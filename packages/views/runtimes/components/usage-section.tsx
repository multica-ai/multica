"use client";

import { useMemo, useState } from "react";
import { BarChart3, ChevronRight, AlertCircle } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { cn } from "@multica/ui/lib/utils";
import {
  CompactNumberFlow,
  CurrencyNumberFlow,
} from "@multica/ui/components/ui/number-flow";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { RuntimeUsage, AgentRuntime } from "@multica/core/types";
import {
  runtimeUsageOptions,
  runtimeUsageByAgentOptions,
} from "@multica/core/runtimes/queries";
import { useCustomPricingStore } from "@multica/core/runtimes/custom-pricing-store";
import { usePricingSnapshot } from "@multica/core/runtimes/server-pricing";
import { useViewingTimezone } from "../../common/use-viewing-timezone";
import {
  cacheHitRatePercent,
  formatTokens,
  formatUsd,
  estimateCost,
  estimateCacheSavings,
  aggregateByDate,
  aggregateByWeek,
  aggregateCostByAgent,
  aggregateCostByModel,
  collectUnmappedModels,
  inspectCacheSavingsStatus,
  inspectRowsCostStatus,
  pctChange,
  sliceWindow,
  type CostByKey,
} from "../utils";
import { KpiCard } from "./shared";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  DailyCostChart,
  DailyTokensChart,
  WeeklyCostChart,
  WeeklyTokensChart,
  ActivityHeatmap,
} from "./charts";
import { CustomPricingDialog } from "./custom-pricing-dialog";
import { useT } from "../../i18n";
import { ObjectSectionEmpty } from "../../layout/object-page";
import {
  Segmented,
  TIME_RANGES,
  dimsForDays,
  type Dim,
  type TimeRange as DashboardTimeRange,
} from "../../dashboard/components/dashboard-shared";
import { DimSegmented } from "../../dashboard/components/dim-segmented";

// Single source of truth for the period selector. KPIs, the When-chart, the
// Cost-by tabs, and the CSV export all read from the same `days` value so
// the labels ("· 30D") and the data slice never disagree. Same ranges as the
// Analytics page except 1d, and except 365d: this page reads a fixed 180-day
// cache.
const PERIODS = TIME_RANGES.filter(
  (r): r is Exclude<(typeof TIME_RANGES)[number], { days: 1 | 365 }> =>
    r.days !== 1 && r.days !== 365,
);

type TimeRange = Exclude<DashboardTimeRange, 1 | 365>;

// Top-level orchestrator. Owns the time window, fetches a 180-day usage
// cache once, slices it into "current" / "prior" windows for delta math,
// and threads everything into the four visual blocks below.
//
// 180 days (vs the older 90) is sized for the Heatmap tab — it shows 26
// weeks (~6 months) so the long view actually looks long. The 7d/30d/90d
// period selector slices client-side; the prior-window delta on the Cost
// KPI also benefits from having extra history available.

