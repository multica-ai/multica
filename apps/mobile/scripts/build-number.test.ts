// @vitest-environment node
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import {
  STATE_FILE,
  advanceBuildNumber,
  advancedState,
  currentState,
  dayStamp,
  formatBuildNumber,
  readBuildNumber,
} from "./build-number.js";

const DEC_8 = new Date(2026, 11, 8, 9, 30);

let root: string;

beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), "multica-build-number-"));
});

afterEach(() => {
  rmSync(root, { recursive: true, force: true });
});

describe("dayStamp", () => {
  it("formats month and day without a year", () => {
    expect(dayStamp(DEC_8)).toBe("1208");
  });

  it("pads single-digit months and days", () => {
    expect(dayStamp(new Date(2026, 0, 5))).toBe("0105");
  });
});

describe("formatBuildNumber", () => {
  it("appends the counter as two digits", () => {
    expect(formatBuildNumber({ day: "1208", seq: 1 })).toBe("120801");
    expect(formatBuildNumber({ day: "1208", seq: 42 })).toBe("120842");
  });
});

describe("currentState", () => {
  it("starts the day at 01 with no stored state", () => {
    expect(currentState(null, "1208")).toEqual({ day: "1208", seq: 1 });
  });

  it("continues today's counter", () => {
    expect(currentState({ day: "1208", seq: 7 }, "1208")).toEqual({
      day: "1208",
      seq: 7,
    });
  });

  it("restarts when the stored state belongs to an earlier day", () => {
    expect(currentState({ day: "1207", seq: 9 }, "1208")).toEqual({
      day: "1208",
      seq: 1,
    });
  });

  it.each([
    ["a zero counter", { day: "1208", seq: 0 }],
    ["a counter past the two-digit format", { day: "1208", seq: 100 }],
    ["a fractional counter", { day: "1208", seq: 1.5 }],
    ["a missing counter", { day: "1208" }],
    ["a non-object", "120801"],
  ])("restarts on %s", (_label, stored) => {
    expect(currentState(stored, "1208")).toEqual({ day: "1208", seq: 1 });
  });
});

describe("advancedState", () => {
  it("points at the next number", () => {
    expect(advancedState({ day: "1208", seq: 1 })).toEqual({
      day: "1208",
      seq: 2,
    });
  });

  it("refuses to reuse the last two-digit slot", () => {
    expect(() => advancedState({ day: "1208", seq: 99 })).toThrow(/99/);
  });
});

describe("counter file", () => {
  it("reports 01 for the day without writing anything", () => {
    expect(readBuildNumber(root, DEC_8)).toBe("120801");
    expect(existsSync(join(root, STATE_FILE))).toBe(false);
  });

  it("hands out one number per advance and keeps the next one stored", () => {
    expect(advanceBuildNumber(root, DEC_8)).toBe("120801");
    expect(advanceBuildNumber(root, DEC_8)).toBe("120802");
    // The file holds the number the next build will get.
    expect(readBuildNumber(root, DEC_8)).toBe("120803");
    expect(JSON.parse(readFileSync(join(root, STATE_FILE), "utf8"))).toEqual({
      day: "1208",
      seq: 3,
    });
  });

  it("resets the counter on a new day and keeps it in step", () => {
    advanceBuildNumber(root, new Date(2026, 11, 7));
    expect(advanceBuildNumber(root, DEC_8)).toBe("120801");
    expect(advanceBuildNumber(root, DEC_8)).toBe("120802");
  });

  it("ignores an unreadable state file instead of failing the build", () => {
    writeFileSync(join(root, STATE_FILE), "{ not json");
    expect(readBuildNumber(root, DEC_8)).toBe("120801");
  });
});
