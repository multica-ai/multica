/**
 * @vitest-environment jsdom
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { QueryClient, QueryClientProvider, type InfiniteData } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { setApiInstance } from "../api";
import type { ApiClient } from "../api/client";
import { useReplyToChatTelepathy } from "../chat/mutations";
import { chatKeys } from "../chat/queries";
import { useReplyToIssueTelepathy } from "../issues/mutations";
import { issueKeys } from "../issues/queries";
import type { ChatMessage, ChatMessagesPage, Comment, Telepathy, TimelineEntry } from "../types";

vi.mock("../hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

const telepathy: Telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "tool",
  kind: "ask",
  sensitive_reply: true,
  run_live: true,
  waiting: true,
  status: "open",
};

function wrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

describe("useReplyToIssueTelepathy", () => {
  let qc: QueryClient;
  const carrier: TimelineEntry = {
    type: "comment",
    id: "carrier",
    actor_type: "agent",
    actor_id: "agent-1",
    content: "Which account?",
    created_at: "2026-12-18T10:00:00Z",
    telepathy,
  };
  const reply: Comment = {
    id: "reply-1",
    issue_id: "issue-1",
    author_type: "member",
    author_id: "user-1",
    content: "Sensitive reply placeholder",
    type: "comment",
    parent_id: "carrier",
    reactions: [],
    attachments: [],
    created_at: "2026-12-18T10:01:00Z",
    updated_at: "2026-12-18T10:01:00Z",
    resolved_at: null,
    resolved_by_type: null,
    resolved_by_id: null,
    telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "wait" },
  };

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(issueKeys.timeline("issue-1"), [carrier]);
  });

  it("awaits the server, then appends the reply and marks the carrier answered", async () => {
    const replyToIssueTelepathy = vi.fn().mockResolvedValue(reply);
    setApiInstance({ replyToIssueTelepathy } as unknown as ApiClient);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useReplyToIssueTelepathy("issue-1"), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({ carrierCommentId: "carrier", telepathyId: "tp-1", content: "481516", sensitive: true });
    });

    expect(replyToIssueTelepathy).toHaveBeenCalledWith("issue-1", "carrier", "481516", { telepathy_id: "tp-1", sensitive: true });
    const timeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline("issue-1"))!;
    expect(timeline.map((e) => e.id)).toEqual(["carrier", "reply-1"]);
    expect(timeline[0]!.telepathy).toMatchObject({
      status: "answered",
      reply: { author_id: "user-1", comment_id: "reply-1", sensitive: true, delivery: "wait" },
    });
    expect(timeline[1]!.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: "wait" });
    expect(JSON.stringify(timeline)).not.toContain("481516");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.tasks("issue-1") });
  });

  it("does not duplicate a reply the broadcast already added", async () => {
    qc.setQueryData(issueKeys.timeline("issue-1"), [carrier, { type: "comment", id: "reply-1", actor_type: "member", actor_id: "user-1", created_at: reply.created_at }]);
    setApiInstance({ replyToIssueTelepathy: vi.fn().mockResolvedValue(reply) } as unknown as ApiClient);
    const { result } = renderHook(() => useReplyToIssueTelepathy("issue-1"), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync({ carrierCommentId: "carrier", telepathyId: "tp-1", content: "x", sensitive: true });
    });
    const timeline = qc.getQueryData<TimelineEntry[]>(issueKeys.timeline("issue-1"))!;
    expect(timeline).toHaveLength(2);
    expect(timeline[1]!.telepathy_reply?.sensitive).toBe(true);
  });

  it("leaves the cache alone and refetches the timeline when the server refuses", async () => {
    setApiInstance({ replyToIssueTelepathy: vi.fn().mockRejectedValue(new Error("403")) } as unknown as ApiClient);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useReplyToIssueTelepathy("issue-1"), { wrapper: wrapper(qc) });
    await act(async () => {
      await result.current.mutateAsync({ carrierCommentId: "carrier", telepathyId: "tp-1", content: "x", sensitive: false }).catch(() => undefined);
    });
    expect(qc.getQueryData<TimelineEntry[]>(issueKeys.timeline("issue-1"))).toEqual([carrier]);
    expect(invalidate).toHaveBeenCalledWith({ queryKey: issueKeys.timeline("issue-1") });
  });
});

describe("useReplyToChatTelepathy", () => {
  const carrier: ChatMessage = {
    id: "m-carrier",
    chat_session_id: "s-1",
    role: "assistant",
    content: "Paste the code.",
    task_id: null,
    created_at: "2026-12-18T10:00:00Z",
    message_kind: "telepathy",
    telepathy,
  };

  it("stores the reply without the sensitive value and marks the carrier answered", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage("s-1"), {
      pages: [{ messages: [carrier], limit: 50, has_more: false, next_cursor: null }],
      pageParams: [null],
    });
    qc.setQueryData<ChatMessage[]>(chatKeys.messages("s-1"), [carrier]);
    const replyToChatTelepathy = vi.fn().mockResolvedValue({
      message_id: "m-reply",
      created_at: "2026-12-18T10:01:00Z",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "run" },
    });
    setApiInstance({ replyToChatTelepathy } as unknown as ApiClient);
    const invalidate = vi.spyOn(qc, "invalidateQueries");
    const { result } = renderHook(() => useReplyToChatTelepathy(), { wrapper: wrapper(qc) });

    await act(async () => {
      await result.current.mutateAsync({
        sessionId: "s-1",
        carrierMessageId: "m-carrier",
        telepathyId: "tp-1",
        content: "481516",
        sensitive: true,
      });
    });

    expect(replyToChatTelepathy).toHaveBeenCalledWith("s-1", "481516", { telepathy_id: "tp-1", sensitive: true });
    for (const messages of [
      qc.getQueryData<InfiniteData<ChatMessagesPage>>(chatKeys.messagesPage("s-1"))!.pages[0]!.messages,
      qc.getQueryData<ChatMessage[]>(chatKeys.messages("s-1"))!,
    ]) {
      expect(messages.map((m) => m.id)).toEqual(["m-carrier", "m-reply"]);
      expect(messages[0]!.telepathy).toMatchObject({ status: "answered", reply: { chat_message_id: "m-reply", delivery: "run" } });
      expect(messages[1]!.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: "run" });
      expect(JSON.stringify(messages)).not.toContain("481516");
    }
    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatKeys.pendingTask("s-1") });
  });
});
