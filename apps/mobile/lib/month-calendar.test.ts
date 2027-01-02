// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  addMonths,
  isSameLocalDay,
  monthGrid,
  startOfLocalDay,
  weekdayLabels,
} from "./month-calendar";

describe("monthGrid", () => {
  it("starts December 2026 on Sunday and includes 30 as an in-month day", () => {
    const cells = monthGrid(new Date(2026, 11, 15));
    expect(cells).toHaveLength(42);
    expect(cells[0]?.date.getDay()).toBe(0);
    const selected = cells.find((cell) =>
      isSameLocalDay(cell.date, new Date(2026, 11, 30)),
    );
    expect(selected?.inMonth).toBe(true);
  });

  it("marks leading November days as outside December", () => {
    const cells = monthGrid(new Date(2026, 11, 1));
    expect(cells[0]?.inMonth).toBe(false);
    expect(cells[0]?.date.getMonth()).toBe(10);
  });
});

describe("calendar helpers", () => {
  it("adds months without keeping the original day-of-month", () => {
    const next = addMonths(new Date(2026, 0, 31), 1);
    expect(next.getFullYear()).toBe(2026);
    expect(next.getMonth()).toBe(1);
    expect(next.getDate()).toBe(1);
  });

  it("strips the time from a local day", () => {
    const day = startOfLocalDay(new Date(2026, 11, 30, 18, 45));
    expect(day.getHours()).toBe(0);
    expect(isSameLocalDay(day, new Date(2026, 11, 30))).toBe(true);
  });

  it("returns seven weekday labels", () => {
    expect(weekdayLabels("en")).toHaveLength(7);
  });
});
