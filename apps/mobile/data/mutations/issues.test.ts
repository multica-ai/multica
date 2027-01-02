// @vitest-environment node
import { MutationObserver, onlineManager, QueryClient, QueryObserver } from "@tanstack/react-query";
import { EMPTY_APP_CONFIG } from "@multica/core/api/schemas";
import type { AppConfigResponse } from "@multica/core/api/schemas";
import type { AgentTask, Comment, Issue, TimelineEntry } from "@multica/core/types";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/data/api";
import { appConfigOptions } from "@/data/queries/billing";
import { inboxKeys } from "@/data/queries/inbox";
import { issueKeys } from "@/data/queries/issue-keys";
import { appendCreatedComment, commentToTimelineEntry } from "@/data/realtime/issue-ws-updaters";
import { useFailedCommentsStore } from "@/data/stores/failed-comments-store";
import { useAuthStore } from "@/data/auth-store";
import {
  discardFailedComment,
  prepareComposerComment,
  sendComment,
  useAnswerCommentQuestion,
  useCancelTask,
  useCreateComment,
  useDeleteComment,
  useDeleteIssue,
  useUpdateIssue,
  type CreateCommentVars,
} from "./issues";
import type { CommentRequest } from "@/lib/comment-idempotency";

const state = vi.hoisted(() => ({
  qc: undefined as unknown as QueryClient,
  wsId: "workspace-1",
  observer: undefined as unknown as MutationObserver<unknown, unknown, unknown, unknown>,
  reuseObserver: false,
  result: () => ({} as { isPending: boolean; isPaused: boolean; isSuccess: boolean; isError: boolean }),
}));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQueryClient: () => state.qc,
    // Drive the hook's options through a real MutationObserver so the test
    // runs the same mutate → onSuccess → onSettled lifecycle as the app.
    useMutation: (
      options: ConstructorParameters<typeof actual.MutationObserver>[1],
    ) => {
      const observer = state.reuseObserver
        ? state.observer
        : new actual.MutationObserver(state.qc, options);
      observer.setOptions(options);
      state.observer = observer;
      state.result = () => observer.getCurrentResult();
      return { mutateAsync: (variables: unknown) => observer.mutate(variables) };
    },
  };
});

vi.mock("@/data/api", () => ({
  api: {
    answerCommentQuestion: vi.fn(),
    createComment: vi.fn(),
    deleteComment: vi.fn(async () => undefined),
    cancelTaskById: vi.fn(async () => undefined),
    deleteIssue: vi.fn(async () => undefined),
    updateIssue: vi.fn(async () => ({} as Issue)),
  },
}));

vi.mock("@/data/auth-store", () => ({ useAuthStore: vi.fn() }));

vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (
    selector: (s: { currentWorkspaceId: string }) => unknown,
  ) => selector({ currentWorkspaceId: state.wsId }),
}));

const wsId = "workspace-1";
const issueId = "issue-1";
const timelineKey = issueKeys.timeline(wsId, issueId);

function comment(id: string, parentId: string | null = null): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    created_at: "2026-09-11T07:00:00Z",
    content: `content of ${id}`,
    parent_id: parentId,
  };
}

// A thread whose root has a reply chain, plus an unrelated comment.
function seedThread() {
  state.qc.setQueryData<TimelineEntry[]>(timelineKey, [
    comment("comment-1"),
    comment("reply-1", "comment-1"),
    comment("reply-2", "reply-1"),
    comment("comment-2"),
  ]);
}

