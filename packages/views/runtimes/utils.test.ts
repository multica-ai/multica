// @vitest-environment node
import { describe, it, expect, afterEach, beforeEach, vi } from "vitest";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import { setServerPriceResolverForTest } from "@multica/core/runtimes/server-pricing-store";
import type { AgentRuntime, RuntimeUsage } from "@multica/core/types";
import { installDefaultServerPriceResolver } from "../test/setup";

import {
  addDaysIso,
  aggregateByDate,
  aggregateByWeek,
  aggregateCostByModel,
  cacheHitRatePercent,
  collectUnmappedModels,
  computeCostInWindow,
  computeWindowCostCompleteness,
  estimateCost,
  estimateCostBreakdown,
  formatCredits,
  formatSpend,
  formatTokens,
  formatUsdWithStatus,
  hasTokenFigure,
  inspectCacheSavingsStatus,
  inspectRowCostStatus,
  inspectRowsCostStatus,
  isModelPriced,
  isSelfHealingRuntime,
  sliceWindow,
  summarizeTaskUsage,
  summarizeTaskUsageAcross,
  todayIso,
  weekStartIso,
} from "./utils";

afterEach(() => {
  // Reset overrides and restore the fixture-backed server resolver so tests
  // don't bleed pricing state into one another.
  useCustomPricingStore.setState({ pricings: {} });
  installDefaultServerPriceResolver();
});

const zeroUsage = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_write_tokens: 0,
};

describe("cacheHitRatePercent", () => {
  it("includes cache writes in the input-side denominator", () => {
    expect(cacheHitRatePercent(0, 72, 28)).toBe(72);
  });

  it("does not round an incomplete hit rate up to 100%", () => {
    expect(cacheHitRatePercent(45, 9_955, 0)).toBe(99);
    expect(cacheHitRatePercent(0, 10_000, 0)).toBe(100);
  });

  it("returns null when there are no input-side tokens", () => {
    expect(cacheHitRatePercent(0, 0, 0)).toBeNull();
  });
});

describe("isSelfHealingRuntime", () => {
  function makeRuntime(overrides: Partial<AgentRuntime>): AgentRuntime {
    return {
      id: "rt-1",
      workspace_id: "ws-1",
      daemon_id: null,
      name: "rt",
      runtime_mode: "local",
      provider: "claude",
      launch_header: "",
      status: "online",
      device_info: "",
      metadata: {},
      owner_id: null,
      visibility: "private",
      last_seen_at: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
      ...overrides,
    };
  }

  it("flags an online local runtime as self-healing", () => {
    expect(
      isSelfHealingRuntime(
        makeRuntime({ runtime_mode: "local", status: "online" }),
      ),
    ).toBe(true);
  });

  it("treats an offline local runtime as safe to delete", () => {
    // Daemon isn't running, so the server-side delete is final — no
    // re-registration race to worry about.
    expect(
      isSelfHealingRuntime(
        makeRuntime({ runtime_mode: "local", status: "offline" }),
      ),
    ).toBe(false);
  });

  it("treats cloud runtimes as safe to delete regardless of status", () => {
    // Cloud workers are managed by Fleet, not a self-restarting local daemon.
    expect(
      isSelfHealingRuntime(
        makeRuntime({ runtime_mode: "cloud", status: "online" }),
      ),
    ).toBe(false);
    expect(
      isSelfHealingRuntime(
        makeRuntime({ runtime_mode: "cloud", status: "offline" }),
      ),
    ).toBe(false);
  });
});

