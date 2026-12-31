import { QueryClient, QueryObserver } from "@tanstack/react-query";
import type {
  Comment,
  CommentDeletedPayload,
  CommentUpdatedPayload,
  Issue,
  TimelineEntry,
} from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/data/api";
import { useCreateComment } from "@/data/mutations/issues";
import { issueKeys } from "@/data/queries/issue-keys";
import { useFailedCommentsStore } from "@/data/stores/failed-comments-store";
import { commentToTimelineEntry } from "./issue-ws-updaters";
import { useIssueRealtime } from "./use-issue-realtime";

type EventHandler = (payload: unknown) => void;

interface MockWS {
  on: ReturnType<typeof vi.fn>;
  onReconnect: ReturnType<typeof vi.fn>;
}

type SubscriptionSetup = (ws: MockWS, wsId: string) => (() => void)[];

const state = vi.hoisted(() => ({
  qc: undefined as unknown as QueryClient,
  subscriptionSetups: [] as SubscriptionSetup[],
}));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQueryClient: () => state.qc,
    // Drive useCreateComment through a real MutationObserver so onMutate and
    // onSuccess run as they do in the app.
    useMutation: (
      options: ConstructorParameters<typeof actual.MutationObserver>[1],
    ) => {
      const observer = new actual.MutationObserver(state.qc, options);
      return { mutateAsync: (variables: unknown) => observer.mutate(variables) };
    },
  };
});

vi.mock("@/lib/use-ws-subscriptions", () => ({
  useWSSubscriptions: (setup: SubscriptionSetup) => {
    state.subscriptionSetups.push(setup);
  },
}));

vi.mock("@/data/api", () => ({
  api: { createComment: vi.fn() },
}));

// useCreateComment reads the sender and the workspace; only the in-flight
// optimistic row they produce matters here.
vi.mock("@/data/auth-store", () => ({
  useAuthStore: (
    selector: (s: { user: { id: string } | null }) => unknown,
  ) => selector({ user: { id: "user-1" } }),
}));

vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (
    selector: (s: { currentWorkspaceId: string }) => unknown,
  ) => selector({ currentWorkspaceId: wsId }),
}));

const wsId = "workspace-1";
const issueId = "issue-1";
const detailKey = issueKeys.detail(wsId, issueId);

// Runs the setup useIssueRealtime registered and returns an emitter for the
// events it subscribed to.
function connect() {
  expect(state.subscriptionSetups).toHaveLength(1);
  const handlers = new Map<string, EventHandler>();
  const ws: MockWS = {
    on: vi.fn((event: string, handler: EventHandler) => {
      handlers.set(event, handler);
      return () => {};
    }),
    onReconnect: vi.fn(() => () => {}),
  };
  state.subscriptionSetups[0](ws, wsId);
  return (event: string, payload: unknown) => {
    const handler = handlers.get(event);
    if (!handler) throw new Error(`no handler for ${event}`);
    handler(payload);
  };
}

function deletedPayload(issueRevision?: number): CommentDeletedPayload {
  return { comment_id: "comment-1", issue_id: issueId, issue_revision: issueRevision };
}

// #8296: deleting a comment that has replies tombstones it via comment:updated.
function tombstonePayload(issueRevision?: number): CommentUpdatedPayload {
  return {
    comment: {
      id: "comment-1",
      issue_id: issueId,
      author_type: "member",
      author_id: "user-1",
      content: "",
      type: "comment",
      parent_id: null,
      reactions: [],
      attachments: [],
      created_at: "2026-09-11T07:00:00Z",
      updated_at: "2026-09-11T08:00:00Z",
      revision: 2,
      resolved_at: null,
      resolved_by_type: null,
      resolved_by_id: null,
      deleted_at: "2026-09-11T08:00:00Z",
    },
    issue_revision: issueRevision,
  };
}

describe("useIssueRealtime owner issue revision on comment deletes", () => {
  beforeEach(() => {
    state.qc = new QueryClient();
    state.subscriptionSetups.length = 0;
  });

  it.each([
    ["comment:deleted", deletedPayload],
    ["comment:updated", tombstonePayload],
  ] as const)("%s with issue_revision refetches only an older cached issue", (event, payload) => {
    state.qc.setQueryData<Issue>(detailKey, { id: issueId, revision: 5 } as Issue);
    useIssueRealtime(issueId);
    const emit = connect();

    emit(event, payload(5));
    expect(state.qc.getQueryState(detailKey)?.isInvalidated).toBe(false);

    emit(event, payload(6));
    expect(state.qc.getQueryState(detailKey)?.isInvalidated).toBe(true);
  });

  it.each([
    ["comment:deleted", deletedPayload],
    ["comment:updated", tombstonePayload],
  ] as const)("%s without issue_revision refetches every loaded owner projection", (event, payload) => {
    const issue = { id: issueId, revision: 7 } as Issue;
    const myKey = issueKeys.myList(wsId, "assigned", { assignee_id: "user-1" });
    state.qc.setQueryData<Issue>(detailKey, issue);
    state.qc.setQueryData<Issue[]>(myKey, [issue]);
    state.qc.setQueryData<Issue[]>(issueKeys.list(wsId), [issue]);
    useIssueRealtime(issueId);
    const emit = connect();

    emit(event, payload());

    for (const key of [detailKey, myKey, issueKeys.list(wsId)]) {
      expect(state.qc.getQueryState(key)?.isInvalidated).toBe(true);
    }
  });
});

