// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import { compareTimelineTimestamps, sortTimelineEntriesAsc } from "./timeline-sort";

function entry(id: string, created_at: string): TimelineEntry {
  return {
    type: "comment",
    id,
    actor_type: "member",
    actor_id: "user-1",
    content: id,
    created_at,
  };
}

describe("timeline-sort", () => {
  it("compares mixed timezone offsets chronologically instead of lexicographically", () => {
    // 19:24:10+08:00 is 11:24:10Z, which is earlier than 11:31:41.620Z.
    // Raw string comparison put "11:31Z" before "19:24+08:00".
    expect(
      compareTimelineTimestamps("2026-12-21T19:24:10+08:00", "2026-12-21T11:31:41.620Z"),
    ).toBeLessThan(0);

    const sorted = sortTimelineEntriesAsc([
      entry("pending-comment-1", "2026-12-21T11:31:41.620Z"),
      entry("server-1", "2026-12-21T19:24:10+08:00"),
      entry("server-2", "2026-12-21T06:25:00-05:00"), // 11:25:00Z
    ]);

    expect(sorted.map((e) => e.id)).toEqual([
      "server-1",
      "server-2",
      "pending-comment-1",
    ]);
  });

  it("orders whole-second and fractional-second UTC timestamps accurately", () => {
    // ASCII '.' (46) < 'Z' (90), so string compare sorted .100Z before Z.
    expect(
      compareTimelineTimestamps("2026-12-21T11:30:00Z", "2026-12-21T11:30:00.100Z"),
    ).toBeLessThan(0);

    const sorted = sortTimelineEntriesAsc([
      entry("b", "2026-12-21T11:30:00.100Z"),
      entry("a", "2026-12-21T11:30:00Z"),
    ]);
    expect(sorted.map((e) => e.id)).toEqual(["a", "b"]);
  });

  it("breaks equal-instant ties deterministically by id", () => {
    const sorted = sortTimelineEntriesAsc([
      entry("c-2", "2026-12-21T11:30:00.000Z"),
      entry("c-1", "2026-12-21T11:30:00.000Z"),
    ]);
    expect(sorted.map((e) => e.id)).toEqual(["c-1", "c-2"]);
  });
});
