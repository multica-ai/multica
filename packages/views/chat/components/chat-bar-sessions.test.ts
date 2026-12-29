// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { ChatSession } from "@multica/core/types";
import { chatActivity, chatBarOrder, selectChatBarSessions } from "./chat-bar-sessions";

function session(id: string, minute: number, overrides: Partial<ChatSession> = {}): ChatSession {
  const at = new Date(Date.UTC(2026, 10, 11, 8, minute)).toISOString();
  return {
    id,
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: id,
    status: "active",
    has_unread: false,
    created_at: at,
    updated_at: at,
    ...overrides,
  };
}

const ids = (items: { session: ChatSession }[]) => items.map((item) => item.session.id);

function select(
  input: Partial<Parameters<typeof selectChatBarSessions>[0]> & { sessions: ChatSession[] },
) {
  return selectChatBarSessions({
    runningSessionIds: new Set(),
    openSessionId: null,
    kept: [],
    dismissed: {},
    maxVisible: 4,
    ...input,
  });
}

describe("selectChatBarSessions", () => {
  it("keeps only chats that are running, unread or open", () => {
    const { visible, overflow } = select({
      sessions: [
        session("idle", 1),
        session("running", 2),
        session("unread", 3, { has_unread: true }),
        session("open", 4),
      ],
      runningSessionIds: new Set(["running"]),
      openSessionId: "open",
      maxVisible: 4,
    });

    expect(ids(visible)).toEqual(["open", "unread", "running"]);
    expect(visible.map((item) => [item.running, item.unread, item.open])).toEqual([
      [false, false, true],
      [false, true, false],
      [true, false, false],
    ]);
    expect(overflow).toEqual([]);
  });

  it("keeps the chip of a chat that was opened here, after it is read and closed", () => {
    const { visible } = select({
      sessions: [session("opened", 1), session("never-opened", 2)],
      kept: ["opened"],
    });

    expect(ids(visible)).toEqual(["opened"]);
  });

  it("hides a closed chip until its chat moves again", () => {
    const quiet = session("closed", 1, { has_unread: true });
    const moved = session("moved", 2, {
      has_unread: true,
      last_message: { created_at: new Date(Date.UTC(2026, 10, 11, 9)).toISOString() } as ChatSession["last_message"],
    });
    const { visible } = select({
      sessions: [quiet, moved],
      kept: ["closed"],
      dismissed: { closed: chatActivity(quiet), moved: moved.updated_at },
    });

    expect(ids(visible)).toEqual(["moved"]);
  });

  it("shows the open chat even when its chip was closed", () => {
    const closed = session("closed", 1);
    const { visible } = select({
      sessions: [closed],
      openSessionId: "closed",
      dismissed: { closed: chatActivity(closed) },
    });

    expect(ids(visible)).toEqual(["closed"]);
  });

  it("leaves archived chats out even when they are unread or running", () => {
    const { visible } = select({
      sessions: [
        session("archived-unread", 1, { status: "archived", has_unread: true }),
        session("archived-running", 2, { status: "archived" }),
      ],
      runningSessionIds: new Set(["archived-running"]),
      openSessionId: null,
      maxVisible: 4,
    });

    expect(visible).toEqual([]);
  });

  it("orders by creation, so a newer message does not reorder the chips", () => {
    const { visible } = select({
      sessions: [
        session("older", 1, {
          has_unread: true,
          updated_at: new Date(Date.UTC(2026, 10, 11, 9)).toISOString(),
        }),
        session("newer", 2, { has_unread: true }),
      ],
      runningSessionIds: new Set(),
      openSessionId: null,
      maxVisible: 4,
    });

    expect(ids(visible)).toEqual(["newer", "older"]);
  });

  it("puts what does not fit into the overflow", () => {
    const { visible, overflow } = select({
      sessions: [1, 2, 3, 4].map((n) => session(`s${n}`, n, { has_unread: true })),
      runningSessionIds: new Set(),
      openSessionId: null,
      maxVisible: 2,
    });

    expect(ids(visible)).toEqual(["s4", "s3"]);
    expect(ids(overflow)).toEqual(["s2", "s1"]);
  });

  it("brings the open chat out of the overflow, because the window opens above its chip", () => {
    const { visible, overflow } = select({
      sessions: [1, 2, 3, 4].map((n) => session(`s${n}`, n, { has_unread: true })),
      runningSessionIds: new Set(),
      openSessionId: "s1",
      maxVisible: 2,
    });

    expect(ids(visible)).toEqual(["s1", "s4"]);
    expect(ids(overflow)).toEqual(["s3", "s2"]);
  });

  it("always has room for one chip", () => {
    const { visible } = select({
      sessions: [session("only", 1, { has_unread: true })],
      runningSessionIds: new Set(),
      openSessionId: null,
      maxVisible: 0,
    });

    expect(ids(visible)).toEqual(["only"]);
  });
});

describe("chatBarOrder", () => {
  it("lists every chip, overflow included, newest first, without pulling the open chat forward", () => {
    const sessions = Array.from({ length: 7 }, (_, i) => session(`c${i}`, i, { has_unread: i !== 3 }));
    const order = chatBarOrder({
      sessions: [...sessions, session("archived", 30, { has_unread: true, status: "archived" })],
      runningSessionIds: new Set(),
      // The oldest chip is open: the bar shows it first, the order keeps its place.
      openSessionId: "c0",
      kept: [],
      dismissed: {},
    });
    expect(order.map((s) => s.id)).toEqual(["c6", "c5", "c4", "c2", "c1", "c0"]);
    expect(
      ids(
        select({ sessions, openSessionId: "c0" }).visible,
      )[0],
    ).toBe("c0");
  });
});