// The server broadcasts `comment:created` before it answers the POST, so the
// author's own event finds that send still cached as an `optimistic-*` row.
describe("useIssueRealtime comment:created over an in-flight send", () => {
  const timelineKey = issueKeys.timeline(wsId, issueId);
  const earlier: TimelineEntry = {
    type: "comment",
    id: "comment-1",
    actor_type: "member",
    actor_id: "user-1",
    created_at: "2026-09-11T07:00:00Z",
    content: "earlier comment",
    parent_id: null,
  };
  const confirmed: Comment = {
    id: "comment-2",
    issue_id: issueId,
    author_type: "member",
    author_id: "user-1",
    content: "sent just now",
    type: "comment",
    parent_id: null,
    reactions: [],
    attachments: [],
    created_at: "2026-09-11T08:00:00Z",
    updated_at: "2026-09-11T08:00:00Z",
    resolved_at: null,
    resolved_by_type: null,
    resolved_by_id: null,
    revision: 1,
    issue_revision: 2,
  };
  const rows = () =>
    state.qc.getQueryData<TimelineEntry[]>(timelineKey)?.map((e) => e.id);

  beforeEach(() => {
    state.qc = new QueryClient();
    state.subscriptionSetups.length = 0;
    useFailedCommentsStore.setState({ failed: {} });
    vi.mocked(api.createComment).mockReset();
    vi.useRealTimers();
  });

  it("replaces the in-flight optimistic row with the broadcast comment", () => {
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [
      earlier,
      {
        ...earlier,
        id: "optimistic-1",
        content: confirmed.content,
        created_at: "2026-09-11T07:30:00Z",
      },
    ]);
    useIssueRealtime(issueId);
    const emit = connect();

    emit("comment:created", { comment: confirmed, issue_revision: confirmed.issue_revision });

    expect(rows()).toEqual(["comment-1", "comment-2"]);
  });

  it("shows the author's own comment once when the broadcast arrives before the POST is answered", async () => {
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    let saved = false;
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [earlier]);
    // Mounted as on the issue screen, so the success invalidation refetches.
    const view = new QueryObserver(state.qc, {
      queryKey: timelineKey,
      staleTime: Infinity,
      queryFn: async () =>
        saved ? [earlier, commentToTimelineEntry(confirmed)] : [earlier],
    });
    const stopWatching = view.subscribe(() => {});
    let answer!: (comment: Comment) => void;
    vi.mocked(api.createComment).mockReturnValue(
      new Promise<Comment>((resolve) => {
        answer = resolve;
      }),
    );

    useIssueRealtime(issueId);
    const emit = connect();
    const sending = useCreateComment(issueId).mutateAsync({
      content: confirmed.content,
      idempotencyKey: "key-1",
    });
    await vi.waitFor(() => expect(api.createComment).toHaveBeenCalledOnce());
    expect(rows()).toEqual(["comment-1", expect.stringMatching(/^optimistic-/)]);

    // The server saves the comment, broadcasts, and only then answers.
    saved = true;
    emit("comment:created", { comment: confirmed, issue_revision: confirmed.issue_revision });
    expect(rows()).toEqual(["comment-1", "comment-2"]);

    answer(confirmed);
    await sending;
    await vi.waitFor(() =>
      expect(state.qc.isFetching({ queryKey: timelineKey })).toBe(0),
    );
    expect(rows()).toEqual(["comment-1", "comment-2"]);

    stopWatching();
    state.qc.clear();
  });

  it("keeps a failed row for Retry / Discard when the POST fails after a matching broadcast", async () => {
    // The optimistic row is stamped 08:30, between the broadcast comment
    // (08:00) and a later comment from someone else (09:00).
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date("2026-09-11T08:30:00Z"));
    state.qc = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
    state.qc.setQueryData<TimelineEntry[]>(timelineKey, [earlier]);
    let fail!: (err: Error) => void;
    vi.mocked(api.createComment).mockReturnValue(
      new Promise<Comment>((_, reject) => {
        fail = reject;
      }),
    );

    useIssueRealtime(issueId);
    const emit = connect();
    const sending = useCreateComment(issueId).mutateAsync({
      content: confirmed.content,
      idempotencyKey: "key-1",
    });
    await vi.waitFor(() => expect(api.createComment).toHaveBeenCalledOnce());
    const optimisticId = rows()?.[1];
    expect(optimisticId).toMatch(/^optimistic-/);

    // The broadcast pairs with the in-flight row, someone else comments, then
    // the POST times out.
    emit("comment:created", { comment: confirmed, issue_revision: confirmed.issue_revision });
    expect(rows()).toEqual(["comment-1", "comment-2"]);
    emit("comment:created", {
      comment: {
        ...confirmed,
        id: "comment-3",
        author_id: "user-2",
        content: "someone else",
        created_at: "2026-09-11T09:00:00Z",
        updated_at: "2026-09-11T09:00:00Z",
      },
      issue_revision: 3,
    });
    fail(new Error("timeout"));
    await expect(sending).rejects.toThrow("timeout");
    vi.useRealTimers();

    // Restored in timeline order, not after the newer comment.
    expect(rows()).toEqual(["comment-1", "comment-2", optimisticId, "comment-3"]);
    expect(useFailedCommentsStore.getState().failed[optimisticId!]).toMatchObject({
      content: confirmed.content,
      error: "timeout",
    });
  });
});
