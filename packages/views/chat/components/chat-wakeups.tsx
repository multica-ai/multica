"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlarmClock, ArrowRight, BellOff, CheckCircle2, ChevronDown, ChevronUp, Clock, RotateCcw, X, Zap } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Switch } from "@multica/ui/components/ui/switch";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { cn } from "@multica/ui/lib/utils";
import { autopilotDetailOptions, autopilotListOptions } from "@multica/core/autopilots/queries";
import { useUpdateAutopilot, useUpdateAutopilotTrigger } from "@multica/core/autopilots/mutations";
import { chatWakeupsOptions } from "@multica/core/chat/queries";
import { useCancelChatWakeup, useFireChatWakeup, useRetryChatWakeup } from "@multica/core/chat/mutations";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import type { Autopilot, ChatMessage, ChatWakeup } from "@multica/core/types";
import { useAppShell } from "../../layout/app-shell-context";
import { AppLink } from "../../navigation";
import { useStatusLabel } from "../../issues/utils/status-label";
import { StatusIcon } from "../../issues/components/status-icon";
import { ScheduleEditor } from "../../autopilots/components/schedule-editor/schedule-editor";
import { parseCron, toCron } from "../../autopilots/components/schedule-editor/cron-mapping";
import { getDefaultScheduleConfig, type ScheduleConfig } from "../../autopilots/components/schedule-editor/model";
import { browserTimezone } from "../../common/timezone-select";
import { useLocale, useT } from "../../i18n";
import { CHAT_COLUMN, CHAT_GUTTER } from "./chat-column";
import { WakeupTimingEditor } from "./chat-wakeup-timing-editor";

const EMPTY: ChatWakeup[] = [];
const MINUTE = 60_000;

/** A conversation's wakeups; empty for a new chat or an older server. */
export function useChatWakeups(sessionId: string | null | undefined): ChatWakeup[] {
  const { data } = useQuery(chatWakeupsOptions(sessionId ?? ""));
  return sessionId ? data ?? EMPTY : EMPTY;
}

/** Re-renders on a coarse clock so countdowns stay roughly current. */
function useNow(intervalMs = 30_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(id);
  }, [intervalMs]);
  return now;
}

function relativeTime(locale: string, targetIso: string | null | undefined, now: number): string {
  const target = targetIso ? Date.parse(targetIso) : NaN;
  if (Number.isNaN(target)) return "";
  const diff = target - now;
  const abs = Math.abs(diff);
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  if (abs < 60 * MINUTE) return rtf.format(Math.round(diff / MINUTE), "minute");
  if (abs < 48 * 60 * MINUTE) return rtf.format(Math.round(diff / (60 * MINUTE)), "hour");
  return rtf.format(Math.round(diff / (24 * 60 * MINUTE)), "day");
}

/** Under 30 minutes, or the last fifth of its window, a wait is running out. */
export function isWakeupRunningOut(w: ChatWakeup, now: number): boolean {
  if (w.status !== "active" || w.kind === "at") return false;
  const expires = Date.parse(w.expires_at);
  const created = Date.parse(w.created_at);
  if (Number.isNaN(expires)) return false;
  const left = expires - now;
  if (left < 30 * MINUTE) return true;
  const total = expires - created;
  return total > 0 && left / total < 0.2;
}

export type WakeupReportState = "waiting" | "running" | "failed";

/**
 * How the report turn of a wakeup that came back is going. Null once it
 * reported, or when the wakeup has not come back.
 */
export function wakeupReportState(w: ChatWakeup): WakeupReportState | null {
  if ((w.status !== "fired" && w.status !== "expired") || !w.last_task_id) return null;
  switch (w.last_task_status) {
    case undefined:
    case "":
    case "completed":
      return null;
    case "running":
      return "running";
    case "failed":
    case "cancelled":
      return "failed";
    default:
      return "waiting";
  }
}

export function activeWakeupsByDeadline(wakeups: ChatWakeup[]): ChatWakeup[] {
  return wakeups
    .filter((w) => w.status === "active")
    .sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at));
}

