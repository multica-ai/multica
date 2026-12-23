"use client";

import { useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, errorCode } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import {
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
} from "@multica/core/autopilots";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspaceSlug } from "@multica/core/paths";
import { projectCheckinOptions } from "@multica/core/projects/queries";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Collapsible, CollapsibleContent } from "@multica/ui/components/ui/collapsible";
import { PopoverTitle } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { useRunProjectCheckin, useUpdateProject } from "@multica/core/projects/mutations";
import { Clock, Moon, RotateCcw, Settings2 } from "@multica/ui/icons";
import { InputGroup, InputGroupAddon, InputGroupTimeInput } from "@multica/ui/components/ui/input-group";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Switch } from "@multica/ui/components/ui/switch";
import { browserTimezone, timezoneOptions } from "../../common/timezone-select";
import { formatInTimeZone } from "../../common/format-in-time-zone";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { failureReasonLabel, FAILURE_REASON_I18N_KEYS } from "../../agents/components/tabs/task-failure";
import { clockInTimeZone } from "../../autopilots/components/automation-time";
import { QuietHoursOverrideControl } from "../../autopilots/components/automation-silence-sheet";
import { cityLabel, TimezonePicker } from "../../autopilots/components/pickers/timezone-picker";
import { RichContent } from "../../rich-content";
import { useLocale, useT } from "../../i18n";
import type { CheckinDailyTime, Project, UpdateProjectRequest } from "@multica/core/types";
import { CheckinInstructionsRow } from "./project-checkin-instructions";
import { PanelPage } from "./project-panel-page";

const INTERVALS = [1800, 3600, 14400, 86400] as const;
const DAILY = 86400;
const DEFAULT_INTERVAL = 14400;
const DEFAULT_DAILY_TIME = "10:00";

export const SETTINGS_PAGE = "settings";
export const BRIEF_PAGE = "brief";

export function intervalOf(project: Project) {
  return INTERVALS.find((seconds) => seconds === project.checkin_interval_seconds) ?? DEFAULT_INTERVAL;
}

export function useCheckinLabel(project: Project) {
  const { t } = useT("projects");
  if (!project.checkin_enabled) {
    return project.checkin_paused_reason === "idle_paused" ? t(($) => $.wakeup.paused) : "";
  }
  const seconds = intervalOf(project);
  return seconds === 86400
    ? t(($) => $.wakeup.daily_checkin)
    : t(($) => $.wakeup.cadence, { interval: t(($) => $.wakeup.intervals[seconds]) });
}

/** Why a check-in could not start. */
export function checkinErrorText(t: ReturnType<typeof useT<"projects">>["t"], error: unknown): string {
  switch (errorCode(error)) {
    case "chat_busy": return t(($) => $.wakeup.busy);
    case "lead_offline": return t(($) => $.wakeup.offline);
    case "checkin_unavailable": return t(($) => $.wakeup.unavailable);
    case "checkin_forbidden": return t(($) => $.wakeup.no_permission);
    default: return t(($) => $.wakeup.failed);
  }
}

/** The schedule, the latest check-in and what may be done about them, for every page of the card. */
export function useProjectCheckin(project: Project) {
  const { t } = useT("projects");
  const locale = useLocale();
  const wsId = useWorkspaceId();
  const wsSlug = useWorkspaceSlug();
  const { data: workspaces = [] } = useQuery({ ...workspaceListOptions(), enabled: Boolean(wsSlug) });
  const workspace = wsSlug ? workspaces.find((w) => w.slug === wsSlug) : undefined;
  const workspaceQuiet = parseWorkspaceAutomationSettings(workspace?.settings).quietHours;
  const update = useUpdateProject();
  const sessionId = project.channel_checkin ? project.id : project.chat_session_id ?? "";
  const closed = !!project.archived_at || project.status === "completed" || project.status === "cancelled";
  const status = useQuery(projectCheckinOptions(wsId, project.id, closed ? "" : sessionId));
  const start = useRunProjectCheckin(project.id, sessionId);
  const forbidden = status.error instanceof ApiError && [403, 404].includes(status.error.status);
  // Never show a cached brief after a permission change or while reopening.
  const run = status.isFetchedAfterMount && !status.isError ? status.data : undefined;
  const running = start.isPending || run?.status === "running";
  const scheduled = Boolean(project.checkin_enabled) && !update.isPending ? run : undefined;
  const { hours } = resolveEffectiveQuietHours(project.checkin_quiet_hours, workspaceQuiet);
  const interval = intervalOf(project);
  const dailyZone = interval === DAILY ? project.checkin_daily_time?.timezone : undefined;
  const disabled = update.isPending || closed || forbidden || !sessionId;

  return {
    sessionId, closed, forbidden, disabled, status, start, run, running, workspaceQuiet,
    locked: closed || forbidden,
    enabled: Boolean(project.checkin_enabled),
    interval,
    next: formatDeadlineClock(scheduled?.next_at, locale),
    scheduleZone: dailyZone ?? (hours?.enabled ? hours.timezone : undefined),
    overdue: scheduled?.overdue,
    quiet: hours?.enabled && scheduled?.quiet,
    /** Sends only what changed: a new frequency must not turn check-ins on or forget why they paused. */
    save(change: UpdateProjectRequest) {
      if (disabled) return;
      void update
        .mutateAsync({ id: project.id, expected_lead_agent_id: project.lead_agent_id, ...change })
        .catch(() => toast.error(t(($) => $.wakeup.update_failed)));
    },
  };
}

