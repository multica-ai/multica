"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Gauge } from "@multica/ui/icons";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  deriveRuntimeHealth,
  runtimeListOptions,
  workspaceRuntimeRateLimitsOptions,
} from "@multica/core/runtimes";
import {
  describeRateLimitWindow,
  tightestRateLimitWindow,
  type RateLimitTone,
  type RateLimitWindowView,
} from "@multica/core/runtimes/rate-limits";
import type { AgentRuntime, RuntimeRateLimits } from "@multica/core/types";
import { useT, useTimeAgo } from "../../i18n";
import { BOTTOM_BAR_ITEM_CLASS } from "../../layout/bottom-bar-styles";
import { useNavigation } from "../../navigation";
import { ProviderLogo } from "./provider-logo";
import {
  TEXT_TONE,
  useMinuteTick,
  useRateLimitText,
} from "./rate-limit-section";
import { runtimeMachineId, splitRuntimeName } from "./runtime-machines";

type QuotaTab = "my_online" | "others";

export interface RuntimeQuotaEntry {
  runtime: AgentRuntime;
  rateLimits: RuntimeRateLimits;
  views: RateLimitWindowView[];
  tightest: RateLimitWindowView | undefined;
  online: boolean;
  isMine: boolean;
  label: string;
  machine: string | null;
}

export interface PartitionedRuntimeQuotas {
  myOnline: RuntimeQuotaEntry[];
  myOffline: RuntimeQuotaEntry[];
  shared: RuntimeQuotaEntry[];
}

const POPOVER_BAR_FILL: Record<RateLimitTone, string> = {
  normal: "bg-foreground/55",
  warning: "bg-warning",
  critical: "bg-destructive",
};

function urgencyScore(view: RateLimitWindowView | undefined): number {
  if (!view || view.hasReset) return -1;
  if (view.limited) return 1000;
  return view.used ?? -1;
}

function formatEntryNames(runtime: AgentRuntime): { label: string; machine: string | null } {
  const { base, hostname } = splitRuntimeName(runtime.name);
  const custom = runtime.custom_name?.trim();
  const label = custom && custom !== hostname ? custom : base;
  const machine =
    hostname ??
    runtime.device_info?.split(" · ")[0]?.trim() ??
    null;
  return {
    label,
    machine: machine && machine !== label ? machine : null,
  };
}

function shortProviderLabel(runtime: AgentRuntime): string {
  switch (runtime.provider) {
    case "claude":
      return "Claude";
    case "codex":
      return "Codex";
    case "antigravity":
      return "Antigravity";
    case "copilot":
      return "Copilot";
    case "kimi":
      return "Kimi";
    case "grok":
      return "Grok";
    default:
      return splitRuntimeName(runtime.name).base;
  }
}

export function partitionRuntimeQuotas(
  runtimes: readonly AgentRuntime[],
  rateLimitsByRuntimeId: Readonly<Record<string, RuntimeRateLimits>>,
  currentUserId: string | null,
  now: number,
): PartitionedRuntimeQuotas {
  const myOnline: RuntimeQuotaEntry[] = [];
  const myOffline: RuntimeQuotaEntry[] = [];
  const shared: RuntimeQuotaEntry[] = [];

  for (const runtime of runtimes) {
    const rateLimits = rateLimitsByRuntimeId[runtime.id];
    if (!rateLimits) continue;
    const views = rateLimits.windows.map((w) =>
      describeRateLimitWindow(w, rateLimits.observed_at, now),
    );
    if (views.length === 0 && !rateLimits.credits) continue;
    const tightest = tightestRateLimitWindow(views);
    const online = deriveRuntimeHealth(runtime, now) === "online";
    const isMine = !!currentUserId && runtime.owner_id === currentUserId;
    const { label, machine } = formatEntryNames(runtime);
    const entry: RuntimeQuotaEntry = {
      runtime,
      rateLimits,
      views,
      tightest,
      online,
      isMine,
      label,
      machine,
    };
    if (isMine && online) myOnline.push(entry);
    else if (isMine) myOffline.push(entry);
    else shared.push(entry);
  }

  const byUrgency = (a: RuntimeQuotaEntry, b: RuntimeQuotaEntry) => {
    const delta = urgencyScore(b.tightest) - urgencyScore(a.tightest);
    if (delta !== 0) return delta;
    return a.label.localeCompare(b.label);
  };
  myOnline.sort(byUrgency);
  myOffline.sort(byUrgency);
  shared.sort(byUrgency);

  return { myOnline, myOffline, shared };
}