function useWakeupText() {
  const { t } = useT("chat");
  const locale = useLocale();
  return {
    t,
    status: (w: ChatWakeup) => {
      if (w.end_reason === "silent_dismissed") return t(($) => $.wakeup.status.silent_dismissed);
      const report = wakeupReportState(w);
      return report ? t(($) => $.wakeup.report[report]) : t(($) => $.wakeup.status[w.status]);
    },
    /** Why a wakeup ended without coming back. */
    failure: (w: ChatWakeup) => {
      if (w.status !== "failed") return "";
      switch (w.end_reason) {
        case "permission_revoked":
        case "access_lost":
        case "dispatch_failed":
          return t(($) => $.wakeup.failure[w.end_reason as "permission_revoked" | "access_lost" | "dispatch_failed"]);
      }
      return w.last_error ?? "";
    },
    kind: (w: ChatWakeup) => t(($) => $.wakeup.kind[w.kind]),
    /** The one time a reader needs: when it fires, or when it gives up. */
    timing: (w: ChatWakeup, now: number) => {
      if (w.status !== "active") return "";
      if (w.kind === "at") {
        return t(($) => $.wakeup.reminder_at, { relative: relativeTime(locale, w.fire_at, now) });
      }
      return t(($) => $.wakeup.ends, { relative: relativeTime(locale, w.expires_at, now) });
    },
    nextCheck: (w: ChatWakeup, now: number) =>
      w.kind === "check" && w.status === "active"
        ? t(($) => $.wakeup.next_check, { relative: relativeTime(locale, w.next_eval_at, now) })
        : "",
  };
}

function useCancel(
  sessionId: string,
  onCancelled?: (wakeup: ChatWakeup) => void,
  onCancelError?: () => void,
) {
  const { t } = useT("chat");
  const cancel = useCancelChatWakeup();
  return (wakeup: ChatWakeup) => {
    onCancelled?.(wakeup);
    cancel.mutate(
      { sessionId, wakeupId: wakeup.id },
      {
        onError: () => {
          onCancelError?.();
          toast.error(t(($) => $.wakeup.cancel_failed));
        },
      },
    );
  };
}

function useFireNow(sessionId: string, onFired?: () => void) {
  const { t } = useT("chat");
  const fire = useFireChatWakeup();
  return {
    pending: fire.isPending,
    run: (wakeupId: string) =>
      fire.mutate(
        { sessionId, wakeupId },
        {
          onSuccess: () => onFired?.(),
          onError: () => toast.error(t(($) => $.wakeup.wake_failed)),
        },
      ),
  };
}

export function formatDeadlineClock(iso: string | null | undefined, locale?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  const now = new Date();
  const sameDay =
    d.getFullYear() === now.getFullYear() &&
    d.getMonth() === now.getMonth() &&
    d.getDate() === now.getDate();
  const clock = d.toLocaleTimeString(locale, { hour: "2-digit", minute: "2-digit", hour12: false });
  return sameDay ? clock : `${d.toLocaleDateString(locale, { month: "short", day: "numeric" })} ${clock}`;
}

function conditionSummaryLine(w: ChatWakeup): string | null {
  const cond = w.condition;
  if (!cond || cond.type !== "issues") return null;
  const total = w.progress?.total ?? (Array.isArray(cond.issue_ids) ? cond.issue_ids.length : 0);
  const wakeOnBlocked = cond.wake_on_blocked !== false;
  const state = typeof cond.state === "string" ? cond.state : "ready";
  const target =
    state === "done"
      ? "done"
      : state === "ended"
        ? "completed or closed"
        : state === "in_review"
          ? "in review"
          : "in review or done";
  return wakeOnBlocked
    ? `Summarizes once all ${total} are ${target}. Wakes early if blocked.`
    : `Summarizes once all ${total} are ${target}.`;
}

function useRetry(sessionId: string) {
  const { t } = useT("chat");
  const retry = useRetryChatWakeup();
  return {
    pending: retry.isPending,
    run: (wakeupId: string) =>
      retry.mutate(
        { sessionId, wakeupId },
        { onError: () => toast.error(t(($) => $.wakeup.retry_failed)) },
      ),
  };
}

function RetryButton({ wakeup, sessionId }: { wakeup: ChatWakeup; sessionId: string }) {
  const { t } = useT("chat");
  const retry = useRetry(sessionId);
  return (
    <Button
      variant="ghost"
      size="xs"
      className="shrink-0"
      disabled={retry.pending}
      onClick={() => retry.run(wakeup.id)}
    >
      <RotateCcw aria-hidden />
      {t(($) => $.wakeup.retry)}
    </Button>
  );
}

export function WakeupIssueList({ items }: { items: NonNullable<ChatWakeup["progress"]>["items"] }) {
  const labelOf = useStatusLabel(useWorkspaceId());
  return (
    <div className="mt-2.5 max-h-48 space-y-1.5 overflow-y-auto">
      {items.map((item) => (
        <div key={item.issue_id} className="flex min-w-0 items-center gap-2 text-caption">
          <StatusIcon status={item.status} className="size-3.5 shrink-0" />
          <span className="shrink-0 font-mono text-muted-foreground">{item.identifier}</span>
          <span className="min-w-0 flex-1 truncate text-foreground" title={item.title}>
            {item.title || item.identifier}
          </span>
          <span className={cn(
            "max-w-1/3 truncate text-micro",
            item.blocked ? "font-medium text-warning" : item.satisfied ? "text-muted-foreground" : "text-faint-foreground",
          )}>
            {labelOf(item.status)}
          </span>
        </div>
      ))}
    </div>
  );
}

