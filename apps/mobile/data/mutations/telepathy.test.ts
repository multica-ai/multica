// @vitest-environment node
import { QueryClient } from "@tanstack/react-query";
import type { ChatMessage, Comment, Telepathy, TimelineEntry } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { api } from "@/data/api";
import { issueKeys } from "@/data/queries/issue-keys";
import { chatKeys } from "@/data/queries/chat";
import { useReplyToChatTelepathy, useReplyToIssueTelepathy } from "./telepathy";

const state = vi.hoisted(() => ({
  qc: undefined as unknown as QueryClient,
}));

vi.mock("@tanstack/react-query", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@tanstack/react-query")>();
  return {
    ...actual,
    useQueryClient: () => state.qc,
    // Drive the hook's options through a real MutationObserver so the test
    // runs the same mutate → onSuccess / onError lifecycle as the app.
    useMutation: (options: ConstructorParameters<typeof actual.MutationObserver>[1]) => {
      const observer = new actual.MutationObserver(state.qc, options);
      return { mutateAsync: (variables: unknown) => observer.mutate(variables) };
    },
  };
});

vi.mock("@/data/api", () => ({
  api: {
    replyToIssueTelepathy: vi.fn(),
    replyToChatTelepathy: vi.fn(),
  },
}));

vi.mock("@/data/auth-store", () => ({
  useAuthStore: { getState: () => ({ user: { id: "user-1" } }) },
}));

vi.mock("@/data/workspace-store", () => ({
  useWorkspaceStore: (selector: (s: { currentWorkspaceId: string }) => unknown) =>
    selector({ currentWorkspaceId: "ws-1" }),
}));

const wsId = "ws-1";
const issueId = "issue-1";

function telepathy(overrides: Partial<Telepathy> = {}): Telepathy {
  return {
    id: "tp-1",
    task_id: "task-1",
    agent_id: "agent-1",
    source: "tool",
    kind: "ask",
    sensitive_reply: false,
    run_live: true,
    waiting: true,
    status: "open",
    ...overrides,
  };
}

describe("useReplyToIssueTelepathy", () => {
  beforeEach(() => {
    state.qc = new QueryClient();
    vi.mocked(api.replyToIssueTelepathy).mockReset();
  });

  it("posts the reply and marks the carrier answered with the server's delivery", async () => {
    state.qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId), [
      {
        type: "comment",
        id: "c-1",
        actor_type: "agent",
        actor_id: "agent-1",
        created_at: "2026-12-18T09:00:00Z",
        content: "Which environment?",
        telepathy: telepathy(),
      },
    ]);
    vi.mocked(api.replyToIssueTelepathy).mockResolvedValue({
      id: "c-2",
      author_id: "user-1",
      created_at: "2026-12-18T10:00:00Z",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: false, delivery: "wait" },
    } as Comment);
    const invalidate = vi.spyOn(state.qc, "invalidateQueries");

    await useReplyToIssueTelepathy(issueId).mutateAsync({
      carrierCommentId: "c-1",
      telepathyId: "tp-1",
      content: "staging",
      sensitive: false,
    });

    expect(api.replyToIssueTelepathy).toHaveBeenCalledWith(issueId, "c-1", "staging", {
      telepathy_id: "tp-1",
      sensitive: false,
    });
    const [carrier] = state.qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId)) ?? [];
    expect(carrier?.telepathy).toMatchObject({
      status: "answered",
      reply: { author_id: "user-1", comment_id: "c-2", delivery: "wait", sensitive: false },
    });
    const keys = invalidate.mock.calls.map(([filters]) => filters?.queryKey);
    expect(keys).toContainEqual(issueKeys.timeline(wsId, issueId));
    expect(keys).toContainEqual(issueKeys.tasks(wsId, issueId));
  });

  it("leaves the carrier open and refetches the timeline when the post fails", async () => {
    state.qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId), [
      {
        type: "comment",
        id: "c-1",
        actor_type: "agent",
        actor_id: "agent-1",
        created_at: "",
        telepathy: telepathy(),
      },
    ]);
    vi.mocked(api.replyToIssueTelepathy).mockRejectedValue(new Error("boom"));
    const invalidate = vi.spyOn(state.qc, "invalidateQueries");

    await expect(
      useReplyToIssueTelepathy(issueId).mutateAsync({
        carrierCommentId: "c-1",
        telepathyId: "tp-1",
        content: "x",
        sensitive: false,
      }),
    ).rejects.toThrow("boom");

    const [carrier] = state.qc.getQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId)) ?? [];
    expect(carrier?.telepathy?.status).toBe("open");
    expect(invalidate.mock.calls.map(([f]) => f?.queryKey)).toContainEqual(
      issueKeys.timeline(wsId, issueId),
    );
  });
});

describe("useReplyToChatTelepathy", () => {
  beforeEach(() => {
    state.qc = new QueryClient();
    vi.mocked(api.replyToChatTelepathy).mockReset();
  });

  it("posts the reply, marks the carrier answered and refreshes the transcript and run", async () => {
    state.qc.setQueryData<ChatMessage[]>(chatKeys.messages("s-1"), [
      {
        id: "m-1",
        chat_session_id: "s-1",
        role: "assistant",
        content: "Need the code",
        task_id: null,
        created_at: "",
        message_kind: "telepathy",
        telepathy: telepathy({ sensitive_reply: true }),
      },
    ]);
    vi.mocked(api.replyToChatTelepathy).mockResolvedValue({
      message_id: "m-2",
      task_id: "task-2",
      created_at: "2026-12-18T10:00:00Z",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "follow_up" },
    });
    const invalidate = vi.spyOn(state.qc, "invalidateQueries");

    await useReplyToChatTelepathy().mutateAsync({
      sessionId: "s-1",
      carrierMessageId: "m-1",
      telepathyId: "tp-1",
      content: "123456",
      sensitive: true,
    });

    expect(api.replyToChatTelepathy).toHaveBeenCalledWith("s-1", "123456", {
      telepathy_id: "tp-1",
      sensitive: true,
    });
    const [carrier] = state.qc.getQueryData<ChatMessage[]>(chatKeys.messages("s-1")) ?? [];
    expect(carrier?.telepathy).toMatchObject({
      status: "answered",
      reply: { author_id: "user-1", chat_message_id: "m-2", delivery: "follow_up", sensitive: true },
    });
    const keys = invalidate.mock.calls.map(([f]) => f?.queryKey);
    expect(keys).toContainEqual(chatKeys.messages("s-1"));
    expect(keys).toContainEqual(chatKeys.pendingTask("s-1"));
  });
});