function PopoverWindowMeter({
  view,
  muted,
}: {
  view: RateLimitWindowView;
  muted?: boolean;
}) {
  const text = useRateLimitText();
  const label = text.windowLabel(view.window);
  const usageShort = text.usageShort(view);
  const reset = view.hasReset ? null : text.reset(view);
  const verdict = !muted ? text.verdict(view) : null;
  const showVerdict = verdict && (view.limited || view.aheadOfPace !== undefined);
  const remaining = view.hasReset ? 100 : view.limited ? 0 : (view.remaining ?? 0);

  return (
    <div className="space-y-1">
      <div className="flex items-baseline justify-between gap-2 text-caption">
        <span className={cn("truncate", muted ? "text-muted-foreground" : "text-foreground/85")}>
          {label}
        </span>
        <div className="flex shrink-0 items-baseline gap-1.5 tabular-nums">
          <span
            className={cn(
              "font-medium",
              view.hasReset || muted
                ? "text-muted-foreground"
                : TEXT_TONE[view.tone] || "text-foreground",
            )}
          >
            {usageShort ?? "—"}
          </span>
          {reset && <span className="text-micro text-muted-foreground">{reset}</span>}
        </div>
      </div>

      <div
        role="meter"
        aria-label={label}
        aria-valuemin={0}
        aria-valuemax={100}
        aria-valuenow={Math.round(Math.min(Math.max(remaining, 0), 100))}
        className="relative h-1 w-full rounded-full bg-foreground/10"
      >
        <div
          className={cn(
            "absolute inset-y-0 left-0 rounded-full transition-[width,background-color] duration-200 ease-ui-out motion-reduce:transition-none",
            view.hasReset
              ? "bg-muted-foreground/25"
              : muted
                ? "bg-muted-foreground/35"
                : POPOVER_BAR_FILL[view.tone],
          )}
          style={{ width: `${Math.min(Math.max(remaining, 0), 100)}%` }}
        />
        {view.remainingTimePercent !== undefined && !view.limited && !view.hasReset && !muted && (
          <div
            aria-hidden="true"
            className="absolute -inset-y-0.5 w-0.5 -translate-x-1/2 rounded-full bg-foreground/35"
            style={{ left: `${view.remainingTimePercent}%` }}
          />
        )}
      </div>

      {showVerdict && (
        <p className={cn("truncate text-micro", TEXT_TONE[verdict.tone] || "text-muted-foreground")}>
          {verdict.text}
        </p>
      )}
    </div>
  );
}

function PopoverRuntimeCard({
  entry,
  muted,
  onOpen,
}: {
  entry: RuntimeQuotaEntry;
  muted?: boolean;
  onOpen: (runtime: AgentRuntime) => void;
}) {
  const text = useRateLimitText();
  const timeAgo = useTimeAgo();
  const credits = entry.rateLimits.credits;

  return (
    <div className="space-y-2 px-3.5 py-2.5">
      <button
        type="button"
        onClick={() => onOpen(entry.runtime)}
        className="group flex w-full cursor-pointer items-center justify-between gap-2 text-left outline-none focus-visible:underline"
      >
        <div className="flex min-w-0 items-center gap-2">
          <ProviderLogo
            provider={entry.runtime.provider}
            className={cn("size-3.5 shrink-0", muted && "opacity-55 saturate-50")}
          />
          <span
            className={cn(
              "truncate text-label font-medium group-hover:underline",
              muted ? "text-muted-foreground" : "text-foreground",
            )}
          >
            {entry.label}
          </span>
          {entry.machine && (
            <span className="truncate text-caption text-muted-foreground">
              · {entry.machine}
            </span>
          )}
        </div>
        <div className="flex shrink-0 items-center gap-1 text-micro text-muted-foreground tabular-nums">
          <span>{timeAgo(entry.rateLimits.observed_at)}</span>
          <ChevronRight
            aria-hidden="true"
            className="size-3 opacity-0 transition-opacity group-hover:opacity-100"
          />
        </div>
      </button>

      <div className="space-y-2 pl-[22px]">
        {entry.views.map((view, idx) => (
          <PopoverWindowMeter
            key={`${view.window.kind}-${view.window.label ?? idx}`}
            view={view}
            muted={muted}
          />
        ))}
        {credits && (
          <div className="flex items-center justify-between text-caption text-muted-foreground">
            <span>{text.t(($) => $.rate_limits.credits)}</span>
            <span className="tabular-nums text-foreground/85">
              {credits.unlimited
                ? text.t(($) => $.rate_limits.credits_unlimited)
                : credits.has_credits && credits.balance
                  ? text.creditBalance(credits.balance)
                  : text.t(($) => $.rate_limits.credits_none)}
            </span>
          </div>
        )}
      </div>
    </div>
  );
}