function WakeupRow({
  wakeup,
  sessionId,
  now,
  editing = false,
  onEditingChange,
  onCancelled,
  onFired,
}: {
  wakeup: ChatWakeup;
  sessionId: string;
  now: number;
  editing?: boolean;
  onEditingChange?: (editing: boolean) => void;
  onCancelled?: (wakeup: ChatWakeup) => void;
  onFired?: () => void;
}) {
  const text = useWakeupText();
  const { t: common } = useT("common");
  const cancel = useCancel(sessionId, onCancelled);
  const fireNow = useFireNow(sessionId, onFired);
  const urgent = isWakeupRunningOut(wakeup, now);
  const active = wakeup.status === "active";
  const report = wakeupReportState(wakeup);
  const failure = text.failure(wakeup);
  const details = [text.kind(wakeup), text.timing(wakeup, now), text.nextCheck(wakeup, now)].filter(Boolean);
  const isEditing = editing && active;
  const progress = active && wakeup.progress && wakeup.progress.items.length > 0 ? wakeup.progress : null;
  const summaryLine = progress ? conditionSummaryLine(wakeup) : null;

  if (progress) {
    const deadlineClock = formatDeadlineClock(wakeup.expires_at);
    return (
      <div
        data-slot="chat-wakeup-row"
        data-testid="chat-wakeup-issues-card"
        className="rounded-md px-2.5 py-2"
      >
        <div className="flex items-center justify-between gap-2">
          <div className="flex min-w-0 items-center gap-1.5">
            <AlarmClock aria-hidden className="size-3.5 shrink-0 text-brand" />
            <span className="truncate text-label font-medium text-foreground">{wakeup.title}</span>
          </div>
          <span className="shrink-0 text-caption font-medium text-muted-foreground tabular-nums">
            {text.t(($) => $.wakeup.ready, { ready: progress.ready, total: progress.total })}
          </span>
        </div>

        {summaryLine && (
          <p className="mt-1.5 text-caption leading-snug text-muted-foreground">
            {summaryLine}
          </p>
        )}

        <WakeupIssueList items={progress.items} />

        <div className="mt-3 flex items-center justify-between gap-2 border-t border-surface-border pt-2.5">
          <span className={cn("inline-flex items-center gap-1 text-caption text-muted-foreground tabular-nums", urgent && "text-warning")}>
            <Clock aria-hidden className="size-3.5 shrink-0" />
            <span>{deadlineClock ? text.t(($) => $.wakeup.due, { time: deadlineClock }) : text.timing(wakeup, now)}</span>
          </span>
          <div className="flex items-center gap-1.5">
            <Button
              variant="ghost"
              size="xs"
              data-testid="chat-wakeup-cancel-btn"
              onClick={() => cancel(wakeup)}
            >
              {common(($) => $.cancel)}
            </Button>
            <Button
              variant="outline"
              size="xs"
              data-testid="chat-wakeup-fire-now-btn"
              disabled={fireNow.pending}
              onClick={() => fireNow.run(wakeup.id)}
            >
              {text.t(($) => $.wakeup.wake)}
            </Button>
          </div>
        </div>
      </div>
    );
  }

  return (
    <Collapsible
      data-slot="chat-wakeup-row"
      open={isEditing}
      onOpenChange={(open) => onEditingChange?.(open)}
      className={cn("rounded-md px-2 py-1.5 transition-colors", isEditing && "bg-surface-hover")}
    >
      <div className="flex min-w-0 items-start gap-2">
        {wakeup.end_reason === "silent_dismissed" ? (
          <BellOff aria-hidden className="mt-0.5 size-3.5 shrink-0 text-success" />
        ) : (
          <AlarmClock
            aria-hidden
            className={cn("mt-0.5 size-3.5 shrink-0", active ? "text-brand" : "text-faint-foreground")}
          />
        )}
        <div className="min-w-0 flex-1">
          <div className={cn("truncate text-body", !active && "text-muted-foreground")}>{wakeup.title}</div>
          <div
            className={cn(
              "text-caption text-muted-foreground",
              urgent && "text-warning",
              report === "failed" && "text-destructive",
            )}
          >
            {active ? details.join(" · ") : text.status(wakeup)}
          </div>
          {wakeup.last_check_note && (active || wakeup.end_reason === "silent_dismissed") && (
            <div className="truncate text-caption text-muted-foreground">
              {wakeup.end_reason === "silent_dismissed"
                ? wakeup.last_check_note
                : text.t(($) => $.wakeup.last_check, { note: wakeup.last_check_note })}
            </div>
          )}
          {failure && <div className="truncate text-caption text-destructive">{failure}</div>}
        </div>
        {report === "failed" && <RetryButton wakeup={wakeup} sessionId={sessionId} />}
        {active && onEditingChange && (
          <CollapsibleTrigger
            render={
              <IconButton
                variant="ghost"
                size="icon-xs"
                className="shrink-0 text-muted-foreground aria-expanded:bg-surface-selected aria-expanded:text-foreground"
                label={text.t(($) => $.wakeup.change_timing)}
              />
            }
          >
            <Clock aria-hidden />
          </CollapsibleTrigger>
        )}
        {active && (
          <IconButton
            variant="ghost"
            size="icon-xs"
            className="shrink-0 text-muted-foreground"
            label={text.t(($) => $.wakeup.cancel)}
            onClick={() => cancel(wakeup)}
          >
            <X aria-hidden />
          </IconButton>
        )}
      </div>
      {active && onEditingChange && (
        <CollapsibleContent>
          <WakeupTimingEditor wakeup={wakeup} sessionId={sessionId} onClose={() => onEditingChange(false)} />
        </CollapsibleContent>
      )}
    </Collapsible>
  );
}