describe("useCreateComment retry after a lost response", () => {
  const saved = { ...comment("comment-1", "root-1"), content: "ping" };
  let server: TimelineEntry[];
  let refetchFails: boolean;
  let stopWatching: () => void;

  beforeEach(async () => {
    server = [];
    refetchFails = false;
    state.qc = new QueryClient({
      defaultOptions: { mutations: { retry: false }, queries: { retry: false } },
    });
    const timeline = new QueryObserver<TimelineEntry[]>(state.qc, {
      queryKey: timelineKey,
      queryFn: async () => {
        if (refetchFails) throw new Error("offline");
        return [...server];
      },
    });
    stopWatching = timeline.subscribe(() => {});
    await vi.waitFor(() => expect(state.qc.getQueryData(timelineKey)).toEqual([]));
    vi.mocked(useAuthStore).mockReturnValue("user-1");
    useFailedCommentsStore.setState({ failed: {} });
    // The server saves the comment, but only the second attempt hears back.
    vi.mocked(api.createComment)
      .mockReset()
      .mockImplementationOnce(async () => {
        server = [saved];
        throw new Error("Request timed out after 30000ms");
      })
      .mockResolvedValueOnce({ id: saved.id } as Comment);
  });

  afterEach(() => {
    stopWatching();
    vi.mocked(useAuthStore).mockReset();
  });

  it.each(["before the failure", "before the retry", "after the retry"])(
    "sends the same key and shows one comment when comment:created arrives %s",
    async (arrives) => {
      const broadcast = () => appendCreatedComment(state.qc, wsId, issueId, saved);
      const sending = useCreateComment(issueId).mutateAsync({
        content: "ping",
        parentId: "root-1",
        idempotencyKey: "key-1",
      });
      const failure = expect(sending).rejects.toThrow("timed out");
      if (arrives === "before the failure") broadcast();
      await failure;
      if (arrives === "before the retry") broadcast();

      const [[optimisticId, failed]] = Object.entries(useFailedCommentsStore.getState().failed);
      discardFailedComment(state.qc, wsId, issueId, optimisticId);
      await useCreateComment(issueId).mutateAsync(failed);
      if (arrives === "after the retry") broadcast();

      const attempts = vi.mocked(api.createComment).mock.calls;
      expect(attempts).toHaveLength(2);
      expect(attempts[0]![2]).toMatchObject({ parentId: "root-1", idempotencyKey: "key-1" });
      expect(attempts[1]).toEqual(attempts[0]);
      await vi.waitFor(() => expect(state.qc.getQueryData(timelineKey)).toEqual([saved]));
      expect(useFailedCommentsStore.getState().failed).toEqual({});
    },
  );

  const typed = { content: "ping", parentId: "root-1" };
  const failedRows = () => Object.entries(useFailedCommentsStore.getState().failed);
  const keysSent = () =>
    vi.mocked(api.createComment).mock.calls.map(([, , opts]) => opts?.idempotencyKey);

  // Mirrors InlineCommentComposer.onSubmit: only the draft restored after a
  // failed send carries that send's key into the next send.
  function composer() {
    let restored: CreateCommentVars | null = null;
    return async (request: CommentRequest = typed) => {
      const previous = restored;
      restored = null;
      const vars = prepareComposerComment(state.qc, wsId, issueId, previous, request);
      try {
        await sendComment(useCreateComment(issueId), vars);
      } catch (err) {
        restored = vars;
        throw err;
      }
    };
  }

  // Mirrors the failed row's Retry in comment-card.tsx.
  function retryRow() {
    const [[optimisticId, failed]] = failedRows();
    discardFailedComment(state.qc, wsId, issueId, optimisticId);
    return { key: failed.idempotencyKey, done: sendComment(useCreateComment(issueId), failed) };
  }

  function deferred() {
    let resolve!: (value: Comment) => void;
    let reject!: (err: Error) => void;
    const promise = new Promise<Comment>((res, rej) => {
      resolve = res;
      reject = rej;
    });
    return { promise, resolve, reject };
  }

  it("reuses the key when the restored text is sent again, and replaces the failed row", async () => {
    const send = composer();
    await expect(send()).rejects.toThrow("timed out");
    expect(failedRows()).toHaveLength(1);

    await send();

    const [first, second] = keysSent();
    expect(second).toBe(first);
    await vi.waitFor(() => expect(state.qc.getQueryData(timelineKey)).toEqual([saved]));
    expect(failedRows()).toEqual([]);
  });

  it("keeps one failed row when resending the restored text keeps failing", async () => {
    vi.mocked(api.createComment).mockReset().mockRejectedValue(new Error("Network request failed"));
    const send = composer();

    for (let attempt = 0; attempt < 3; attempt++) {
      await expect(send()).rejects.toThrow("Network request failed");
    }

    expect(new Set(keysSent()).size).toBe(1);
    expect(failedRows()).toHaveLength(1);
    const rows = state.qc.getQueryData<TimelineEntry[]>(timelineKey) ?? [];
    expect(rows.map((e) => e.id)).toEqual([failedRows()[0]![0]]);
  });

  it("gives A a new key after A failed and B was sent, and leaves A's row retrying with its own key", async () => {
    vi.mocked(api.createComment)
      .mockReset()
      .mockRejectedValueOnce(new Error("Request timed out after 30000ms"))
      .mockResolvedValueOnce({ id: "comment-b" } as Comment)
      .mockResolvedValueOnce({ id: "comment-a2" } as Comment)
      .mockResolvedValueOnce({ id: "comment-a" } as Comment);
    const send = composer();

    await expect(send()).rejects.toThrow("timed out");
    await send({ content: "later" });
    await send();
    const retry = retryRow();
    await retry.done;

    const [a, b, newA, retried] = keysSent();
    expect(new Set([a, b, newA]).size).toBe(3);
    expect(retried).toBe(a);
  });

  it.each(["succeeds", "fails"])(
    "sends once when the restored text is sent while a Retry is in flight and the Retry %s",
    async (outcome) => {
      const answer = deferred();
      vi.mocked(api.createComment)
        .mockReset()
        .mockRejectedValueOnce(new Error("Request timed out after 30000ms"))
        .mockReturnValueOnce(answer.promise)
        .mockResolvedValueOnce({ id: saved.id } as Comment);
      const send = composer();
      await expect(send()).rejects.toThrow("timed out");

      const retry = retryRow();
      await vi.waitFor(() => expect(api.createComment).toHaveBeenCalledTimes(2));
      const resend = send();

      if (outcome === "succeeds") {
        answer.resolve({ id: saved.id } as Comment);
        await Promise.all([retry.done, resend]);
        expect(api.createComment).toHaveBeenCalledTimes(2);
        expect(failedRows()).toEqual([]);
        return;
      }
      answer.reject(new Error("Network request failed"));
      await expect(retry.done).rejects.toThrow("Network request failed");
      await expect(resend).rejects.toThrow("Network request failed");
      expect(api.createComment).toHaveBeenCalledTimes(2);
      expect(failedRows()).toHaveLength(1);

      // The draft is still linked to that send: resending it replaces the row.
      await send();
      expect(new Set(keysSent()).size).toBe(1);
      expect(failedRows()).toEqual([]);
      const rows = state.qc.getQueryData<TimelineEntry[]>(timelineKey) ?? [];
      expect(rows.filter((e) => e.id.startsWith("optimistic-"))).toEqual([]);
    },
  );

  it("sends once when the restored text is sent while a Retry waits for the network", async () => {
    vi.mocked(api.createComment).mockResolvedValue({ id: saved.id } as Comment);
    const send = composer();
    await expect(send()).rejects.toThrow("timed out");
    state.qc.mount();
    onlineManager.setOnline(false);
    try {
      const retry = retryRow();
      const resend = send();
      // Let onMutate finish: the paused Retry has its row but no request yet.
      await new Promise((resolve) => setTimeout(resolve, 0));
      expect(api.createComment).toHaveBeenCalledTimes(1);

      onlineManager.setOnline(true);
      await Promise.all([retry.done, resend]);
    } finally {
      onlineManager.setOnline(true);
      state.qc.unmount();
    }

    const [first, ...later] = keysSent();
    expect(later).toEqual([first]);
    await vi.waitFor(() => expect(state.qc.getQueryData(timelineKey)).toEqual([saved]));
    expect(failedRows()).toEqual([]);
  });

  it.each(["Retry succeeds", "the row is discarded"])(
    "gives the restored text a new key once %s",
    async (ending) => {
      vi.mocked(api.createComment).mockResolvedValueOnce({ id: "comment-2" } as Comment);
      const send = composer();
      await expect(send()).rejects.toThrow("timed out");
      if (ending === "Retry succeeds") {
        await retryRow().done;
      } else {
        const [[optimisticId]] = failedRows();
        discardFailedComment(state.qc, wsId, issueId, optimisticId);
      }

      await send();

      const keys = keysSent();
      expect(keys.at(-1)).not.toBe(keys[0]);
    },
  );

  it("shows the saved comment when the refetch after the send fails", async () => {
    const savedComment = {
      id: "comment-1",
      issue_id: issueId,
      author_type: "member",
      author_id: "user-1",
      content: "ping",
      type: "comment",
      parent_id: "root-1",
      reactions: [],
      attachments: [],
      created_at: "2026-09-11T07:00:00Z",
      updated_at: "2026-09-11T07:00:00Z",
    } as unknown as Comment;
    vi.mocked(api.createComment).mockReset().mockResolvedValueOnce(savedComment);
    refetchFails = true;

    await composer()();

    expect(state.qc.getQueryData(timelineKey)).toEqual([commentToTimelineEntry(savedComment)]);
    expect(failedRows()).toEqual([]);
  });
});

