// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { registerTimelineJump, timelineJumpFor } from "./timeline-jump";

const jump = () => ({ top: vi.fn(), latest: vi.fn() });

describe("timeline jump registry", () => {
  it("answers with the newest mount for an issue, and forgets each on unmount", () => {
    const page = jump();
    const releasePage = registerTimelineJump("issue-1", page);
    expect(timelineJumpFor("issue-1")).toBe(page);

    const peek = jump();
    const releasePeek = registerTimelineJump("issue-1", peek);
    expect(timelineJumpFor("issue-1")).toBe(peek);

    releasePeek();
    expect(timelineJumpFor("issue-1")).toBe(page);
    releasePage();
    expect(timelineJumpFor("issue-1")).toBeNull();
  });

  it("keeps issues apart", () => {
    const one = jump();
    const release = registerTimelineJump("issue-1", one);
    expect(timelineJumpFor("issue-2")).toBeNull();
    expect(timelineJumpFor("issue-1")).toBe(one);
    release();
  });
});