export function UsageSection({ runtime }: { runtime: AgentRuntime }) {
  const { t, i18n } = useT("runtimes");
  const runtimeId = runtime.id;
  // Reports render in the viewer's timezone — the backend slices the UTC
  // hourly rollup on the same `tz` we pass here, so every frontend window
  // calculation shares one axis with the server.
  const tz = useViewingTimezone();
  const { data: usage = [], isLoading: loading } = useQuery(
    runtimeUsageOptions(runtimeId, 180, tz),
  );
  const [days, setDays] = useState<TimeRange>(30);
  // Observe server-resolved rates for the runtime's usage rows so the KPI
  // cards (which call estimateCost at render-time) re-evaluate when rates
  // resolve, retry, or change. The aggregate sub-components (WhenChart,
  // CostByBlock, ActivityHeatmap) each subscribe on their own and pass the
  // snapshot as a memo dep there.
  usePricingSnapshot(usage);

  if (loading) return <UsageSkeleton />;
  if (usage.length === 0) return <UsageEmpty />;

  // Slice the cached 180-day window into the user's selected sub-window AND
  // the immediately prior window of equal length. The KPI delta ("+18% vs
  // prev") then compares like-for-like ranges instead of "this period vs
  // all of history". Tz-aware so the cutoff lands on the same calendar
  // boundary the backend used when bucketing rows.
  const { filtered, prevFiltered } = sliceWindow(usage, days, tz);

  const totals = computeTotals(filtered);
  const prevTotals = computeTotals(prevFiltered);
  const costCompleteness = inspectRowsCostStatus(filtered);
  const prevCostCompleteness = inspectRowsCostStatus(prevFiltered);
  const cacheSavingsStatus = inspectCacheSavingsStatus(filtered);

  const tokensTotal =
    totals.input + totals.output + totals.cacheRead + totals.cacheWrite;
  const cacheHitRate = cacheHitRatePercent(
    totals.input,
    totals.cacheRead,
    totals.cacheWrite,
  );

  // Suppress the period-over-period delta unless both windows have complete
  // rates; comparing partial totals produces misleading percentage swings.
  const costDelta =
    costCompleteness.status === "complete" &&
    prevCostCompleteness.status === "complete"
      ? pctChange(totals.cost, prevTotals.cost)
      : null;
  const locales = i18n.resolvedLanguage ?? i18n.language;

  return (
    <div className="space-y-5">
      {/* The section's only filter: the KPIs, the When chart's window and
          the cost-by aggregations all follow it. The heatmap view ignores
          it (always 26 weeks) and says so in its caption. */}
      <div className="flex flex-wrap items-center justify-end gap-3">
        <span className="text-caption uppercase tracking-wider text-muted-foreground">
          {t(($) => $.usage.period_label)}
        </span>
        <Segmented
          label={t(($) => $.usage.period_label)}
          value={days}
          onChange={setDays}
          options={PERIODS.map((r) => ({ label: r.label, value: r.days }))}
        />
      </div>

      {/* Pricing bar. Sits above the KPI grid so a *partial* unmapping
          (some priced + some unpriced models in the same window) still has
          a visible entry point into the manual-pricing dialog — otherwise
          the chart would render normally and the unmapped tokens would silently
          contribute $0 to totals. Stays reachable once every model is priced
          if the user has saved overrides, so those rates remain editable. */}
      <CustomPricingBar usage={filtered} />

      {/* Stacks below `sm`, matching the Analytics tabs' KPI rows. Three
          fixed columns leave ~70px of content width inside `KpiCard`'s p-5 at
          a 390px viewport, and a `text-display` value ("960.1M", "$1,234.56")
          is far wider than that — it painted past the card's right edge
          instead of wrapping, because a number is one unbreakable token
          (#7836). `divide-y` carries the separator through the stacked
          orientation so the row still reads as one grouped card. */}
      <div className="grid grid-cols-1 divide-y rounded-lg border bg-card sm:grid-cols-3 sm:divide-x sm:divide-y-0">
        <KpiCard
          label={t(($) => $.usage.kpi_cost_label, { days })}
          value={
            costCompleteness.status === "unavailable" ? (
              <span>—</span>
            ) : costCompleteness.status === "partial" ? (
              <span className="inline-flex items-baseline">
                <span>≥</span>
                <CurrencyNumberFlow
                  value={totals.cost}
                  locales={locales}
                  aria-label={`≥${formatUsd(totals.cost)}`}
                />
              </span>
            ) : (
              <CurrencyNumberFlow
                value={totals.cost}
                locales={locales}
                aria-label={formatUsd(totals.cost)}
              />
            )
          }
          hint={
            costDelta == null ? undefined : (
              <span
                className={
                  costDelta > 0
                    ? "text-warning"
                    : costDelta < 0
                      ? "text-success"
                      : ""
                }
              >
                {t(($) => $.usage.kpi_cost_delta, {
                  sign: costDelta > 0 ? "+" : "",
                  pct: costDelta,
                })}
              </span>
            )
          }
        />
        <KpiCard
          label={t(($) => $.usage.kpi_cache_label, { days })}
          value={
            cacheSavingsStatus === "unavailable" ? (
              <span>—</span>
            ) : cacheSavingsStatus === "partial" ? (
              <span className="inline-flex items-baseline">
                <span>≥</span>
                <CurrencyNumberFlow
                  value={totals.cacheSavings}
                  locales={locales}
                  aria-label={`≥${formatUsd(totals.cacheSavings)}`}
                />
              </span>
            ) : (
              <CurrencyNumberFlow
                value={totals.cacheSavings}
                locales={locales}
                aria-label={formatUsd(totals.cacheSavings)}
              />
            )
          }
          accent={
            cacheSavingsStatus !== "unavailable" && totals.cacheSavings > 0
              ? "success"
              : "default"
          }
          hint={
            <span>
              {cacheHitRate == null
                ? "—"
                : t(($) => $.usage.kpi_cache_hint, {
                    pct: cacheHitRate,
                    reads: formatTokens(totals.cacheRead),
                  })}
            </span>
          }
        />
        <KpiCard
          label={t(($) => $.usage.kpi_tokens_label, { days })}
          value={
            <CompactNumberFlow
              value={tokensTotal}
              locales={locales}
              aria-label={formatTokens(tokensTotal)}
            />
          }
          hint={
            <span>
              {t(($) => $.usage.kpi_tokens_hint, {
                input: formatTokens(totals.input),
                output: formatTokens(totals.output),
              })}
            </span>
          }
        />
      </div>

      {/* Layer 2 — WHEN chart. */}
      <WhenChart usage={usage} filtered={filtered} days={days} tz={tz} />

      {/* Layer 3 — WHO/WHAT burned the spend. */}
      <CostByBlock runtimeId={runtimeId} days={days} usage={filtered} tz={tz} />

      {/* Layer 4 — Folded raw view. The Heatmap used to live here too; it
          was promoted into the WHEN chart's toggle, leaving only the
          breakdown table behind. */}
      <FoldedRow usage={filtered} />
    </div>
  );
}

