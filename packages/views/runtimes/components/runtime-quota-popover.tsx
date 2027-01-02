"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { ChevronRight, EyeOff, Gauge } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import {
  RUNTIME_QUOTA_SAVE_FAILED_TOAST_ID,
  deriveRuntimeHealth,
  runtimeListOptions,
  useRuntimeQuotaActions,
  useRuntimeQuotaPrefs,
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
import { PanelDisclosure } from "../../layout/panel-nav";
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

export interface FilteredRuntimeQuotas {
  visible: PartitionedRuntimeQuotas;
  hiddenEntries: RuntimeQuotaEntry[];
  totalBeforeHide: number;
  visibleOthersCount: number;
  visibleCount: number;
}

export function runtimeQuotaEntryDisplayName(
  entry: Pick<RuntimeQuotaEntry, "label" | "machine">,
): string {
  return entry.machine ? `${entry.label} · ${entry.machine}` : entry.label;
}

/**
 * Splits partitioned quota entries into visible buckets and the matching
 * hidden entries list. IDs that no longer exist in `partitioned` (deleted or
 * inaccessible runtimes) are silently ignored and excluded from `hiddenEntries`.
 */
export function applyRuntimeQuotaVisibility(
  partitioned: PartitionedRuntimeQuotas,
  hiddenIds: ReadonlySet<string>,
): FilteredRuntimeQuotas {
  const myOnline: RuntimeQuotaEntry[] = [];
  const myOffline: RuntimeQuotaEntry[] = [];
  const shared: RuntimeQuotaEntry[] = [];
  const hiddenEntries: RuntimeQuotaEntry[] = [];

  for (const entry of partitioned.myOnline) {
    if (hiddenIds.has(entry.runtime.id)) hiddenEntries.push(entry);
    else myOnline.push(entry);
  }
  for (const entry of partitioned.myOffline) {
    if (hiddenIds.has(entry.runtime.id)) hiddenEntries.push(entry);
    else myOffline.push(entry);
  }
  for (const entry of partitioned.shared) {
    if (hiddenIds.has(entry.runtime.id)) hiddenEntries.push(entry);
    else shared.push(entry);
  }

  const totalBeforeHide =
    partitioned.myOnline.length +
    partitioned.myOffline.length +
    partitioned.shared.length;
  const visibleOthersCount = myOffline.length + shared.length;
  const visibleCount = myOnline.length + visibleOthersCount;

  return {
    visible: { myOnline, myOffline, shared },
    hiddenEntries,
    totalBeforeHide,
    visibleOthersCount,
    visibleCount,
  };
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
  onHide,
}: {
  entry: RuntimeQuotaEntry;
  muted?: boolean;
  onOpen: (runtime: AgentRuntime) => void;
  onHide: (entry: RuntimeQuotaEntry) => void;
}) {
  const text = useRateLimitText();
  const credits = entry.rateLimits.credits;
  const showCredits = hasActiveRateLimitCredits(credits);
  const hideLabel = text.t(($) => $.rate_limits.hide_runtime);

  return (
    <div className="group/quota-card space-y-2.5 px-4 py-3">
      <div className="flex items-center justify-between gap-2">
        <button
          type="button"
          onClick={() => onOpen(entry.runtime)}
          className="group/link flex min-w-0 flex-1 cursor-pointer items-center gap-2 text-left outline-none focus-visible:underline"
        >
          <ProviderLogo
            provider={entry.runtime.provider}
            className={cn("size-3.5 shrink-0", muted && "opacity-55 saturate-50")}
          />
          <span
            className={cn(
              "truncate text-label font-medium group-hover/link:underline",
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
          <ChevronRight
            aria-hidden="true"
            className="size-3 shrink-0 text-muted-foreground opacity-0 transition-opacity group-hover/link:opacity-100"
          />
        </button>

        <TooltipHint label={hideLabel} side="top">
          <button
            type="button"
            data-action="hide-runtime-quota"
            data-runtime-id={entry.runtime.id}
            aria-label={hideLabel}
            onClick={() => onHide(entry)}
            className="inline-flex size-[22px] shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground opacity-0 transition-[opacity,background-color,color] duration-150 ease-ui-out outline-none hover:bg-surface-hover hover:text-foreground focus-visible:opacity-100 focus-visible:ring-2 focus-visible:ring-ring group-hover/quota-card:opacity-100 group-focus-within/quota-card:opacity-100 motion-reduce:transition-none [@media(hover:none)]:opacity-100"
          >
            <EyeOff aria-hidden="true" className="size-3.5" />
          </button>
        </TooltipHint>
      </div>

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

function PopoverRuntimeCardMotionItem({
  entry,
  muted,
  onOpen,
  onHide,
}: {
  entry: RuntimeQuotaEntry;
  muted?: boolean;
  onOpen: (runtime: AgentRuntime) => void;
  onHide: (entry: RuntimeQuotaEntry) => void;
}) {
  const isPresent = useIsPresent();
  const reduceMotion = useReducedMotion();
  return (
    <motion.div
      aria-hidden={!isPresent || undefined}
      inert={!isPresent}
      initial={false}
      exit={{
        opacity: 0,
        height: 0,
        overflow: "hidden",
        transition: {
          duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
          ease: UI_EASE_OUT,
        },
      }}
      className={cn(!isPresent && "pointer-events-none")}
    >
      <PopoverRuntimeCard
        entry={entry}
        muted={muted}
        onOpen={onOpen}
        onHide={onHide}
      />
    </motion.div>
  );
}

type PendingFocus =
  | {
      kind: "hide";
      runtimeId: string;
      action: "toggle-hidden-runtime-quotas" | "restore-all-runtime-quotas";
    }
  | { kind: "restore"; runtimeId: string }
  | { kind: "restore-all" }
  | { kind: "hide-rollback"; runtimeId: string };

function resolveActiveQuotaTab(
  showTabs: boolean,
  visibleMyOnlineCount: number,
  selectedTab: QuotaTab | null,
): QuotaTab {
  if (!showTabs) {
    return visibleMyOnlineCount > 0 ? "my_online" : "others";
  }
  return selectedTab === "others" ? "others" : "my_online";
}

function findByDataAction(
  root: HTMLElement | null,
  action: string,
): HTMLElement | null {
  if (!root) return null;
  for (const el of root.querySelectorAll<HTMLElement>("[data-action]")) {
    if (el.dataset.action === action) return el;
  }
  return null;
}

function findHideButton(
  root: HTMLElement | null,
  runtimeId: string,
): HTMLElement | null {
  if (!root) return null;
  for (const el of root.querySelectorAll<HTMLElement>("[data-action]")) {
    if (
      el.dataset.action === "hide-runtime-quota" &&
      el.dataset.runtimeId === runtimeId
    ) {
      return el;
    }
  }
  return null;
}

/**
 * Quiet, pull-on-demand runtime quota popover in the left app rail (MUL-11840).
 * Always stays monochrome with zero proactive alerts, dots, or status text at
 * rest. Clicking opens a calm panel grouped by model pool with pace-aware tones.
 */
export function RuntimeQuotaStatus({
  wsId,
  tooltipDelay,
  pendingSlot,
  variant = "rail",
}: {
  wsId: string;
  tooltipDelay?: number;
  pendingSlot?: React.ReactNode;
  /**
   * - `rail`: monochrome icon button in the legacy AppRail.
   * - `v1-inline`: quiet monochrome icon button beside Settings in V1Sidebar.
   */
  variant?: "rail" | "v1-inline";
}) {
  const { t } = useT("runtimes");
  const timeAgo = useTimeAgo();
  const wsPaths = useWorkspacePaths();
  const { push } = useNavigation();
  // Gate runtime queries on resolved non-guest membership so guests never fire
  // a 403 request while workspace members load.
  const { userId, role, isLoading: roleLoading } = useCurrentMember(wsId);
  const canReadRuntimes = role !== null && role !== "guest";
  const now = useMinuteTick();
  const hiddenListId = useId();
  const popoverRef = useRef<HTMLDivElement>(null);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const pendingFocusRef = useRef<PendingFocus | null>(null);
  const [focusTick, setFocusTick] = useState(0);
  const [open, setOpen] = useState(false);
  const [selectedTab, setSelectedTab] = useState<QuotaTab | null>(null);
  const [hiddenExpanded, setHiddenExpanded] = useState(false);
  const [announcement, setAnnouncement] = useState("");

  const requestFocus = (pending: PendingFocus) => {
    pendingFocusRef.current = pending;
    setFocusTick((tick) => tick + 1);
  };

  const { data: runtimes = [], isLoading: runtimesLoading } = useQuery({
    ...runtimeListOptions(wsId),
    enabled: canReadRuntimes,
  });
  const { data: rateLimitsResp, isLoading: limitsLoading } = useQuery({
    ...workspaceRuntimeRateLimitsOptions(wsId),
    enabled: canReadRuntimes,
  });
  const { hiddenSet } = useRuntimeQuotaPrefs(wsId, {
    enabled: canReadRuntimes,
  });
  const { hideRuntime, restoreRuntime, restoreAll } = useRuntimeQuotaActions(
    wsId,
    {
      enabled: canReadRuntimes,
      onSaveFailed: () => {
        toast.error(t(($) => $.rate_limits.save_failed), {
          id: RUNTIME_QUOTA_SAVE_FAILED_TOAST_ID,
        });
      },
    },
  );

  const hiddenKey = useMemo(
    () => [...hiddenSet].sort().join(","),
    [hiddenSet],
  );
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
  const filtered = useMemo(
    () => applyRuntimeQuotaVisibility(partitioned, hiddenSet),
    [partitioned, hiddenSet],
  );

  const showTabs =
    filtered.visible.myOnline.length > 0 && filtered.visibleOthersCount > 0;
  const activeTab = resolveActiveQuotaTab(
    showTabs,
    filtered.visible.myOnline.length,
    selectedTab,
  );

  // Depend on hiddenKey (not filtered, which changes every minute tick) so a
  // stale focus request can never steal focus during an unrelated re-render.
  useEffect(() => {
    if (!open || !pendingFocusRef.current) return;
    const pending = pendingFocusRef.current;
    const root = popoverRef.current;
    if (!root) return;

    if (pending.kind === "hide" && !hiddenSet.has(pending.runtimeId)) return;
    if (
      (pending.kind === "restore" || pending.kind === "hide-rollback") &&
      hiddenSet.has(pending.runtimeId)
    ) {
      return;
    }
    if (pending.kind === "restore-all" && hiddenSet.size > 0) return;

    pendingFocusRef.current = null;
    let target: HTMLElement | null = null;
    if (pending.kind === "hide") {
      target = findByDataAction(root, pending.action);
    } else if (pending.kind === "restore") {
      target =
        findHideButton(root, pending.runtimeId) ??
        findByDataAction(root, "toggle-hidden-runtime-quotas") ??
        root.querySelector<HTMLElement>(
          '[role="tab"], [data-action="hide-runtime-quota"]',
        );
    } else if (pending.kind === "restore-all") {
      target = root.querySelector<HTMLElement>(
        '[role="tab"][aria-selected="true"], [data-action="hide-runtime-quota"]',
      );
    } else if (!root.contains(document.activeElement)) {
      target =
        findHideButton(root, pending.runtimeId) ??
        root.querySelector<HTMLElement>('[role="tab"][aria-selected="true"]') ??
        triggerRef.current;
    }
    target?.focus();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, hiddenKey, activeTab, hiddenExpanded, focusTick]);

  if (roleLoading || runtimesLoading || limitsLoading) return pendingSlot ?? null;
  // Keep the trigger visible when snapshots exist even if every entry is hidden,
  // preventing a deadlock where users cannot restore hidden runtimes.
  if (filtered.totalBeforeHide === 0) return null;

  const visibleEntries =
    activeTab === "my_online"
      ? filtered.visible.myOnline
      : [...filtered.visible.myOffline, ...filtered.visible.shared];
  const syncedAt = latestObservedAt(visibleEntries);
  const allHidden =
    filtered.visibleCount === 0 && filtered.hiddenEntries.length > 0;

  const openRuntime = (runtime: AgentRuntime) => {
    setOpen(false);
    push(wsPaths.runtimeSettings(runtimeMachineId(runtime), runtime.id));
  };

  const handleHide = (entry: RuntimeQuotaEntry) => {
    const willHaveVisible = filtered.visibleCount > 1;
    requestFocus({
      kind: "hide",
      runtimeId: entry.runtime.id,
      action: willHaveVisible
        ? "toggle-hidden-runtime-quotas"
        : "restore-all-runtime-quotas",
    });
    setAnnouncement(
      t(($) => $.rate_limits.hidden_announce, {
        name: runtimeQuotaEntryDisplayName(entry),
      }),
    );
    void hideRuntime(entry.runtime.id).then((ok) => {
      if (!ok) {
        requestFocus({ kind: "hide-rollback", runtimeId: entry.runtime.id });
      }
    });
  };

  const handleRestore = (entry: RuntimeQuotaEntry) => {
    const targetTab: QuotaTab =
      entry.isMine && entry.online ? "my_online" : "others";
    setSelectedTab(targetTab);
    requestFocus({ kind: "restore", runtimeId: entry.runtime.id });
    setAnnouncement(
      t(($) => $.rate_limits.restored_announce, {
        name: runtimeQuotaEntryDisplayName(entry),
      }),
    );
    void restoreRuntime(entry.runtime.id).then((ok) => {
      if (
        !ok &&
        pendingFocusRef.current?.kind === "restore" &&
        pendingFocusRef.current.runtimeId === entry.runtime.id
      ) {
        pendingFocusRef.current = null;
      }
    });
  };

  const handleRestoreAll = () => {
    setHiddenExpanded(false);
    requestFocus({ kind: "restore-all" });
    setAnnouncement(t(($) => $.rate_limits.restored_all_announce));
    void restoreAll().then((ok) => {
      if (!ok && pendingFocusRef.current?.kind === "restore-all") {
        pendingFocusRef.current = null;
      }
    });
  };

  const triggerLabel = t(($) => $.rate_limits.rail_trigger);

  return (
    <Popover
      open={open}
      onOpenChange={setOpen}
      onOpenChangeComplete={(isOpen) => {
        if (!isOpen) {
          setSelectedTab(null);
          setHiddenExpanded(false);
          setAnnouncement("");
          pendingFocusRef.current = null;
        }
      }}
    >
      <TooltipHint label={triggerLabel} side={variant === "v1-inline" ? "top" : "right"} delay={tooltipDelay}>
        <PopoverTrigger
          ref={triggerRef}
          data-slot="runtime-quota-trigger"
          aria-label={triggerLabel}
          className={
            variant === "v1-inline"
              ? "inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent data-popup-open:text-foreground [&_svg]:size-[15px]"
              : RAIL_ICON_BUTTON_CLASS
          }
        >
          <Gauge aria-hidden="true" />
        </PopoverTrigger>
      </TooltipHint>

      <PopoverContent
        ref={popoverRef}
        side="right"
        align="end"
        sideOffset={8}
        className="w-[368px] max-w-[calc(100vw-4rem)] gap-0 overflow-hidden p-0"
        data-slot="runtime-quota-popover"
      >
        <div className="sr-only" role="status" aria-live="polite">
          {announcement}
        </div>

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
                  {filtered.visible.myOnline.length}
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
                  {filtered.visibleOthersCount}
                </span>
              </button>
            </div>
          </div>
        ) : (
          <div className="flex items-center justify-between border-b border-border/70 p-3">
            <span className="text-label font-medium text-foreground">
              {triggerLabel}
            </span>
            {filtered.visible.myOnline.length > 0 && (
              <span className="text-micro text-muted-foreground tabular-nums">
                {t(($) => $.rate_limits.online_count, {
                  count: filtered.visible.myOnline.length,
                })}
              </span>
            )}
          </div>
        )}

        <div className="max-h-[420px] overflow-y-auto">
          {!allHidden &&
            (activeTab === "my_online" ? (
              <div className="divide-y divide-border/50">
                <AnimatePresence initial={false} presenceAffectsLayout={false}>
                  {filtered.visible.myOnline.map((entry) => (
                    <PopoverRuntimeCardMotionItem
                      key={entry.runtime.id}
                      entry={entry}
                      onOpen={openRuntime}
                      onHide={handleHide}
                    />
                  ))}
                </AnimatePresence>
              </div>
            ) : (
              <div>
                {filtered.visible.myOffline.length > 0 && (
                  <div>
                    <div className="bg-surface/40 px-3 py-1.5 text-micro font-medium text-muted-foreground">
                      {t(($) => $.rate_limits.group_my_offline)}
                    </div>
                    <div className="divide-y divide-border/50">
                      <AnimatePresence initial={false} presenceAffectsLayout={false}>
                        {filtered.visible.myOffline.map((entry) => (
                          <PopoverRuntimeCardMotionItem
                            key={entry.runtime.id}
                            entry={entry}
                            muted
                            onOpen={openRuntime}
                            onHide={handleHide}
                          />
                        ))}
                      </AnimatePresence>
                    </div>
                  </div>
                )}
                {filtered.visible.shared.length > 0 && (
                  <div
                    className={cn(
                      filtered.visible.myOffline.length > 0 &&
                        "border-t border-border/60",
                    )}
                  >
                    <div className="bg-surface/40 px-3 py-1.5 text-micro font-medium text-muted-foreground">
                      {t(($) => $.rate_limits.group_shared)}
                    </div>
                    <div className="divide-y divide-border/50">
                      <AnimatePresence initial={false} presenceAffectsLayout={false}>
                        {filtered.visible.shared.map((entry) => (
                          <PopoverRuntimeCardMotionItem
                            key={entry.runtime.id}
                            entry={entry}
                            onOpen={openRuntime}
                            onHide={handleHide}
                          />
                        ))}
                      </AnimatePresence>
                    </div>
                  </div>
                )}
              </div>
            ))}

          {filtered.hiddenEntries.length > 0 &&
            (allHidden ? (
              <div className="bg-surface/35">
                <div className="px-4 pt-5 pb-4 text-center">
                  <p className="text-label font-medium text-foreground">
                    {t(($) => $.rate_limits.hidden_empty_title)}
                  </p>
                  <p className="mt-1 mb-3 text-caption text-muted-foreground">
                    {t(($) => $.rate_limits.hidden_empty_hint)}
                  </p>
                  <Button
                    type="button"
                    variant="outline"
                    size="xs"
                    data-action="restore-all-runtime-quotas"
                    onClick={handleRestoreAll}
                  >
                    {t(($) => $.rate_limits.restore_all)}
                  </Button>
                </div>
                <HiddenRuntimeList
                  id={hiddenListId}
                  className="border-t border-border/60"
                  entries={filtered.hiddenEntries}
                  onRestore={handleRestore}
                />
              </div>
            ) : (
              <div className="border-t border-border/70 bg-surface/35">
                <div className="flex items-center justify-between gap-2 pl-4 pr-2">
                  <button
                    type="button"
                    data-action="toggle-hidden-runtime-quotas"
                    aria-expanded={hiddenExpanded}
                    aria-controls={hiddenExpanded ? hiddenListId : undefined}
                    onClick={() => setHiddenExpanded((prev) => !prev)}
                    className="inline-flex cursor-pointer items-center gap-1.5 rounded-sm py-2 px-1 text-caption text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <span>
                      {t(($) => $.rate_limits.hidden_group, {
                        count: filtered.hiddenEntries.length,
                      })}
                    </span>
                    <ChevronRight
                      aria-hidden="true"
                      className={cn(
                        "size-3 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                        hiddenExpanded && "rotate-90",
                      )}
                    />
                  </button>
                  {hiddenExpanded && (
                    <button
                      type="button"
                      data-action="restore-all-runtime-quotas"
                      onClick={handleRestoreAll}
                      className="cursor-pointer rounded-sm px-1.5 py-1 text-caption text-foreground transition-colors outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                    >
                      {t(($) => $.rate_limits.restore_all)}
                    </button>
                  )}
                </div>
                <PanelDisclosure
                  open={hiddenExpanded}
                  id={hiddenListId}
                  className="border-t border-border/60"
                >
                  <HiddenRuntimeList
                    entries={filtered.hiddenEntries}
                    onRestore={handleRestore}
                  />
                </PanelDisclosure>
              </div>
            ))}
        </div>

        <div className="flex items-center justify-between gap-2 border-t border-border/60 bg-surface/35 px-4 py-2">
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

function HiddenRuntimeList({
  id,
  className,
  entries,
  onRestore,
}: {
  id?: string;
  className?: string;
  entries: readonly RuntimeQuotaEntry[];
  onRestore: (entry: RuntimeQuotaEntry) => void;
}) {
  return (
    <div id={id} className={cn("divide-y divide-border/45", className)}>
      {entries.map((entry) => (
        <HiddenRuntimeRow
          key={entry.runtime.id}
          entry={entry}
          onRestore={onRestore}
        />
      ))}
    </div>
  );
}

function HiddenRuntimeRow({
  entry,
  onRestore,
}: {
  entry: RuntimeQuotaEntry;
  onRestore: (entry: RuntimeQuotaEntry) => void;
}) {
  const { t } = useT("runtimes");
  return (
    <div className="flex items-center gap-2 px-4 py-2 text-caption text-muted-foreground">
      <ProviderLogo
        provider={entry.runtime.provider}
        className="size-3.5 shrink-0 opacity-55 saturate-50"
      />
      <span className="min-w-0 flex-1 truncate">
        {runtimeQuotaEntryDisplayName(entry)}
      </span>
      <button
        type="button"
        data-action="restore-runtime-quota"
        data-runtime-id={entry.runtime.id}
        onClick={() => onRestore(entry)}
        className="shrink-0 cursor-pointer rounded-sm px-1.5 py-0.5 text-caption text-foreground transition-colors outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
      >
        {t(($) => $.rate_limits.restore)}
      </button>
    </div>
  );
}
