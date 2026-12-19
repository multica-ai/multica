// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { Telepathy } from "@multica/core/types";
import {
  answeredTelepathy,
  telepathyCardState,
  telepathyDeliveryKey,
  telepathyLivenessFromPendingChatTask,
  telepathyLivenessFromTask,
  telepathyReplyContent,
} from "./telepathy";

function telepathy(overrides: Partial<Telepathy> = {}): Telepathy {
  return {
    id: "tp-1",
    task_id: "task-1",
    agent_id: "agent-1",
    source: "tool",
    kind: "ask",
    sensitive_reply: false,
    run_live: true,
    waiting: false,
    status: "open",
    ...overrides,
  };
}

const LIVE = { live: true, waiting: false };
const WAITING = { live: true, waiting: true };
const ENDED = { live: false, waiting: false };

describe("telepathyCardState", () => {
  it("an open ask on a live run takes the attention tone and opens its box", () => {
    expect(telepathyCardState(telepathy(), LIVE)).toMatchObject({
      share: false,
      answered: false,
      openAsk: true,
      tone: "open",
      run: "live",
      stateLine: "live",
      delivery: null,
      boxOpenByDefault: true,
      sensitiveByDefault: false,
    });
  });

  it("an ask the agent waits on is the strongest tone and says so", () => {
    expect(telepathyCardState(telepathy({ waiting: true }), WAITING)).toMatchObject({
      tone: "waiting",
      stateLine: "waiting",
      run: "live",
    });
  });

  it("an ask on an ended run says the reply starts a new run", () => {
    expect(telepathyCardState(telepathy({ run_live: false }), ENDED)).toMatchObject({
      tone: "open",
      run: "ended",
      stateLine: "ended",
      boxOpenByDefault: true,
    });
  });

  it("a share stays calm and opens its box behind Reply", () => {
    expect(telepathyCardState(telepathy({ kind: "share" }), WAITING)).toMatchObject({
      share: true,
      openAsk: false,
      tone: "calm",
      stateLine: "waiting",
      boxOpenByDefault: false,
    });
  });

  it("a share never starts masked, even when the payload asks for it", () => {
    expect(
      telepathyCardState(telepathy({ kind: "share", sensitive_reply: true }), LIVE).sensitiveByDefault,
    ).toBe(false);
    expect(telepathyCardState(telepathy({ sensitive_reply: true }), LIVE).sensitiveByDefault).toBe(true);
  });

  it("an answered ask is calm, keeps its box closed and reports the delivery", () => {
    const answered = answeredTelepathy(telepathy(), {
      author_id: "user-1",
      comment_id: "c-2",
      sensitive: false,
      delivery: "follow_up",
      replied_at: "2026-12-18T10:00:00Z",
    });
    expect(answered.status).toBe("answered");
    expect(telepathyCardState(answered, ENDED)).toMatchObject({
      answered: true,
      openAsk: false,
      tone: "calm",
      delivery: "follow_up",
      boxOpenByDefault: false,
    });
  });

  it("an answer with an unknown delivery leaves it unsaid", () => {
    const answered = answeredTelepathy(telepathy(), {
      author_id: "user-1",
      sensitive: false,
      replied_at: "",
    });
    expect(telepathyCardState(answered, LIVE).delivery).toBeNull();
  });
});

describe("telepathyDeliveryKey", () => {
  it.each([
    ["wait", "telepathy.delivery_wait"],
    ["run", "telepathy.delivery_run"],
    ["follow_up", "telepathy.delivery_follow_up"],
  ] as const)("%s → %s", (delivery, key) => {
    expect(telepathyDeliveryKey(delivery)).toBe(key);
  });

  it("returns null without a delivery", () => {
    expect(telepathyDeliveryKey(null)).toBeNull();
  });
});

describe("liveness", () => {
  it("follows the issue task's status, falling back to run_live", () => {
    expect(telepathyLivenessFromTask(telepathy({ waiting: true }), { status: "running" })).toEqual(WAITING);
    expect(telepathyLivenessFromTask(telepathy({ waiting: true }), { status: "completed" })).toEqual(ENDED);
    expect(telepathyLivenessFromTask(telepathy({ run_live: false }), undefined)).toEqual(ENDED);
    expect(telepathyLivenessFromTask(telepathy(), undefined)).toEqual(LIVE);
  });

  it("in a chat, is live only while the run is the session's pending task", () => {
    const tp = telepathy({ waiting: true });
    expect(telepathyLivenessFromPendingChatTask(tp, undefined)).toEqual(WAITING);
    expect(telepathyLivenessFromPendingChatTask(tp, { task_id: "task-1" })).toEqual(WAITING);
    expect(telepathyLivenessFromPendingChatTask(tp, { task_id: "task-2" })).toEqual(ENDED);
    expect(telepathyLivenessFromPendingChatTask(tp, {})).toEqual(ENDED);
    expect(telepathyLivenessFromPendingChatTask(tp, null)).toEqual(ENDED);
  });
});

describe("telepathyReplyContent", () => {
  it("trims ordinary text, sends a secret as typed, and refuses blanks", () => {
    expect(telepathyReplyContent("  use staging \n", false)).toBe("use staging");
    expect(telepathyReplyContent(" s3cret ", true)).toBe(" s3cret ");
    expect(telepathyReplyContent("   ", false)).toBeNull();
    expect(telepathyReplyContent("", true)).toBeNull();
  });
});
