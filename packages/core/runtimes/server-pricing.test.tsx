/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { api, setApiInstance } from "../api";
import { ApiError, type ApiClient } from "../api/client";
import {
  USAGE_PRICE_RETRY_INTERVAL_MS,
  USAGE_PRICE_STALE_TIME_MS,
  lookupServerPrice,
  resetServerPricingForTest,
  seedServerPricesForTest,
  serverPricingKey,
  setServerPriceResolverForTest,
  usagePriceKeys,
  usePricingSnapshot,
  type PricingSubject,
} from "./server-pricing";

function makeWrapper(qc: QueryClient) {
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={qc}>{children}</QueryClientProvider>;
  };
}

function createTestQueryClient(): QueryClient {
  return new QueryClient({
    defaultOptions: {
      queries: {
        retry: false,
      },
    },
  });
}

describe("server-pricing (TanStack Query)", () => {
  let getUsagePricesMock: ReturnType<typeof vi.fn>;
  let originalApi: ApiClient;

  beforeEach(() => {
    originalApi = api;
    resetServerPricingForTest();
    getUsagePricesMock = vi.fn();
    setApiInstance({
      getUsagePrices: getUsagePricesMock,
    } as unknown as ApiClient);
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    resetServerPricingForTest();
    setApiInstance(originalApi);
  });

  it("batches multiple pairs from a single render into one POST /api/usage/prices call and normalizes providers", async () => {
    getUsagePricesMock.mockResolvedValueOnce({
      prices: [
        {
          provider: "",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
        {
          provider: "",
          model: "unknown-model",
          price: null,
        },
        {
          provider: "claude",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
        {
          provider: "cursor",
          model: "unknown-model",
          price: null,
        },
      ],
    });

    const qc = createTestQueryClient();
    const subjects: PricingSubject[] = [
      { provider: "Claude", model: "claude-sonnet-4-6" },
      { provider: "claude", model: " claude-sonnet-4-6 " },
      { provider: "Cursor", model: "unknown-model" },
    ];

    const { result } = renderHook(() => usePricingSnapshot(subjects), {
      wrapper: makeWrapper(qc),
    });

    // Pending before the batch window settles.
    expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
      state: "pending",
    });

    await waitFor(() => {
      expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
        state: "priced",
        tier: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
      });
    });

    expect(lookupServerPrice("cursor", "unknown-model", qc)).toEqual({
      state: "unpriced",
    });
    // Bare ("", model) pairs are not requested unless `includeBareModels` is enabled.
    expect(lookupServerPrice("", "claude-sonnet-4-6", qc)).toEqual({
      state: "pending",
    });
    expect(getUsagePricesMock).toHaveBeenCalledTimes(1);
    expect(getUsagePricesMock).toHaveBeenCalledWith([
      { provider: "claude", model: "claude-sonnet-4-6" },
      { provider: "cursor", model: "unknown-model" },
    ]);
    expect(result.current.serverSignature).toContain("success:");
  });

  it("only fetches bare model pairs when includeBareModels is enabled", async () => {
    getUsagePricesMock.mockResolvedValueOnce({
      prices: [
        {
          provider: "",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
        {
          provider: "claude",
          model: "claude-sonnet-4-6",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
      ],
    });

    const qc = createTestQueryClient();
    renderHook(
      () =>
        usePricingSnapshot([{ provider: "claude", model: "claude-sonnet-4-6" }], {
          includeBareModels: true,
        }),
      { wrapper: makeWrapper(qc) },
    );

    await waitFor(() => {
      expect(lookupServerPrice("", "claude-sonnet-4-6", qc)).toEqual({
        state: "priced",
        tier: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
      });
    });

    expect(getUsagePricesMock).toHaveBeenCalledWith([
      { provider: "", model: "claude-sonnet-4-6" },
      { provider: "claude", model: "claude-sonnet-4-6" },
    ]);
  });

  it("splits batches exceeding 200 pairs and exceeding the 128 KiB JSON body cap", async () => {
    getUsagePricesMock.mockImplementation(
      async (models: Array<{ provider: string; model: string }>) => ({
        prices: models.map((m) => ({
          provider: m.provider,
          model: m.model,
          price: { input: 1, output: 2, cache_read: 0.1, cache_write: 0.2 },
        })),
      }),
    );

    const qc = createTestQueryClient();
    const subjects: PricingSubject[] = Array.from({ length: 205 }, (_, i) => ({
      provider: "openai",
      model: `model-${i}`,
    }));

    renderHook(() => usePricingSnapshot(subjects), {
      wrapper: makeWrapper(qc),
    });

    await waitFor(() => {
      expect(lookupServerPrice("openai", "model-204", qc)).toEqual({
        state: "priced",
        tier: { input: 1, output: 2, cacheRead: 0.1, cacheWrite: 0.2 },
      });
    });

    // 205 provider-qualified subjects split into 200 + 5.
    expect(getUsagePricesMock).toHaveBeenCalledTimes(2);
    expect(getUsagePricesMock.mock.calls[0]?.[0]).toHaveLength(200);
    expect(getUsagePricesMock.mock.calls[1]?.[0]).toHaveLength(5);

    // Byte-cap splitting with escaped quotes (each quote doubles in JSON).
    getUsagePricesMock.mockClear();
    const qcBytes = createTestQueryClient();
    const quoteHeavyProvider = `"`.repeat(240);
    const quoteHeavySubjects: PricingSubject[] = Array.from({ length: 190 }, (_, i) => ({
      provider: quoteHeavyProvider,
      model: `${`"`.repeat(240)}-${i}`,
    }));

    renderHook(() => usePricingSnapshot(quoteHeavySubjects), {
      wrapper: makeWrapper(qcBytes),
    });

    await waitFor(() => {
      expect(
        lookupServerPrice(quoteHeavyProvider, `${`"`.repeat(240)}-189`, qcBytes),
      ).toMatchObject({ state: "priced" });
    });

    expect(getUsagePricesMock.mock.calls.length).toBeGreaterThanOrEqual(2);
    for (const [sent] of getUsagePricesMock.mock.calls) {
      const bytes = new TextEncoder().encode(JSON.stringify({ models: sent })).length;
      expect(bytes).toBeLessThanOrEqual(128 * 1024);
    }
  });

  it("handles blank models locally as unpriced and overlong strings as failed without network calls", async () => {
    const qc = createTestQueryClient();
    const overlongModel = "a".repeat(257);
    const overlongProvider = "p".repeat(257);

    renderHook(
      () =>
        usePricingSnapshot([
          { provider: "claude", model: "" },
          { provider: "claude", model: "   " },
          { provider: "claude", model: overlongModel },
          { provider: overlongProvider, model: "valid-model" },
        ]),
      { wrapper: makeWrapper(qc) },
    );

    await Promise.resolve();
    expect(getUsagePricesMock).not.toHaveBeenCalled();
    expect(lookupServerPrice("claude", "", qc)).toEqual({ state: "unpriced" });
    expect(lookupServerPrice("claude", "   ", qc)).toEqual({ state: "unpriced" });
    expect(lookupServerPrice("claude", overlongModel, qc)).toEqual({ state: "failed" });
    expect(lookupServerPrice(overlongProvider, "valid-model", qc)).toEqual({
      state: "failed",
    });
  });

  it("marks omitted response entries as failed rather than unpriced", async () => {
    vi.useFakeTimers();
    getUsagePricesMock.mockResolvedValue({
      prices: [
        {
          provider: "",
          model: "present-model",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
        {
          provider: "claude",
          model: "present-model",
          price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
        },
      ],
    });

    const qc = createTestQueryClient();
    renderHook(
      () =>
        usePricingSnapshot([
          { provider: "claude", model: "present-model" },
          { provider: "claude", model: "omitted-model" },
        ]),
      { wrapper: makeWrapper(qc) },
    );

    // Flush initial request + single immediate retry (1s).
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1_500);
    });

    expect(lookupServerPrice("claude", "present-model", qc)).toMatchObject({
      state: "priced",
    });
    expect(lookupServerPrice("claude", "omitted-model", qc)).toEqual({
      state: "failed",
    });
  });

  it("automatically retries failed lookups on an open page without needing a re-render", async () => {
    vi.useFakeTimers();
    // Simulate an older server returning 404 initially, then succeeding once upgraded.
    getUsagePricesMock
      .mockRejectedValueOnce(new ApiError("not found", 404, "Not Found"))
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "",
            model: "claude-opus-4-6",
            price: { input: 5, output: 25, cache_read: 0.5, cache_write: 6.25 },
          },
          {
            provider: "claude",
            model: "claude-opus-4-6",
            price: { input: 5, output: 25, cache_read: 0.5, cache_write: 6.25 },
          },
        ],
      });

    const qc = createTestQueryClient();
    const subjects: PricingSubject[] = [{ provider: "claude", model: "claude-opus-4-6" }];

    const { result } = renderHook(() => usePricingSnapshot(subjects), {
      wrapper: makeWrapper(qc),
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(20);
    });

    expect(lookupServerPrice("claude", "claude-opus-4-6", qc)).toEqual({
      state: "failed",
    });
    const failedSig = result.current.serverSignature;
    expect(getUsagePricesMock).toHaveBeenCalledTimes(1);

    // Without re-rendering or unmounting, advancing past the retry interval
    // triggers TanStack Query's automatic refetch and updates the open view.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(USAGE_PRICE_RETRY_INTERVAL_MS + 50);
    });

    expect(getUsagePricesMock).toHaveBeenCalledTimes(2);
    expect(lookupServerPrice("claude", "claude-opus-4-6", qc)).toEqual({
      state: "priced",
      tier: { input: 5, output: 25, cacheRead: 0.5, cacheWrite: 6.25 },
    });
    expect(result.current.serverSignature).not.toBe(failedSig);

    // Once resolved, polling stops.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(USAGE_PRICE_RETRY_INTERVAL_MS * 3);
    });
    expect(getUsagePricesMock).toHaveBeenCalledTimes(2);
  });

  it("does not poll after 401/403 authentication rejections", async () => {
    vi.useFakeTimers();
    getUsagePricesMock.mockRejectedValue(
      new ApiError("unauthorized", 401, "Unauthorized"),
    );

    const qc = createTestQueryClient();
    renderHook(
      () => usePricingSnapshot([{ provider: "claude", model: "claude-sonnet-4-6" }]),
      { wrapper: makeWrapper(qc) },
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(USAGE_PRICE_RETRY_INTERVAL_MS * 2);
    });

    expect(getUsagePricesMock).toHaveBeenCalledTimes(1);
    expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
      state: "failed",
    });
  });

  it("preserves previously resolved rates if a stale background refresh fails", async () => {
    vi.useFakeTimers();
    getUsagePricesMock
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "",
            model: "claude-sonnet-4-6",
            price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
          },
          {
            provider: "claude",
            model: "claude-sonnet-4-6",
            price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
          },
        ],
      })
      .mockRejectedValue(new Error("transient outage"));

    const qc = createTestQueryClient();
    const subjects: PricingSubject[] = [{ provider: "claude", model: "claude-sonnet-4-6" }];

    renderHook(() => usePricingSnapshot(subjects), {
      wrapper: makeWrapper(qc),
    });

    await act(async () => {
      await vi.advanceTimersByTimeAsync(20);
    });
    expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
      state: "priced",
      tier: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
    });

    // Advance past staleTime and trigger a refetch that fails.
    await act(async () => {
      await vi.advanceTimersByTimeAsync(USAGE_PRICE_STALE_TIME_MS + 1_000);
    });
    const refetchPromise = qc.refetchQueries({ queryKey: usagePriceKeys.all });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(2_000);
    });
    await refetchPromise;

    // Cached tier is preserved instead of flashing back to "failed" ("—").
    expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
      state: "priced",
      tier: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
    });
  });

  it("clears cached prices on queryClient.clear() and drops stale in-flight responses", async () => {
    let resolveDeferred!: (value: unknown) => void;
    getUsagePricesMock.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveDeferred = resolve;
        }),
    );

    const qc = createTestQueryClient();
    const { unmount } = renderHook(
      () => usePricingSnapshot([{ provider: "claude", model: "claude-sonnet-4-6" }]),
      { wrapper: makeWrapper(qc) },
    );

    await waitFor(() => {
      expect(getUsagePricesMock).toHaveBeenCalledTimes(1);
    });

    // Simulate logout / server switch (clearClientSessionData -> queryClient.clear()).
    unmount();
    qc.clear();

    // Resolve the pre-logout response after the cache was cleared.
    await act(async () => {
      resolveDeferred({
        prices: [
          {
            provider: "claude",
            model: "claude-sonnet-4-6",
            price: { input: 99, output: 99, cache_read: 9, cache_write: 9 },
          },
        ],
      });
      await Promise.resolve();
      await Promise.resolve();
    });

    expect(qc.getQueryState(usagePriceKeys.pair("claude", "claude-sonnet-4-6"))).toBeUndefined();
    expect(lookupServerPrice("claude", "claude-sonnet-4-6", qc)).toEqual({
      state: "pending",
    });
  });

  it("supports synchronous test resolvers and renders safely without a QueryClientProvider", () => {
    setServerPriceResolverForTest((provider, model) =>
      provider === "claude" && model === "claude-haiku-4-5"
        ? { input: 1, output: 5, cacheRead: 0.1, cacheWrite: 1.25 }
        : null,
    );

    const { result } = renderHook(() =>
      usePricingSnapshot([{ provider: "claude", model: "claude-haiku-4-5" }]),
    );

    expect(getUsagePricesMock).not.toHaveBeenCalled();
    expect(lookupServerPrice("claude", "claude-haiku-4-5")).toEqual({
      state: "priced",
      tier: { input: 1, output: 5, cacheRead: 0.1, cacheWrite: 1.25 },
    });
    expect(lookupServerPrice("claude", "missing")).toEqual({ state: "unpriced" });
    expect(result.current.testVersion).toBeGreaterThan(0);
    expect(serverPricingKey("Claude", " claude-haiku-4-5 ")).toBe("claude\0claude-haiku-4-5");
  });

  it("coalesces simultaneous multi-model retries and 30s polls into single batched requests", async () => {
    vi.useFakeTimers();
    const batchRows: PricingSubject[] = Array.from({ length: 12 }, (_, i) => ({
      provider: "codex",
      model: `m-${i}`,
    }));
    const okBatch = (models: Array<{ provider: string; model: string }>) =>
      Promise.resolve({
        prices: models.map((m) => ({
          ...m,
          price: { input: 3, output: 5, cache_read: 0, cache_write: 0 },
        })),
      });

    for (const status of [404, 429, 500, 400, 401, 403]) {
      getUsagePricesMock.mockReset();
      getUsagePricesMock
        .mockRejectedValueOnce(new ApiError(`err-${status}`, status, `Status ${status}`))
        .mockImplementation(okBatch);

      const qc = createTestQueryClient();
      const hook = renderHook(
        () => {
          const snap = usePricingSnapshot(batchRows);
          return snap.lookup("codex", "m-0");
        },
        { wrapper: makeWrapper(qc) },
      );

      await act(async () => {
        await vi.advanceTimersByTimeAsync(20);
      });
      await act(async () => {
        await vi.advanceTimersByTimeAsync(USAGE_PRICE_RETRY_INTERVAL_MS + 100);
      });

      const sizes = getUsagePricesMock.mock.calls.map((c) => (c[0] as unknown[]).length);
      const noPoll = status === 400 || status === 401 || status === 403;
      expect(hook.result.current.state).toBe(noPoll ? "failed" : "priced");
      expect(sizes).toEqual(noPoll ? [12] : [12, 12]);
      hook.unmount();
    }
  });

  it("coalesces simultaneous multi-model 503 retries under real timers", async () => {
    const batchRows: PricingSubject[] = Array.from({ length: 12 }, (_, i) => ({
      provider: "codex",
      model: `real-m-${i}`,
    }));
    getUsagePricesMock
      .mockRejectedValueOnce(new ApiError("unavailable", 503, "Service Unavailable"))
      .mockImplementation(async (models: Array<{ provider: string; model: string }>) => ({
        prices: models.map((m) => ({
          ...m,
          price: { input: 2, output: 4, cache_read: 0, cache_write: 0 },
        })),
      }));

    const qc = createTestQueryClient();
    renderHook(() => usePricingSnapshot(batchRows), { wrapper: makeWrapper(qc) });

    await waitFor(
      () => {
        expect(
          batchRows.every(
            (r) => lookupServerPrice(r.provider, r.model!, qc).state === "priced",
          ),
        ).toBe(true);
      },
      { timeout: 3_000 },
    );

    const sizes = getUsagePricesMock.mock.calls.map((c) => (c[0] as unknown[]).length);
    expect(sizes).toEqual([12, 12]);
  });

  it("cancels queued batch entries when unmounted and cleared before flush", async () => {
    vi.useFakeTimers();
    getUsagePricesMock.mockImplementation(
      async (models: Array<{ provider: string; model: string }>) => ({
        prices: models.map((m) => ({
          ...m,
          price: { input: 3, output: 5, cache_read: 0, cache_write: 0 },
        })),
      }),
    );

    const qc = createTestQueryClient();
    const oldView = renderHook(
      () => usePricingSnapshot([{ provider: "codex", model: "old-model" }]),
      { wrapper: makeWrapper(qc) },
    );
    // Unmount and clear before the batch window flushes.
    oldView.unmount();
    qc.clear();

    renderHook(
      () => usePricingSnapshot([{ provider: "codex", model: "new-model" }]),
      { wrapper: makeWrapper(qc) },
    );

    await act(async () => {
      await vi.advanceTimersByTimeAsync(20);
    });

    expect(getUsagePricesMock).toHaveBeenCalledTimes(1);
    expect(getUsagePricesMock).toHaveBeenCalledWith([
      { provider: "codex", model: "new-model" },
    ]);
  });

  it("isolates price reads across simultaneous QueryClientProvider trees", () => {
    const qc1 = createTestQueryClient();
    const qc2 = createTestQueryClient();
    seedServerPricesForTest(qc1, [
      { provider: "codex", model: "shared-model", tier: { input: 1, output: 5, cacheRead: 0, cacheWrite: 0 } },
    ]);
    seedServerPricesForTest(qc2, [
      { provider: "codex", model: "shared-model", tier: { input: 2, output: 5, cacheRead: 0, cacheWrite: 0 } },
    ]);

    const h1 = renderHook(
      () => {
        const snap = usePricingSnapshot([{ provider: "codex", model: "shared-model" }]);
        return { viaHelper: lookupServerPrice("codex", "shared-model"), viaSnap: snap.lookup("codex", "shared-model") };
      },
      { wrapper: makeWrapper(qc1) },
    );
    const h2 = renderHook(
      () => {
        const snap = usePricingSnapshot([{ provider: "codex", model: "shared-model" }]);
        return { viaHelper: lookupServerPrice("codex", "shared-model"), viaSnap: snap.lookup("codex", "shared-model") };
      },
      { wrapper: makeWrapper(qc2) },
    );

    expect(h1.result.current.viaHelper).toMatchObject({ state: "priced", tier: { input: 1 } });
    expect(h2.result.current.viaHelper).toMatchObject({ state: "priced", tier: { input: 2 } });
    expect(h1.result.current.viaSnap).toMatchObject({ state: "priced", tier: { input: 1 } });
    expect(h2.result.current.viaSnap).toMatchObject({ state: "priced", tier: { input: 2 } });

    h1.rerender();
    h2.rerender();

    expect(h1.result.current.viaHelper).toMatchObject({ state: "priced", tier: { input: 1 } });
    expect(h2.result.current.viaHelper).toMatchObject({ state: "priced", tier: { input: 2 } });
    expect(h1.result.current.viaSnap).toMatchObject({ state: "priced", tier: { input: 1 } });
    expect(h2.result.current.viaSnap).toMatchObject({ state: "priced", tier: { input: 2 } });
  });

  it("refetches previously unpriced models immediately when usagePriceKeys.all is invalidated", async () => {
    getUsagePricesMock
      .mockResolvedValueOnce({
        prices: [
          { provider: "", model: "future-model", price: null },
          { provider: "openai", model: "future-model", price: null },
        ],
      })
      .mockResolvedValueOnce({
        prices: [
          {
            provider: "",
            model: "future-model",
            price: { input: 4, output: 20, cache_read: 0.4, cache_write: 0 },
          },
          {
            provider: "openai",
            model: "future-model",
            price: { input: 4, output: 20, cache_read: 0.4, cache_write: 0 },
          },
        ],
      });

    const qc = createTestQueryClient();
    const subjects: PricingSubject[] = [{ provider: "openai", model: "future-model" }];
    renderHook(() => usePricingSnapshot(subjects), { wrapper: makeWrapper(qc) });

    await waitFor(() => {
      expect(lookupServerPrice("openai", "future-model", qc)).toEqual({ state: "unpriced" });
    });

    // Even well within the 1h staleTime, invalidating usagePriceKeys.all
    // (as the Dashboard Refresh button does) refetches the new server rate.
    await act(async () => {
      await qc.invalidateQueries({ queryKey: usagePriceKeys.all });
    });

    await waitFor(() => {
      expect(lookupServerPrice("openai", "future-model", qc)).toEqual({
        state: "priced",
        tier: { input: 4, output: 20, cacheRead: 0.4, cacheWrite: 0 },
      });
    });
    expect(getUsagePricesMock).toHaveBeenCalledTimes(2);
  });
});