/** Ended rows show their last report and retry action; only active waits use the clock. */
export function EndedWakeups({ wakeups, sessionId }: { wakeups: ChatWakeup[]; sessionId: string }) {
  const { t } = useT("chat");
  const ended = wakeups.filter((w) => w.status !== "active");
  if (!ended.length) return null;
  return (
    <div className="border-t border-surface-border pt-1">
      <div className="px-2 py-1 text-caption text-muted-foreground">{t(($) => $.wakeup.panel_ended)}</div>
      {ended.map((w) => <WakeupRow key={w.id} wakeup={w} sessionId={sessionId} now={0} />)}
    </div>
  );
}

/** Every wakeup of the conversation; an active one can change its timing in place. */
function WakeupPanel({
  wakeups,
  sessionId,
  onCancelled,
  onFired,
}: {
  wakeups: ChatWakeup[];
  sessionId: string;
  onCancelled?: (wakeup: ChatWakeup) => void;
  onFired?: () => void;
}) {
  const { t } = useT("chat");
  const now = useNow();
  const active = activeWakeupsByDeadline(wakeups);
  const [editingId, setEditingId] = useState<string | null>(null);
  const showSingleDetail = active.length === 1 && Boolean(active[0]?.progress?.items.length) && wakeups.length === 1;
  return (
    <>
      {!showSingleDetail && (
        <div className="shrink-0 px-2 py-1.5 text-caption font-medium text-muted-foreground">
          {t(($) => $.wakeup.panel_title)}
        </div>
      )}
      <div className="min-h-0 flex-1 overflow-y-auto">
        {wakeups.length === 0 && (
          <div className="px-2 py-1.5 text-caption text-muted-foreground">{t(($) => $.wakeup.panel_empty)}</div>
        )}
        {active.map((w) => (
          <WakeupRow
            key={w.id}
            wakeup={w}
            sessionId={sessionId}
            now={now}
            editing={editingId === w.id}
            onEditingChange={(editing) => setEditingId(editing ? w.id : null)}
            onCancelled={onCancelled}
            onFired={onFired}
          />
        ))}
        <EndedWakeups wakeups={wakeups} sessionId={sessionId} />
      </div>
    </>
  );
}

const PANEL_CLASS = "max-h-[min(28rem,var(--available-height))] w-80 gap-0 overflow-hidden p-1";

/**
 * What the agent is waiting on, just above the composer: the wait that ends
 * soonest, its deadline, live multi-issue progress when available, and the rest
 * behind "+N". Briefly confirms cancellation without disturbing the draft.
 */