// Full SKU & alias catalog parity is verified directly against Go's pricing
// table in `server/internal/metrics/pricing_parity_test.go` (plus fixture sync
// in `TestServerPriceFixtureInSync`). These tests cover frontend pricing
// composition: server-resolved rates, provider-reported cost precedence,
// custom overrides, and completeness states (`complete` / `partial` /
// `unavailable`).
describe("estimateCost", () => {
  it("prices server-resolved models across all four token buckets", () => {
    const cost = estimateCost({
      ...zeroUsage,
      model: "claude-sonnet-4-6",
      input_tokens: 1_000_000,
      output_tokens: 1_000_000,
      cache_read_tokens: 1_000_000,
      cache_write_tokens: 1_000_000,
    });
    // 1M × ($3 + $15 + $0.30 + $3.75) = $22.05.
    expect(cost).toBeCloseTo(22.05, 5);
  });

  it("respects provider-scoped server rates without leaking across providers", () => {
    const auto = (provider?: string) =>
      estimateCost({ ...zeroUsage, provider, model: "auto", input_tokens: 1_000_000 });

    expect(auto("cursor")).toBeCloseTo(1.25, 5);
    expect(auto("acme")).toBe(0);
    expect(auto(undefined)).toBe(0);
  });

  it("treats $0 server-priced free tiers as priced and complete", () => {
    expect(isModelPriced("glm-4.5-flash")).toBe(true);
    const row = {
      ...zeroUsage,
      model: "glm-4.5-flash",
      input_tokens: 1_000_000,
      output_tokens: 1_000_000,
    };
    expect(estimateCost(row)).toBe(0);
    expect(inspectRowCostStatus(row).status).toBe("complete");
    expect(collectUnmappedModels([row])).toEqual([]);
  });

  it("returns 0 for a genuinely unknown model so the UI can flag it", () => {
    expect(
      estimateCost({
        ...zeroUsage,
        model: "totally-made-up-model",
        input_tokens: 1_000_000,
      }),
    ).toBe(0);
    expect(isModelPriced("totally-made-up-model")).toBe(false);
  });

  it("reports provider-qualified keys for unmapped generic model ids", () => {
    const unmapped = collectUnmappedModels([
      { ...zeroUsage, provider: "acme", model: "auto" },
      { ...zeroUsage, provider: "cursor", model: "auto" },
    ]);
    expect(unmapped).toEqual(["acme/auto"]);
  });

  // -------------------------------------------------------------------------
  // Provider-reported cost. `cost_usd_ticks` is what the provider actually
  // charged (1e-10 USD) for the rows behind an aggregate; `uncosted_*` are the
  // tokens it did not price and which therefore still need the rate table.
  // -------------------------------------------------------------------------

  it("uses the provider's own cost instead of the rate table when it reports one", () => {
    // Real grok 0.2.106 turn: 2049 uncached input + 10880 cache read + 29
    // output, costUsdTicks 75360000 = $0.007536. Here the rate table would
    // agree, which is what makes it a clean check that the authoritative
    // number is the one being used rather than added to an estimate.
    expect(
      estimateCost({
        ...zeroUsage,
        provider: "grok",
        model: "grok-4.5",
        input_tokens: 2049,
        cache_read_tokens: 10880,
        output_tokens: 29,
        cost_usd_ticks: 75_360_000,
        uncosted_input_tokens: 0,
        uncosted_output_tokens: 0,
        uncosted_cache_read_tokens: 0,
        uncosted_cache_write_tokens: 0,
      }),
    ).toBeCloseTo(0.007536, 10);
  });

  it("keeps the long-context surcharge the rate table cannot express", () => {
    // xAI bills a request at 2x once its prompt reaches 200K tokens. The same
    // tokens priced from the table give the short-context figure; the
    // provider's own number carries the surcharge, and must not be quietly
    // replaced by the cheaper local estimate.
    const tokens = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-4.5",
      input_tokens: 1_000_000,
      output_tokens: 1_000_000,
    };
    const shortContext = estimateCost(tokens);
    expect(shortContext).toBeCloseTo(8, 5);

    const longContext = estimateCost({
      ...tokens,
      cost_usd_ticks: 16 * 10_000_000_000, // $16 — the 2x tier
      uncosted_input_tokens: 0,
      uncosted_output_tokens: 0,
      uncosted_cache_read_tokens: 0,
      uncosted_cache_write_tokens: 0,
    });
    expect(longContext).toBeCloseTo(16, 5);
  });

  it("adds an estimate for the tokens the provider did not price", () => {
    // A bucket can mix rows that carry a provider cost with rows that don't —
    // two providers in one aggregate, or Grok either side of a CLI upgrade.
    // Reporting only the authoritative half would under-report the bucket.
    expect(
      estimateCost({
        ...zeroUsage,
        provider: "grok",
        model: "grok-4.5",
        input_tokens: 1_000_000,
        output_tokens: 1_000_000,
        cost_usd_ticks: 4 * 10_000_000_000, // $4 for the priced half
        uncosted_input_tokens: 1_000_000, // $2 at the table rate
        uncosted_output_tokens: 1_000_000, // $6 at the table rate
        uncosted_cache_read_tokens: 0,
        uncosted_cache_write_tokens: 0,
      }),
    ).toBeCloseTo(12, 5);
  });

  it("falls back to estimating the full row when the backend omits the split", () => {
    // A backend older than the cost split sends no `uncosted_*` fields.
    // Treating that as "nothing left to estimate" would report $0 for every
    // row, so an absent split must estimate the full token counts.
    expect(
      estimateCost({
        ...zeroUsage,
        provider: "grok",
        model: "grok-4.5",
        input_tokens: 1_000_000,
        output_tokens: 1_000_000,
      }),
    ).toBeCloseTo(8, 5);
  });

  it("does not double-charge a cost that arrives without its token split", () => {
    // Defensive: an authoritative cost with no `uncosted_*` must not also get
    // a full-row estimate stacked on top.
    expect(
      estimateCost({
        ...zeroUsage,
        provider: "grok",
        model: "grok-4.5",
        input_tokens: 1_000_000,
        output_tokens: 1_000_000,
        cost_usd_ticks: 16 * 10_000_000_000,
      }),
    ).toBeCloseTo(16, 5);
  });

  it("reports provider cost even for a model with no rate-table row", () => {
    // `grok-composer-*` has no published rate, but a turn the provider priced
    // itself needs no rate — the money is known exactly.
    expect(
      estimateCost({
        ...zeroUsage,
        provider: "grok",
        model: "grok-composer-2.5-fast",
        input_tokens: 500,
        output_tokens: 100,
        cost_usd_ticks: 12_345_678_900,
        uncosted_input_tokens: 0,
        uncosted_output_tokens: 0,
        uncosted_cache_read_tokens: 0,
        uncosted_cache_write_tokens: 0,
      }),
    ).toBeCloseTo(1.23456789, 8);
  });

  it("keeps the breakdown and the headline agreeing on an unpriced model", () => {
    // `grok-composer-*` has no rate row, so there is nothing to split by — but
    // the provider priced the turn. If the breakdown returned zeros here the
    // stacked chart would read $0 while the headline read the real cost, and
    // the unmapped banner (correctly) would not be shown to explain it.
    const usage = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-composer-2.5-fast",
      input_tokens: 500,
      output_tokens: 100,
      cost_usd_ticks: 12_345_678_900,
      uncosted_input_tokens: 0,
      uncosted_output_tokens: 0,
      uncosted_cache_read_tokens: 0,
      uncosted_cache_write_tokens: 0,
    };
    const b = estimateCostBreakdown(usage);
    expect(b.input + b.output + b.cacheRead + b.cacheWrite).toBeCloseTo(
      estimateCost(usage),
      8,
    );
    expect(b.input).toBeCloseTo(1.23456789, 8);
  });

  it("reports no cost for an unpriced model the provider did not price either", () => {
    // The control for the case above: no rates and no provider cost must stay
    // at zero rather than inventing a figure.
    const usage = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-composer-2.5-fast",
      input_tokens: 500,
      output_tokens: 100,
    };
    expect(estimateCost(usage)).toBe(0);
    const b = estimateCostBreakdown(usage);
    expect(b.input + b.output + b.cacheRead + b.cacheWrite).toBe(0);
    // ...and it still asks the user for a rate, because one would help here.
    expect(collectUnmappedModels([usage])).toEqual(["grok/grok-composer-2.5-fast"]);
  });

  it("keeps the cost breakdown summing to the total on provider-priced rows", () => {
    // The stacked chart is drawn from the breakdown while the headline uses
    // estimateCost; if the authoritative charge were dropped from the split
    // the two would silently disagree on every Grok row.
    const usage = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-4.5",
      input_tokens: 1_000_000,
      output_tokens: 1_000_000,
      cost_usd_ticks: 16 * 10_000_000_000,
      uncosted_input_tokens: 0,
      uncosted_output_tokens: 0,
      uncosted_cache_read_tokens: 0,
      uncosted_cache_write_tokens: 0,
    };
    const b = estimateCostBreakdown(usage);
    expect(b.input + b.output + b.cacheRead + b.cacheWrite).toBeCloseTo(
      estimateCost(usage),
      5,
    );
    // Split follows the rate table's own proportions ($2 input : $6 output).
    expect(b.input).toBeCloseTo(4, 5);
    expect(b.output).toBeCloseTo(12, 5);
  });

  it("drops a fully provider-priced model from the unmapped diagnostic", () => {
    // The banner asks the user to supply a missing rate. A row the provider
    // priced in full needs no rate, so prompting for one would invite
    // overriding a real bill with a guess.
    const row = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-composer-2.5-fast",
      input_tokens: 500,
      cost_usd_ticks: 12_345_678_900,
      uncosted_input_tokens: 0,
      uncosted_output_tokens: 0,
      uncosted_cache_read_tokens: 0,
      uncosted_cache_write_tokens: 0,
    };
    expect(collectUnmappedModels([row])).toEqual([]);
    // ...but the same model still surfaces while any of its tokens are
    // unpriced, because those genuinely need a rate.
    expect(
      collectUnmappedModels([{ ...row, uncosted_input_tokens: 500 }]),
    ).toEqual(["grok/grok-composer-2.5-fast"]);
  });

  it("leaves Grok SKUs that xAI does not publish a price for unmapped", () => {
    expect(isModelPriced("grok-composer-2.5-fast", "xai")).toBe(false);
  });
});