type Checkin = ReturnType<typeof useProjectCheckin>;
type Tone = "muted" | "warning" | "destructive";
const TONES: Record<Tone, string> = {
  muted: "text-muted-foreground",
  warning: "text-warning",
  destructive: "text-destructive",
};

/** What the latest check-in came to. */
function useLatestCheckin(project: Project, { run, running, status, start }: Checkin) {
  const { t } = useT("projects");
  const { t: agents } = useT("agents");
  const locale = useLocale();
  // An error belongs to the run that was on screen when it was asked for.
  const error = running || start.context?.previousRunAt !== run?.at ? null : start.error;
  const refresh = status.isError || run?.status === "unknown";
  const time = formatDeadlineClock(run?.at, locale);
  const result = (text: string, tone: Tone = "muted", retry = tone !== "muted") => ({ text, tone, retry, refresh, error });

  if (refresh) return result(t(($) => $.wakeup.status_failed), "muted", true);
  if (error) {
    const code = errorCode(error);
    return result(checkinErrorText(t, error), code === "lead_offline" ? "warning" : code === "chat_busy" ? "muted" : "destructive", true);
  }
  if (!run) return result("");
  if (run.status === "running") return result(t(($) => $.wakeup.started, { time }));
  // Any later run, manual ones included, replaces a skipped outcome.
  if (project.checkin_last_outcome === "skipped_offline") return result(t(($) => $.wakeup.offline), "warning");
  if (project.checkin_last_outcome === "skipped_no_change") {
    const checked = formatDeadlineClock(project.checkin_last_checked_at, locale);
    const same = t(($) => $.wakeup.outcomes.skipped_no_change);
    return result(checked ? `${t(($) => $.wakeup.last, { time: checked })} · ${same}` : same);
  }
  const stamp = run.manual ? t(($) => $.wakeup.manual, { time }) : t(($) => $.wakeup.last, { time });
  switch (run.status) {
    case "idle": return result(t(($) => $.wakeup.description));
    case "silent": return result(`${stamp} · ${t(($) => $.wakeup.outcomes.checked_in_silent)}`);
    case "reported": return result(stamp);
    case "offline": return result(t(($) => $.wakeup.offline), "warning");
    case "cancelled": return result(t(($) => $.wakeup.cancelled), "muted", true);
    case "timeout": return result(t(($) => $.wakeup.timeout), "destructive");
    case "failed":
      return result(
        run.failure_reason && Object.hasOwn(FAILURE_REASON_I18N_KEYS, run.failure_reason)
          ? t(($) => $.wakeup.failed_reason, { reason: failureReasonLabel(run.failure_reason, agents) })
          : t(($) => $.wakeup.failed),
        "destructive",
      );
    default: return result(t(($) => $.wakeup.status_failed), "muted", true);
  }
}

/**
 * When a Daily check-in runs. One that never got a time keeps its own moment,
 * so show that until someone picks another.
 */
function DailyTimeControl({ value, nextAt, disabled, onSave }: {
  value: CheckinDailyTime | null | undefined;
  nextAt: string | null | undefined;
  disabled: boolean;
  onSave: (next: CheckinDailyTime) => void;
}) {
  const { t } = useT("autopilots");
  const [draft, setDraft] = useState<string>();
  const timezone = value?.timezone ?? browserTimezone();
  const saved = value?.time ?? (clockInTimeZone(nextAt ?? "", timezone) || DEFAULT_DAILY_TIME);

  function commit() {
    if (draft && draft !== saved && !disabled) onSave({ time: draft, timezone });
    setDraft(undefined);
  }

  return (
    <div className="flex items-center gap-1 pt-2">
      <span className="mr-auto text-label text-foreground">{t(($) => $.schedule_editor.time_label)}</span>
      <TimezonePicker
        className="h-7 w-auto min-w-0 max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
        value={timezone}
        options={timezoneOptions(timezone)}
        disabled={disabled}
        ariaLabel={t(($) => $.schedule_editor.a11y.timezone)}
        onChange={(next) => {
          if (next !== timezone) onSave({ time: draft ?? saved, timezone: next });
        }}
      />
      <InputGroup
        className="h-7 w-24 shrink-0 rounded-md"
        onBlur={(e) => {
          if (!e.currentTarget.contains(e.relatedTarget)) commit();
        }}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            commit();
          }
        }}
      >
        <InputGroupAddon className="pl-2 pr-0">
          <Clock className="size-3.5 text-muted-foreground" />
        </InputGroupAddon>
        <InputGroupTimeInput
          className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
          disabled={disabled}
          showIcon={false}
          value={draft ?? saved}
          hourLabel={t(($) => $.schedule_editor.a11y.fixed_hour)}
          minuteLabel={t(($) => $.schedule_editor.a11y.fixed_minute)}
          onChange={setDraft}
        />
      </InputGroup>
    </div>
  );
}