// WhenChart — answers "WHEN was this runtime spending money?".
// Daily / Weekly is card-scoped and offers only the grains the period allows,
// so it never changes the period (MUL-5759). Heatmap is an independent view
// toggled inside this card; it ignores both, always showing 26 weeks.

type DailyMetric = "cost" | "tokens";

function WhenChart({
  usage,
  filtered,
  days,
  tz,
}: {
  usage: RuntimeUsage[];
  filtered: RuntimeUsage[];
  days: TimeRange;
  tz: string;
}) {
  const { t } = useT("runtimes");
  const { t: tUsage } = useT("usage");
  const allowedDims = dimsForDays(days);
  const [dim, setDim] = useState<Dim>("daily");
  // Derived, never written back: 7d and 180d each draw the one grain they
  // allow, and widening back to 30d / 90d restores the reader's choice.
  const effectiveDim: Dim = allowedDims.includes(dim) ? dim : allowedDims[0]!;
  const [showHeatmap, setShowHeatmap] = useState(false);
  // Daily and Weekly share a Cost-vs-Tokens metric toggle.
  const [chartMetric, setChartMetric] = useState<DailyMetric>("cost");
  // Memo dep — the aggregates below run `estimateCost`, which consults the
  // server pricing cache and local custom overrides. Without listing pricing
  // here the memos cache stale totals when query data hasn't changed.
  const pricing = usePricingSnapshot(usage);

  const { dailyCostStack, dailyTokens } = useMemo(() => {
    void pricing;
    return aggregateByDate(filtered);
  }, [filtered, pricing]);
  // Weekly aggregation builds exactly N trailing calendar weeks anchored at
  // today (in the runtime tz). Buckets are pre-zeroed inside aggregateByWeek
  // so weeks with no usage render as empty bars; rows outside the window are
  // dropped. This avoids the earlier bug where slicing on a sparse 180-day
  // aggregate surfaced old populated weeks instead of in-range empty ones.
  const weekCount = Math.max(1, Math.ceil(days / 7));
  const { weeklyTokens, weeklyCostStack } = useMemo(() => {
    void pricing;
    return aggregateByWeek(usage, tz, weekCount);
  }, [usage, tz, weekCount, pricing]);

  const metricToggleVisible = !showHeatmap;
  // Both metrics carry a cache-read segment now: the token stack always did,
  // and the cost stack gained one when it stopped dropping cache-read spend
  // from its total (MUL-6334).
  const legendIncludesCacheRead = !showHeatmap;

  return (
    <div className="rounded-lg border bg-card p-4">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <h4 className="text-body font-semibold">{t(($) => $.usage.when_title)}</h4>
          {/* Metric and grain toggles — the heatmap has neither, so both
              hide while it is on. */}
          {metricToggleVisible && (
            <>
              <Segmented
                label={tUsage(($) => $.daily.metric_label)}
                value={chartMetric}
                onChange={setChartMetric}
                options={
                  [
                    { label: t(($) => $.usage.daily_metric_cost), value: "cost" },
                    { label: t(($) => $.usage.daily_metric_tokens), value: "tokens" },
                  ] as const
                }
              />
              <DimSegmented
                allowedDims={allowedDims}
                value={effectiveDim}
                onChange={setDim}
              />
            </>
          )}
          {/* "On" puts the card into a fixed 26-week long-view that ignores
              the period selector. */}
          <button
            type="button"
            onClick={() => setShowHeatmap((v) => !v)}
            className={`rounded-md border px-2.5 py-1 text-caption font-medium transition-colors ${
              showHeatmap
                ? "border-foreground bg-foreground text-background"
                : "border-border text-muted-foreground hover:text-foreground"
            }`}
            aria-pressed={showHeatmap}
          >
            {t(($) => $.usage.when_tab_heatmap)}
          </button>
        </div>
        {!showHeatmap && (
          <ChartLegend includeCacheRead={legendIncludesCacheRead} />
        )}
      </div>

      {showHeatmap && (
        <p className="mb-2 text-center text-caption text-muted-foreground">
          {t(($) => $.usage.heatmap_caption)}
        </p>
      )}

      <div className="min-h-[260px]">
        {showHeatmap ? (
          <ActivityHeatmap usage={usage} tz={tz} />
        ) : effectiveDim === "daily" ? (
          <DailyTab
            metric={chartMetric}
            costData={dailyCostStack}
            tokensData={dailyTokens}
            usage={filtered}
          />
        ) : (
          <WeeklyTab
            metric={chartMetric}
            costData={weeklyCostStack}
            tokensData={weeklyTokens}
            usage={filtered}
          />
        )}
      </div>
    </div>
  );
}