describe("useDeleteComment", () => {
  beforeEach(() => {
    state.qc = new QueryClient();
    vi.mocked(api.deleteComment).mockClear();
  });

  it("uses the keep-replies route and tombstones a comment with replies when the server declares it", async () => {
    state.qc.setQueryData(appConfigOptions().queryKey, {
      ...EMPTY_APP_CONFIG,
      comment_delete_keep_replies_supported: true,
    });
    seedThread();

    await useDeleteComment(issueId).mutateAsync("comment-1");

    expect(api.deleteComment).toHaveBeenCalledWith("comment-1", { keepReplies: true });
    const timeline = state.qc.getQueryData<TimelineEntry[]>(timelineKey);
    expect(timeline?.map((e) => e.id)).toEqual(["comment-1", "reply-1", "reply-2", "comment-2"]);
    expect(timeline?.[0]).toMatchObject({ content: "" });
    expect(timeline?.[0]?.deleted_at).toEqual(expect.any(String));
  });

  it.each<[string, AppConfigResponse | undefined]>([
    ["has not loaded", undefined],
    ["omits the capability", { cdn_domain: "", allow_signup: true }],
    ["declares it false", { ...EMPTY_APP_CONFIG, comment_delete_keep_replies_supported: false }],
  ])("uses the legacy route and drops every cached reply when the config %s", async (_label, config) => {
    if (config) state.qc.setQueryData(appConfigOptions().queryKey, config);
    seedThread();

    await useDeleteComment(issueId).mutateAsync("comment-1");

    expect(api.deleteComment).toHaveBeenCalledWith("comment-1", { keepReplies: false });
    expect(state.qc.getQueryData<TimelineEntry[]>(timelineKey)?.map((e) => e.id)).toEqual([
      "comment-2",
    ]);
  });

  it("refetches the owner issue projections because the 204 carries no issue_revision", async () => {
    const issue = { id: issueId, revision: 3 } as Issue;
    const myKey = issueKeys.myList(wsId, "assigned", { assignee_id: "user-1" });
    state.qc.setQueryData<Issue>(issueKeys.detail(wsId, issueId), issue);
    state.qc.setQueryData<Issue[]>(myKey, [issue]);
    state.qc.setQueryData<Issue[]>(issueKeys.list(wsId), [issue]);

    await useDeleteComment(issueId).mutateAsync("comment-1");

    for (const key of [issueKeys.detail(wsId, issueId), myKey, issueKeys.list(wsId)]) {
      expect(state.qc.getQueryState(key)?.isInvalidated).toBe(true);
    }
  });
});