/** The first screen's check-in block: when it runs next, what it last said, and its switch. */
export function CheckinSummary({ project, checkin, canRun, onSettings, onBrief }: {
  project: Project;
  checkin: Checkin;
  /** False for a private check-in that reports to someone else. */
  canRun: boolean;
  onSettings: () => void;
  onBrief: (brief: { title: string; content: string }) => void;
}) {
  const { t } = useT("projects");
  const { t: autopilots } = useT("autopilots");
  const locale = useLocale();
  const { run, running, status, start, enabled, interval, next, closed, locked, disabled } = checkin;
  const latest = useLatestCheckin(project, checkin);
  const cadence = interval === DAILY
    ? t(($) => $.wakeup.intervals[DAILY])
    : t(($) => $.wakeup.every, { interval: t(($) => $.wakeup.intervals[interval]) });
  const nextRun = next && autopilots(($) => $.automation.popover.next_run, { time: next });

  let schedule: ReactNode = [cadence, nextRun].filter(Boolean).join(" · ");
  if (project.archived_at) schedule = t(($) => $.wakeup.archived);
  else if (closed) schedule = t(($) => $.wakeup.closed);
  else if (checkin.forbidden) schedule = `${cadence} · ${t(($) => $.wakeup.no_permission)}`;
  else if (!enabled) {
    schedule = project.checkin_paused_reason === "idle_paused"
      ? t(($) => $.wakeup.idle)
      : `${cadence} · ${t(($) => $.wakeup.off)}`;
  } else if (checkin.quiet) {
    schedule = (
      <>
        <Moon aria-hidden className="mr-1 inline size-3 align-[-1.5px]" />
        {[t(($) => $.wakeup.quiet_active), nextRun].filter(Boolean).join(" · ")}
      </>
    );
  } else if (checkin.overdue) {
    schedule = <>{cadence} · <span className="text-warning">{t(($) => $.wakeup.overdue)}</span></>;
  }

  return (
    <section className="p-1.5">
      <div className={cn("flex min-w-0 items-center gap-2 rounded-md px-2 py-1.5 transition-colors", !locked && "hover:bg-surface-hover")}>
        <div className="min-w-0 flex-1">
          <PopoverTitle className="truncate text-label font-medium text-foreground">{t(($) => $.wakeup.project)}</PopoverTitle>
          <p className="text-pretty text-caption text-muted-foreground tabular-nums">{schedule}</p>
        </div>
        {!locked && (
          <IconButton
            size="icon-xs"
            data-panel-page={SETTINGS_PAGE}
            className="shrink-0 text-muted-foreground"
            label={t(($) => $.wakeup.settings)}
            onClick={onSettings}
          >
            <Settings2 aria-hidden />
          </IconButton>
        )}
        <Switch
          checked={enabled}
          disabled={disabled}
          aria-label={t(($) => $.wakeup.automatic)}
          data-testid="project-checkin-popover-switch"
          onCheckedChange={(checked) => checkin.save({ checkin_enabled: checked, checkin_interval_seconds: interval })}
        />
      </div>
      {!locked && canRun && (
        <div className="flex min-h-7 items-center justify-between gap-2 px-2">
          <div role="status" className={cn("min-w-0 text-pretty text-caption tabular-nums", TONES[latest.tone])}>
            {latest.text}
            {run?.brief && !latest.error && !running && (
              <button
                type="button"
                data-panel-page={BRIEF_PAGE}
                className="ml-2 rounded-xs text-brand outline-none hover:underline focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                onClick={() => onBrief({
                  title: t(($) => $.wakeup.brief_title, { time: formatDeadlineClock(run.at, locale) }),
                  content: run.brief ?? "",
                })}
              >
                {t(($) => $.wakeup.view_brief)}
              </button>
            )}
          </div>
          <Button
            data-testid="project-checkin-run"
            variant="ghost"
            size="xs"
            className="-mr-2 shrink-0 whitespace-nowrap font-normal text-muted-foreground"
            disabled={disabled || running || (!run && !latest.refresh) || (latest.refresh && status.isFetching)}
            onClick={() => {
              if (latest.refresh) void status.refetch();
              else start.mutate();
            }}
          >
            {running ? <Spinner aria-hidden className="size-3" /> : latest.retry && <RotateCcw aria-hidden />}
            {running ? t(($) => $.wakeup.running) : latest.retry ? t(($) => $.wakeup.retry) : t(($) => $.wakeup.run_now)}
          </Button>
        </div>
      )}
      {!locked && project.channel_checkin === false && checkin.sessionId && (
        <p className="px-2 pt-0.5 pb-1 text-balance text-caption text-muted-foreground">{t(($) => $.channel.legacyCheckin)}</p>
      )}
    </section>
  );
}

