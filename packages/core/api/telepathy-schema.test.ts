import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import {
  ChatMessageSchema,
  CommentSchema,
  TelepathyChatReplyResponseSchema,
  TimelineEntriesSchema,
} from "./schemas";

afterEach(() => {
  vi.unstubAllGlobals();
});

const telepathy = {
  id: "tp-1",
  task_id: "task-1",
  agent_id: "agent-1",
  source: "tool",
  sensitive_reply: true,
  run_live: true,
  waiting: false,
  status: "open",
};

const comment = {
  id: "c-1",
  issue_id: "issue-1",
  author_type: "agent",
  author_id: "agent-1",
  content: "Which account should I use?",
  type: "comment",
  parent_id: null,
  created_at: "2026-12-18T10:00:00Z",
  updated_at: "2026-12-18T10:00:00Z",
};

const timelineEntry = {
  type: "comment",
  id: "c-1",
  actor_type: "agent",
  actor_id: "agent-1",
  created_at: "2026-12-18T10:00:00Z",
  content: "Which account should I use?",
};

const chatMessage = {
  id: "m-1",
  chat_session_id: "s-1",
  role: "assistant",
  content: "Which account should I use?",
  task_id: null,
  created_at: "2026-12-18T10:00:00Z",
  message_kind: "telepathy",
};

function jsonResponse(body: unknown, status = 201) {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

describe("Telepathy schemas", () => {
  it("reads a carrier and its answered reply on a comment", () => {
    const parsed = CommentSchema.parse({
      ...comment,
      telepathy: {
        ...telepathy,
        status: "answered",
        reply: { author_id: "user-1", comment_id: "c-2", sensitive: true, delivery: "wait", replied_at: "2026-12-18T10:01:00Z" },
      },
    });
    expect(parsed.telepathy).toMatchObject({ id: "tp-1", status: "answered", sensitive_reply: true });
    expect(parsed.telepathy?.reply).toMatchObject({ author_id: "user-1", comment_id: "c-2", delivery: "wait" });
  });

  it("reads a person's reply marker on a timeline entry", () => {
    const [entry] = TimelineEntriesSchema.parse([
      { ...timelineEntry, id: "c-2", actor_type: "member", telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "run" } },
    ]);
    expect(entry?.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: "run" });
  });

  it("falls back on unknown enum values instead of dropping the message", () => {
    const [entry] = TimelineEntriesSchema.parse([{
      ...timelineEntry,
      telepathy: {
        ...telepathy,
        source: "psychic",
        status: "pondering",
        reply: { author_id: "user-1", sensitive: false, delivery: "carrier-pigeon", replied_at: "2026-12-18T10:01:00Z" },
      },
    }]);
    expect(entry?.telepathy).toMatchObject({ source: "tool", status: "open" });
    expect(entry?.telepathy?.reply?.delivery).toBeUndefined();
    const [reply] = TimelineEntriesSchema.parse([
      { ...timelineEntry, id: "c-2", telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "later" } },
    ]);
    expect(reply?.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: undefined });
  });

  it("reads the kind and treats a missing or unknown kind as an ask", () => {
    const [legacy, ask, share, unknown] = TimelineEntriesSchema.parse([
      { ...timelineEntry, id: "c-1", telepathy },
      { ...timelineEntry, id: "c-2", telepathy: { ...telepathy, kind: "ask" } },
      { ...timelineEntry, id: "c-3", telepathy: { ...telepathy, kind: "share", sensitive_reply: false } },
      { ...timelineEntry, id: "c-4", telepathy: { ...telepathy, kind: "rumor" } },
    ]);
    expect(legacy?.telepathy?.kind).toBe("ask");
    expect(ask?.telepathy?.kind).toBe("ask");
    expect(share?.telepathy?.kind).toBe("share");
    expect(unknown?.telepathy?.kind).toBe("ask");
    expect(ChatMessageSchema.parse({ ...chatMessage, telepathy: { ...telepathy, kind: "share" } }).telepathy?.kind).toBe("share");
    expect(CommentSchema.parse({ ...comment, telepathy: { ...telepathy, kind: null } }).telepathy?.kind).toBe("ask");
  });

  it("drops an unreadable telepathy object but keeps the comment and the timeline", () => {
    const parsed = TimelineEntriesSchema.parse([
      { ...timelineEntry, id: "c-1", telepathy: { task_id: "task-1" } },
      { ...timelineEntry, id: "c-2", telepathy: "yes" },
      { ...timelineEntry, id: "c-3", telepathy_reply: { sensitive: true } },
      { ...timelineEntry, id: "c-4", telepathy: { ...telepathy, waiting: "maybe", run_live: null, reply: "broken" } },
    ]);
    expect(parsed.map((e) => e.id)).toEqual(["c-1", "c-2", "c-3", "c-4"]);
    expect(parsed[0]?.telepathy).toBeUndefined();
    expect(parsed[1]?.telepathy).toBeUndefined();
    expect(parsed[2]?.telepathy_reply).toBeUndefined();
    expect(parsed[3]?.telepathy).toMatchObject({ id: "tp-1", waiting: false, run_live: false });
    expect(parsed[3]?.telepathy?.reply).toBeUndefined();
  });

  it("reads the telepathy message kind in chat and degrades unknown kinds", () => {
    const parsed = ChatMessageSchema.parse({ ...chatMessage, telepathy });
    expect(parsed.message_kind).toBe("telepathy");
    expect(parsed.telepathy).toMatchObject({ id: "tp-1", task_id: "task-1" });
    expect(ChatMessageSchema.parse({ ...chatMessage, message_kind: "future_kind", telepathy: 7 })).toMatchObject({
      message_kind: "message",
      telepathy: undefined,
    });
    expect(ChatMessageSchema.parse({
      ...chatMessage,
      role: "user",
      message_kind: "message",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "follow_up" },
    }).telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: "follow_up" });
  });

  it("needs only a message id in a chat reply response", () => {
    const minimal = TelepathyChatReplyResponseSchema.parse({ message_id: "m-2" });
    expect(minimal.message_id).toBe("m-2");
    expect(minimal.task_id).toBeUndefined();
    expect(minimal.telepathy_reply).toBeUndefined();
    expect(TelepathyChatReplyResponseSchema.parse({
      message_id: "m-2",
      task_id: "",
      created_at: 5,
      telepathy_reply: { telepathy_id: "tp-1", sensitive: false, delivery: "wait" },
    })).toMatchObject({ task_id: undefined, created_at: undefined, telepathy_reply: { delivery: "wait" } });
    expect(TelepathyChatReplyResponseSchema.safeParse({ task_id: "t" }).success).toBe(false);
  });
});