describe("server-backed pricing states and CostStatus", () => {
  const pricedRow = {
    ...zeroUsage,
    provider: "anthropic",
    model: "claude-sonnet-4-6",
    input_tokens: 1_000_000,
  };
  const unpricedRow = {
    ...zeroUsage,
    provider: "acme",
    model: "unknown-model-x",
    input_tokens: 1_000_000,
  };

  it("formats complete, partial, and unavailable USD values unambiguously", () => {
    expect(formatUsdWithStatus(12.34, "complete")).toBe("$12.34");
    expect(formatUsdWithStatus(12.34, "partial")).toBe("≥$12.34");
    expect(formatUsdWithStatus(12.34, "unavailable")).toBe("—");
    expect(formatUsdWithStatus(0, "unavailable")).toBe("—");
  });

  it("treats pending and failed server lookups as unavailable and hides unmapped warnings", () => {
    for (const state of ["pending", "failed"] as const) {
      setServerPriceResolverForTest(() => ({ state }));

      expect(inspectRowCostStatus(pricedRow)).toMatchObject({
        status: "unavailable",
        hasPendingOrFailed: true,
      });
      expect(estimateCost(pricedRow)).toBe(0);
      // Do not flash "Set custom prices" while rates are loading or unreachable.
      expect(collectUnmappedModels([pricedRow])).toEqual([]);
      // Even a saved custom rate must not apply until the server confirms unpriced.
      useCustomPricingStore.getState().setCustomPricing("claude-sonnet-4-6", {
        input: 99,
        output: 0,
        cacheRead: 0,
        cacheWrite: 0,
      });
      expect(estimateCost(pricedRow)).toBe(0);
      useCustomPricingStore.setState({ pricings: {} });
    }
  });

  it("never collapses a pending lookup mixed with a priced row into partial", () => {
    setServerPriceResolverForTest((_provider, model) =>
      model === "claude-sonnet-4-6"
        ? { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 }
        : { state: "pending" },
    );

    const comp = inspectRowsCostStatus([pricedRow, unpricedRow]);
    expect(comp.hasPendingOrFailed).toBe(true);
    expect(comp.status).toBe("unavailable");
  });

  it("marks priced + server-confirmed unpriced rows as partial and formats with ≥", () => {
    const label = (c: string, p: string) => `${c} ${p}`;
    const summary = summarizeTaskUsage([pricedRow, unpricedRow]);
    expect(summary?.cost).toBeCloseTo(3, 5);
    expect(summary?.costStatus).toBe("partial");
    expect(formatSpend(summary!, label)).toBe("≥$3.00");

    const unpricedOnly = summarizeTaskUsage([unpricedRow]);
    expect(unpricedOnly?.cost).toBe(0);
    expect(unpricedOnly?.costStatus).toBe("unavailable");
    expect(formatSpend(unpricedOnly!, label)).toBe("—");
  });

  it("keeps free $0 server-priced models distinct from missing rates", () => {
    const label = (c: string, p: string) => `${c} ${p}`;
    const freeRow = { ...zeroUsage, model: "glm-4.5-flash", input_tokens: 1_000_000 };
    const freeOnly = summarizeTaskUsage([freeRow]);
    expect(freeOnly?.costStatus).toBe("complete");
    expect(formatSpend(freeOnly!, label)).toBe("$0.00");

    const mixed = summarizeTaskUsage([freeRow, unpricedRow]);
    expect(mixed?.costStatus).toBe("partial");
    expect(formatSpend(mixed!, label)).toBe("≥$0.00");
  });

  it("keeps provider-reported cost_usd_ticks complete even when server pricing fails", () => {
    setServerPriceResolverForTest(() => ({ state: "failed" }));

    const authoritativeRow = {
      ...zeroUsage,
      provider: "grok",
      model: "grok-composer-2.5-fast",
      input_tokens: 500,
      cost_usd_ticks: 12_340_000_000, // $1.234
      uncosted_input_tokens: 0,
      uncosted_output_tokens: 0,
      uncosted_cache_read_tokens: 0,
      uncosted_cache_write_tokens: 0,
    };
    const comp = inspectRowCostStatus(authoritativeRow);
    expect(comp.status).toBe("complete");
    expect(comp.hasPendingOrFailed).toBe(false);
    expect(estimateCost(authoritativeRow)).toBeCloseTo(1.234, 6);
  });

  it("reports cache savings completeness and window completeness accurately", () => {
    const withCache = {
      ...zeroUsage,
      model: "claude-sonnet-4-6",
      cache_read_tokens: 1_000_000,
    };
    const unpricedCache = {
      ...zeroUsage,
      provider: "acme",
      model: "unknown-model-x",
      cache_read_tokens: 1_000_000,
    };
    expect(inspectCacheSavingsStatus([withCache])).toBe("complete");
    expect(inspectCacheSavingsStatus([withCache, unpricedCache])).toBe("partial");
    expect(inspectCacheSavingsStatus([unpricedCache])).toBe("unavailable");

    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date("2026-05-20T12:00:00Z"));
      const rows: RuntimeUsage[] = [
        { runtime_id: "r", date: "2026-05-19", provider: "anthropic", model: "claude-sonnet-4-6", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
        { runtime_id: "r", date: "2026-05-19", provider: "acme", model: "unknown-model-x", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
      ];
      expect(computeWindowCostCompleteness(rows, 7, "UTC").status).toBe("partial");
    } finally {
      vi.useRealTimers();
    }
  });

  it("keeps >256-byte models unavailable without activating custom overrides or unmapped prompts", () => {
    const overlong = "x".repeat(257);
    useCustomPricingStore.getState().setCustomPricing(`acme/${overlong}`, {
      input: 3,
      output: 15,
      cacheRead: 0.3,
      cacheWrite: 3.75,
    });
    const row = { ...zeroUsage, provider: "acme", model: overlong, input_tokens: 1_000_000 };
    expect(inspectRowCostStatus(row).status).toBe("unavailable");
    expect(estimateCost(row)).toBe(0);
    expect(collectUnmappedModels([row])).toEqual([]);
  });

  it("tracks per-bucket costStatus in aggregateByDate and aggregateByWeek independently", () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date("2026-05-20T12:00:00Z"));
      const rows: RuntimeUsage[] = [
        // Week 1 (2026-05-11): complete day
        { runtime_id: "r", date: "2026-05-11", provider: "anthropic", model: "claude-sonnet-4-6", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
        // Week 2 (2026-05-18): partial day (priced + unpriced)
        { runtime_id: "r", date: "2026-05-18", provider: "anthropic", model: "claude-sonnet-4-6", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
        { runtime_id: "r", date: "2026-05-18", provider: "acme", model: "unknown-model-x", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
        // Week 2 (2026-05-19): unavailable day (unpriced only)
        { runtime_id: "r", date: "2026-05-19", provider: "acme", model: "unknown-model-x", input_tokens: 1_000_000, output_tokens: 0, cache_read_tokens: 0, cache_write_tokens: 0 },
      ];
      const { dailyCostStack } = aggregateByDate(rows);
      expect(dailyCostStack.map((d) => [d.date, d.costStatus])).toEqual([
        ["2026-05-11", "complete"],
        ["2026-05-18", "partial"],
        ["2026-05-19", "unavailable"],
      ]);

      const { weeklyCostStack } = aggregateByWeek(rows, "UTC", 2);
      expect(weeklyCostStack.map((w) => [w.weekStart, w.costStatus])).toEqual([
        ["2026-05-11", "complete"],
        ["2026-05-18", "partial"],
      ]);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("isModelPriced", () => {
  it("recognises both Claude and Codex/GPT families", () => {
    expect(isModelPriced("claude-sonnet-5")).toBe(true);
    expect(isModelPriced("claude-fable-5")).toBe(true);
    expect(isModelPriced("claude-fable-5-1")).toBe(true);
    expect(isModelPriced("claude-fable-5-2")).toBe(true);
    expect(isModelPriced("claude-sonnet-4-6")).toBe(true);
    expect(isModelPriced("gpt-5-codex")).toBe(true);
    expect(isModelPriced("gpt-5-mini")).toBe(true);
    expect(isModelPriced("o3")).toBe(true);
    expect(isModelPriced("totally-made-up-model")).toBe(false);
  });

  it("still rejects OpenAI dotted variants that don't have their own row", () => {
    expect(isModelPriced("gpt-5.5-mini")).toBe(false);
  });
});

describe("collectUnmappedModels", () => {
  it("only surfaces names that miss every pricing tier", () => {
    const rows = [
      { ...zeroUsage, model: "claude-sonnet-4-6" },
      { ...zeroUsage, model: "gpt-5-codex" },
      { ...zeroUsage, model: "fictional-model-x" },
    ];
    expect(collectUnmappedModels(rows)).toEqual(["fictional-model-x"]);
  });
});

describe("user-supplied custom pricing", () => {
  it("prices a model the maintained catalog doesn't ship", () => {
    useCustomPricingStore.getState().setCustomPricing("gpt-5.5-mini", {
      input: 1,
      output: 4,
      cacheRead: 0.1,
      cacheWrite: 1,
    });
    expect(isModelPriced("gpt-5.5-mini")).toBe(true);
    expect(
      estimateCost({
        ...zeroUsage,
        model: "gpt-5.5-mini",
        input_tokens: 1_000_000,
        output_tokens: 1_000_000,
      }),
    ).toBeCloseTo(5, 5);
  });

  it("does NOT shadow the maintained catalog when both define the same model", () => {
    // Catalog wins so a user can't accidentally over-charge themselves for
    // a model we already track (and so a stale local override doesn't
    // silently disagree with what the dashboard shows everyone else).
    useCustomPricingStore.getState().setCustomPricing("claude-sonnet-4-6", {
      input: 999,
      output: 999,
      cacheRead: 999,
      cacheWrite: 999,
    });
    expect(
      estimateCost({
        ...zeroUsage,
        model: "claude-sonnet-4-6",
        input_tokens: 1_000_000,
      }),
    ).toBeCloseTo(3, 5); // maintained input rate, not the 999 override
  });

  it("falls back to a stripped dated snapshot in the custom store", () => {
    useCustomPricingStore.getState().setCustomPricing("brand-new-model", {
      input: 2,
      output: 8,
      cacheRead: 0.2,
      cacheWrite: 2,
    });
    expect(
      estimateCost({
        ...zeroUsage,
        model: "brand-new-model-2026-04-01",
        input_tokens: 1_000_000,
      }),
    ).toBeCloseTo(2, 5);
  });

  it("resolves a provider-qualified override only for the matching provider", () => {
    // The dialog stores the override under the provider-qualified key that
    // `collectUnmappedModels` surfaced, so it must price a provider-scoped
    // `auto` row without leaking onto another provider's `auto`.
    useCustomPricingStore.getState().setCustomPricing("acme/auto", {
      input: 2,
      output: 8,
      cacheRead: 0.2,
      cacheWrite: 2,
    });
    expect(
      estimateCost({ ...zeroUsage, provider: "acme", model: "auto", input_tokens: 1_000_000 }),
    ).toBeCloseTo(2, 5);
    // A row with no provider must not pick up the provider-scoped override.
    expect(isModelPriced("auto")).toBe(false);
  });

  it("removeCustomPricing clears the override", () => {
    const store = useCustomPricingStore.getState();
    store.setCustomPricing("gpt-5.5-mini", {
      input: 1,
      output: 4,
      cacheRead: 0.1,
      cacheWrite: 1,
    });
    expect(isModelPriced("gpt-5.5-mini")).toBe(true);
    useCustomPricingStore.getState().removeCustomPricing("gpt-5.5-mini");
    expect(isModelPriced("gpt-5.5-mini")).toBe(false);
  });

  it("priced + unpriced models in the same window produce a mixed-cost aggregate", () => {
    // The partial-unmapping case: chart renders normally because some
    // models are priced, but the unmapped ones silently contribute $0 if
    // we don't surface them. Confirm aggregateCostByModel exposes both
    // sides so the UI can show a notice for the gap.
    const rows = [
      {
        ...zeroUsage,
        model: "claude-sonnet-4-6",
        input_tokens: 1_000_000,
        date: "2026-01-01",
        provider: "anthropic",
        agent_count: 1,
      },
      {
        ...zeroUsage,
        model: "fictional-model-x",
        input_tokens: 1_000_000,
        date: "2026-01-01",
        provider: "fictional",
        agent_count: 1,
      },
    ];
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const byModel = aggregateCostByModel(rows as any);
    // Priced vendor-prefixed id stays bare; the unmapped generic id is
    // provider-qualified so it matches the unmapped notice / pricing dialog.
    const sonnet = byModel.find((r) => r.key === "claude-sonnet-4-6");
    const fictional = byModel.find((r) => r.key === "fictional/fictional-model-x");
    expect(sonnet?.cost).toBeCloseTo(3, 5);
    expect(fictional?.cost).toBe(0);
    // The unmapped key is provider-qualified so a user can price this exact
    // (provider, model) pair without affecting another provider's same id.
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    expect(collectUnmappedModels(rows as any)).toEqual(["fictional/fictional-model-x"]);
  });

  it("keeps the same generic model id from two providers as distinct by-model rows", () => {
    // Two providers reporting the bare id `auto` must not collapse into one
    // mislabelled `auto` row — each is provider-qualified so the priced
    // (cursor) and unpriced (other) sides stay separable.
    const rows = [
      { ...zeroUsage, model: "auto", provider: "cursor", input_tokens: 1_000_000, date: "2026-01-01" },
      { ...zeroUsage, model: "auto", provider: "acme", input_tokens: 1_000_000, date: "2026-01-01" },
    ];
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const byModel = aggregateCostByModel(rows as any);
    expect(byModel.map((r) => r.key).toSorted()).toEqual(["acme/auto", "cursor/auto"]);
    expect(byModel.find((r) => r.key === "cursor/auto")?.cost).toBeCloseTo(1.25, 5);
    expect(byModel.find((r) => r.key === "acme/auto")?.cost).toBe(0);
  });

  it("preserves alias canonicalization and Cursor Fast-mode isolation for local custom overrides", () => {
    const tier = { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 };

    // Cursor Fast mode must never borrow the standard `cursor/<base>` override.
    useCustomPricingStore.getState().setCustomPricing("cursor/local-x", tier);
    expect(
      estimateCost({ ...zeroUsage, provider: "cursor", model: "local-x[fast=true]", input_tokens: 1_000_000 }),
    ).toBe(0);

    // Cursor Fast variant resolves through `cursor/<base>-fast`.
    useCustomPricingStore.getState().setCustomPricing("cursor/local-x-fast", tier);
    expect(
      estimateCost({ ...zeroUsage, provider: "cursor", model: "local-x-thinking-fast", input_tokens: 1_000_000 }),
    ).toBeCloseTo(3, 5);

    // Antigravity display label resolves through `antigravity/<canonical>`.
    useCustomPricingStore.getState().setCustomPricing("antigravity/claude-opus-99-9", tier);
    expect(
      estimateCost({ ...zeroUsage, provider: "antigravity", model: "Claude Opus 99.9 (High)", input_tokens: 1_000_000 }),
    ).toBeCloseTo(3, 5);

    // Anthropic dot-to-dash canonicalization applies to custom overrides.
    useCustomPricingStore.getState().setCustomPricing("anthropic/claude-opus-99-9", tier);
    expect(
      estimateCost({ ...zeroUsage, provider: "anthropic", model: "claude-opus-99.9", input_tokens: 1_000_000 }),
    ).toBeCloseTo(3, 5);
  });

  it("aggregateCostByModel reflects a newly-saved custom price on re-call with the same input", () => {
    // Regression for the memo-dependency bug GPT-Boy flagged: aggregate
    // helpers must give different answers before vs after a price save,
    // otherwise child components (WhenChart / CostByBlock / ActivityHeatmap)
    // that memo on query data alone keep showing pre-save totals.
    const rows = [
      {
        ...zeroUsage,
        model: "fictional-model-x",
        input_tokens: 1_000_000,
        date: "2026-01-01",
        provider: "fictional",
        agent_count: 1,
      },
    ];
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const before = aggregateCostByModel(rows as any);
    expect(before[0]?.cost).toBe(0);

    useCustomPricingStore.getState().setCustomPricing("fictional-model-x", {
      input: 2,
      output: 8,
      cacheRead: 0.2,
      cacheWrite: 2,
    });
    // eslint-disable-next-line @typescript-eslint/no-explicit-any
    const after = aggregateCostByModel(rows as any);
    expect(after[0]?.cost).toBeCloseTo(2, 5);
  });
});

// ---------------------------------------------------------------------------
// Calendar helpers + weekly aggregation. All of these run on YYYY-MM-DD
// strings (the wire shape of RuntimeUsage.date) and on a runtime-supplied
// IANA timezone — the host browser's tz should never affect the result.
// ---------------------------------------------------------------------------

describe("weekStartIso", () => {
  it("returns the Monday of the same ISO week", () => {
    // 2026-05-19 is a Tuesday → Monday is 2026-05-18.
    expect(weekStartIso("2026-05-19")).toBe("2026-05-18");
  });

  it("treats Monday as the start of its own week (idempotent)", () => {
    expect(weekStartIso("2026-05-18")).toBe("2026-05-18");
  });

  it("rolls Sunday back to the previous Monday", () => {
    // 2026-05-17 is a Sunday → Monday is 2026-05-11.
    expect(weekStartIso("2026-05-17")).toBe("2026-05-11");
  });

  it("crosses month and year boundaries", () => {
    // 2026-01-03 is a Saturday → Monday is 2025-12-29.
    expect(weekStartIso("2026-01-03")).toBe("2025-12-29");
  });
});

describe("addDaysIso", () => {
  it("adds across month boundary", () => {
    expect(addDaysIso("2026-05-30", 3)).toBe("2026-06-02");
  });

  it("subtracts across year boundary", () => {
    expect(addDaysIso("2026-01-02", -5)).toBe("2025-12-28");
  });
});

describe("todayIso", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  it("uses the runtime's timezone, not the host's, to decide today", () => {
    // 2026-05-19 16:00 UTC. In Asia/Shanghai (UTC+8) it's already 2026-05-20.
    // In America/Los_Angeles (UTC-7 on this date) it's still 2026-05-19.
    vi.setSystemTime(new Date("2026-05-19T16:00:00Z"));
    expect(todayIso("Asia/Shanghai")).toBe("2026-05-20");
    expect(todayIso("America/Los_Angeles")).toBe("2026-05-19");
    expect(todayIso("UTC")).toBe("2026-05-19");
  });
});

describe("sliceWindow (timezone-aware)", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function makeUsage(date: string): RuntimeUsage {
    return {
      runtime_id: "r",
      date,
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    };
  }

  it("cuts the current window at today-in-tz, not today-in-host-utc", () => {
    // Host clock is 2026-05-19 23:00 UTC → still May 19 in UTC, May 20 in Shanghai.
    // A daily-usage row dated 2026-05-20 (the runtime's "today" in Shanghai)
    // should be included in the current window when tz=Asia/Shanghai.
    vi.setSystemTime(new Date("2026-05-19T23:00:00Z"));
    const usage = [
      makeUsage("2026-05-13"),
      makeUsage("2026-05-19"),
      makeUsage("2026-05-20"),
    ];
    // The Shanghai window is 05-14..05-20, so 05-13 falls out; a cutoff read
    // from the host clock (today 05-19) would have kept it.
    const { filtered } = sliceWindow(usage, 7, "Asia/Shanghai");
    expect(filtered.map((u) => u.date)).toEqual([
      "2026-05-19",
      "2026-05-20",
    ]);
  });

  it("returns the immediately prior window of equal length", () => {
    vi.setSystemTime(new Date("2026-05-19T12:00:00Z"));
    const usage = [
      makeUsage("2026-05-01"),
      makeUsage("2026-05-08"),
      makeUsage("2026-05-15"),
      makeUsage("2026-05-19"),
    ];
    const { filtered, prevFiltered } = sliceWindow(usage, 7, "UTC");
    expect(filtered.map((u) => u.date)).toEqual(["2026-05-15", "2026-05-19"]);
    expect(prevFiltered.map((u) => u.date)).toEqual(["2026-05-08"]);
  });

  it("covers exactly `days` calendar days, today included, in both windows", () => {
    vi.setSystemTime(new Date("2026-05-19T12:00:00Z"));
    const usage = [
      makeUsage("2026-05-05"),
      makeUsage("2026-05-06"),
      makeUsage("2026-05-12"),
      makeUsage("2026-05-13"),
      makeUsage("2026-05-19"),
    ];
    const { filtered, prevFiltered } = sliceWindow(usage, 7, "UTC");
    expect(filtered.map((u) => u.date)).toEqual(["2026-05-13", "2026-05-19"]);
    expect(prevFiltered.map((u) => u.date)).toEqual(["2026-05-06", "2026-05-12"]);
  });
});

describe("aggregateByDate", () => {
  // MUL-6334: the daily cost stack computed `estimateCostBreakdown` and then
  // summed only three of its four components, silently dropping cache-read
  // spend from every bar and from the tooltip Total that sums them.
  function makeUsage(
    date: string,
    tokens: Partial<{
      input: number;
      output: number;
      cacheRead: number;
      cacheWrite: number;
    }>,
    model = "gpt-5.6-sol",
  ): RuntimeUsage {
    return {
      runtime_id: "r",
      date,
      provider: "openai",
      model,
      input_tokens: tokens.input ?? 0,
      output_tokens: tokens.output ?? 0,
      cache_read_tokens: tokens.cacheRead ?? 0,
      cache_write_tokens: tokens.cacheWrite ?? 0,
    };
  }

  it("bills cache reads in the daily stack and its total", () => {
    // gpt-5.6-sol: input $5/M, output $30/M, cacheRead $0.50/M.
    const rows = [
      makeUsage("2026-05-11", { input: 1_000_000, cacheRead: 10_000_000 }),
    ];
    const { dailyCostStack } = aggregateByDate(rows);
    const day = dailyCostStack[0];
    expect(day?.cacheRead).toBeCloseTo(5, 2);
    expect(day?.total).toBeCloseTo(10, 2);
  });

  it("keeps every daily bucket's total equal to the sum of estimateCost", () => {
    // The invariant the reporter asked for. A cache-read-dominated workload is
    // the only shape that catches the regression: with zero cache reads the
    // broken and fixed totals are identical.
    const rows = [
      makeUsage("2026-05-11", {
        input: 4_300_000,
        output: 456_400,
        cacheRead: 79_300_000,
      }),
      makeUsage("2026-05-11", { input: 1_000, output: 500 }),
      makeUsage("2026-05-12", { cacheRead: 50_000_000 }),
      // Anthropic rows exercise the cache-write segment too.
      makeUsage(
        "2026-05-12",
        { input: 200_000, output: 20_000, cacheRead: 8_000_000, cacheWrite: 400_000 },
        "claude-sonnet-4-6",
      ),
    ];
    const { dailyCostStack } = aggregateByDate(rows);
    expect(dailyCostStack).toHaveLength(2);
    for (const day of dailyCostStack) {
      const expected = rows
        .filter((r) => r.date === day.date)
        .reduce((sum, r) => sum + estimateCost(r), 0);
      // Each of the four segments is rounded to cents before being summed —
      // that is what keeps the tooltip footer equal to the bars above it — so
      // the bucket can sit up to half a cent per segment off the exact figure.
      // The tolerance is the rounding, not slack for a dropped category: a
      // missing segment shows up as dollars, not cents.
      expect(Math.abs(day.total - expected)).toBeLessThanOrEqual(0.02);
      // Total is what the tooltip footer prints; the segments are what it
      // sums to get there. They have to be exactly the same number.
      expect(day.input + day.output + day.cacheRead + day.cacheWrite).toBeCloseTo(
        day.total,
        10,
      );
    }
  });

  it("reproduces the reported gpt-5.6-sol undercount", () => {
    // The exact workload from the bug report: the chart showed $35.19 against
    // a true $74.84, hiding $39.65 (53%) of spend.
    const rows = [
      makeUsage("2026-05-11", {
        input: 4_300_000,
        output: 456_400,
        cacheRead: 79_300_000,
      }),
    ];
    const { dailyCostStack, dailyCost } = aggregateByDate(rows);
    expect(dailyCostStack[0]?.total).toBeCloseTo(74.84, 2);
    // The non-stacked series always included cache reads; the stack now agrees
    // with it, which is what makes the chart agree with the Cost KPI.
    expect(dailyCostStack[0]?.total).toBeCloseTo(dailyCost[0]?.cost ?? 0, 2);
  });

  it("still reports a non-zero total when spend is entirely cache reads", () => {
    // `total` gates the chart's empty state, which blames an unmapped model
    // when it reads 0. A cache-read-only bucket used to trip that.
    const rows = [makeUsage("2026-05-11", { cacheRead: 20_000_000 })];
    const { dailyCostStack } = aggregateByDate(rows);
    expect(dailyCostStack[0]?.total).toBeCloseTo(10, 2);
  });
});

describe("aggregateByWeek", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  function makeUsage(
    date: string,
    input: number,
    output: number,
    cacheRead = 0,
    cacheWrite = 0,
  ): RuntimeUsage {
    return {
      runtime_id: "r",
      date,
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: input,
      output_tokens: output,
      cache_read_tokens: cacheRead,
      cache_write_tokens: cacheWrite,
    };
  }

  it("groups daily rows into Mon-anchored ISO weeks", () => {
    // 2026-05-24 is Sunday, so the calendar week containing "today" is
    // Mon=05-18..Sun=05-24. With weekCount=2 the window covers weeks
    // 2026-05-11 and 2026-05-18 — exactly the two weeks the rows fall in.
    vi.setSystemTime(new Date("2026-05-24T12:00:00Z"));
    // 2026-05-11 is Mon; 2026-05-17 is Sun (same week).
    // 2026-05-18 is Mon (next week).
    const rows = [
      makeUsage("2026-05-11", 1_000_000, 0),
      makeUsage("2026-05-17", 0, 1_000_000),
      makeUsage("2026-05-18", 2_000_000, 0),
    ];
    const { weeklyTokens } = aggregateByWeek(rows, "UTC", 2);
    expect(weeklyTokens).toHaveLength(2);
    expect(weeklyTokens[0]).toMatchObject({
      weekStart: "2026-05-11",
      weekEnd: "2026-05-17",
      input: 1_000_000,
      output: 1_000_000,
      partial: false,
      daysCovered: 7,
    });
    expect(weeklyTokens[1]).toMatchObject({
      weekStart: "2026-05-18",
      weekEnd: "2026-05-24",
      input: 2_000_000,
      partial: false,
      daysCovered: 7,
    });
  });

  it("flags the in-progress week as partial with days-elapsed count", () => {
    // 2026-05-20 is a Wednesday (Mon=05-18, Sun=05-24).
    vi.setSystemTime(new Date("2026-05-20T08:00:00Z"));
    const rows = [makeUsage("2026-05-18", 1_000_000, 0)];
    const { weeklyTokens } = aggregateByWeek(rows, "UTC", 1);
    expect(weeklyTokens[0]).toMatchObject({
      weekStart: "2026-05-18",
      weekEnd: "2026-05-24",
      partial: true,
      daysCovered: 3, // Mon, Tue, Wed
    });
  });

  it("sums costs per week using the model pricing table", () => {
    // 2026-05-17 sits in the calendar week of 2026-05-11..2026-05-17, so
    // weekCount=1 anchors the window on that same week.
    vi.setSystemTime(new Date("2026-05-17T12:00:00Z"));
    // 1M input × $3 + 1M output × $15 = $18 per row. Two rows in the same
    // week (Mon + Wed) → $36 weekly total.
    const rows = [
      makeUsage("2026-05-11", 1_000_000, 1_000_000),
      makeUsage("2026-05-13", 1_000_000, 1_000_000),
    ];
    const { weeklyCostStack } = aggregateByWeek(rows, "UTC", 1);
    expect(weeklyCostStack).toHaveLength(1);
    expect(weeklyCostStack[0]?.total).toBeCloseTo(36, 2);
  });

  it("bills cache reads in the weekly stack and its total (MUL-6334)", () => {
    vi.setSystemTime(new Date("2026-05-17T12:00:00Z"));
    // claude-sonnet-4-6: input $3/M, output $15/M, cacheRead $0.30/M,
    // cacheWrite $3.75/M. Row: $3 + $15 + $6 (20M cache reads) + $3.75 = $27.75.
    const rows = [
      makeUsage("2026-05-11", 1_000_000, 1_000_000, 20_000_000, 1_000_000),
    ];
    const { weeklyCostStack } = aggregateByWeek(rows, "UTC", 1);
    const week = weeklyCostStack[0];
    expect(week?.cacheRead).toBeCloseTo(6, 2);
    expect(week?.total).toBeCloseTo(27.75, 2);
    // Same invariant the daily stack holds: bucket total === sum of estimateCost.
    expect(week?.total).toBeCloseTo(
      rows.reduce((sum, r) => sum + estimateCost(r), 0),
      2,
    );
  });

  it("emits trailing calendar weeks pinned to today, dropping older populated weeks", () => {
    // Regression for MUL-2382 weekly window scoping:
    // before the fix, aggregateByWeek built buckets only for weeks that had
    // data and the caller did `.slice(-weekCount)`. With sparse data (an old
    // populated week far outside the selected window plus an empty stretch
    // closer to today), that slice would surface the OLD populated week
    // instead of the trailing in-window weeks. The chart should now show
    // exactly the trailing calendar weeks, with the empty in-range weeks
    // present as zero-valued buckets rather than disappearing.
    vi.setSystemTime(new Date("2026-05-19T12:00:00Z"));
    // 30-day window @ 2026-05-19 → 5 trailing weeks (Mon=04-20, 04-27,
    // 05-04, 05-11, 05-18). 2026-04-13 (Mon) is one week earlier — outside
    // the window. No data in any of the 5 in-range weeks.
    const rows = [makeUsage("2026-04-13", 1_000_000, 1_000_000)];
    const { weeklyTokens, weeklyCostStack } = aggregateByWeek(rows, "UTC", 5);

    expect(weeklyTokens.map((w) => w.weekStart)).toEqual([
      "2026-04-20",
      "2026-04-27",
      "2026-05-04",
      "2026-05-11",
      "2026-05-18",
    ]);
    // Every in-range week is empty — the old populated week was dropped.
    for (const w of weeklyTokens) {
      expect(w.input).toBe(0);
      expect(w.output).toBe(0);
      expect(w.cacheRead).toBe(0);
      expect(w.cacheWrite).toBe(0);
    }
    for (const w of weeklyCostStack) {
      expect(w.total).toBe(0);
    }
  });

  it("keeps in-window weeks empty when nearby data sits inside the window", () => {
    // Sparse-but-in-range case: only the oldest in-window week has data;
    // the remaining trailing weeks must render as empty buckets, not be
    // collapsed to a single populated bar.
    vi.setSystemTime(new Date("2026-05-19T12:00:00Z"));
    const rows = [makeUsage("2026-04-22", 1_000_000, 1_000_000)]; // week of 04-20
    const { weeklyTokens } = aggregateByWeek(rows, "UTC", 5);
    expect(weeklyTokens).toHaveLength(5);
    expect(weeklyTokens[0]).toMatchObject({
      weekStart: "2026-04-20",
      input: 1_000_000,
      output: 1_000_000,
    });
    for (const w of weeklyTokens.slice(1)) {
      expect(w.input).toBe(0);
      expect(w.output).toBe(0);
    }
  });
});

// computeCostInWindow drives the runtime-list cost cell and its ↑/↓ delta.
// The `tz` argument was inserted as the THIRD positional parameter (before
// `offsetDays`) in the timezone-architecture RFC — a positional-arg slip
// here is otherwise silent, so the window math, the end-exclusive boundary,
// the offset shift, and the tz-of-"today" all need explicit coverage.
describe("computeCostInWindow", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });
  afterEach(() => {
    vi.useRealTimers();
  });

  // claude-sonnet-4-6 is priced at $3 / 1M input tokens, so a row with
  // 1M input tokens contributes exactly $3.
  function priced(date: string, inputTokens: number): RuntimeUsage {
    return {
      runtime_id: "r",
      date,
      provider: "anthropic",
      model: "claude-sonnet-4-6",
      input_tokens: inputTokens,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_write_tokens: 0,
    };
  }

  it("sums cost over the trailing daysBack window, end-exclusive of today", () => {
    // 2026-05-19 23:00 UTC is already 2026-05-20 in Asia/Shanghai, so
    // "today" is 2026-05-20 and the 7-day window is [2026-05-13, 2026-05-20).
    vi.setSystemTime(new Date("2026-05-19T23:00:00Z"));
    const rows = [
      priced("2026-05-12", 1_000_000), // before window — excluded
      priced("2026-05-13", 1_000_000), // window start — included
      priced("2026-05-19", 1_000_000), // included
      priced("2026-05-20", 1_000_000), // today — excluded (end-exclusive)
    ];
    expect(computeCostInWindow(rows, 7, "Asia/Shanghai")).toBeCloseTo(6, 5);
  });

  it("offsetDays shifts the window back to the prior period", () => {
    // today = 2026-05-20; offsetDays=7, daysBack=7 → window [05-06, 05-13).
    vi.setSystemTime(new Date("2026-05-20T12:00:00Z"));
    const rows = [
      priced("2026-05-05", 1_000_000), // before prior window — excluded
      priced("2026-05-06", 1_000_000), // prior window start — included
      priced("2026-05-12", 1_000_000), // included
      priced("2026-05-13", 1_000_000), // in the current window, not prior — excluded
    ];
    expect(computeCostInWindow(rows, 7, "UTC", 7)).toBeCloseTo(6, 5);
  });

  it("reads 'today' in the supplied tz, not the host clock", () => {
    // Host clock is 2026-05-19 in UTC but already 2026-05-20 in Shanghai.
    // A row dated 2026-05-19 falls inside the 1-day window only when the
    // tz pushes "today" forward to 2026-05-20.
    vi.setSystemTime(new Date("2026-05-19T20:00:00Z"));
    const rows = [priced("2026-05-19", 1_000_000)];
    expect(computeCostInWindow(rows, 1, "UTC")).toBe(0); // today=05-19, window [05-18,05-19)
    expect(computeCostInWindow(rows, 1, "Asia/Shanghai")).toBeCloseTo(3, 5);
  });

  it("returns 0 for an unpriced model rather than NaN", () => {
    vi.setSystemTime(new Date("2026-05-20T12:00:00Z"));
    const rows: RuntimeUsage[] = [
      { ...priced("2026-05-19", 1_000_000), model: "totally-made-up-model" },
    ];
    expect(computeCostInWindow(rows, 7, "UTC")).toBe(0);
  });

  it("returns 0 for an empty row set", () => {
    vi.setSystemTime(new Date("2026-05-20T12:00:00Z"));
    expect(computeCostInWindow([], 7, "UTC")).toBe(0);
  });
});

