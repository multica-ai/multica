// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  issueDateFilterDays,
  issueDateFilterRange,
  sameIssueDateFilter,
  sanitizeIssueDateFilter,
} from "./date-filter";

describe("sanitizeIssueDateFilter", () => {
  it("keeps presets and custom ranges, ordering a reversed range", () => {
    expect(sanitizeIssueDateFilter({ field: "created_at", preset: "today" })).toEqual({
      field: "created_at",
      preset: "today",
    });
    expect(sanitizeIssueDateFilter({ field: "updated_at", from: "2026-03-09", to: "2026-03-01" })).toEqual({
      field: "updated_at",
      from: "2026-03-01",
      to: "2026-03-09",
    });
  });

  it.each([
    ["nothing", undefined],
    ["null", null],
    ["an unknown field", { field: "due_date", preset: "today" }],
    ["an unknown preset", { field: "created_at", preset: "this_month" }],
    ["a day that does not exist", { field: "created_at", from: "2026-02-30", to: "2026-03-01" }],
    ["a timestamp", { field: "created_at", from: "2026-03-01T00:00:00Z", to: "2026-03-02" }],
    ["a missing end", { field: "created_at", from: "2026-03-01" }],
  ])("drops %s", (_name, value) => {
    expect(sanitizeIssueDateFilter(value)).toBeNull();
  });
});

describe("issueDateFilterDays", () => {
  it("ends presets on the viewer's day, so a saved Today moves with the calendar", () => {
    const today = { field: "created_at", preset: "today" } as const;
    expect(issueDateFilterDays(today, "2026-12-01")).toEqual({ from: "2026-12-01", to: "2026-12-01" });
    expect(issueDateFilterDays(today, "2026-12-02")).toEqual({ from: "2026-12-02", to: "2026-12-02" });
    expect(issueDateFilterDays({ field: "created_at", preset: "last_3_days" }, "2026-03-01")).toEqual({
      from: "2026-02-27",
      to: "2026-03-01",
    });
    expect(issueDateFilterDays({ field: "updated_at", preset: "last_7_days" }, "2026-01-03")).toEqual({
      from: "2025-12-28",
      to: "2026-01-03",
    });
  });

  it("keeps a custom range's own days", () => {
    expect(
      issueDateFilterDays({ field: "created_at", from: "2026-01-01", to: "2026-01-05" }, "2026-12-01"),
    ).toEqual({ from: "2026-01-01", to: "2026-01-05" });
  });
});

describe("issueDateFilterRange", () => {
  it("runs from local midnight of the first day to local midnight after the last", () => {
    expect(issueDateFilterRange({ field: "updated_at", preset: "last_3_days" }, "2026-03-11")).toEqual({
      field: "updated_at",
      start: new Date(2026, 2, 9).toISOString(),
      end: new Date(2026, 2, 12).toISOString(),
    });
  });
});

describe("sameIssueDateFilter", () => {
  it("compares field and preset or days", () => {
    const today = { field: "created_at", preset: "today" } as const;
    expect(sameIssueDateFilter(today, { ...today })).toBe(true);
    expect(sameIssueDateFilter(today, { field: "updated_at", preset: "today" })).toBe(false);
    expect(sameIssueDateFilter(today, { field: "created_at", from: "2026-03-11", to: "2026-03-11" })).toBe(false);
    expect(sameIssueDateFilter(today, null)).toBe(false);
    expect(sameIssueDateFilter(null, null)).toBe(true);
  });
});