export function ChatWakeupStrip({ sessionId, wakeups }: { sessionId: string | null; wakeups: ChatWakeup[] }) {
  const text = useWakeupText();
  const now = useNow();
  const [open, setOpen] = useState(false);
  const [cancelNotice, setCancelNotice] = useState<string | null>(null);
  const noticeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (noticeTimerRef.current) clearTimeout(noticeTimerRef.current);
    };
  }, []);

  const handleCancelled = (w: ChatWakeup) => {
    setOpen(false);
    const total = w.progress?.total ?? 0;
    const msg =
      total > 0
        ? `Wakeup cancelled · ${total} ${total === 1 ? "issue" : "issues"} unaffected`
        : "Wakeup cancelled";
    setCancelNotice(msg);
    if (noticeTimerRef.current) clearTimeout(noticeTimerRef.current);
    noticeTimerRef.current = setTimeout(() => setCancelNotice(null), 4000);
  };

  const clearCancelNotice = () => {
    if (noticeTimerRef.current) clearTimeout(noticeTimerRef.current);
    setCancelNotice(null);
  };

  const cancel = useCancel(sessionId ?? "", handleCancelled, clearCancelNotice);
  const active = activeWakeupsByDeadline(wakeups);
  const head = active[0];

  if (!sessionId) return null;

  if (!head) {
    if (!cancelNotice) return null;
    return (
      <div data-slot="chat-wakeup-strip" data-testid="chat-wakeup-cancel-notice" className={cn(CHAT_GUTTER, "mb-1.5")}>
        <div
          className={cn(
            CHAT_COLUMN,
            "flex min-w-0 items-center gap-1.5 rounded-lg bg-surface px-2.5 py-1 text-caption text-muted-foreground ring-1 ring-surface-border",
          )}
        >
          <CheckCircle2 aria-hidden className="size-3.5 shrink-0 text-success" />
          <span className="min-w-0 truncate">{cancelNotice}</span>
        </div>
      </div>
    );
  }

  const urgent = isWakeupRunningOut(head, now);
  const label = text.t(($) => $.wakeup.panel_title);
  const progress = head.progress && head.progress.total > 0 ? head.progress : null;
  const remainingItems = progress ? progress.items.filter((i) => !i.satisfied) : [];
  const remainingHint =
    remainingItems.length === 1
      ? remainingItems[0]!.title || remainingItems[0]!.identifier
      : remainingItems.length > 1
        ? `${remainingItems.length} remaining`
        : null;
  const pct = progress ? Math.min(100, Math.round((progress.ready / progress.total) * 100)) : 0;
  const deadlineClock = formatDeadlineClock(head.expires_at);

  return (
    <div data-slot="chat-wakeup-strip" className={cn(CHAT_GUTTER, "mb-1.5")}>
      <div
        className={cn(
          CHAT_COLUMN,
          "flex min-w-0 items-center gap-1.5 rounded-lg px-2.5 py-1 text-caption ring-1",
          urgent
            ? "bg-warning/10 text-foreground ring-warning/30"
            : "bg-surface text-muted-foreground ring-surface-border",
        )}
      >
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger
            aria-label={label}
            className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 rounded-sm py-0.5 text-left outline-none focus-visible:ring-1 focus-visible:ring-brand"
          >
            <AlarmClock aria-hidden className={cn("size-3.5 shrink-0", !urgent && "text-brand")} />
            {progress ? (
              <>
                <span className="shrink-0 font-medium text-foreground">{head.title}</span>
                <span
                  aria-hidden
                  className="h-1.5 w-10 shrink-0 overflow-hidden rounded-full bg-muted"
                >
                  <span
                    className="block h-full rounded-full bg-brand transition-[width] duration-200"
                    style={{ width: `${pct}%` }}
                  />
                </span>
                <span className="shrink-0 font-medium text-foreground tabular-nums">
                  {text.t(($) => $.wakeup.ready, { ready: progress.ready, total: progress.total })}
                </span>
                {remainingHint && (
                  <span className="min-w-0 truncate text-muted-foreground">
                    · {text.t(($) => $.wakeup.waiting, { name: remainingHint })}
                  </span>
                )}
                {open ? (
                  <ChevronDown aria-hidden className="size-3 shrink-0 text-muted-foreground" />
                ) : (
                  <ChevronUp aria-hidden className="size-3 shrink-0 text-muted-foreground" />
                )}
                <span className="ml-auto shrink-0 text-muted-foreground tabular-nums">
                  {deadlineClock ? text.t(($) => $.wakeup.due, { time: deadlineClock }) : text.timing(head, now)}
                </span>
              </>
            ) : (
              <>
                <span className="min-w-0 truncate">
                  {text.t(($) => $.wakeup.strip_waiting, { title: head.title })}
                </span>
                <span className="shrink-0">· {text.timing(head, now)}</span>
              </>
            )}
            {active.length > 1 && (
              <span className="shrink-0 rounded-sm bg-muted px-1 text-foreground">+{active.length - 1}</span>
            )}
          </PopoverTrigger>
          <PopoverContent align="start" side="top" sideOffset={8} aria-label={label} className={PANEL_CLASS}>
            <WakeupPanel
              wakeups={wakeups}
              sessionId={sessionId}
              onCancelled={handleCancelled}
              onFired={() => setOpen(false)}
            />
          </PopoverContent>
        </Popover>
        <IconButton
          variant="ghost"
          size="icon-xs"
          className="shrink-0 text-current"
          label={text.t(($) => $.wakeup.cancel)}
          onClick={() => cancel(head)}
        >
          <X aria-hidden />
        </IconButton>
      </div>
    </div>
  );
}

