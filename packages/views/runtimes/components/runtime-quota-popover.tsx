"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronRight, Gauge } from "@multica/ui/icons";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import {
  deriveRuntimeHealth,
  runtimeListOptions,
  workspaceRuntimeRateLimitsOptions,
} from "@multica/core/runtimes";
import {
  describeRateLimitWindow,
  hasActiveRateLimitCredits,
  orderRateLimitWindowViews,
  tightestRateLimitWindow,
  type RateLimitTone,
  type RateLimitWindowView,
} from "@multica/core/runtimes/rate-limits";
import type { AgentRuntime, RuntimeRateLimits } from "@multica/core/types";
import { useT, useTimeAgo } from "../../i18n";
import { RAIL_ICON_BUTTON_CLASS } from "../../layout/rail-styles";
import { useNavigation } from "../../navigation";
import { ProviderLogo } from "./provider-logo";
import {
  TEXT_TONE,
  useMinuteTick,
  useRateLimitText,
} from "./rate-limit-section";
import {
  runtimeMachineId,
  runtimeRowLabel,
  sharedCustomName,
  splitRuntimeName,
} from "./runtime-machines";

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

function resolveMachineTitle(group: AgentRuntime[]): string | null {
  const shared = sharedCustomName(group);
  if (shared) return shared;
  for (const rt of group) {
    const host = splitRuntimeName(rt.name).hostname;
    if (host) return host;
    const device = rt.device_info?.split(" · ")[0]?.trim();
    if (device) return device;
  }
  return null;
}

function formatEntryNames(
  runtime: AgentRuntime,
  machineTitle: string | null,
): { label: string; machine: string | null } {
  const label = runtimeRowLabel(runtime, machineTitle ?? "");
  return {
    label,
    machine: machineTitle && machineTitle !== label ? machineTitle : null,
  };
}