function DailyTab({
  metric,
  costData,
  tokensData,
  usage,
}: {
  metric: DailyMetric;
  costData: Parameters<typeof DailyCostChart>[0]["data"];
  tokensData: Parameters<typeof DailyTokensChart>[0]["data"];
  usage: RuntimeUsage[];
}) {
  if (metric === "tokens") {
    // Token chart fires its own empty state: if no tokens were recorded the
    // chart is genuinely empty (independent of pricing — unmapped models
    // still contribute raw token counts).
    const totalTokens = tokensData.reduce(
      (s, d) => s + d.input + d.output + d.cacheRead + d.cacheWrite,
      0,
    );
    if (totalTokens === 0) return <EmptyChartState usage={usage} />;
    return <DailyTokensChart data={tokensData} />;
  }
  const totalCost = costData.reduce((s, d) => s + d.total, 0);
  if (totalCost === 0) return <EmptyChartState usage={usage} />;
  return <DailyCostChart data={costData} />;
}

function WeeklyTab({
  metric,
  costData,
  tokensData,
  usage,
}: {
  metric: DailyMetric;
  costData: Parameters<typeof WeeklyCostChart>[0]["data"];
  tokensData: Parameters<typeof WeeklyTokensChart>[0]["data"];
  usage: RuntimeUsage[];
}) {
  if (metric === "tokens") {
    const totalTokens = tokensData.reduce(
      (s, d) => s + d.input + d.output + d.cacheRead + d.cacheWrite,
      0,
    );
    if (totalTokens === 0) return <EmptyChartState usage={usage} />;
    return <WeeklyTokensChart data={tokensData} />;
  }
  const totalCost = costData.reduce((s, d) => s + d.total, 0);
  if (totalCost === 0) return <EmptyChartState usage={usage} />;
  return <WeeklyCostChart data={costData} />;
}

