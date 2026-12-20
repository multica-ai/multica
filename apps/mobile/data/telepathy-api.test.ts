// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";

import { api, ApiError } from "./api";
import { ChatMessageSchema, CommentSchema } from "./schemas";

// api.ts refuses to load without a base URL; set it before the import runs.
vi.hoisted(() => {
  process.env.EXPO_PUBLIC_API_URL = "https://api.example.test";
});

vi.mock("@/data/workspace-store", () => ({
  getCurrentSlug: () => "acme",
  getCurrentWorkspaceId: () => "ws-1",
}));

function lastRequest(fetchMock: ReturnType<typeof vi.fn>) {
  const [url, init] = fetchMock.mock.calls.at(-1) as [string, RequestInit];
  return { url, method: init.method, body: JSON.parse(String(init.body)) };
}

// Same request shape as web's replyToIssueTelepathy / replyToChatTelepathy
// in packages/core/api/client.ts.
describe("api.replyToIssueTelepathy", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("posts a reply comment under the carrier with telepathy_reply", async () => {
    const fetchMock = vi.fn(async () =>
      Response.json({
        id: "c-2",
        issue_id: "issue-1",
        author_type: "member",
        author_id: "user-1",
        content: "ok",
        parent_id: "c-1",
        created_at: "2026-12-18T10:00:00Z",
        telepathy_reply: { telepathy_id: "tp-1", sensitive: false, delivery: "run" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const comment = await api.replyToIssueTelepathy("issue-1", "c-1", "ok", {
      telepathy_id: "tp-1",
      sensitive: false,
    });

    expect(lastRequest(fetchMock)).toEqual({
      url: "https://api.example.test/api/issues/issue-1/comments",
      method: "POST",
      body: {
        content: "ok",
        type: "comment",
        parent_id: "c-1",
        telepathy_reply: { telepathy_id: "tp-1", sensitive: false },
      },
    });
    expect(comment.id).toBe("c-2");
    expect(comment.telepathy_reply).toEqual({ telepathy_id: "tp-1", sensitive: false, delivery: "run" });
  });

  it("sends a sensitive reply as typed", async () => {
    const fetchMock = vi.fn(async () => Response.json({ id: "c-3" }));
    vi.stubGlobal("fetch", fetchMock);

    await api.replyToIssueTelepathy("issue-1", "c-1", " 123456 ", { telepathy_id: "tp-1", sensitive: true });

    expect(lastRequest(fetchMock).body).toMatchObject({
      content: " 123456 ",
      telepathy_reply: { telepathy_id: "tp-1", sensitive: true },
    });
  });
});

describe("api.replyToChatTelepathy", () => {
  afterEach(() => vi.unstubAllGlobals());

  it("posts a chat message with telepathy_reply and no steer flag", async () => {
    const fetchMock = vi.fn(async () =>
      Response.json({
        message_id: "m-2",
        created_at: "2026-12-18T10:00:00Z",
        telepathy_reply: { telepathy_id: "tp-1", sensitive: false, delivery: "wait" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const result = await api.replyToChatTelepathy("s-1", "use staging", {
      telepathy_id: "tp-1",
      sensitive: false,
    });

    expect(lastRequest(fetchMock)).toEqual({
      url: "https://api.example.test/api/chat/sessions/s-1/messages",
      method: "POST",
      body: {
        content: "use staging",
        telepathy_reply: { telepathy_id: "tp-1", sensitive: false },
      },
    });
    expect(result).toMatchObject({
      message_id: "m-2",
      telepathy_reply: { telepathy_id: "tp-1", delivery: "wait" },
    });
    expect(result.task_id).toBeUndefined();
  });

  it("rejects a response without a message id", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
    await expect(
      api.replyToChatTelepathy("s-1", "ok", { telepathy_id: "tp-1", sensitive: false }),
    ).rejects.toBeInstanceOf(ApiError);
  });
});

describe("Telepathy in mobile schemas", () => {
  it("keeps a chat Telepathy message's kind and payload", () => {
    const parsed = ChatMessageSchema.parse({
      id: "m-1",
      chat_session_id: "s-1",
      role: "assistant",
      content: "Which environment?",
      task_id: null,
      message_kind: "telepathy",
      telepathy: {
        id: "tp-1",
        task_id: "task-1",
        agent_id: "agent-1",
        kind: "share",
        sensitive_reply: false,
        run_live: true,
        waiting: false,
        status: "open",
      },
    });
    expect(parsed.message_kind).toBe("telepathy");
    expect(parsed.telepathy).toMatchObject({ id: "tp-1", kind: "share", source: "tool" });
  });

  it("drops an unreadable payload so the message renders as plain text", () => {
    const parsed = ChatMessageSchema.parse({
      id: "m-1",
      chat_session_id: "s-1",
      role: "assistant",
      content: "hi",
      telepathy: { kind: "ask" },
    });
    expect(parsed.telepathy).toBeUndefined();
  });

  it("reads an unknown kind as an ask and an unknown delivery as absent", () => {
    const parsed = CommentSchema.parse({
      id: "c-1",
      telepathy: {
        id: "tp-1",
        kind: "poll",
        status: "answered",
        reply: { author_id: "user-1", sensitive: true, delivery: "teleport", replied_at: "" },
      },
    });
    expect(parsed.telepathy?.kind).toBe("ask");
    expect(parsed.telepathy?.reply?.delivery).toBeUndefined();
    expect(parsed.telepathy?.reply?.sensitive).toBe(true);
  });
});
