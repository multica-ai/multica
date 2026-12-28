// @vitest-environment node
import { describe, expect, it } from "vitest";
import { defaultQueryRetry } from "./query-client";

describe("defaultQueryRetry", () => {
  it("retries a failed read once", () => {
    const error = { status: 500 };
    expect(defaultQueryRetry(0, error)).toBe(true);
    expect(defaultQueryRetry(1, error)).toBe(false);
    expect(defaultQueryRetry(0, new TypeError("fetch failed"))).toBe(true);
  });

  it("never retries a rate-limited read", () => {
    expect(defaultQueryRetry(0, { status: 429, retryAfterMs: 30_000 })).toBe(false);
  });
});
