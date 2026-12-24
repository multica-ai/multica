// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import {
  createChatBottomFollow,
  DISENGAGE_SCROLL_UP_PX,
  distanceFromBottom,
  isAtLiveEnd,
  REENGAGE_EDGE_PX,
  type ScrollMetrics,
} from "./stick-to-bottom";
import { FOLLOW_EDGE_THRESHOLD } from "../../common/task-transcript/transcript-follow";

const VIEWPORT = 600;

function at(content: number, fromBottom: number): ScrollMetrics {
  return {
    clientHeight: VIEWPORT,
    scrollHeight: content,
    scrollTop: Math.max(0, content - VIEWPORT - fromBottom),
  };
}

function makeFollow(options?: { initialFollowing?: boolean; onFollowingChange?: (f: boolean) => void }) {
  let t = 1000;
  const follow = createChatBottomFollow({
    now: () => t,
    initialFollowing: options?.initialFollowing,
    onFollowingChange: options?.onFollowingChange,
  });
  follow.setActive(true);
  return {
    follow,
    tick: (ms: number) => {
      t += ms;
    },
  };
}

describe("distanceFromBottom", () => {
  it("measures the content left below the fold", () => {
    expect(distanceFromBottom(at(2000, 340))).toBe(340);
  });

  it("floors at zero when the content is shorter than the viewport", () => {
    expect(distanceFromBottom({ clientHeight: 600, scrollHeight: 200, scrollTop: 0 })).toBe(0);
  });

  it("sees the live end slide away when the composer shrinks the viewport", () => {
    expect(
      distanceFromBottom({
        clientHeight: VIEWPORT - 72,
        scrollHeight: 2000,
        scrollTop: 2000 - VIEWPORT,
      }),
    ).toBe(72);
  });
});

describe("isAtLiveEnd", () => {
  it("keeps following inside the edge threshold and releases past it", () => {
    expect(isAtLiveEnd(at(4000, FOLLOW_EDGE_THRESHOLD))).toBe(true);
    expect(isAtLiveEnd(at(4000, FOLLOW_EDGE_THRESHOLD + 1))).toBe(false);
  });
});

