import { describe, expect, it } from "vitest";
import type { TimelineEntry } from "../types";
import { selectPinnedComments } from "./pinned-comments";

const entry = (id: string, extra: Partial<TimelineEntry> = {}): TimelineEntry => ({
  type: "comment",
  id,
  actor_type: "member",
  actor_id: "u",
  created_at: "2026-12-04T08:00:00Z",
  ...extra,
});

describe("selectPinnedComments", () => {
  it("keeps live pinned comments in timeline order", () => {
    const timeline = [
      entry("a", { pinned_at: "2026-12-04T10:00:00Z" }),
      entry("b"),
      entry("act", { type: "activity", pinned_at: "2026-12-04T10:00:00Z" }),
      entry("c", { pinned_at: "2026-12-04T09:00:00Z", deleted_at: "2026-12-04T11:00:00Z" }),
      entry("d", { pinned_at: "2026-12-04T09:00:00Z" }),
    ];
    expect(selectPinnedComments(timeline).map((e) => e.id)).toEqual(["a", "d"]);
  });
});