// EmptyChartState — drop-in replacement for "the chart would render empty".
// Three cases worth distinguishing:
//   1. No tokens at all → "no usage" (genuinely nothing happened).
//   2. Tokens present while server rates are loading or unavailable → "—".
//   3. Tokens present and server confirmed no rate → list the unmapped models.

function EmptyChartState({ usage }: { usage: RuntimeUsage[] }) {
  const { t } = useT("runtimes");
  const hasTokens = usage.some(
    (u) =>
      u.input_tokens + u.output_tokens + u.cache_read_tokens + u.cache_write_tokens >
      0,
  );
  const costCompleteness = inspectRowsCostStatus(usage);
  const unmapped = collectUnmappedModels(usage);

  return (
    <div className="flex aspect-[3/1] flex-col items-center justify-center gap-2 rounded-md border border-dashed bg-muted/20 p-6 text-center">
      <BarChart3 className="h-5 w-5 text-faint-foreground" />
      {!hasTokens ? (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.usage.empty_no_usage)}
        </p>
      ) : costCompleteness.hasPendingOrFailed ? (
        <p className="text-caption text-muted-foreground">—</p>
      ) : unmapped.length > 0 ? (
        // CTA lives in the page-level UnmappedPricingNotice above. Keep the
        // chart-area copy descriptive only so the two surfaces don't bicker.
        <>
          <p className="text-caption text-muted-foreground">
            {t(($) => $.usage.empty_pricing_missing)}
          </p>
          <p className="font-mono text-micro text-foreground">
            {unmapped.join(", ")}
          </p>
          <p className="text-micro text-muted-foreground">
            {t(($) => $.usage.empty_pricing_hint)}
          </p>
        </>
      ) : (
        <p className="text-caption text-muted-foreground">
          {t(($) => $.usage.empty_zero_cost)}
        </p>
      )}
    </div>
  );
}

// CustomPricingBar — the only entry point into the custom-pricing dialog,
// rendered above the KPI grid. Two states:
//
//   1. The window contains unpriced models → warning banner. Covers the
//      partial-unmapping case where the chart still renders (so
//      EmptyChartState never fires) but some tokens silently contribute $0.
//   2. Everything resolves, but the user has saved overrides → a quiet row
//      that still offers the dialog. Gating the whole bar on "something is
//      unmapped" used to hide it the moment the last override was saved:
//      the override made the model resolve, the banner disappeared, and the
//      saved rates could no longer be corrected or removed from the UI.
//
// Hidden entirely when nothing is unmapped and nothing is overridden.

