// @vitest-environment node
import { describe, expect, it } from "vitest";
import { getProjectProgress } from "./project-issue-metrics";

describe("getProjectProgress", () => {
  it("falls back to issue_count / done_count from servers without progress", () => {
    expect(getProjectProgress({ issue_count: 4, done_count: 1 })).toEqual({
      unit: "issues",
      scope: 4,
      completed: 1,
      started: 0,
      unstarted: 3,
      cancelled: 0,
      percent: 25,
    });
    expect(getProjectProgress({ issue_count: 0, done_count: 0 }).percent).toBe(0);
  });
});
