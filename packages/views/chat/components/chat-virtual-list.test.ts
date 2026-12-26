// @vitest-environment node
import { describe, expect, it } from "vitest";
import { shiftsReadingPosition } from "./chat-virtual-list";

describe("reading history in a variable-height chat", () => {
  const top = 800;
  const height = 600;

  it("accounts for changes above the viewport in either direction, even at rest", () => {
    expect(shiftsReadingPosition({ start: 700, end: 800 }, top, height, false)).toBe(true);
  });

  it("leaves the text alone when a visible reply grows at its end", () => {
    expect(shiftsReadingPosition({ start: 700, end: 1500 }, top, height, false)).toBe(false);
    expect(shiftsReadingPosition({ start: 1500, end: 1700 }, top, height, false)).toBe(false);
  });

  it("keeps an already visible answer steady when its work log appears above the reading line", () => {
    expect(shiftsReadingPosition({ start: 700, end: 1500 }, top, height, true)).toBe(true);
    expect(shiftsReadingPosition({ start: 900, end: 1040 }, top, height, true)).toBe(true);
    expect(shiftsReadingPosition({ start: 1200, end: 1350 }, top, height, true)).toBe(false);
  });
});
