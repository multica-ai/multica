// @vitest-environment node
import { afterEach, describe, expect, it } from "vitest";
import { observeWriteTime, readWatermark, resetReadWatermarkForTests } from "./read-watermark";

afterEach(() => resetReadWatermarkForTests());

describe("read watermark", () => {
  it("starts at zero and only moves forward", () => {
    expect(readWatermark()).toBe(0);
    observeWriteTime(2000);
    observeWriteTime(1000);
    expect(readWatermark()).toBe(2000);
  });

  it("accepts the header's string form", () => {
    observeWriteTime("1733200000123");
    expect(readWatermark()).toBe(1733200000123);
  });

  it("ignores values that are not a write time", () => {
    observeWriteTime(1000);
    for (const value of [null, undefined, "", " ", "soon", Number.NaN, Number.POSITIVE_INFINITY, {}]) {
      observeWriteTime(value);
    }
    expect(readWatermark()).toBe(1000);
  });
});