describe("summarizeTaskUsage", () => {
  // claude-opus-5: 5 / 25 / 0.50 / 6.25 per million.
  const opus = {
    provider: "anthropic",
    model: "claude-opus-5",
    input_tokens: 96_000,
    output_tokens: 34_000,
    cache_read_tokens: 712_000,
    cache_write_tokens: 50_000,
  };
  // gpt-5.6-terra: 2 / 12 / 0.20 / 2.50 per million.
  const terra = {
    provider: "openai",
    model: "gpt-5.6-terra",
    input_tokens: 31_000,
    output_tokens: 12_000,
    cache_read_tokens: 158_000,
    cache_write_tokens: 11_000,
  };

  it("sums every token bucket into the headline figure", () => {
    const s = summarizeTaskUsage([opus]);
    expect(s?.tokens).toBe(96_000 + 34_000 + 712_000 + 50_000);
    expect(s?.input).toBe(96_000);
    expect(s?.cacheWrite).toBe(50_000);
    expect(s?.models).toEqual(["claude-opus-5"]);
  });

  it("prices each model slice at its own rate, not the combined total", () => {
    // Priced separately: 1.9985 (opus) + 0.2651 (terra).
    // Priced as one blob at either rate, the answer would be wrong.
    const s = summarizeTaskUsage([opus, terra]);
    expect(s?.cost).toBeCloseTo(1.9985 + 0.2651, 5);
    expect(s?.models).toEqual(["claude-opus-5", "gpt-5.6-terra"]);
  });

  it("prefers the provider's own cost over the rate table", () => {
    // 3e10 ticks = $3.00, well above what the rate table would charge, so a
    // rate-table result would be visibly different.
    const s = summarizeTaskUsage([{ ...opus, cost_usd_ticks: 30_000_000_000 }]);
    expect(s?.cost).toBeCloseTo(3, 5);
  });

  it("returns null for no usage rather than a zeroed summary", () => {
    // Both must be null: a run with no recorded usage was not free, and a
    // 0 here would render as "$0.00" and assert that it was.
    expect(summarizeTaskUsage(undefined)).toBeNull();
    expect(summarizeTaskUsage([])).toBeNull();
  });

  it("counts tokens for an unpriced model but leaves its cost at 0", () => {
    const s = summarizeTaskUsage([{ ...opus, model: "totally-made-up-model" }]);
    expect(s?.tokens).toBe(892_000);
    expect(s?.cost).toBe(0);
  });

  it("reports cache savings against full input pricing", () => {
    // 712K cache reads at opus: would have cost 5/M, actually cost 0.50/M.
    const s = summarizeTaskUsage([opus]);
    expect(s?.cacheSavings).toBeCloseTo((712_000 * (5 - 0.5)) / 1_000_000, 5);
  });
});

