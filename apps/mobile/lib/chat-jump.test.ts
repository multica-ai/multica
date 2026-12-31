import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ChatMessage } from "@multica/core/types";
import {
  createJumpTracker,
  JUMP_HIDDEN,
  JUMP_SETTLE_MS,
  JUMP_SHOW_DELAY_MS,
  JUMP_STALL_MS,
  latestReplyId,
  shouldShowJump,
  type JumpState,
  type ScrollToEnd,
} from "./chat-jump";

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

  it("does not toggle at one position in a very short viewport", () => {
    expect(shouldShowJump(at(45, 200), false)).toBe(true);
    expect(shouldShowJump(at(45, 200), true)).toBe(true);
    expect(shouldShowJump(at(40, 200), true)).toBe(false);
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

describe("createJumpTracker", () => {
  let state: JumpState;
  let scrollToEnd: ReturnType<typeof vi.fn<ScrollToEnd>>;
  let tracker: ReturnType<typeof createJumpTracker>;
  let contentHeight: number;

  beforeEach(() => {
    vi.useFakeTimers();
    contentHeight = at(0).contentHeight;
    state = JUMP_HIDDEN;
    scrollToEnd = vi.fn<ScrollToEnd>();
    tracker = createJumpTracker((next) => {
      state = next;
    });
    tracker.setLatestReply("r1");
    tracker.measure(at(0));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  /** Grow the content by `height` without moving the reader. */
  function grow(height: number) {
    contentHeight += height;
    tracker.measure({ contentHeight });
  }

  async function tapFrom(distance: number) {
    tracker.measure(at(distance));
    vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
    tracker.jumpToEnd(scrollToEnd);
    await vi.advanceTimersByTimeAsync(0);
  }

  describe("new reply", () => {
    it("records one that lands during the show delay", () => {
      tracker.measure(at(500));
      tracker.setLatestReply("r2");
      expect(state.visible).toBe(false);
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual({ visible: true, hasNewReply: true });
    });

    it("records one that lands while the delay re-arms", () => {
      tracker.measure(at(900));
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS - 1);
      tracker.measure(at(500));
      vi.advanceTimersByTime(1);
      expect(state.visible).toBe(false);
      tracker.setLatestReply("r2");
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual({ visible: true, hasNewReply: true });
    });

    it("forgets it when the reader returns before the delay ends", () => {
      tracker.measure(at(500));
      tracker.setLatestReply("r2");
      tracker.measure(at(0));
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS * 2);
      expect(state).toEqual(JUMP_HIDDEN);
      tracker.measure(at(500));
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual({ visible: true, hasNewReply: false });
    });

    it("ignores one that lands while the list is still following", () => {
      tracker.measure(at(100));
      tracker.setLatestReply("r2");
      tracker.measure(at(500));
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual({ visible: true, hasNewReply: false });
    });

    it("does not carry over to another chat", () => {
      tracker.measure(at(500));
      tracker.setLatestReply("r2");
      tracker.reset();
      tracker.setLatestReply("other");
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual(JUMP_HIDDEN);
      tracker.measure(at(500));
      vi.advanceTimersByTime(JUMP_SHOW_DELAY_MS);
      expect(state).toEqual({ visible: true, hasNewReply: false });
    });
  });

  describe("jump", () => {
    it("scrolls again when content grows on the way or just after landing", async () => {
      await tapFrom(500);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);

      grow(40);
      await vi.advanceTimersByTimeAsync(0);
      expect(scrollToEnd).toHaveBeenCalledTimes(2);

      tracker.measure({ offset: contentHeight - VIEWPORT });
      await vi.advanceTimersByTimeAsync(JUMP_SETTLE_MS - 1);
      grow(40);
      await vi.advanceTimersByTimeAsync(0);
      expect(scrollToEnd).toHaveBeenCalledTimes(3);
    });

    it("leaves later growth to the list once settled", async () => {
      await tapFrom(500);
      tracker.measure({ offset: contentHeight - VIEWPORT });
      expect(state).toEqual(JUMP_HIDDEN);
      await vi.advanceTimersByTimeAsync(JUMP_SETTLE_MS);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);
    });

    it("waits for the list's own scroll before issuing another", async () => {
      let finish = () => {};
      scrollToEnd.mockReturnValueOnce(
        new Promise<void>((resolve) => {
          finish = resolve;
        }),
      );
      await tapFrom(5000);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);

      finish();
      await vi.advanceTimersByTimeAsync(0);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(2);
    });

    it("gives up while the list is still on its way back to the top", async () => {
      await tapFrom(3000);
      tracker.measure(at(2500));
      // iOS reports a status bar tap only once the list has reached the top.
      tracker.measure(at(2700));
      grow(40);
      await vi.advanceTimersByTimeAsync(0);
      tracker.measure({ offset: 0 });
      grow(40);
      await vi.advanceTimersByTimeAsync(60_000);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);
    });

    it("does not land a jump the reader has already scrolled back from", async () => {
      let finish = () => {};
      let isActive = () => true;
      scrollToEnd.mockImplementationOnce((active) => {
        isActive = active;
        return new Promise<void>((resolve) => {
          finish = resolve;
        });
      });
      await tapFrom(3000);
      tracker.measure(at(2500));
      expect(isActive()).toBe(true);
      tracker.measure(at(2700));
      expect(isActive()).toBe(false);
      finish();
      await vi.advanceTimersByTimeAsync(0);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);
    });

    it("keeps going when finished steps collapse on the way", async () => {
      await tapFrom(3000);
      tracker.measure(at(500));
      contentHeight -= 1000;
      tracker.measure({ contentHeight });
      tracker.measure({ offset: contentHeight - VIEWPORT });
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(2);
    });

    it("gives up once the list has stalled short of the end", async () => {
      await tapFrom(3000);
      tracker.measure(at(2500));
      await vi.advanceTimersByTimeAsync(JUMP_STALL_MS);
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);
    });

    it("keeps going while the list is still moving, however long it takes", async () => {
      await tapFrom(3000);
      for (let distance = 2500; distance >= 500; distance -= 500) {
        tracker.measure(at(distance));
        await vi.advanceTimersByTimeAsync(JUMP_STALL_MS - 1);
      }
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(2);
    });

    it("survives a small correction backward on the way", async () => {
      await tapFrom(3000);
      tracker.measure(at(2500));
      tracker.measure(at(2510));
      tracker.measure(at(2000));
      grow(40);
      expect(scrollToEnd).toHaveBeenCalledTimes(2);
    });

    it.each([
      ["the reader drags", () => tracker.cancelJump()],
      ["the chat changes", () => tracker.reset()],
    ])("stops when %s", async (_name, interrupt) => {
      await tapFrom(500);
      interrupt();
      grow(40);
      await vi.advanceTimersByTimeAsync(0);
      expect(scrollToEnd).toHaveBeenCalledTimes(1);
    });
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
