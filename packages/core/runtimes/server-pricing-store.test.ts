import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { ApiClient, setApiInstance } from "../api";
import {
  clearServerPricing,
  lookupServerPrice,
  resetServerPricingForTest,
  useServerPricingStore,
} from "./server-pricing-store";

describe("server-pricing-store", () => {
  let client: ApiClient;

  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date("2026-12-29T00:00:00Z"));
    client = new ApiClient("http://localhost:8080");
    setApiInstance(client);
    resetServerPricingForTest();
  });

  afterEach(() => {
    vi.restoreAllMocks();
    vi.useRealTimers();
    resetServerPricingForTest();
  });

  it("batches and deduplicates lookups in the same microtask", async () => {
    const spy = vi.spyOn(client, "getUsagePrices").mockResolvedValue({
      prices: [
        {
          provider: "anthropic",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
        {
          provider: "acme",
          model: "unknown-model",
          price: null,
        },
      ],
    });

    expect(lookupServerPrice("Anthropic", "claude-sonnet-4-6")).toEqual({ state: "pending" });
    expect(lookupServerPrice("anthropic", "claude-sonnet-4-6")).toEqual({ state: "pending" });
    expect(lookupServerPrice("acme", "unknown-model")).toEqual({ state: "pending" });

    expect(spy).not.toHaveBeenCalled();
    await Promise.resolve();
    await Promise.resolve();

    expect(spy).toHaveBeenCalledTimes(1);
    expect(spy).toHaveBeenCalledWith([
      { provider: "anthropic", model: "claude-sonnet-4-6" },
      { provider: "acme", model: "unknown-model" },
    ]);

    expect(lookupServerPrice("anthropic", "claude-sonnet-4-6")).toEqual({
      state: "priced",
      tier: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
    });
    expect(lookupServerPrice("acme", "unknown-model")).toEqual({ state: "unpriced" });
  });

  it("chunks batches larger than 200 pairs", async () => {
    const spy = vi.spyOn(client, "getUsagePrices").mockImplementation(async (models) => ({
      prices: models.map((m) => ({ ...m, price: null })),
    }));

    for (let i = 0; i < 205; i++) {
      expect(lookupServerPrice("openai", `model-${i}`)).toEqual({ state: "pending" });
    }

    await Promise.resolve();
    await Promise.resolve();

    expect(spy).toHaveBeenCalledTimes(2);
    expect(spy.mock.calls[0]![0]).toHaveLength(200);
    expect(spy.mock.calls[1]![0]).toHaveLength(5);
  });

  it("short-circuits blank as unpriced and >256-byte inputs as failed without hitting the server", async () => {
    const spy = vi.spyOn(client, "getUsagePrices").mockResolvedValue({ prices: [] });
    const tooLong = "x".repeat(257);

    expect(lookupServerPrice("anthropic", "   ")).toEqual({ state: "unpriced" });
    expect(lookupServerPrice(tooLong, "claude-sonnet-4-6")).toEqual({ state: "failed" });
    expect(lookupServerPrice("anthropic", tooLong)).toEqual({ state: "failed" });
    // Multi-byte UTF-8: 100 3-byte chars = 300 UTF-8 bytes > 256.
    expect(lookupServerPrice("anthropic", "模".repeat(100))).toEqual({ state: "failed" });

    await Promise.resolve();
    await Promise.resolve();
    expect(spy).not.toHaveBeenCalled();
  });

  it("splits batches so escaped JSON payloads stay within the 128 KiB body cap", async () => {
    const spy = vi.spyOn(client, "getUsagePrices").mockImplementation(async (models) => ({
      prices: models.map((m) => ({ ...m, price: null })),
    }));
    const encoder = new TextEncoder();
    const provider = "p".repeat(255);

    // 200 pairs whose raw fields each fit <= 256 bytes, but JSON-escaping
    // 250 backslashes doubles the model length (~780 bytes/entry > 128 KiB total).
    for (let i = 0; i < 200; i++) {
      const model = `${"\\".repeat(250)}-${String(i).padStart(3, "0")}`;
      expect(lookupServerPrice(provider, model)).toEqual({ state: "pending" });
    }

    await Promise.resolve();
    await Promise.resolve();

    expect(spy.mock.calls.length).toBeGreaterThan(1);
    let totalSent = 0;
    for (const [models] of spy.mock.calls) {
      totalSent += models.length;
      expect(models.length).toBeLessThanOrEqual(200);
      expect(encoder.encode(JSON.stringify({ models })).length).toBeLessThanOrEqual(128 * 1024);
    }
    expect(totalSent).toBe(200);
  });

  it("treats malformed API responses as failed with backoff instead of unpriced", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ prices: [{ provider: "anthropic", model: "m", price: { input: "bad" } }] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
    try {
      expect(lookupServerPrice("anthropic", "m")).toEqual({ state: "pending" });
      await vi.advanceTimersByTimeAsync(0);
      expect(lookupServerPrice("anthropic", "m")).toEqual({ state: "failed" });
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("retries failed lookups only after the 30s backoff", async () => {
    const spy = vi
      .spyOn(client, "getUsagePrices")
      .mockRejectedValueOnce(new Error("404 Not Found"))
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "openai",
            model: "gpt-5.4",
            price: { input: 2.5, output: 15, cache_read: 0.25, cache_write: 2.5 },
          },
        ],
      });

    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "pending" });
    await Promise.resolve();
    await Promise.resolve();

    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "failed" });
    expect(spy).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(29_000);
    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "failed" });
    await Promise.resolve();
    expect(spy).toHaveBeenCalledTimes(1);

    vi.advanceTimersByTime(1_000);
    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "pending" });
    await Promise.resolve();
    await Promise.resolve();

    expect(spy).toHaveBeenCalledTimes(2);
    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({
      state: "priced",
      tier: { input: 2.5, output: 15, cacheRead: 0.25, cacheWrite: 2.5 },
    });
  });

  it("marks omitted response keys as failed rather than unpriced", async () => {
    vi.spyOn(client, "getUsagePrices").mockResolvedValue({ prices: [] });

    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "pending" });
    await Promise.resolve();
    await Promise.resolve();

    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({ state: "failed" });
  });

  it("serves stale rates while refreshing past the 1h TTL", async () => {
    const spy = vi
      .spyOn(client, "getUsagePrices")
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "openai",
            model: "gpt-5.4",
            price: { input: 2.5, output: 15, cache_read: 0.25, cache_write: 2.5 },
          },
        ],
      })
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "openai",
            model: "gpt-5.4",
            price: { input: 2.0, output: 12, cache_read: 0.2, cache_write: 2.0 },
          },
        ],
      });

    lookupServerPrice("openai", "gpt-5.4");
    await Promise.resolve();
    await Promise.resolve();

    vi.advanceTimersByTime(60 * 60 * 1000);

    // Returns previous tier synchronously while enqueueing refresh.
    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({
      state: "priced",
      tier: { input: 2.5, output: 15, cacheRead: 0.25, cacheWrite: 2.5 },
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(spy).toHaveBeenCalledTimes(2);
    expect(lookupServerPrice("openai", "gpt-5.4")).toEqual({
      state: "priced",
      tier: { input: 2.0, output: 12, cacheRead: 0.2, cacheWrite: 2.0 },
    });
  });

  it("discards in-flight responses from before clearServerPricing", async () => {
    let resolveReq!: (value: { prices: Array<{ provider: string; model: string; price: { input: number; output: number; cache_read: number; cache_write: number } }> }) => void;
    vi.spyOn(client, "getUsagePrices").mockReturnValue(
      new Promise((resolve) => {
        resolveReq = resolve;
      }),
    );

    expect(lookupServerPrice("anthropic", "claude-sonnet-4-6")).toEqual({ state: "pending" });
    await Promise.resolve();

    const versionBeforeClear = useServerPricingStore.getState().version;
    clearServerPricing();
    expect(useServerPricingStore.getState().version).toBeGreaterThan(versionBeforeClear);

    const versionAfterClear = useServerPricingStore.getState().version;
    resolveReq({
      prices: [
        {
          provider: "anthropic",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
      ],
    });
    await Promise.resolve();
    await Promise.resolve();

    // Stale response must neither bump version nor repopulate cache.
    expect(useServerPricingStore.getState().version).toBe(versionAfterClear);
    expect(lookupServerPrice("anthropic", "claude-sonnet-4-6")).toEqual({ state: "pending" });
  });
});