function CustomPricingBar({ usage }: { usage: RuntimeUsage[] }) {
  const { t } = useT("runtimes");
  const [dialogOpen, setDialogOpen] = useState(false);
  // Observe server pricing resolutions as well as custom overrides so the
  // bar appears only after the server confirms a model has no rate.
  usePricingSnapshot(usage);
  // Boolean (not the object) so the selector stays referentially stable.
  const hasOverrides = useCustomPricingStore(
    (s) => Object.keys(s.pricings).length > 0,
  );
  const unmapped = collectUnmappedModels(usage);
  if (unmapped.length === 0 && !hasOverrides) return null;

  const hasGap = unmapped.length > 0;
  return (
    <div
      role={hasGap ? "alert" : undefined}
      className={cn(
        "flex flex-wrap items-center gap-3 rounded-lg border px-3 py-2 text-caption",
        hasGap ? "border-warning/30 bg-warning/10" : "bg-muted/20",
      )}
    >
      {hasGap ? (
        <>
          <AlertCircle className="h-4 w-4 shrink-0 text-warning" />
          <div className="min-w-0 flex-1 space-y-0.5">
            <p className="text-foreground">
              {t(($) => $.usage.unmapped_notice, { count: unmapped.length })}
            </p>
            <p className="truncate font-mono text-micro text-muted-foreground">
              {unmapped.join(", ")}
            </p>
          </div>
        </>
      ) : (
        <p className="min-w-0 flex-1 text-muted-foreground">
          {t(($) => $.usage.custom_pricing.active_notice)}
        </p>
      )}
      <Button
        type="button"
        variant="outline"
        size="sm"
        onClick={() => setDialogOpen(true)}
      >
        {hasGap
          ? t(($) => $.usage.custom_pricing.open_button)
          : t(($) => $.usage.custom_pricing.edit_button)}
      </Button>
      <CustomPricingDialog
        open={dialogOpen}
        onOpenChange={setDialogOpen}
        unmappedModels={unmapped}
      />
    </div>
  );
}

// Chart legend — one coloured dot + label per stack segment, rendered in
// WhenChart's header so the chart body keeps its full vertical real estate.

function ChartLegend({ includeCacheRead = false }: { includeCacheRead?: boolean }) {
  const { t } = useT("runtimes");
  // The cache-read pip sits between output and cache-write, matching the
  // segment order both the token and the cost stacks draw. Only the heatmap,
  // which has no stack at all, leaves it out.
  const items = [
    { label: t(($) => $.usage.legend_input), color: "var(--color-chart-1)" },
    { label: t(($) => $.usage.legend_output), color: "var(--color-chart-2)" },
    ...(includeCacheRead
      ? [{ label: t(($) => $.usage.legend_cache_read), color: "var(--color-chart-4)" }]
      : []),
    { label: t(($) => $.usage.legend_cache_write), color: "var(--color-chart-3)" },
  ];
  return (
    <div className="flex items-center gap-3 text-caption text-muted-foreground">
      {items.map((it) => (
        <span key={it.label} className="inline-flex items-center gap-1.5">
          <span
            className="h-2 w-2 rounded-sm"
            style={{ background: it.color }}
          />
          {it.label}
        </span>
      ))}
    </div>
  );
}

// Cost-by block: two-tab attribution view (by agent / by model).

