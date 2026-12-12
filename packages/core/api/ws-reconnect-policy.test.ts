// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  computeWsReconnectDelay,
  isDocumentHidden,
} from "./ws-reconnect-policy";

describe("computeWsReconnectDelay", () => {
  it("uses tiered uniform-jitter windows for foreground tabs", () => {
    expect(computeWsReconnectDelay(0, { isHidden: false, random: () => 0 })).toBe(1_000);
    expect(computeWsReconnectDelay(0, { isHidden: false, random: () => 1 })).toBe(8_000);
    expect(computeWsReconnectDelay(1, { isHidden: false, random: () => 0 })).toBe(2_000);
    expect(computeWsReconnectDelay(1, { isHidden: false, random: () => 1 })).toBe(16_000);
    expect(computeWsReconnectDelay(2, { isHidden: false, random: () => 0 })).toBe(4_000);
    expect(computeWsReconnectDelay(2, { isHidden: false, random: () => 1 })).toBe(30_000);
    expect(computeWsReconnectDelay(3, { isHidden: false, random: () => 0 })).toBe(8_000);
    expect(computeWsReconnectDelay(9, { isHidden: false, random: () => 1 })).toBe(30_000);
  });

  it("uses wider background windows for hidden tabs", () => {
    expect(computeWsReconnectDelay(0, { isHidden: true, random: () => 0 })).toBe(10_000);
    expect(computeWsReconnectDelay(0, { isHidden: true, random: () => 1 })).toBe(45_000);
    expect(computeWsReconnectDelay(1, { isHidden: true, random: () => 0 })).toBe(15_000);
    expect(computeWsReconnectDelay(1, { isHidden: true, random: () => 1 })).toBe(45_000);
    expect(computeWsReconnectDelay(2, { isHidden: true, random: () => 0 })).toBe(15_000);
    expect(computeWsReconnectDelay(5, { isHidden: true, random: () => 1 })).toBe(60_000);
  });

  it("clamps invalid attempt and random values safely", () => {
    expect(computeWsReconnectDelay(-2, { isHidden: false, random: () => -0.5 })).toBe(1_000);
    expect(computeWsReconnectDelay(Number.NaN, { isHidden: false, random: () => Number.NaN })).toBe(4_500);
    expect(computeWsReconnectDelay(0, { isHidden: false, random: () => 2 })).toBe(8_000);
  });
});

describe("isDocumentHidden", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("returns false when document is unavailable", () => {
    expect(isDocumentHidden()).toBe(false);
  });

  it("checks visibilityState === 'hidden' strictly", () => {
    vi.stubGlobal("document", { visibilityState: "hidden" });
    expect(isDocumentHidden()).toBe(true);

    vi.stubGlobal("document", { visibilityState: "visible" });
    expect(isDocumentHidden()).toBe(false);
  });
});