export function CheckinBriefPage({ title, content, onBack }: { title: string; content: string; onBack: () => void }) {
  return (
    <PanelPage title={title} onBack={onBack}>
      <div className="max-h-[22rem] overflow-y-auto p-3">
        <RichContent content={content} density="compact" phase="settled" />
      </div>
    </PanelPage>
  );
}

/** Everything about the schedule. It can be prepared while check-ins are off, without turning them on. */
export function CheckinSettingsPage({ project, checkin, instructionsDraft, onEditInstructions, onBack }: {
  project: Project;
  checkin: Checkin;
  instructionsDraft: string | undefined;
  onEditInstructions: () => void;
  onBack: () => void;
}) {
  const { t } = useT("projects");
  const { t: autopilots } = useT("autopilots");
  const reduceMotion = useReducedMotion();
  const locale = useLocale();
  const { interval, disabled, next, scheduleZone, overdue, save } = checkin;
  const localZone = browserTimezone();
  // Keep the two lines in the layout while saving, but hide the old times until the server replies.
  const nextAt = checkin.enabled && !checkin.run?.overdue ? checkin.run?.next_at : undefined;
  const compareZones = nextAt && scheduleZone && scheduleZone !== localZone;
  const nextRun = overdue
    ? t(($) => $.wakeup.overdue)
    : next && autopilots(($) => $.automation.popover.next_run, { time: next });
  // The cached state is enough here, and keeps the row focusable on the way back from its page.
  const saved = checkin.status.isError ? undefined : checkin.status.data;
  return (
    <PanelPage
      title={t(($) => $.wakeup.settings)}
      aside={!compareZones && nextRun}
      onBack={onBack}
    >
      <section className="p-3">
        <Tabs
          value={interval}
          onValueChange={(value) => {
            const seconds = Number(value);
            const pickTime = seconds === DAILY && !project.checkin_daily_time;
            save({
              checkin_interval_seconds: seconds,
              ...(pickTime && { checkin_daily_time: { time: DEFAULT_DAILY_TIME, timezone: browserTimezone() } }),
            });
          }}
        >
          <TabsList aria-label={t(($) => $.wakeup.frequency)} className="w-full">
            {INTERVALS.map((seconds) => (
              <TabsTrigger
                key={seconds}
                value={seconds}
                disabled={disabled}
                data-testid={`project-checkin-interval-${seconds}`}
                className="min-w-0 whitespace-nowrap px-1 text-caption font-normal data-active:font-medium"
              >
                {t(($) => $.wakeup.intervals[seconds])}
              </TabsTrigger>
            ))}
          </TabsList>
        </Tabs>
        <Collapsible open={interval === DAILY}>
          <CollapsibleContent className={reduceMotion ? "transition-none" : undefined}>
            <DailyTimeControl
              value={project.checkin_daily_time}
              nextAt={project.checkin_next_at}
              disabled={disabled}
              onSave={(daily) => save({ checkin_interval_seconds: DAILY, checkin_daily_time: daily })}
            />
          </CollapsibleContent>
        </Collapsible>
        <QuietHoursOverrideControl
          compact
          value={project.checkin_quiet_hours ?? null}
          workspaceDefault={checkin.workspaceQuiet}
          disabled={disabled}
          onSave={(value) => save({ checkin_quiet_hours: value })}
        />
        <CheckinInstructionsRow
          saved={saved && project.channel_checkin === false ? { default_instructions: saved.default_instructions, instructions: "" } : saved}
          draft={instructionsDraft}
          onOpen={onEditInstructions}
        />
        {compareZones && (
          <div className={cn("mt-2 text-pretty text-caption text-muted-foreground tabular-nums", !next && "invisible")}>
            <p>{t(($) => $.wakeup.next_checkin, { time: formatInTimeZone(nextAt, scheduleZone, locale) })} · {cityLabel(scheduleZone)}</p>
            <p>{t(($) => $.wakeup.local_time, { time: formatInTimeZone(nextAt, localZone, locale) })} · {cityLabel(localZone)}</p>
          </div>
        )}
      </section>
    </PanelPage>
  );
}