describe("summarizeTaskUsageAcross", () => {
  const slice = {
    model: "claude-opus-5",
    input_tokens: 1_000_000,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
  };

  it("skips runs with no usage instead of nulling the whole total", () => {
    const total = summarizeTaskUsageAcross([[slice], undefined, [], [slice]]);
    expect(total?.tokens).toBe(2_000_000);
    expect(total?.cost).toBeCloseTo(10, 5);
  });

  it("is null only when no run has any usage", () => {
    expect(summarizeTaskUsageAcross([undefined, [], undefined])).toBeNull();
    expect(summarizeTaskUsageAcross([])).toBeNull();
  });
});

describe("formatTokens", () => {
  it("uses a compact unit ladder for large token counts", () => {
    expect(formatTokens(999)).toBe("999");
    expect(formatTokens(1_000)).toBe("1K");
    expect(formatTokens(1_050)).toBe("1.1K");
    expect(formatTokens(1_000_000)).toBe("1M");
    expect(formatTokens(2_200_000_000)).toBe("2.2B");
    expect(formatTokens(29_513_100_000)).toBe("29.5B");
    expect(formatTokens(1_000_000_000_000)).toBe("1T");
  });

  it("promotes values that round across a unit boundary", () => {
    expect(formatTokens(999_949)).toBe("999.9K");
    expect(formatTokens(999_950)).toBe("1M");
    expect(formatTokens(999_999_999)).toBe("1B");
  });
});