function AgentRoutineScheduleInline({
  wsId,
  routineId,
  detailHref,
  onNavigate,
  onClose,
}: {
  wsId: string;
  routineId: string;
  detailHref: string;
  onNavigate: () => void;
  onClose: () => void;
}) {
  const { t: common } = useT("common");
  const { t: tAutopilots } = useT("autopilots");
  const { data: detail, isPending } = useQuery({
    ...autopilotDetailOptions(wsId, routineId),
    enabled: !!wsId && !!routineId,
  });
  const updateTrigger = useUpdateAutopilotTrigger();
  // Mirror AutopilotDialog's multi-schedule guard: only edit in place when the
  // routine has a single unambiguous schedule trigger. With two or more (even
  // when one is disabled), picking the first could write to the wrong row.
  const scheduleTriggers = useMemo(
    () => (detail?.triggers ?? []).filter((trig) => trig.kind === "schedule"),
    [detail?.triggers],
  );
  const uniqueScheduleTrigger = scheduleTriggers.length === 1 ? scheduleTriggers[0]! : null;
  const initialConfig = useMemo<ScheduleConfig>(
    () =>
      uniqueScheduleTrigger?.cron_expression
        ? parseCron(
            uniqueScheduleTrigger.cron_expression,
            uniqueScheduleTrigger.timezone ?? browserTimezone(),
          )
        : getDefaultScheduleConfig(browserTimezone()),
    [uniqueScheduleTrigger?.cron_expression, uniqueScheduleTrigger?.timezone],
  );
  const [draft, setDraft] = useState<ScheduleConfig | null>(null);
  const [valid, setValid] = useState(true);
  const value = draft ?? initialConfig;

  if (isPending || scheduleTriggers.length === 0) return null;

  if (scheduleTriggers.length >= 2) {
    return (
      <div
        data-testid="agent-routine-multi-schedule-notice"
        className="mt-2 rounded-md bg-muted/50 p-3"
      >
        <p className="text-pretty text-caption text-muted-foreground">
          {tAutopilots(($) => $.dialog.schedule_multiple_notice, {
            count: scheduleTriggers.length,
          })}
        </p>
        <div className="mt-2 flex items-center justify-end">
          <AppLink
            href={detailHref}
            onClick={onNavigate}
            className="inline-flex items-center gap-1 whitespace-nowrap text-caption font-medium text-brand hover:underline"
          >
            <span>{tAutopilots(($) => $.detail.edit)}</span>
            <ArrowRight aria-hidden className="size-3" />
          </AppLink>
        </div>
      </div>
    );
  }

  async function handleSave() {
    if (!uniqueScheduleTrigger) return;
    try {
      await updateTrigger.mutateAsync({
        autopilotId: routineId,
        triggerId: uniqueScheduleTrigger.id,
        cron_expression: toCron(value),
        timezone: value.timezone,
      });
      setDraft(null);
      onClose();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <div className="mt-2 rounded-md bg-muted/50 p-3">
      <ScheduleEditor
        value={value}
        onChange={setDraft}
        wsId={wsId}
        disabled={updateTrigger.isPending}
        onValidityChange={setValid}
      />
      <div className="mt-2.5 flex items-center justify-end gap-1.5">
        <Button
          type="button"
          size="xs"
          variant="ghost"
          className="whitespace-nowrap"
          disabled={updateTrigger.isPending}
          onClick={() => {
            setDraft(null);
            onClose();
          }}
        >
          {common(($) => $.cancel)}
        </Button>
        <Button
          type="button"
          size="xs"
          className="whitespace-nowrap"
          disabled={updateTrigger.isPending || !valid}
          onClick={() => void handleSave()}
        >
          {common(($) => $.save)}
        </Button>
      </div>
    </div>
  );
}

function AgentRoutinePopoverRow({
  wsId,
  routine,
  href,
  onNavigate,
}: {
  wsId: string;
  routine: Autopilot;
  href: string;
  onNavigate: () => void;
}) {
  const { t: tAutopilots } = useT("autopilots");
  const locale = useLocale();
  const updateAutopilot = useUpdateAutopilot();
  const [editingSchedule, setEditingSchedule] = useState(false);
  const canWrite = routine.can_write !== false;
  const active = routine.status === "active";
  const hasSchedule = (routine.trigger_kinds ?? []).includes("schedule");
  const nextRunLabel = active && routine.next_run_at
    ? formatDeadlineClock(routine.next_run_at, locale)
    : canWrite && routine.status === "paused"
      ? tAutopilots(($) => $.status.paused)
      : "";

  return (
    <div
      data-slot="agent-routine-popover-row"
      className={cn(
        "rounded-md px-2 py-1.5 transition-colors",
        editingSchedule ? "bg-surface-hover/60" : "hover:bg-surface-hover/70",
      )}
    >
      <div className="flex items-center justify-between gap-2 text-caption">
        <div className="flex min-w-0 flex-1 flex-col">
          <TruncatedTooltip content={routine.title}>
            <AppLink
              href={href}
              onClick={onNavigate}
              className="min-w-0 truncate text-label font-medium text-foreground hover:underline"
            >
              {routine.title}
            </AppLink>
          </TruncatedTooltip>
          {nextRunLabel && (
            <span
              className={cn(
                "truncate text-micro tabular-nums",
                routine.status === "paused" ? "text-warning" : "text-muted-foreground",
              )}
            >
              {nextRunLabel}
            </span>
          )}
        </div>
        {canWrite ? (
          <div className="flex shrink-0 items-center gap-1.5">
            {hasSchedule && (
              <IconButton
                variant="ghost"
                size="icon-xs"
                className={cn("text-muted-foreground", editingSchedule && "bg-surface-selected text-foreground")}
                label={tAutopilots(($) => $.dialog.section_schedule)}
                aria-expanded={editingSchedule}
                onClick={() => setEditingSchedule((prev) => !prev)}
              >
                <Clock className="size-3" />
              </IconButton>
            )}
            <Switch
              size="sm"
              checked={active}
              disabled={updateAutopilot.isPending}
              aria-label={routine.title}
              onCheckedChange={(checked) => {
                void updateAutopilot
                  .mutateAsync({ id: routine.id, status: checked ? "active" : "paused" })
                  .catch((err) => toast.error(err instanceof Error ? err.message : String(err)));
              }}
            />
          </div>
        ) : (
          <span
            className={cn(
              "shrink-0 whitespace-nowrap text-micro",
              routine.status === "paused" ? "text-warning" : "text-muted-foreground",
            )}
          >
            {routine.status === "paused"
              ? tAutopilots(($) => $.status.paused)
              : tAutopilots(($) => $.status.active)}
          </span>
        )}
      </div>
      {canWrite && editingSchedule && (
        <AgentRoutineScheduleInline
          wsId={wsId}
          routineId={routine.id}
          detailHref={href}
          onNavigate={onNavigate}
          onClose={() => setEditingSchedule(false)}
        />
      )}
    </div>
  );
}

/** Header entry to the conversation's follow-ups (and Agent routines under Multica 1.0). */
export function ChatWakeupHeaderButton({
  sessionId,
  wakeups,
  agentId,
}: {
  sessionId: string;
  wakeups: ChatWakeup[];
  agentId?: string;
}) {
  const { t } = useT("chat");
  const { t: tAutopilots } = useT("autopilots");
  const shell = useAppShell();
  const v1Enabled = Boolean(shell?.v1Enabled);
  const wsId = useWorkspaceId();
  const wsSlug = useWorkspaceSlug();
  const wsPaths = wsSlug ? paths.workspace(wsSlug) : null;
  const [open, setOpen] = useState(false);
  const scrollRef = useRef<HTMLDivElement>(null);
  const fadeStyle = useScrollFade(scrollRef, 16, "vertical");
  const { data: autopilots = [] } = useQuery({
    ...autopilotListOptions(wsId),
    enabled: v1Enabled && !!wsId && !!agentId,
  });
  const agentRoutines = useMemo(
    () =>
      agentId
        ? autopilots.filter(
            (a) => a.status !== "archived" && a.assignee_type === "agent" && a.assignee_id === agentId,
          )
        : [],
    [autopilots, agentId],
  );

  if (wakeups.length === 0 && (!v1Enabled || agentRoutines.length === 0)) return null;
  const activeCount = wakeups.filter((w) => w.status === "active").length;
  const activeRoutineCount = agentRoutines.filter((a) => a.status === "active").length;
  const label = t(($) => $.wakeup.panel_title);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={label}
        className="flex h-7 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground outline-none transition-colors hover:bg-accent data-[popup-open]:bg-accent focus-visible:ring-1 focus-visible:ring-brand"
      >
        <AlarmClock
          aria-hidden
          className={cn("size-3.5", (activeCount > 0 || activeRoutineCount > 0) && "text-brand")}
        />
        {activeCount > 0 && <span className="tabular-nums">{activeCount}</span>}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        side="bottom"
        sideOffset={6}
        aria-label={label}
        className="flex max-h-[min(32rem,var(--available-height))] w-80 flex-col gap-0 overflow-hidden p-1"
      >
        <div ref={scrollRef} style={fadeStyle} className="min-h-0 flex-1 overflow-y-auto">
          <WakeupPanel wakeups={wakeups} sessionId={sessionId} />
          {v1Enabled && agentId && wsPaths && (
            <div className="mt-1.5 border-t border-surface-border px-2 pt-2.5 pb-1.5">
              <div className="flex items-center justify-between gap-2 pb-1.5">
                <span className="inline-flex items-center gap-1.5 text-caption font-medium text-foreground">
                  <Zap aria-hidden className="size-3 text-brand" />
                  <span>{tAutopilots(($) => $.automation.popover.agent_routines)}</span>
                </span>
                <AppLink
                  href={wsPaths.autopilots()}
                  onClick={() => setOpen(false)}
                  className="inline-flex items-center gap-0.5 whitespace-nowrap text-micro text-muted-foreground transition-colors hover:text-foreground"
                >
                  <span>{tAutopilots(($) => $.automation.popover.all_automation)}</span>
                  <ArrowRight aria-hidden className="size-3" />
                </AppLink>
              </div>
              {agentRoutines.length === 0 ? (
                <p className="text-pretty text-micro text-muted-foreground">
                  {tAutopilots(($) => $.automation.popover.agent_routines_empty)}
                </p>
              ) : (
                <div className="flex flex-col gap-0.5">
                  {agentRoutines.slice(0, 4).map((routine) => (
                    <AgentRoutinePopoverRow
                      key={routine.id}
                      wsId={wsId}
                      routine={routine}
                      href={wsPaths.autopilotDetail(routine.id)}
                      onNavigate={() => setOpen(false)}
                    />
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}

/**
 * The input row of a wakeup turn: a divider saying why the agent came back,
 * in place of a message the person never wrote.
 */
export function ChatWakeupDivider({ message, wakeup }: { message: ChatMessage; wakeup: ChatWakeup | undefined }) {
  const { t } = useT("chat");
  const { t: projects } = useT("projects");
  const isProjectCheckin = message.message_kind === "project_checkin";
  let reason = isProjectCheckin ? projects(($) => $.wakeup.project) : t(($) => $.wakeup.divider.generic);
  let suffix = "";
  if (wakeup) {
    const isLastTurn = wakeup.last_task_id === message.task_id;
    if (isLastTurn && wakeup.end_reason === "manual") reason = t(($) => $.wakeup.divider.manual);
    else if (isLastTurn && wakeup.status === "expired") reason = t(($) => $.wakeup.divider.expired);
    else reason = t(($) => $.wakeup.divider[wakeup.kind]);
    suffix = wakeup.title;
  } else if (isProjectCheckin) {
    suffix = formatDeadlineClock(message.created_at);
  }
  return (
    <div data-slot="chat-wakeup-divider" className="flex items-center gap-2 py-1 text-caption text-muted-foreground">
      <span aria-hidden className="h-px flex-1 bg-surface-border" />
      <AlarmClock aria-hidden className="size-3.5 shrink-0 text-brand" />
      <span className="min-w-0 truncate">
        {suffix ? `${reason} · ${suffix}` : reason}
      </span>
      <span aria-hidden className="h-px flex-1 bg-surface-border" />
    </div>
  );
}

/** Quiet inline receipt inside the reply that made a promise (rendered above the reply timestamp). */
export function ChatWakeupCards({
  wakeups,
  hideActiveTiming = false,
}: {
  wakeups: ChatWakeup[];
  /** Hide live countdown/progress on active rows when the bottom strip already displays it. */
  hideActiveTiming?: boolean;
}) {
  const text = useWakeupText();
  const now = useNow();
  if (wakeups.length === 0) return null;
  return (
    <div data-slot="chat-wakeup-cards" className="mt-1.5 flex flex-col gap-1">
      {wakeups.map((w) => {
        const active = w.status === "active";
        const urgent = isWakeupRunningOut(w, now);
        const failed = wakeupReportState(w) === "failed";
        const showMeta = !active || !hideActiveTiming;
        return (
          <div
            key={w.id}
            className="flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground"
          >
            <AlarmClock aria-hidden className={cn("size-3.5 shrink-0", active ? "text-brand" : "text-faint-foreground")} />
            <span className="min-w-0 flex-1 truncate">
              {text.t(($) => $.wakeup.card, { title: w.title })}
            </span>
            {showMeta && (
              <span
                className={cn("shrink-0 tabular-nums", urgent && "text-warning", failed && "text-destructive")}
              >
                {active ? text.timing(w, now) : text.status(w)}
              </span>
            )}
            {failed && <RetryButton wakeup={w} sessionId={w.chat_session_id} />}
          </div>
        );
      })}
    </div>
  );
}

/** Wakeups grouped by the turn that created them, for inline reply receipts. */
export function useWakeupsBySourceTask(wakeups: ChatWakeup[] | undefined) {
  return useMemo(() => {
    const map = new Map<string, ChatWakeup[]>();
    for (const w of wakeups ?? EMPTY) {
      if (!w.source_task_id) continue;
      map.set(w.source_task_id, [...(map.get(w.source_task_id) ?? []), w]);
    }
    return map;
  }, [wakeups]);
}
