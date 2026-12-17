import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { workspaceUndoStack } from "@multica/core/undo";
import { useModalStore } from "@multica/core/modals";
import {
  beginInboxUndoAction,
  hasInboxUndo,
  toastInboxUndo,
} from "../inbox/components/inbox-undo-toast";
import {
  WORKSPACE_UNDO_TOAST_DURATION,
  handleWorkspaceUndoKeyDown,
  pushWorkspaceUndo,
} from "./workspace-undo";

vi.mock("sonner", () => {
  let seq = 0;
  return {
    toast: {
      success: vi.fn(() => ++seq),
      dismiss: vi.fn(),
      error: vi.fn(),
    },
  };
});

type ToastOpts = {
  duration: number;
  action: { label: string; onClick: () => void };
  onDismiss: () => void;
  onAutoClose: () => void;
};

const lastToastOpts = () =>
  vi.mocked(toast.success).mock.calls.at(-1)![1] as unknown as ToastOpts;

function makeKeyEvent(
  init: KeyboardEventInit,
  target: EventTarget = document.body,
): KeyboardEvent {
  const event = new KeyboardEvent("keydown", { cancelable: true, ...init });
  Object.defineProperty(event, "target", { value: target, configurable: true });
  return event;
}

describe("workspace-undo", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    workspaceUndoStack.clear();
    useModalStore.setState({ modal: null, data: null });
  });

  afterEach(() => {
    workspaceUndoStack.clear();
    if (hasInboxUndo()) lastToastOpts().onAutoClose();
  });

  it("shows an 8-second toast with Undo action and pops on click without double-running", () => {
    const undo = vi.fn();
    pushWorkspaceUndo({
      workspaceId: "ws-1",
      message: "Status updated",
      undoLabel: "Undo",
      undo,
    });

    expect(lastToastOpts().duration).toBe(WORKSPACE_UNDO_TOAST_DURATION);
    expect(WORKSPACE_UNDO_TOAST_DURATION).toBe(8_000);

    lastToastOpts().action.onClick();
    lastToastOpts().action.onClick();
    expect(undo).toHaveBeenCalledTimes(1);
    expect(workspaceUndoStack.hasUndo("ws-1")).toBe(false);
  });

  it("undoes via non-editable Cmd+Z / Ctrl+Z and plain Z in LIFO order and dismisses toast", () => {
    const first = vi.fn();
    const second = vi.fn();
    pushWorkspaceUndo({ workspaceId: "ws-1", message: "Status updated", undoLabel: "Undo", undo: first });
    pushWorkspaceUndo({ workspaceId: "ws-1", message: "Priority updated", undoLabel: "Undo", undo: second });

    const cmdZ = makeKeyEvent({ key: "z", code: "KeyZ", metaKey: true });
    // On non-Mac jsdom, ctrlKey matches primary; test both ctrlKey and plain Z
    const ctrlZ = makeKeyEvent({ key: "z", code: "KeyZ", ctrlKey: true });
    const handledPrimary =
      handleWorkspaceUndoKeyDown(cmdZ, "ws-1") || handleWorkspaceUndoKeyDown(ctrlZ, "ws-1");
    expect(handledPrimary).toBe(true);
    expect(second).toHaveBeenCalledTimes(1);
    expect(first).not.toHaveBeenCalled();
    expect(toast.dismiss).toHaveBeenCalledTimes(1);

    const plainZ = makeKeyEvent({ key: "z", code: "KeyZ" });
    expect(handleWorkspaceUndoKeyDown(plainZ, "ws-1")).toBe(true);
    expect(plainZ.defaultPrevented).toBe(true);
    expect(first).toHaveBeenCalledTimes(1);
  });

  it("never intercepts Cmd+Z or Z inside editable fields or when a modal is open", () => {
    const undo = vi.fn();
    pushWorkspaceUndo({ workspaceId: "ws-1", message: "Status updated", undoLabel: "Undo", undo });

    const input = document.createElement("input");
    const textarea = document.createElement("textarea");
    const editableDiv = document.createElement("div");
    editableDiv.setAttribute("contenteditable", "true");
    document.body.append(input, textarea, editableDiv);

    for (const el of [input, textarea, editableDiv]) {
      const ev1 = makeKeyEvent({ key: "z", code: "KeyZ" }, el);
      const ev2 = makeKeyEvent({ key: "z", code: "KeyZ", ctrlKey: true }, el);
      const ev3 = makeKeyEvent({ key: "z", code: "KeyZ", metaKey: true }, el);
      expect(handleWorkspaceUndoKeyDown(ev1, "ws-1")).toBe(false);
      expect(handleWorkspaceUndoKeyDown(ev2, "ws-1")).toBe(false);
      expect(handleWorkspaceUndoKeyDown(ev3, "ws-1")).toBe(false);
    }

    input.remove();
    textarea.remove();
    editableDiv.remove();

    useModalStore.setState({ modal: "create-issue", data: null });
    expect(handleWorkspaceUndoKeyDown(makeKeyEvent({ key: "z", code: "KeyZ" }), "ws-1")).toBe(false);
    expect(undo).not.toHaveBeenCalled();
  });

  it("yields plain Z to an active Inbox undo toast and does not preventDefault when stack is empty", () => {
    const wsUndo = vi.fn();
    const inboxUndo = vi.fn();
    pushWorkspaceUndo({ workspaceId: "ws-1", message: "Status updated", undoLabel: "Undo", undo: wsUndo });
    toastInboxUndo("Archived", { label: "Undo", undo: inboxUndo, turn: beginInboxUndoAction() });

    // Plain Z yields so inbox-undo-toast.ts keeps ownership
    const plainZ = makeKeyEvent({ key: "z", code: "KeyZ" });
    expect(handleWorkspaceUndoKeyDown(plainZ, "ws-1")).toBe(false);
    expect(plainZ.defaultPrevented).toBe(false);
    expect(wsUndo).not.toHaveBeenCalled();

    // Primary Cmd+Z/Ctrl+Z triggers the active Inbox undo cleanly
    const primaryHandled =
      handleWorkspaceUndoKeyDown(makeKeyEvent({ key: "z", code: "KeyZ", metaKey: true }), "ws-1") ||
      handleWorkspaceUndoKeyDown(makeKeyEvent({ key: "z", code: "KeyZ", ctrlKey: true }), "ws-1");
    expect(primaryHandled).toBe(true);
    expect(inboxUndo).toHaveBeenCalledTimes(1);
    expect(wsUndo).not.toHaveBeenCalled();

    // Empty stack leaves Z untouched
    workspaceUndoStack.clear();
    const idleZ = makeKeyEvent({ key: "z", code: "KeyZ" });
    expect(handleWorkspaceUndoKeyDown(idleZ, "ws-1")).toBe(false);
    expect(idleZ.defaultPrevented).toBe(false);
  });
});