/**
 * Quiet bottom-bar runtime remaining-quota entry (MUL-11464).
 * Stays monochrome ("Quota") at rest so it never competes with the workspace;
 * gently surfaces a dot + short remaining % only when one of the viewer's own
 * online runtimes crosses warning/critical. Clicking opens a compact two-tab
 * popover ("My online" by default, "Others" for offline and shared runtimes).
 */
export function RuntimeQuotaStatus({ wsId }: { wsId: string }) {
  const { t } = useT("runtimes");
  const wsPaths = useWorkspacePaths();
  const { push } = useNavigation();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const now = useMinuteTick();
  const [open, setOpen] = useState(false);
  const [selectedTab, setSelectedTab] = useState<QuotaTab | null>(null);

  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));
  const { data: rateLimitsResp } = useQuery(workspaceRuntimeRateLimitsOptions(wsId));

  const partitioned = useMemo(
    () =>
      partitionRuntimeQuotas(
        runtimes,
        rateLimitsResp?.rate_limits ?? {},
        userId,
        now,
      ),
    [runtimes, rateLimitsResp, userId, now],
  );

  const othersCount = partitioned.myOffline.length + partitioned.shared.length;
  const totalCount = partitioned.myOnline.length + othersCount;
  if (totalCount === 0) return null;

  const activeTab: QuotaTab =
    selectedTab === "others" && othersCount > 0
      ? "others"
      : selectedTab === "my_online"
        ? "my_online"
        : partitioned.myOnline.length > 0
          ? "my_online"
          : "others";

  // Bottom bar surfaces alerts ONLY for the user's own online runtimes so
  // offline or teammate-shared runtimes never create peripheral noise.
  const topMine = partitioned.myOnline[0];
  const topWindow = topMine?.tightest;
  const alertTone: RateLimitTone =
    topWindow && !topWindow.hasReset ? topWindow.tone : "normal";

  const openRuntime = (runtime: AgentRuntime) => {
    setOpen(false);
    push(wsPaths.runtimeSettings(runtimeMachineId(runtime), runtime.id));
  };

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        setOpen(next);
        if (!next) setSelectedTab(null);
      }}
    >
      <PopoverTrigger
        data-slot="runtime-quota-trigger"
        aria-label={t(($) => $.rate_limits.bar_aria)}
        className={BOTTOM_BAR_ITEM_CLASS}
      >
        {alertTone === "normal" || !topMine || !topWindow ? (
          <>
            <Gauge aria-hidden="true" />
            <span>{t(($) => $.rate_limits.bar_trigger)}</span>
          </>
        ) : (
          <>
            <span
              aria-hidden="true"
              className={cn(
                "size-1.5 shrink-0 rounded-full",
                alertTone === "critical" ? "bg-destructive" : "bg-warning",
              )}
            />
            <span className={cn("font-medium tabular-nums", TEXT_TONE[alertTone])}>
              {topWindow.limited || topWindow.remaining === undefined
                ? t(($) => $.rate_limits.bar_provider_limited, {
                    provider: shortProviderLabel(topMine.runtime),
                  })
                : t(($) => $.rate_limits.bar_provider_remaining, {
                    provider: shortProviderLabel(topMine.runtime),
                    pct: Math.round(topWindow.remaining),
                  })}
            </span>
          </>
        )}
      </PopoverTrigger>

      <PopoverContent
        side="top"
        align="start"
        sideOffset={8}
        className="w-[348px] gap-0 overflow-hidden p-0"
        data-slot="runtime-quota-popover"
      >
        <div className="flex items-center justify-between border-b border-border/70 px-3 pt-2 pb-1.5">
          <div role="tablist" className="flex items-center gap-1">
            <button
              type="button"
              role="tab"
              aria-selected={activeTab === "my_online"}
              onClick={() => setSelectedTab("my_online")}
              className={cn(
                "inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2 py-1 text-caption transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
                activeTab === "my_online"
                  ? "bg-surface-selected font-medium text-foreground"
                  : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
              )}
            >
              <span>{t(($) => $.rate_limits.tab_my_online)}</span>
              <span className="text-micro text-muted-foreground tabular-nums">
                {partitioned.myOnline.length}
              </span>
            </button>

            {othersCount > 0 && (
              <button
                type="button"
                role="tab"
                aria-selected={activeTab === "others"}
                onClick={() => setSelectedTab("others")}
                className={cn(
                  "inline-flex cursor-pointer items-center gap-1.5 rounded-md px-2 py-1 text-caption transition-colors outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  activeTab === "others"
                    ? "bg-surface-selected font-medium text-foreground"
                    : "text-muted-foreground hover:bg-surface-hover hover:text-foreground",
                )}
              >
                <span>{t(($) => $.rate_limits.tab_others)}</span>
                <span className="text-micro text-muted-foreground tabular-nums">
                  {othersCount}
                </span>
              </button>
            )}
          </div>
        </div>

        <div className="max-h-[400px] overflow-y-auto">
          {activeTab === "my_online" ? (
            partitioned.myOnline.length > 0 ? (
              <div className="divide-y divide-border/50">
                {partitioned.myOnline.map((entry) => (
                  <PopoverRuntimeCard
                    key={entry.runtime.id}
                    entry={entry}
                    onOpen={openRuntime}
                  />
                ))}
              </div>
            ) : (
              <div className="px-4 py-8 text-center text-caption text-muted-foreground">
                {t(($) => $.rate_limits.empty_my_online)}
              </div>
            )
          ) : (
            <div>
              {partitioned.myOffline.length > 0 && (
                <div>
                  <div className="bg-surface/40 px-3.5 py-1.5 text-micro font-medium text-muted-foreground">
                    {t(($) => $.rate_limits.group_my_offline)}
                  </div>
                  <div className="divide-y divide-border/50">
                    {partitioned.myOffline.map((entry) => (
                      <PopoverRuntimeCard
                        key={entry.runtime.id}
                        entry={entry}
                        muted
                        onOpen={openRuntime}
                      />
                    ))}
                  </div>
                </div>
              )}
              {partitioned.shared.length > 0 && (
                <div className={cn(partitioned.myOffline.length > 0 && "border-t border-border/60")}>
                  <div className="bg-surface/40 px-3.5 py-1.5 text-micro font-medium text-muted-foreground">
                    {t(($) => $.rate_limits.group_shared)}
                  </div>
                  <div className="divide-y divide-border/50">
                    {partitioned.shared.map((entry) => (
                      <PopoverRuntimeCard
                        key={entry.runtime.id}
                        entry={entry}
                        onOpen={openRuntime}
                      />
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>

        <div className="flex items-center justify-end border-t border-border/60 bg-surface/35 px-3.5 py-2">
          <button
            type="button"
            onClick={() => {
              setOpen(false);
              push(wsPaths.runtimes());
            }}
            className="inline-flex cursor-pointer items-center gap-1 text-caption text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:underline"
          >
            <span>{t(($) => $.rate_limits.manage_runtimes)}</span>
            <ChevronRight aria-hidden="true" className="size-3" />
          </button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
