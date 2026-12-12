// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import {
  WORKSPACE_UNDO_DEFAULT_TTL_MS,
  WORKSPACE_UNDO_MAX_ENTRIES,
  createWorkspaceUndoStack,
} from "./workspace-undo-stack";

describe("createWorkspaceUndoStack", () => {
  it("pops entries LIFO within the active workspace and ignores other workspaces", async () => {
    const stack = createWorkspaceUndoStack();
    const order: string[] = [];

    stack.push(
      {
        workspaceId: "ws-1",
        message: "Status updated",
        undoLabel: "Undo",
        undo: () => {
          order.push("ws-1:first");
        },
      },
      1_000,
    );
    stack.push(
      {
        workspaceId: "ws-2",
        message: "Other workspace",
        undoLabel: "Undo",
        undo: () => {
          order.push("ws-2:only");
        },
      },
      1_500,
    );
    stack.push(
      {
        workspaceId: "ws-1",
        message: "Priority updated",
        undoLabel: "Undo",
        undo: () => {
          order.push("ws-1:second");
        },
      },
      2_000,
    );

    expect(stack.hasUndo("ws-1", 2_500)).toBe(true);
    expect(await stack.undoLatest("ws-1", 2_500)).toBe(true);
    expect(await stack.undoLatest("ws-1", 2_500)).toBe(true);
    expect(await stack.undoLatest("ws-1", 2_500)).toBe(false);
    expect(order).toEqual(["ws-1:second", "ws-1:first"]);
    // ws-2 entry remains intact
    expect(stack.hasUndo("ws-2", 2_500)).toBe(true);
  });

  it("expires entries once their TTL elapses", async () => {
    const stack = createWorkspaceUndoStack();
    const undo = vi.fn();
    stack.push(
      {
        workspaceId: "ws-1",
        message: "Issue moved",
        undoLabel: "Undo",
        undo,
      },
      10_000,
    );

    expect(stack.hasUndo("ws-1", 10_000 + WORKSPACE_UNDO_DEFAULT_TTL_MS - 1)).toBe(true);
    expect(stack.hasUndo("ws-1", 10_000 + WORKSPACE_UNDO_DEFAULT_TTL_MS)).toBe(false);
    expect(await stack.undoLatest("ws-1", 10_000 + WORKSPACE_UNDO_DEFAULT_TTL_MS)).toBe(false);
    expect(undo).not.toHaveBeenCalled();
  });

  it("pops atomically before running async undo so concurrent triggers cannot double-undo", async () => {
    const stack = createWorkspaceUndoStack();
    let resolveUndo!: () => void;
    const undo = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveUndo = resolve;
        }),
    );

    const entry = stack.push(
      {
        workspaceId: "ws-1",
        message: "Status updated",
        undoLabel: "Undo",
        undo,
      },
      1_000,
    );

    const first = stack.undoById(entry.id);
    const second = stack.undoById(entry.id);
    expect(await second).toBe(false);
    resolveUndo();
    expect(await first).toBe(true);
    expect(undo).toHaveBeenCalledTimes(1);
  });

  it("routes undo failures to onError and returns false", async () => {
    const stack = createWorkspaceUndoStack();
    const err = new Error("conflict");
    const onError = vi.fn();
    const entry = stack.push(
      {
        workspaceId: "ws-1",
        message: "Status updated",
        undoLabel: "Undo",
        undo: () => Promise.reject(err),
        onError,
      },
      1_000,
    );

    expect(await stack.undoById(entry.id)).toBe(false);
    expect(onError).toHaveBeenCalledWith(err);
  });

  it("caps the stack at WORKSPACE_UNDO_MAX_ENTRIES by dropping oldest entries", () => {
    const stack = createWorkspaceUndoStack();
    const removed: string[] = [];
    stack.subscribeEvents((event) => {
      if (event.type === "removed") removed.push(event.id);
    });

    const ids: string[] = [];
    for (let i = 0; i < WORKSPACE_UNDO_MAX_ENTRIES + 3; i++) {
      ids.push(
        stack.push(
          {
            workspaceId: "ws-1",
            message: `Action ${i}`,
            undoLabel: "Undo",
            undo: vi.fn(),
          },
          1_000 + i,
        ).id,
      );
    }

    expect(stack.store.getState().entries).toHaveLength(WORKSPACE_UNDO_MAX_ENTRIES);
    expect(removed).toEqual(ids.slice(0, 3));
  });

  it("clears entries for one workspace without touching another", () => {
    const stack = createWorkspaceUndoStack();
    stack.push({ workspaceId: "ws-1", message: "A", undoLabel: "Undo", undo: vi.fn() }, 1_000);
    stack.push({ workspaceId: "ws-2", message: "B", undoLabel: "Undo", undo: vi.fn() }, 1_000);

    stack.clear("ws-1");
    expect(stack.hasUndo("ws-1", 1_100)).toBe(false);
    expect(stack.hasUndo("ws-2", 1_100)).toBe(true);
  });
});