function CostByBlock({
  runtimeId,
  days,
  usage,
  tz,
}: {
  runtimeId: string;
  days: number;
  usage: RuntimeUsage[];
  tz: string;
}) {
  const { t } = useT("runtimes");
  const [tab, setTab] = useState<"agent" | "model">("agent");
  // by-agent is server-side aggregation (fetched lazily on tab activation).
  // by-model derives from the daily cache the parent already has — free.
  const { data: byAgentRows = [] } = useQuery({
    ...runtimeUsageByAgentOptions(runtimeId, days, tz),
    enabled: tab === "agent",
  });

  // Memo dep — same reason as WhenChart: aggregateCostBy{Agent,Model} call
  // estimateCost, which consults the server pricing cache and override store.
  const pricingSubjects = useMemo(
    () => [...usage, ...byAgentRows],
    [usage, byAgentRows],
  );
  const pricing = usePricingSnapshot(pricingSubjects, {
    includeBareModels: true,
  });

  const wsId = useWorkspaceId();
  const { data: agents = [] } = useQuery(agentListOptions(wsId));

  const byAgent = useMemo(() => {
    void pricing;
    return aggregateCostByAgent(byAgentRows);
  }, [byAgentRows, pricing]);
  const byModel = useMemo(() => {
    void pricing;
    return aggregateCostByModel(usage);
  }, [usage, pricing]);

  const caption =
    tab === "agent"
      ? t(($) => $.usage.cost_by_caption_agent, { count: byAgent.length })
      : t(($) => $.usage.cost_by_caption_model, { count: byModel.length });

  return (
    <div>
      <div className="flex flex-wrap items-center justify-between gap-3 border-b pb-3">
        <div className="flex items-center gap-3">
          <h4 className="text-body font-semibold">
            {tab === "agent"
              ? t(($) => $.usage.cost_by_title_agent)
              : t(($) => $.usage.cost_by_title_model)}
          </h4>
          <Segmented
            label={t(($) => $.usage.cost_by_label)}
            value={tab}
            onChange={setTab}
            options={
              [
                { label: t(($) => $.usage.cost_by_tab_agent), value: "agent" },
                { label: t(($) => $.usage.cost_by_tab_model), value: "model" },
              ] as const
            }
          />
        </div>
        <span className="text-caption text-muted-foreground">{caption}</span>
      </div>
      <div className="pt-4">
        {tab === "agent" && (
          <CostByList
            rows={byAgent}
            renderKey={(key) => {
              const agent = agents.find((a) => a.id === key);
              return (
                <div className="flex min-w-0 items-center gap-2">
                  <ActorAvatar actorType="agent" actorId={key} size="md" enableHoverCard />
                  <span className="cursor-pointer truncate text-body font-medium">
                    {agent?.name ?? key}
                  </span>
                </div>
              );
            }}
          />
        )}
        {tab === "model" && (
          <CostByList
            rows={byModel}
            renderKey={(key) => (
              <span className="block truncate font-mono text-caption text-foreground">
                {key}
              </span>
            )}
          />
        )}
      </div>
    </div>
  );
}

// Generic horizontal-bar list shared by both Cost-by tabs. Each row scales
// its bar relative to the heaviest row in the set, so the visual ranking
// is always 0..max and the biggest spender visually fills the column.
function CostByList({
  rows,
  renderKey,
  emptyHint,
}: {
  rows: CostByKey[];
  renderKey: (key: string) => React.ReactNode;
  emptyHint?: string;
}) {
  const { t } = useT("runtimes");
  if (rows.length === 0) {
    return (
      <p className="py-4 text-center text-caption text-muted-foreground">
        {emptyHint ?? t(($) => $.usage.empty_no_usage)}
      </p>
    );
  }
  const maxCost = rows.reduce(
    (m, r) => (r.costStatus === "unavailable" ? m : Math.max(m, r.cost)),
    0,
  );
  return (
    <div className="space-y-2">
      {rows.map((row) => {
        const pct =
          row.costStatus === "unavailable" || maxCost <= 0
            ? 0
            : (row.cost / maxCost) * 100;
        const costLabel =
          row.costStatus === "unavailable"
            ? "—"
            : `${row.costStatus === "partial" ? "≥" : ""}$${row.cost.toFixed(2)}`;
        return (
          <div
            key={row.key}
            className="grid grid-cols-[minmax(0,1fr)_minmax(0,2fr)_5rem_5rem] items-center gap-3 py-1"
          >
            <div className="min-w-0">{renderKey(row.key)}</div>
            <div className="relative h-2 overflow-hidden rounded-full bg-muted">
              <div
                className="h-full rounded-full bg-chart-1 transition-[width] duration-200 ease-ui-out motion-reduce:transition-none"
                style={{ width: `${pct}%` }}
              />
            </div>
            <div className="text-right text-caption tabular-nums text-muted-foreground">
              {formatTokens(row.tokens)}
            </div>
            <div className="text-right text-body font-medium tabular-nums">
              {costLabel}
            </div>
          </div>
        );
      })}
    </div>
  );
}

// Folded row — single chevron-toggle link revealing the raw breakdown
// table. The Activity heatmap used to live here too; it was promoted to a
// WhenChart toggle, leaving only the breakdown table behind.

