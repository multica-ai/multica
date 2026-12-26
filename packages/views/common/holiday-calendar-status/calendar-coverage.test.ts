// @vitest-environment node
import { describe, expect, it } from "vitest";
import type { HolidayCalendarStatus } from "@multica/core/types";
import { calendarCoverageFrom, formatCoverageDate } from "./calendar-coverage";

// The one derivation both surfaces read (autopilot schedule editor + issue
// wakeup dialog). Canonical matrix: what a holiday-calendar
// query result is allowed to say.
describe("calendarCoverageFrom", () => {
  const from = (data: HolidayCalendarStatus | undefined, over: Partial<{ isSuccess: boolean; isError: boolean }> = {}) =>
    calendarCoverageFrom({ isSuccess: true, isError: false, data, ...over });

  it("reads a healthy status with its boundary", () => {
    expect(from({ status: "ok", coverage_end: "2026-12-31" })).toEqual({ state: "ok", coverageEnd: "2026-12-31" });
    expect(from({ status: "expiring", coverage_end: "2026-12-31" })).toEqual({ state: "expiring", coverageEnd: "2026-12-31" });
    expect(from({ status: "stale", coverage_end: "2026-07-14" })).toEqual({ state: "stale", coverageEnd: "2026-07-14" });
  });

  it("renders nothing while the query is in flight", () => {
    expect(from(undefined, { isSuccess: false })).toEqual({ state: "loading" });
  });

  it("collapses every failure shape into unavailable", () => {
    // Transport error / 404 from a server without the endpoint.
    expect(from(undefined, { isSuccess: false, isError: true })).toEqual({ state: "unavailable" });
    // The schema already degrades an unknown status; a success with no data
    // left has nothing healthy to show either.
    expect(from({ status: "unavailable", coverage_end: null })).toEqual({ state: "unavailable" });
    expect(from(undefined)).toEqual({ state: "unavailable" });
  });

  it("refuses to print a boundary template with a hole in it", () => {
    // A healthy status without a readable boundary date cannot be shown as
    // healthy — every state's copy names its date.
    expect(from({ status: "ok", coverage_end: null })).toEqual({ state: "unavailable" });
    expect(from({ status: "ok", coverage_end: "31/12/2026" })).toEqual({ state: "unavailable" });
  });
});

describe("formatCoverageDate", () => {
  it("formats the calendar date itself, not a local-zone shift of it", () => {
    // Parsed and formatted in UTC: a local-zone format would move the day in
    // negative offsets.
    expect(formatCoverageDate("2026-12-31", "en-US")).toBe("December 31, 2026");
    expect(formatCoverageDate("2026-07-14", "zh-Hans")).toBe("2026年7月14日");
    // The stale detail speaks about the day AFTER the boundary.
    expect(formatCoverageDate("2026-12-31", "en-US", 1)).toBe("January 1, 2027");
  });

  it("falls back to the raw value it cannot parse", () => {
    expect(formatCoverageDate("not-a-date", "en-US")).toBe("not-a-date");
  });
});