function deferred() {
  let resolve!: () => void;
  let reject!: (error: Error) => void;
  const promise = new Promise<void>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

describe("useUpdateIssue blocker references", () => {
  it("keeps reference objects while blocker IDs are submitted and accepts the server result", async () => {
    state.wsId = wsId;
    state.reuseObserver = false;
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    const key = issueKeys.detail(wsId, issueId);
    const blocker = { id: "blocker-1", identifier: "TEST-1", title: "Prerequisite", status: "todo", via: "manual", closed: false };
    const previous = { id: issueId, revision: 1, title: "Before", blocked_by: [blocker], blocked_count: 1 } as Issue;
    const server = { ...previous, revision: 2, title: "After", blocked_by: [], blocked_count: 0 };
    state.qc.setQueryData(key, previous);
    const request = deferred();
    vi.mocked(api.updateIssue).mockImplementationOnce(async () => {
      await request.promise;
      return server;
    });
    const patch = { title: "After", blocked_by: ["blocker-2"], remove_blocked_by: ["blocker-1"] };
    const mutation = useUpdateIssue(issueId).mutateAsync(patch);
    await vi.waitFor(() => expect(api.updateIssue).toHaveBeenCalledWith(issueId, patch));
    expect(state.qc.getQueryData<Issue>(key)).toMatchObject({ title: "After", blocked_by: [blocker], blocked_count: 1 });
    expect(state.qc.getQueryData<Issue>(key)).not.toHaveProperty("remove_blocked_by");
    request.resolve();
    await mutation;
    expect(state.qc.getQueryData<Issue>(key)).toEqual(server);
    state.qc.clear();
  });
});

const activeKey = issueKeys.activeTasks(wsId, issueId);
const tasksKey = issueKeys.tasks(wsId, issueId);
const run = { id: "task-1", status: "running" } as AgentTask;
const otherRun = { id: "task-2", status: "queued" } as AgentTask;

describe("useCancelTask", () => {
  beforeEach(() => {
    onlineManager.setOnline(true);
    state.wsId = wsId;
    state.reuseObserver = false;
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    state.qc.mount();
    state.qc.setQueryData(activeKey, [run, otherRun]);
    state.qc.setQueryData(tasksKey, [run, otherRun]);
    vi.mocked(api.cancelTaskById).mockReset();
  });

  afterEach(() => {
    onlineManager.setOnline(true);
    state.qc.unmount();
    state.qc.clear();
    state.reuseObserver = false;
    state.wsId = wsId;
  });

  it("keeps the run visible while the API is pending and refreshes both lists after acknowledgement", async () => {
    const request = deferred();
    vi.mocked(api.cancelTaskById).mockReturnValue(request.promise);
    const pending = useCancelTask(issueId).mutateAsync(run.id);
    await vi.waitFor(() => expect(api.cancelTaskById).toHaveBeenCalledWith(run.id));
    const visibleBeforeAcknowledgement = state.qc.getQueryData(activeKey);
    expect(state.result().isPending).toBe(true);
    request.resolve();
    await pending;

    expect(visibleBeforeAcknowledgement).toEqual([run, otherRun]);
    // The cached list changes only when an authoritative refetch/WS update arrives.
    expect(state.qc.getQueryData(activeKey)).toEqual([run, otherRun]);
    expect(state.result().isSuccess).toBe(true);
    expect(state.qc.getQueryState(activeKey)?.isInvalidated).toBe(true);
    expect(state.qc.getQueryState(tasksKey)?.isInvalidated).toBe(true);
  });

  it("exposes rejection without rolling a newer authoritative cache update back", async () => {
    const request = deferred();
    vi.mocked(api.cancelTaskById).mockReturnValue(request.promise);
    const pending = useCancelTask(issueId).mutateAsync(run.id);
    const rejected = expect(pending).rejects.toThrow("Stop rejected");
    await vi.waitFor(() => expect(api.cancelTaskById).toHaveBeenCalledOnce());
    // Another run completes while this request is in flight.
    state.qc.setQueryData(activeKey, [run]);
    request.reject(new Error("Stop rejected"));
    await rejected;

    expect(state.result().isError).toBe(true);
    expect(state.qc.getQueryData(activeKey)).toEqual([run]);
    expect(state.qc.getQueryState(activeKey)?.isInvalidated).toBe(true);
    expect(state.qc.getQueryState(tasksKey)?.isInvalidated).toBe(true);
  });

  it("keeps offline-paused runs visible before any request and resumes on reconnect", async () => {
    onlineManager.setOnline(false);
    vi.mocked(api.cancelTaskById).mockResolvedValue(undefined);
    const pending = useCancelTask(issueId).mutateAsync(run.id);
    await vi.waitFor(() => expect(state.result().isPaused).toBe(true));
    // Let async onMutate finish even though the mutation is already paused.
    await new Promise((resolve) => setTimeout(resolve, 0));
    const visibleWhileOffline = state.qc.getQueryData(activeKey);
    expect(api.cancelTaskById).not.toHaveBeenCalled();
    onlineManager.setOnline(true);
    await pending;

    expect(visibleWhileOffline).toEqual([run, otherRun]);
    expect(api.cancelTaskById).toHaveBeenCalledExactlyOnceWith(run.id);
    expect(state.result().isSuccess).toBe(true);
  });

  it("invalidates only the originating workspace and issue after a workspace switch", async () => {
    const otherWorkspace = issueKeys.activeTasks("workspace-2", issueId);
    const otherIssue = issueKeys.activeTasks(wsId, "issue-2");
    state.qc.setQueryData(otherWorkspace, [otherRun]);
    state.qc.setQueryData(otherIssue, [otherRun]);
    const request = deferred();
    vi.mocked(api.cancelTaskById).mockReturnValue(request.promise);
    const pending = useCancelTask(issueId).mutateAsync(run.id);
    await vi.waitFor(() => expect(api.cancelTaskById).toHaveBeenCalledOnce());
    state.wsId = "workspace-2";
    // A real mounted hook updates its pending mutation options on rerender.
    state.reuseObserver = true;
    useCancelTask(issueId);
    request.resolve();
    await pending;

    expect(state.qc.getQueryState(activeKey)?.isInvalidated).toBe(true);
    for (const key of [otherWorkspace, otherIssue]) {
      expect(state.qc.getQueryData(key)).toEqual([otherRun]);
      expect(state.qc.getQueryState(key)?.isInvalidated).toBe(false);
    }
  });
});

describe("useDeleteIssue", () => {
  const listKey = issueKeys.list(wsId);
  const assignedKey = issueKeys.myList(wsId, "assigned", { assignee_id: "user-1" });
  const createdKey = issueKeys.myList(wsId, "created", { creator_id: "user-1" });
  const detailKey = issueKeys.detail(wsId, issueId);
  const issue = { id: issueId, title: "Keep until deleted" } as Issue;
  const other = { id: "issue-2" } as Issue;

  beforeEach(() => {
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    vi.mocked(api.deleteIssue).mockReset();
    for (const key of [listKey, assignedKey, createdKey]) {
      state.qc.setQueryData<Issue[]>(key, [issue, other]);
    }
    state.qc.setQueryData(detailKey, issue);
    state.qc.setQueryData(timelineKey, [comment("comment-1")]);
    state.qc.setQueryData(issueKeys.activeTasks(wsId, issueId), [{ id: "run-1" }]);
    state.qc.setQueryData(issueKeys.tasks(wsId, issueId), [{ id: "run-1" }]);
    state.qc.setQueryData(issueKeys.list("other-workspace"), [issue]);
  });

  it("keeps lists and details while pending, then clears them only after success", async () => {
    let resolveDelete!: () => void;
    vi.mocked(api.deleteIssue).mockReturnValueOnce(new Promise<void>((resolve) => { resolveDelete = resolve; }));
    const pending = useDeleteIssue().mutateAsync(issueId);
    await vi.waitFor(() => expect(api.deleteIssue).toHaveBeenCalledWith(issueId));
    for (const key of [listKey, assignedKey, createdKey]) {
      expect(state.qc.getQueryData(key)).toEqual([issue, other]);
    }
    expect(state.qc.getQueryData(detailKey)).toEqual(issue);
    resolveDelete();
    await pending;
    for (const key of [listKey, assignedKey, createdKey]) {
      expect(state.qc.getQueryData(key)).toEqual([other]);
    }
    for (const key of [detailKey, timelineKey, issueKeys.activeTasks(wsId, issueId), issueKeys.tasks(wsId, issueId)]) {
      expect(state.qc.getQueryState(key)).toBeUndefined();
    }
    expect(state.qc.getQueryData(issueKeys.list("other-workspace"))).toEqual([issue]);
  });

  it.each([403, 500])("keeps all issue caches intact when deletion fails with %s", async (status) => {
    const error = Object.assign(new Error("Delete rejected"), { status });
    vi.mocked(api.deleteIssue).mockRejectedValueOnce(error);
    await expect(useDeleteIssue().mutateAsync(issueId)).rejects.toBe(error);
    for (const key of [listKey, assignedKey, createdKey]) {
      expect(state.qc.getQueryData(key)).toEqual([issue, other]);
      expect(state.qc.getQueryState(key)?.isInvalidated).toBe(false);
    }
    expect(state.qc.getQueryData(detailKey)).toEqual(issue);
    expect(state.qc.getQueryData(timelineKey)).toEqual([comment("comment-1")]);
    expect(state.qc.getQueryData(issueKeys.activeTasks(wsId, issueId))).toEqual([{ id: "run-1" }]);
    expect(state.qc.getQueryData(issueKeys.tasks(wsId, issueId))).toEqual([{ id: "run-1" }]);
  });
});

describe("useAnswerCommentQuestion", () => {
  beforeEach(() => {
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    state.reuseObserver = false;
    vi.mocked(api.answerCommentQuestion).mockReset();
  });

  it("updates the question comment, appends the answer comment, and invalidates tasks/inbox", async () => {
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [
      {
        type: "comment",
        id: "comment-q1",
        actor_type: "agent",
        actor_id: "agent-1",
        created_at: "2026-12-25T10:00:00Z",
        content: "Pick one",
        question: {
          text: "Pick one",
          questions: [
            {
              id: "q1",
              title: "Mode",
              description: "Mode?",
              type: "single",
              allow_other: false,
              options: [{ id: "opt-a", label: "A" }],
            },
          ],
        },
      },
    ]);
    const tasksKey = issueKeys.tasks(wsId, issueId);
    const activeKey = issueKeys.activeTasks(wsId, issueId);
    const inboxListKey = inboxKeys.list(wsId);
    const unreadSummaryKey = inboxKeys.unreadSummary();
    state.qc.setQueryData(tasksKey, []);
    state.qc.setQueryData(activeKey, []);
    state.qc.setQueryData(inboxListKey, []);
    state.qc.setQueryData(unreadSummaryKey, []);

    vi.mocked(api.answerCommentQuestion).mockResolvedValueOnce({
      question: {
        id: "comment-q1",
        issue_id: issueId,
        author_type: "agent",
        author_id: "agent-1",
        content: "Pick one",
        type: "comment",
        parent_id: null,
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:00:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        revision: 2,
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        question_answered_at: "2026-12-25T10:02:00Z",
        question_answer_comment_id: "comment-a1",
      },
      answer: {
        id: "comment-a1",
        issue_id: issueId,
        author_type: "member",
        author_id: "user-1",
        content: "A",
        type: "comment",
        parent_id: "comment-q1",
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:02:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        revision: 1,
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        question_answer: {
          question_comment_id: "comment-q1",
          answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
        },
      },
      agent_started: true,
    });

    await useAnswerCommentQuestion(issueId).mutateAsync({
      commentId: "comment-q1",
      answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
    });

    const timeline = state.qc.getQueryData<TimelineEntry[]>(timelineKey);
    expect(timeline).toHaveLength(2);
    expect(timeline?.[0]).toMatchObject({
      id: "comment-q1",
      question_answered_at: "2026-12-25T10:02:00Z",
      question_answer_comment_id: "comment-a1",
    });
    expect(timeline?.[1]).toMatchObject({
      id: "comment-a1",
      parent_id: "comment-q1",
      question_answer: {
        question_comment_id: "comment-q1",
        answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
      },
    });
    expect(state.qc.getQueryState(tasksKey)?.isInvalidated).toBe(true);
    expect(state.qc.getQueryState(activeKey)?.isInvalidated).toBe(true);
    expect(state.qc.getQueryState(inboxListKey)?.isInvalidated).toBe(true);
    expect(state.qc.getQueryState(unreadSummaryKey)?.isInvalidated).toBe(true);
  });

  it("keeps a newer WS comment revision instead of rolling back to a stale HTTP response", async () => {
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [
      {
        type: "comment",
        id: "comment-q1",
        actor_type: "agent",
        actor_id: "agent-1",
        created_at: "2026-12-25T10:00:00Z",
        content: "Pick one (reopened by WS)",
        revision: 3,
        resolved_at: null,
        question_answered_at: "2026-12-25T10:02:00Z",
        question_answer_comment_id: "comment-a1",
      },
    ]);

    vi.mocked(api.answerCommentQuestion).mockResolvedValueOnce({
      question: {
        id: "comment-q1",
        issue_id: issueId,
        author_type: "agent",
        author_id: "agent-1",
        content: "Pick one (stale HTTP)",
        type: "comment",
        parent_id: null,
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:00:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        revision: 2,
        resolved_at: "2026-12-25T10:01:00Z",
        resolved_by_type: "member",
        resolved_by_id: "user-1",
        question_answered_at: "2026-12-25T10:02:00Z",
        question_answer_comment_id: "comment-a1",
      },
      answer: {
        id: "comment-a1",
        issue_id: issueId,
        author_type: "member",
        author_id: "user-1",
        content: "A",
        type: "comment",
        parent_id: "comment-q1",
        reactions: [],
        attachments: [],
        created_at: "2026-12-25T10:02:00Z",
        updated_at: "2026-12-25T10:02:00Z",
        revision: 1,
        resolved_at: null,
        resolved_by_type: null,
        resolved_by_id: null,
        question_answer: {
          question_comment_id: "comment-q1",
          answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
        },
      },
      agent_started: true,
    });

    await useAnswerCommentQuestion(issueId).mutateAsync({
      commentId: "comment-q1",
      answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
    });

    const timeline = state.qc.getQueryData<TimelineEntry[]>(timelineKey);
    expect(timeline?.[0]).toMatchObject({
      id: "comment-q1",
      revision: 3,
      content: "Pick one (reopened by WS)",
      resolved_at: null,
    });
  });

  it("invalidates timeline when answering fails (e.g. 409 already answered by teammate)", async () => {
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [comment("comment-q1")]);
    const err = Object.assign(new Error("Already answered"), { status: 409 });
    vi.mocked(api.answerCommentQuestion).mockRejectedValueOnce(err);

    await expect(
      useAnswerCommentQuestion(issueId).mutateAsync({
        commentId: "comment-q1",
        answers: [{ question_id: "q1", option_ids: ["opt-a"] }],
      }),
    ).rejects.toBe(err);

    expect(state.qc.getQueryState(timelineKey)?.isInvalidated).toBe(true);
  });
});