function FoldedRow({ usage }: { usage: RuntimeUsage[] }) {
  const { t } = useT("runtimes");
  const [open, setOpen] = useState(false);
  return (
    <Collapsible open={open} onOpenChange={setOpen} className="border-t pt-3">
      <CollapsibleTrigger className="inline-flex cursor-pointer items-center gap-1 rounded-xs text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <ChevronRight
          className={cn(
            "h-3 w-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
            open && "rotate-90",
          )}
          aria-hidden="true"
        />
        {t(($) => $.usage.daily_breakdown_toggle)}
      </CollapsibleTrigger>
      <CollapsibleContent>
        <div className="mt-3 rounded-md border p-4">
          <DailyBreakdownTable usage={usage} />
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

function DailyBreakdownTable({ usage }: { usage: RuntimeUsage[] }) {
  const { t } = useT("runtimes");
  const byDate = new Map<string, RuntimeUsage[]>();
  for (const u of usage) {
    const existing = byDate.get(u.date) ?? [];
    existing.push(u);
    byDate.set(u.date, existing);
  }
  return (
    <div className="rounded-lg border">
      <div className="grid grid-cols-[100px_1fr_80px_80px_80px_80px] gap-2 border-b px-3 py-2 text-caption font-medium text-muted-foreground">
        <div>{t(($) => $.usage.table_date)}</div>
        <div>{t(($) => $.usage.table_model)}</div>
        <div className="text-right">{t(($) => $.usage.table_input)}</div>
        <div className="text-right">{t(($) => $.usage.table_output)}</div>
        <div className="text-right">{t(($) => $.usage.table_cache_r)}</div>
        <div className="text-right">{t(($) => $.usage.table_cache_w)}</div>
      </div>
      <div className="max-h-64 overflow-y-auto divide-y">
        {[...byDate.entries()].map(([date, rows]) =>
          rows.map((row, i) => (
            <div
              key={`${date}-${row.model}-${i}`}
              className="grid grid-cols-[100px_1fr_80px_80px_80px_80px] gap-2 px-3 py-1.5 text-caption"
            >
              <div className="text-muted-foreground">{date}</div>
              <div className="truncate font-mono">{row.model}</div>
              <div className="text-right tabular-nums">
                {formatTokens(row.input_tokens)}
              </div>
              <div className="text-right tabular-nums">
                {formatTokens(row.output_tokens)}
              </div>
              <div className="text-right tabular-nums">
                {formatTokens(row.cache_read_tokens)}
              </div>
              <div className="text-right tabular-nums">
                {formatTokens(row.cache_write_tokens)}
              </div>
            </div>
          )),
        )}
      </div>
    </div>
  );
}

// Loading + empty states

function UsageSkeleton() {
  return (
    <div className="space-y-5">
      <Skeleton className="h-28 rounded-lg" />
      <Skeleton className="h-56 rounded-lg" />
      <Skeleton className="h-32" />
    </div>
  );
}

function UsageEmpty() {
  const { t } = useT("runtimes");
  return (
    <ObjectSectionEmpty icon={BarChart3} description={t(($) => $.usage.no_data)} />
  );
}

// Helpers

interface UsageTotals {
  input: number;
  output: number;
  cacheRead: number;
  cacheWrite: number;
  cost: number;
  cacheSavings: number;
}

function computeTotals(rows: RuntimeUsage[]): UsageTotals {
  return rows.reduce<UsageTotals>(
    (acc, u) => ({
      input: acc.input + u.input_tokens,
      output: acc.output + u.output_tokens,
      cacheRead: acc.cacheRead + u.cache_read_tokens,
      cacheWrite: acc.cacheWrite + u.cache_write_tokens,
      cost: acc.cost + estimateCost(u),
      cacheSavings: acc.cacheSavings + estimateCacheSavings(u),
    }),
    { input: 0, output: 0, cacheRead: 0, cacheWrite: 0, cost: 0, cacheSavings: 0 },
  );
}