function latestObservedAt(entries: readonly RuntimeQuotaEntry[]): string | null {
  let latestMs = -Infinity;
  let latestIso: string | null = null;
  for (const entry of entries) {
    const ms = Date.parse(entry.rateLimits.observed_at);
    if (Number.isFinite(ms) && ms > latestMs) {
      latestMs = ms;
      latestIso = entry.rateLimits.observed_at;
    }
  }
  return latestIso;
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

  // Group runtimes by machine first so a machine-level rename (which stamps
  // the same custom_name on every runtime of that daemon) becomes the machine
  // subtitle rather than duplicating the alias as every runtime's label.
  const runtimesByMachine = new Map<string, AgentRuntime[]>();
  for (const runtime of runtimes) {
    const mid = runtimeMachineId(runtime);
    const list = runtimesByMachine.get(mid);
    if (list) list.push(runtime);
    else runtimesByMachine.set(mid, [runtime]);
  }
  const machineTitleById = new Map<string, string | null>();
  for (const [mid, group] of runtimesByMachine) {
    machineTitleById.set(mid, resolveMachineTitle(group));
  }

  for (const runtime of runtimes) {
    const rateLimits = rateLimitsByRuntimeId[runtime.id];
    if (!rateLimits) continue;
    const views = orderRateLimitWindowViews(
      rateLimits.windows.map((w) =>
        describeRateLimitWindow(w, rateLimits.observed_at, now),
      ),
    );
    const hasCredits = hasActiveRateLimitCredits(rateLimits.credits);
    if (views.length === 0 && !hasCredits) continue;
    const tightest = tightestRateLimitWindow(views);
    const online = deriveRuntimeHealth(runtime, now) === "online";
    const isMine = !!currentUserId && runtime.owner_id === currentUserId;
    const { label, machine } = formatEntryNames(
      runtime,
      machineTitleById.get(runtimeMachineId(runtime)) ?? null,
    );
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
  const verdict = !muted ? text.verdictShort(view) : null;
  const remaining = view.hasReset ? 100 : view.limited ? 0 : (view.remaining ?? 0);

  return (
    <div className="space-y-1">
      <div className="flex items-baseline justify-between gap-3 text-caption">
        <span className={cn("truncate", muted ? "text-muted-foreground" : "text-foreground")}>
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

      {verdict && (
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
  const credits = entry.rateLimits.credits;
  const showCredits = hasActiveRateLimitCredits(credits);

  return (
    <div className="space-y-2.5 px-3.5 py-3">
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
        <ChevronRight
          aria-hidden="true"
          className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover:opacity-100"
        />
      </button>

      <div className="space-y-2.5 pl-[22px]">
        {entry.views.map((view, idx) => (
          <PopoverWindowMeter
            key={`${view.window.kind}-${view.window.label ?? idx}`}
            view={view}
            muted={muted}
          />
        ))}
        {showCredits && credits && (
          <div className="flex items-center justify-between text-caption text-muted-foreground">
            <span>{text.t(($) => $.rate_limits.credits)}</span>
            <span className="tabular-nums text-foreground">
              {credits.unlimited
                ? text.t(($) => $.rate_limits.credits_unlimited)
                : text.creditBalance(credits.balance)}
            </span>
          </div>
        )}
      </div>
    </div>
  );
}

/**
 * Quiet, pull-on-demand runtime quota popover in the left app rail (MUL-11840).
 * Always stays monochrome with zero proactive alerts, dots, or status text at
 * rest. Clicking opens a calm panel grouped by model pool with pace-aware tones.
 */
export function RuntimeQuotaStatus({
  wsId,
  tooltipDelay,
  variant = "rail",
}: {
  wsId: string;
  tooltipDelay?: number;
  /**
   * - `rail`: monochrome icon button in the legacy AppRail.
   * - `v1-inline`: quiet monochrome icon button beside Settings in V1Sidebar.
   * - `v1-anomaly`: on-demand warning/critical pill rendered only when an online
   *   runtime window is approaching or at its rate limit.
   */
  variant?: "rail" | "v1-inline" | "v1-anomaly";
}) {
  const { t } = useT("runtimes");
  const { t: tLayout } = useT("layout");
  const timeAgo = useTimeAgo();
  const wsPaths = useWorkspacePaths();
  const { push } = useNavigation();
  // Gate runtime queries on resolved non-guest membership so guests never fire
  // a 403 request while workspace members load.
  const { userId, role } = useCurrentMember(wsId);
  const canReadRuntimes = role !== null && role !== "guest";
  const now = useMinuteTick();
  const [open, setOpen] = useState(false);
  const [selectedTab, setSelectedTab] = useState<QuotaTab | null>(null);

  const { data: runtimes = [] } = useQuery({
    ...runtimeListOptions(wsId),
    enabled: canReadRuntimes,
  });
  const { data: rateLimitsResp } = useQuery({
    ...workspaceRuntimeRateLimitsOptions(wsId),
    enabled: canReadRuntimes,
  });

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

  const onlineEntries = [...partitioned.myOnline, ...partitioned.shared.filter((e) => e.online)];
  const urgentEntry = onlineEntries.find(
    (entry) =>
      entry.tightest &&
      !entry.tightest.hasReset &&
      (entry.tightest.limited ||
        entry.tightest.tone === "critical" ||
        entry.tightest.tone === "warning"),
  );
  if (variant === "v1-anomaly" && !urgentEntry) return null;

  const showTabs = partitioned.myOnline.length > 0 && othersCount > 0;
  const activeTab: QuotaTab = !showTabs
    ? partitioned.myOnline.length > 0
      ? "my_online"
      : "others"
    : selectedTab === "others"
      ? "others"
      : "my_online";

  const visibleEntries =
    activeTab === "my_online"
      ? partitioned.myOnline
      : [...partitioned.myOffline, ...partitioned.shared];
  const syncedAt = latestObservedAt(visibleEntries);

  const openRuntime = (runtime: AgentRuntime) => {
    setOpen(false);
    push(wsPaths.runtimeSettings(runtimeMachineId(runtime), runtime.id));
  };

  const triggerLabel = t(($) => $.rate_limits.rail_trigger);
  const isCritical =
    urgentEntry?.tightest?.limited || urgentEntry?.tightest?.tone === "critical";

  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      onOpenChangeComplete={(isOpen) => {
        if (!isOpen) setSelectedTab(null);
      }}
    >
      {variant === "v1-anomaly" ? (
        <PopoverTrigger
          data-slot="v1-quota-anomaly"
          aria-label={triggerLabel}
          className={cn(
            "flex h-8 w-full cursor-pointer items-center gap-2 rounded-lg px-2.5 text-left text-caption font-medium transition-colors outline-none hover:brightness-95 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
            isCritical
              ? "bg-destructive/10 text-destructive"
              : "bg-warning-soft text-warning",
          )}
        >
          <Gauge aria-hidden="true" className="size-3.5 shrink-0" />
          <span className="min-w-0 flex-1 truncate">
            {tLayout(($) => $.v1.quota_attention)}
          </span>
          <ChevronRight aria-hidden="true" className="size-3.5 shrink-0 opacity-75" />
        </PopoverTrigger>
      ) : (
        <TooltipHint label={triggerLabel} side={variant === "v1-inline" ? "top" : "right"} delay={tooltipDelay}>
          <PopoverTrigger
            data-slot="runtime-quota-trigger"
            aria-label={triggerLabel}
            className={
              variant === "v1-inline"
                ? "inline-flex size-[30px] shrink-0 cursor-pointer items-center justify-center rounded-nav-item text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring [&_svg]:size-[15px]"
                : RAIL_ICON_BUTTON_CLASS
            }
          >
            <Gauge aria-hidden="true" />
          </PopoverTrigger>
        </TooltipHint>
      )}

      <PopoverContent
        side="right"
        align="end"
        sideOffset={8}
        className="w-[368px] max-w-[calc(100vw-4rem)] gap-0 overflow-hidden p-0"
        data-slot="runtime-quota-popover"
      >
        {showTabs ? (
          <div className="flex items-center justify-between border-b border-border/70 px-3 py-2">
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
            </div>
          </div>
        ) : (
          <div className="flex items-center justify-between border-b border-border/70 px-3.5 py-2.5">
            <span className="text-label font-medium text-foreground">
              {triggerLabel}
            </span>
            {partitioned.myOnline.length > 0 && (
              <span className="text-micro text-muted-foreground tabular-nums">
                {t(($) => $.rate_limits.online_count, {
                  count: partitioned.myOnline.length,
                })}
              </span>
            )}
          </div>
        )}

        <div className="max-h-[420px] overflow-y-auto">
          {activeTab === "my_online" ? (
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

        <div className="flex items-center justify-between gap-2 border-t border-border/60 bg-surface/35 px-3.5 py-2">
          <span className="truncate text-micro text-muted-foreground tabular-nums">
            {syncedAt ? t(($) => $.rate_limits.synced_ago, { ago: timeAgo(syncedAt) }) : null}
          </span>
          <button
            type="button"
            onClick={() => {
              setOpen(false);
              push(wsPaths.runtimes());
            }}
            className="inline-flex shrink-0 cursor-pointer items-center gap-1 text-caption text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:underline"
          >
            <span>{t(($) => $.rate_limits.manage_runtimes)}</span>
            <ChevronRight aria-hidden="true" className="size-3" />
          </button>
        </div>
      </PopoverContent>
    </Popover>
  );
}
