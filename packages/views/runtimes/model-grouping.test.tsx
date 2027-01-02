/**
 * @vitest-environment jsdom
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { api, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  resetServerPricingForTest,
  usePricingSnapshot,
} from "@multica/core/runtimes/server-pricing";
import { installDefaultServerPriceResolver } from "../test/setup";
import { aggregateCostByModel, modelGroupingKey } from "./utils";

// Verifies model grouping against a real TanStack Query cache (without
// `setServerPriceResolverForTest`): pages only pass provider-qualified rows
// into `usePricingSnapshot`, so cold loads must also populate bare ("", model)
// cache entries for `modelGroupingKey` / `isSelfResolvingId` to merge
// cross-provider self-resolving SKUs while keeping provider-scoped ids split.
describe("modelGroupingKey with real QueryClient cache", () => {
  let originalApi: ApiClient;
  let getUsagePricesMock: ReturnType<typeof vi.fn>;

  beforeEach(() => {
    originalApi = api;
    resetServerPricingForTest();
    getUsagePricesMock = vi.fn(
      async (models: Array<{ provider: string; model: string }>) => ({
        prices: models.map(({ provider, model }) => {
          if (model === "claude-sonnet-4-5") {
            return {
              provider,
              model,
              price: { input: 3, output: 15, cache_read: 0.3, cache_write: 3.75 },
            };
          }
          if (provider === "cursor" && model === "auto") {
            return {
              provider,
              model,
              price: { input: 1.25, output: 6, cache_read: 0.25, cache_write: 0 },
            };
          }
          // Bare ("", "auto") and unknown models are unpriced on the server.
          return { provider, model, price: null };
        }),
      }),
    );
    setApiInstance({
      getUsagePrices: getUsagePricesMock,
    } as unknown as ApiClient);
  });

  afterEach(() => {
    cleanup();
    resetServerPricingForTest();
    setApiInstance(originalApi);
    installDefaultServerPriceResolver();
  });

  it("merges self-resolving models across providers on a cold cache while keeping cursor/auto qualified", async () => {
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false } },
    });
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );

    const rows = [
      {
        runtime_id: "rt-claude",
        date: "2026-09-24",
        provider: "claude",
        model: "claude-sonnet-4-5",
        input_tokens: 1_000_000,
        output_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
      {
        runtime_id: "rt-cursor",
        date: "2026-09-24",
        provider: "cursor",
        model: "claude-sonnet-4-5",
        input_tokens: 1_000_000,
        output_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
      {
        runtime_id: "rt-cursor",
        date: "2026-09-24",
        provider: "cursor",
        model: "auto",
        input_tokens: 1_000_000,
        output_tokens: 0,
        cache_read_tokens: 0,
        cache_write_tokens: 0,
      },
    ];

    const { result } = renderHook(
      () => {
        const pricing = usePricingSnapshot(rows, { includeBareModels: true });
        return {
          pricing,
          grouped: aggregateCostByModel(rows),
          sonnetClaude: modelGroupingKey("claude-sonnet-4-5", "claude"),
          sonnetCursor: modelGroupingKey("claude-sonnet-4-5", "cursor"),
          cursorAuto: modelGroupingKey("auto", "cursor"),
        };
      },
      { wrapper },
    );

    await waitFor(() => {
      expect(result.current.sonnetClaude).toBe("claude-sonnet-4-5");
      expect(result.current.sonnetCursor).toBe("claude-sonnet-4-5");
      expect(result.current.cursorAuto).toBe("cursor/auto");
    });

    expect(result.current.grouped.map((g) => ({ key: g.key, cost: g.cost }))).toEqual([
      { key: "claude-sonnet-4-5", cost: 6 },
      { key: "cursor/auto", cost: 1.25 },
    ]);
  });
});