describe("credits usage", () => {
  const qoder = {
    provider: "qoder_cloud",
    model: "",
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_write_tokens: 0,
    credits_micros: 1_250_000,
  };
  const label = (credits: string, provider: string) => `${credits} ${provider} credits`;

  it("sums credits across slices and leaves token cost at zero", () => {
    const s = summarizeTaskUsage([qoder, { ...qoder, credits_micros: 500_000 }]);
    expect(s?.credits).toEqual(new Map([["qoder_cloud", 1.75]]));
    expect(s?.cost).toBe(0);
    expect(s?.models).toEqual([]);
  });

  it("reports no credits when no slice was billed in credits", () => {
    const { credits_micros: _, ...tokensOnly } = qoder;
    expect(summarizeTaskUsage([tokensOnly])?.credits.size).toBe(0);
  });

  it("keeps different providers' credit units separate", () => {
    const s = summarizeTaskUsage([qoder, { ...qoder, provider: "other", credits_micros: 500_000 }]);
    expect(s?.credits).toEqual(new Map([["qoder_cloud", 1.25], ["other", 0.5]]));
    expect(formatSpend(s!, label)).toBe("1.25 qoder_cloud credits + 0.5 other credits");
  });

  it("shows credits alone, USD alone, or both", () => {
    expect(formatSpend({ cost: 0, credits: new Map([["qoder_cloud", 1.75]]) }, label)).toBe("1.75 qoder_cloud credits");
    expect(formatSpend({ cost: 1.5, credits: new Map() }, label)).toBe("$1.50");
    expect(formatSpend({ cost: 1.5, credits: new Map([["qoder_cloud", 2]]) }, label)).toBe("$1.50 + 2 qoder_cloud credits");
    expect(formatSpend({ cost: 0, credits: new Map([["qoder_cloud", 0]]) }, label)).toBe("0 qoder_cloud credits");
  });

  it("formats credits by magnitude", () => {
    expect(formatCredits(0.125)).toBe("0.13");
    expect(formatCredits(250.4)).toBe("250");
    expect(formatCredits(12_500)).toBe(formatTokens(12_500));
  });

  it("hides the token figure only for credits-only usage", () => {
    expect(hasTokenFigure({ tokens: 0, credits: new Map([["qoder_cloud", 1]]) })).toBe(false);
    expect(hasTokenFigure({ tokens: 10, credits: new Map([["qoder_cloud", 1]]) })).toBe(true);
    expect(hasTokenFigure({ tokens: 0, credits: new Map() })).toBe(true);
  });
});
