import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { issueKeys } from "@multica/core/issues/queries";
import { workspaceUndoStack } from "@multica/core/undo";
import type { Issue } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import {
  captureBatchIssueUndoSnapshot,
  captureSingleIssueUndoSnapshot,
  pushBatchIssueUndo,
  pushSingleIssueUndo,
} from "./issue-undo";
import { useIssueSurfaceActions } from "../surface/use-issue-surface-actions";

vi.mock("sonner", () => {
  let seq = 0;
  return {
    toast: {
      success: vi.fn(() => ++seq),
      error: vi.fn(),
      dismiss: vi.fn(),
    },
  };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

const WS = "ws-1";

function makeIssue(overrides: Partial<Issue> = {}): Issue {
  return {
    id: "issue-1",
    workspace_id: WS,
    identifier: "MUL-1",
    number: 1,
    title: "Fix undo",
    description: null,
    status: "todo",
    priority: "medium",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user-1",
    parent_issue_id: null,
    project_id: "proj-1",
    position: 100,
    due_date: null,
    start_date: null,
    stage: null,
    metadata: {},
    properties: {},
    revision: 1,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

describe("issue-undo", () => {
  let qc: QueryClient;

  beforeEach(() => {
    vi.clearAllMocks();
    workspaceUndoStack.clear();
    qc = new QueryClient({
      defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
    });
  });

  it("captures only reversible fields and skips no-op or non-reversible text edits", () => {
    const issue = makeIssue();
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { title: "New title" })).toBeNull();
    expect(captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "todo" })).toBeNull();

    const statusSnap = captureSingleIssueUndoSnapshot(qc, WS, issue.id, { status: "done" });
    expect(statusSnap).toEqual({
      issueId: issue.id,
      identifier: "MUL-1",
      kind: "status",
      previousPatch: { status: "todo" },
    });

    const moveSnap = captureSingleIssueUndoSnapshot(
      qc,
      WS,
      issue.id,
      { status: "in_progress", position: 250 },
      { isMove: true },
    );
    expect(moveSnap).toEqual({
      issueId: issue.id,
      identifier: "MUL-1",
      kind: "move",
      previousPatch: { status: "todo", position: 100 },
    });
  });

  // A cross-project move can remap the status onto the target project's
  // workflow; the undo must send the pre-move status back with the project,
  // even though the move request itself only changes the project.
  it("captures the pre-move status for a cross-project move", () => {
    const qc = new QueryClient();
    const issue = makeIssue({ project_id: "proj-1", status: "todo" });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    const moveSnap = captureSingleIssueUndoSnapshot(
      qc,
      WS,
      issue.id,
      { project_id: "proj-2" },
      { isMove: true },
    );
    expect(moveSnap).toEqual({
      issueId: issue.id,
      identifier: "MUL-1",
      kind: "move",
      previousPatch: { project_id: "proj-1", status: "todo" },
    });
  });

  it("survives caller unmount and reverts single issue update with suppress_run: true", async () => {
    const issue = makeIssue({ status: "todo", priority: "low" });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    let resolveForward!: (updated: Issue) => void;
    const updateIssue = vi
      .fn()
      .mockImplementationOnce(
        () =>
          new Promise<Issue>((resolve) => {
            resolveForward = resolve;
          }),
      )
      .mockImplementationOnce(async (_id: string, patch: Record<string, unknown>) => ({
        ...issue,
        ...patch,
        revision: 3,
      }));

    setApiInstance({ updateIssue } as unknown as ApiClient);

    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    // Mount hook inside i18n provider via renderWithI18n wrapper
    let controller!: ReturnType<typeof useIssueSurfaceActions>;
    function Harness() {
      controller = useIssueSurfaceActions({ createDefaults: {} });
      return null;
    }
    const view = renderWithI18n(wrapper({ children: <Harness /> }));

    act(() => {
      controller.actions.updateIssue(issue.id, { status: "in_progress" });
    });

    // Unmount caller BEFORE the forward write settles.
    await waitFor(() => expect(updateIssue).toHaveBeenCalledTimes(1));
    view.unmount();

    await act(async () => {
      resolveForward({ ...issue, status: "in_progress", revision: 2 });
    });

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS)).toBe(true));
    expect(toast.success).toHaveBeenCalledTimes(1);

    await act(async () => {
      await workspaceUndoStack.undoLatest(WS);
    });

    expect(updateIssue).toHaveBeenNthCalledWith(2, issue.id, {
      status: "todo",
      suppress_run: true,
    });
    expect(qc.getQueryData<Issue>(issueKeys.detail(WS, issue.id))?.status).toBe("todo");
  });

  it("groups heterogeneous previous batch values and restores each issue on undo", async () => {
    const i1 = makeIssue({ id: "i1", status: "todo", priority: "low" });
    const i2 = makeIssue({ id: "i2", status: "in_progress", priority: "high" });
    const i3 = makeIssue({ id: "i3", status: "todo", priority: "urgent" });
    const batchUpdateIssues = vi.fn().mockResolvedValue({ updated: 2 });
    setApiInstance({ batchUpdateIssues } as unknown as ApiClient);

    const snapshot = captureBatchIssueUndoSnapshot(
      qc,
      WS,
      ["i1", "i2", "i3"],
      { status: "done" },
      [i1, i2, i3],
    );
    expect(snapshot).not.toBeNull();
    expect(snapshot?.groups).toHaveLength(2);

    pushBatchIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Updated 3 issues",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo change",
    });

    await workspaceUndoStack.undoLatest(WS);

    expect(batchUpdateIssues).toHaveBeenCalledTimes(2);
    expect(batchUpdateIssues).toHaveBeenCalledWith(["i1", "i3"], {
      status: "todo",
      suppress_run: true,
    });
    expect(batchUpdateIssues).toHaveBeenCalledWith(["i2"], {
      status: "in_progress",
      suppress_run: true,
    });
  });

  it("records undo for board/list drag-and-drop moveIssue and restores previous status and position", async () => {
    const issue = makeIssue({ id: "i-drag", status: "todo", position: 42 });
    qc.setQueryData(issueKeys.detail(WS, issue.id), issue);

    const moveIssue = vi.fn(async () => ({ ...issue, status: "in_progress", position: 99, revision: 2 }));
    const updateIssue = vi.fn(async (_id: string, patch: Record<string, unknown>) => ({
      ...issue,
      ...patch,
      revision: 3,
    }));
    setApiInstance({ moveIssue, updateIssue } as unknown as ApiClient);

    const { result } = renderHook(
      () => useIssueSurfaceActions({ createDefaults: {} }),
      {
        wrapper: ({ children }: { children: ReactNode }) => (
          <QueryClientProvider client={qc}>{children}</QueryClientProvider>
        ),
      },
    );

    const onSettled = vi.fn();
    act(() => {
      result.current.moveIssue(
        issue.id,
        { status: "in_progress", position: 99, before_id: "a", after_id: "b" },
        onSettled,
      );
    });

    await waitFor(() => expect(workspaceUndoStack.hasUndo(WS)).toBe(true));
    expect(onSettled).toHaveBeenCalledTimes(1);

    await act(async () => {
      await workspaceUndoStack.undoLatest(WS);
    });

    expect(updateIssue).toHaveBeenCalledWith(issue.id, {
      status: "todo",
      position: 42,
      suppress_run: true,
    });
  });

  it("optimistically patches, invalidates, and rolls back parent children cache when undoing a sub-issue edit", async () => {
    const parentId = "parent-1";
    const child = makeIssue({
      id: "child-1",
      parent_issue_id: parentId,
      status: "todo",
      priority: "low",
    });
    // Sub-issue exists only in parent's children cache (e.g. SubIssueRow on parent detail page)
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [child]);

    const snapshot = captureSingleIssueUndoSnapshot(qc, WS, child.id, { status: "done" });
    expect(snapshot).not.toBeNull();
    // Simulate forward update having landed in children cache
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [{ ...child, status: "done" }]);

    let resolveUndo!: (v: Issue) => void;
    const updateIssue = vi.fn(
      () =>
        new Promise<Issue>((res) => {
          resolveUndo = res;
        }),
    );
    setApiInstance({ updateIssue } as unknown as ApiClient);
    const invalidateSpy = vi.spyOn(qc, "invalidateQueries");

    pushSingleIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Status updated",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo",
    });

    const undoPromise = workspaceUndoStack.undoLatest(WS);
    // 0ms optimistic revert in parent's children cache before server resolves
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parentId))?.[0]?.status).toBe("todo");

    resolveUndo({ ...child, status: "todo", revision: 2 });
    await undoPromise;

    expect(updateIssue).toHaveBeenCalledWith(child.id, {
      status: "todo",
      suppress_run: true,
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueKeys.children(WS, parentId),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: issueKeys.childProgress(WS),
    });

    // Failure rolls back children cache to pre-undo status
    qc.setQueryData<Issue[]>(issueKeys.children(WS, parentId), [{ ...child, status: "done" }]);
    const failingUpdate = vi.fn().mockRejectedValue(new Error("boom"));
    setApiInstance({ updateIssue: failingUpdate } as unknown as ApiClient);
    pushSingleIssueUndo({
      qc,
      wsId: WS,
      snapshot: snapshot!,
      message: "Status updated",
      undoLabel: "Undo",
      undoFailedMessage: "Failed to undo",
    });

    await workspaceUndoStack.undoLatest(WS);
    expect(qc.getQueryData<Issue[]>(issueKeys.children(WS, parentId))?.[0]?.status).toBe("done");
  });
});
