import { describe, expect, it } from "vitest";
import type { ChatMessage } from "@multica/core/types";
import { latestReplyId, shouldShowJump } from "./chat-jump";

const VIEWPORT = 600;

function at(distance: number, viewportHeight = VIEWPORT) {
  const contentHeight = 5000;
  return {
    offset: contentHeight - viewportHeight - distance,
    contentHeight,
    viewportHeight,
  };
}

function message(id: string, fields: Partial<ChatMessage>): ChatMessage {
  return {
    id,
    chat_session_id: "session",
    role: "user",
    content: id,
    task_id: null,
    created_at: "2026-01-01T00:00:00Z",
    ...fields,
  } as ChatMessage;
}

describe("shouldShowJump", () => {
  it("shows only past the distance where the list stops following", () => {
    expect(shouldShowJump(at(120), false)).toBe(false);
    expect(shouldShowJump(at(121), false)).toBe(true);
  });

  it("scales with a viewport shortened by the keyboard", () => {
    expect(shouldShowJump(at(80, 300), false)).toBe(true);
    expect(shouldShowJump(at(80, 600), false)).toBe(false);
  });

  it("stays visible between the show and hide distances", () => {
    expect(shouldShowJump(at(100), true)).toBe(true);
    expect(shouldShowJump(at(48), true)).toBe(false);
  });

  it("stays hidden for short, overscrolled, or unmeasured lists", () => {
    expect(
      shouldShowJump(
        { offset: 0, contentHeight: 200, viewportHeight: VIEWPORT },
        false,
      ),
    ).toBe(false);
    expect(shouldShowJump(at(-60), true)).toBe(false);
    expect(
      shouldShowJump(
        { offset: 0, contentHeight: 5000, viewportHeight: 0 },
        false,
      ),
    ).toBe(false);
  });
});

describe("latestReplyId", () => {
  it("finds a reply that a queued follow-up has already moved past", () => {
    expect(
      latestReplyId([
        message("a1", { role: "assistant" }),
        message("a2", { role: "assistant" }),
        message("u1", {}),
      ]),
    ).toBe("a2");
  });

  it("ignores project notices and returns null without a reply", () => {
    expect(
      latestReplyId([
        message("u1", {}),
        message("n1", { role: "assistant", message_kind: "project_notice" }),
      ]),
    ).toBeNull();
  });
});