describe("createChatBottomFollow", () => {
  it("disengages immediately on a single upward wheel notch without fighting streaming", () => {
    const onFollowingChange = vi.fn();
    const { follow } = makeFollow({ onFollowingChange });
    follow.onResize(at(2000, 0));

    follow.input(60);
    expect(follow.onScroll(at(2000, 60))).toBe(false);
    expect(follow.isFollowing()).toBe(false);
    expect(onFollowingChange).toHaveBeenCalledWith(false);
    expect(follow.onResize(at(2200, 260))).toBe(false);
  });

  it("disengages even when streaming grows scrollHeight in the exact same frame as wheel-up", () => {
    const { follow } = makeFollow();
    follow.onResize(at(2000, 0));

    // Streaming adds +80px height while user wheels up 60px -> distance jumps
    // by 140px, yet scrollTop moved up 60px (pure reader scroll).
    follow.input(60);
    expect(
      follow.onScroll({
        clientHeight: VIEWPORT,
        scrollHeight: 2080,
        scrollTop: 2000 - VIEWPORT - 60,
      }),
    ).toBe(false);
    expect(follow.isFollowing()).toBe(false);
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 2260, scrollTop: 1340 })).toBe(false);
  });

  it("disengages even when wheel deltaY diverges from actual scrollTop delta (zoom / OS accel)", () => {
    const { follow } = makeFollow();
    follow.onResize(at(2000, 0));

    // Wheel reported 40px, browser actually scrolled 65px (e.g. 125% zoom or macOS accel).
    follow.input(40);
    expect(follow.onScroll(at(2000, 65))).toBe(false);
    expect(follow.isFollowing()).toBe(false);
  });

  it("disengages when wheel-up coalesces with a preceding resize pin", () => {
    const { follow } = makeFollow();
    // Streaming grew 2000 -> 2080 and triggered a pin to scrollTop=1480.
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 2080, scrollTop: 1400 })).toBe(true);

    // User wheels up 30px right as the pin lands -> scrollTop is 1450 (distance 30).
    follow.input(30);
    expect(follow.onScroll({ clientHeight: VIEWPORT, scrollHeight: 2080, scrollTop: 1450 })).toBe(false);
    expect(follow.isFollowing()).toBe(false);
  });

  it("ignores a tiny 2px trackpad micro-nudge and keeps following", () => {
    const { follow, tick } = makeFollow();
    follow.onResize(at(2000, 0));

    follow.input(2);
    expect(follow.onScroll(at(2000, 2))).toBe(false);
    expect(follow.isFollowing()).toBe(true);

    tick(400);
    expect(follow.onResize(at(2180, 182))).toBe(true);
    expect(follow.isFollowing()).toBe(true);
  });

  it("accumulates repeated sub-threshold upward ticks across streaming pins", () => {
    const { follow, tick } = makeFollow();
    follow.onResize(at(2000, 0));

    // 10px ticks are each <= DISENGAGE_SCROLL_UP_PX (24px), so the third tick
    // reaches 30px and releases even if chunks pin back between ticks.
    follow.input(10);
    expect(follow.onScroll(at(2000, 10))).toBe(false);
    expect(follow.isFollowing()).toBe(true);
    tick(400);
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 2180, scrollTop: 1390 })).toBe(true);

    follow.input(10);
    expect(follow.onScroll(at(2180, 10))).toBe(false);
    expect(follow.isFollowing()).toBe(true);
    tick(400);
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 2360, scrollTop: 1570 })).toBe(true);

    follow.input(10);
    expect(follow.onScroll(at(2360, 10))).toBe(false);
    expect(follow.isFollowing()).toBe(false);
  });

  it("does NOT re-engage when content shrinks (e.g. ThinkingStream auto-collapse) while scrolled up", () => {
    const { follow } = makeFollow();
    follow.onResize(at(3000, 0));

    // Reader scrolls up 200px to read earlier content.
    follow.input(200);
    expect(follow.onScroll(at(3000, 200))).toBe(false);
    expect(follow.isFollowing()).toBe(false);

    // ThinkingStream auto-collapses by 250px: scrollHeight shrinks 3000 -> 2750
    // and the browser clamps scrollTop to 2150 (distance 0) with NO downward input.
    expect(follow.onScroll({ clientHeight: VIEWPORT, scrollHeight: 2750, scrollTop: 2150 })).toBe(false);
    expect(follow.isFollowing()).toBe(false);

    // Final answer streams out -> must NOT yank reader down!
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 2950, scrollTop: 2150 })).toBe(false);
    expect(follow.isFollowing()).toBe(false);
  });

  it("re-engages when the reader scrolls back down within REENGAGE_EDGE_PX without snap-pinning", () => {
    const { follow } = makeFollow();
    follow.onResize(at(3000, 0));

    follow.input(300);
    expect(follow.onScroll(at(3000, 300))).toBe(false);
    expect(follow.isFollowing()).toBe(false);

    // Scrolling down into REENGAGE_EDGE_PX re-engages without pinning that step itself.
    follow.input(-(300 - REENGAGE_EDGE_PX));
    expect(follow.onScroll(at(3000, REENGAGE_EDGE_PX))).toBe(false);
    expect(follow.isFollowing()).toBe(true);

    // Subsequent streaming growth follows cleanly.
    expect(follow.onResize({ clientHeight: VIEWPORT, scrollHeight: 3200, scrollTop: 3000 - VIEWPORT - REENGAGE_EDGE_PX })).toBe(true);
  });

  it("honors initialFollowing: false and disengage() even before setActive(true)", () => {
    const restored = createChatBottomFollow({ initialFollowing: false });
    restored.setActive(true);
    expect(restored.isFollowing()).toBe(false);
    expect(restored.onResize(at(2500, 400))).toBe(false);

    const preDisengaged = createChatBottomFollow();
    preDisengaged.disengage();
    preDisengaged.setActive(true);
    expect(preDisengaged.isFollowing()).toBe(false);
  });

  it("disengages scrollbar drags past DISENGAGE_SCROLL_UP_PX immediately", () => {
    const { follow } = makeFollow();
    follow.onResize(at(2000, 0));

    follow.pointerDown(true);
    expect(follow.onScroll(at(2000, DISENGAGE_SCROLL_UP_PX + 10))).toBe(false);
    expect(follow.isFollowing()).toBe(false);
    follow.pointerUp();
    expect(follow.onResize(at(2200, 200))).toBe(false);
  });

  it("does not yank a reader away after text-selection dragging upward into history", () => {
    const { follow } = makeFollow();
    follow.onResize(at(2000, 0));

    follow.pointerDown(false);
    expect(follow.onScroll(at(2000, 200))).toBe(false);
    follow.pointerUp();
    expect(follow.isFollowing()).toBe(false);
    expect(follow.onResize(at(2200, 400))).toBe(false);
  });
});