describe("ApiClient Telepathy replies", () => {
  it("posts an issue reply under the carrier with the reply marker", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({
      ...comment,
      id: "c-2",
      author_type: "member",
      author_id: "user-1",
      parent_id: "c-1",
      content: "Sensitive reply",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true, delivery: "run" },
    }));
    vi.stubGlobal("fetch", fetchMock);
    const result = await new ApiClient("https://api.example.test")
      .replyToIssueTelepathy("issue-1", "c-1", "123456", { telepathy_id: "tp-1", sensitive: true });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/issues/issue-1/comments");
    expect(JSON.parse(String(init?.body))).toEqual({
      content: "123456",
      type: "comment",
      parent_id: "c-1",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true },
    });
    expect(result.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: true, delivery: "run" });
  });

  it("degrades a malformed issue reply response to an empty comment", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ id: 42 })));
    const result = await new ApiClient("https://api.example.test")
      .replyToIssueTelepathy("issue-1", "c-1", "ok", { telepathy_id: "tp-1", sensitive: false });
    expect(result.id).toBe("");
  });

  it("sends a chat reply with the reply marker and no steer flag", async () => {
    const fetchMock = vi.fn().mockResolvedValue(jsonResponse({
      message_id: "m-2",
      task_id: "task-2",
      created_at: "2026-12-18T10:02:00Z",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: false, delivery: "follow_up" },
    }));
    vi.stubGlobal("fetch", fetchMock);
    const result = await new ApiClient("https://api.example.test")
      .replyToChatTelepathy("s-1", "use staging", { telepathy_id: "tp-1", sensitive: false });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(String(url)).toBe("https://api.example.test/api/chat/sessions/s-1/messages");
    expect(JSON.parse(String(init?.body))).toEqual({
      content: "use staging",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: false },
    });
    expect(result).toMatchObject({ message_id: "m-2", task_id: "task-2", telepathy_reply: { delivery: "follow_up" } });
  });

  it("rejects a malformed chat reply response", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(jsonResponse({ message_id: 7 })));
    await expect(
      new ApiClient("https://api.example.test").replyToChatTelepathy("s-1", "ok", { telepathy_id: "tp-1", sensitive: false }),
    ).rejects.toThrow();
  });
});
