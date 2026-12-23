"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ApiError, errorCode } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import {
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
} from "@multica/core/autopilots";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { projectCheckinOptions } from "@multica/core/projects/queries";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { toast } from "sonner";
import { useRunProjectCheckin, useUpdateProject } from "@multica/core/projects/mutations";
import { ArrowRight, Clock, Moon } from "@multica/ui/icons";
import { InputGroup, InputGroupAddon, InputGroupTimeInput } from "@multica/ui/components/ui/input-group";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Switch } from "@multica/ui/components/ui/switch";
import { browserTimezone, timezoneOptions } from "../../common/timezone-select";
import { formatInTimeZone } from "../../common/format-in-time-zone";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { failureReasonLabel, FAILURE_REASON_I18N_KEYS } from "../../agents/components/tabs/task-failure";
import { clockInTimeZone } from "../../autopilots/components/automation-time";
import { QuietHoursOverrideControl } from "../../autopilots/components/automation-silence-sheet";
import { TimezonePicker } from "../../autopilots/components/pickers/timezone-picker";
import { AppLink } from "../../navigation";
import { RichContent } from "../../rich-content";
import { useLocale, useT } from "../../i18n";
import type { CheckinDailyTime, Project, ProjectCheckinStatus } from "@multica/core/types";
import { CheckinInstructionsRow } from "./project-checkin-instructions";

const INTERVALS = [1800, 3600, 14400, 86400] as const;
const DAILY = 86400;
const DEFAULT_INTERVAL = 14400;
const DEFAULT_DAILY_TIME = "10:00";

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
    case "lead_offline": return t(($) => $.wakeup.outcomes.skipped_offline);
    case "checkin_unavailable":
    case "checkin_forbidden": return t(($) => $.wakeup.unavailable);
    default: return t(($) => $.wakeup.failed);
  }
}

function useCheckinFeedback(run: ProjectCheckinStatus | undefined, error: unknown) {
  const { t } = useT("projects");
  const { t: agents } = useT("agents");
  const time = formatDeadlineClock(run?.at, useLocale());
  if (error) return checkinErrorText(t, error);
  if (!run || run.status === "idle") return "";
  const stamp = run.manual ? t(($) => $.wakeup.manual, { time }) : t(($) => $.wakeup.last, { time });
  switch (run.status) {
    case "running": return run.manual ? stamp : t(($) => $.wakeup.started, { time });
    case "silent": return `${stamp} · ${t(($) => $.wakeup.outcomes.checked_in_silent)}`;
    case "reported": return stamp;
    case "offline": return t(($) => $.wakeup.outcomes.skipped_offline);
    case "cancelled": return t(($) => $.wakeup.cancelled);
    case "timeout": return t(($) => $.wakeup.timeout);
    case "failed":
      return run.failure_reason && Object.hasOwn(FAILURE_REASON_I18N_KEYS, run.failure_reason)
        ? failureReasonLabel(run.failure_reason, agents)
        : t(($) => $.wakeup.failed);
    default: return t(($) => $.wakeup.status_failed);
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
    <div className="flex items-center gap-2 pt-2">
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
      <TimezonePicker
        className="-ml-1 h-7 w-auto min-w-0 max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
        value={timezone}
        options={timezoneOptions(timezone)}
        disabled={disabled}
        ariaLabel={t(($) => $.schedule_editor.a11y.timezone)}
        onChange={(next) => {
          if (next !== timezone) onSave({ time: draft ?? saved, timezone: next });
        }}
      />
    </div>
  );
}

export function ProjectCheckinSection({ project, canRun = true, instructionsDraft, onEditInstructions }: {
  canRun?: boolean;
  project: Project;
  instructionsDraft: string | undefined;
  onEditInstructions: () => void;
}) {
  const { t } = useT("projects");
  const { t: tAutopilots } = useT("autopilots");
  const reduceMotion = useReducedMotion();
  const locale = useLocale();
  const wsSlug = useWorkspaceSlug();
  const { data: workspaces = [] } = useQuery({
    ...workspaceListOptions(),
    enabled: Boolean(wsSlug),
  });
  const workspace = wsSlug ? workspaces.find((w) => w.slug === wsSlug) ?? null : null;
  const wsPaths = wsSlug ? paths.workspace(wsSlug) : null;
  const wsSettings = parseWorkspaceAutomationSettings(workspace?.settings);
  const update = useUpdateProject();
  const enabled = Boolean(project.checkin_enabled);
  const interval = intervalOf(project);
  const sessionId = project.channel_checkin ? project.id : project.chat_session_id ?? "";
  const closed = !!project.archived_at || project.status === "completed" || project.status === "cancelled";
  const wsId = useWorkspaceId();
  const status = useQuery(projectCheckinOptions(wsId, project.id, closed ? "" : sessionId));
  const start = useRunProjectCheckin(project.id, sessionId);
  const forbidden = status.error instanceof ApiError && [403, 404].includes(status.error.status);
  const disabled = update.isPending || closed || forbidden || !sessionId;
  // Never show a cached brief after a permission change or while reopening.
  const run = status.isFetchedAfterMount && !status.isError ? status.data : undefined;
  const saved = status.isError ? undefined : status.data;
  const running = start.isPending || run?.status === "running";
  const issue = running || start.context?.previousRunAt !== run?.at ? null : start.error;
  const refresh = status.isError || run?.status === "unknown";
  const retry = refresh || !!issue || ["offline", "failed", "cancelled", "timeout"].includes(run?.status ?? "");
  const feedback = useCheckinFeedback(start.isPending ? undefined : run, issue);
  const { hours } = resolveEffectiveQuietHours(project.checkin_quiet_hours, wsSettings.quietHours);
  const dailyTime = interval === DAILY ? project.checkin_daily_time : null;
  const zone = dailyTime?.timezone ?? (hours?.enabled ? hours.timezone : undefined);
  const otherZone = !!zone && zone !== browserTimezone();
  const localNext = otherZone && run?.next_at
    ? formatInTimeZone(run.next_at, undefined, locale)
    : formatDeadlineClock(run?.next_at, locale);
  const next = otherZone && run?.next_at ? formatInTimeZone(run.next_at, zone, locale) : localNext;
  const overdue = !update.isPending && run?.overdue;
  const lastScheduled = project.checkin_last_outcome;
  const checkedAt = formatDeadlineClock(project.checkin_last_checked_at, locale);
  const lastSkip = lastScheduled === "skipped_offline" || lastScheduled === "skipped_no_change"
    ? t(($) => $.wakeup.outcomes[lastScheduled])
    : "";

  function save(checked: boolean, seconds: number, daily?: CheckinDailyTime) {
    if (disabled || (checked === enabled && seconds === interval && !daily)) return;
    void update.mutateAsync({
      id: project.id,
      expected_lead_agent_id: project.lead_agent_id,
      checkin_enabled: checked,
      checkin_interval_seconds: seconds,
      ...(daily && { checkin_daily_time: daily }),
    }).catch(() => toast.error(t(($) => $.wakeup.update_failed)));
  }

  return (
    <section className="shrink-0 border-t border-surface-border p-4">
      <p className="mb-2 text-caption text-muted-foreground">{project.channel_checkin ? t(($) => $.channel.checkin) : t(($) => $.channel.legacyCheckin)}</p>
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-balance text-label font-medium text-foreground">{t(($) => $.wakeup.project)}</h3>
        {canRun && !closed && !forbidden && (
          <Button
            data-testid="project-checkin-run"
            variant="outline"
            size="sm"
            className="min-w-[68px] justify-center gap-1.5 whitespace-nowrap px-2 text-caption font-normal"
            disabled={disabled || running || (!run && !refresh) || (refresh && status.isFetching)}
            onClick={() => {
              if (refresh) void status.refetch();
              else start.mutate();
            }}
          >
            {running && <Spinner aria-hidden className="size-3" />}
            {running ? t(($) => $.wakeup.running) : retry ? t(($) => $.wakeup.retry) : t(($) => $.wakeup.run_now)}
          </Button>
        )}
      </div>
      <div role="status" className="mt-1.5 text-pretty text-caption leading-relaxed text-muted-foreground tabular-nums">
        {closed || forbidden ? t(($) => $.wakeup.unavailable) : refresh ? t(($) => $.wakeup.status_failed)
          : feedback || (running ? t(($) => $.wakeup.running) : t(($) => $.wakeup.description))}
        {run?.brief && !issue && !running && (
          <Collapsible key={run.message_id} className="inline">
            <CollapsibleTrigger className="ml-2 text-brand hover:underline">
              {t(($) => $.wakeup.view_brief)}
            </CollapsibleTrigger>
            {/* Keep the natural height until close instead of rounding to scrollHeight for one frame. */}
            <CollapsibleContent className={reduceMotion ? "h-auto transition-none" : undefined}>
              <div className="pt-2 text-foreground">
                <RichContent content={run.brief} density="compact" phase="settled" />
              </div>
            </CollapsibleContent>
          </Collapsible>
        )}
      </div>
      <div className="mt-3 flex items-center justify-between gap-2">
        <span className="text-label text-foreground">{t(($) => $.wakeup.automatic)}</span>
        <Switch
          checked={enabled}
          disabled={disabled}
          aria-label={t(($) => $.wakeup.automatic)}
          data-testid="project-checkin-popover-switch"
          onCheckedChange={(checked) => save(checked, interval)}
        />
      </div>
      {!enabled && project.checkin_paused_reason === "idle_paused" && (
        <p className="mt-1.5 text-pretty text-caption text-muted-foreground">{t(($) => $.wakeup.idle)}</p>
      )}
      {enabled && (
        <>
          <Tabs
            value={interval}
            onValueChange={(value) => {
              const seconds = Number(value);
              const pickTime = seconds === DAILY && interval !== DAILY && !project.checkin_daily_time;
              save(true, seconds, pickTime ? { time: DEFAULT_DAILY_TIME, timezone: browserTimezone() } : undefined);
            }}
            className="mt-3"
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
                onSave={(daily) => save(true, DAILY, daily)}
              />
            </CollapsibleContent>
          </Collapsible>
          <QuietHoursOverrideControl
            compact
            value={project.checkin_quiet_hours ?? null}
            workspaceDefault={wsSettings.quietHours}
            disabled={disabled}
            onSave={(value) => {
              void update.mutateAsync({ id: project.id, expected_lead_agent_id: project.lead_agent_id, checkin_quiet_hours: value })
                .catch(() => toast.error(t(($) => $.wakeup.update_failed)));
            }}
          />
        </>
      )}
      {!closed && !forbidden && (
        // The cached state is enough here, and keeps the row focusable on the way back from its page.
        <CheckinInstructionsRow
          saved={saved && project.channel_checkin === false ? { default_instructions: saved.default_instructions, instructions: "" } : saved}
          draft={instructionsDraft}
          onOpen={onEditInstructions}
        />
      )}
      {enabled && (
        <div className="mt-2 flex flex-wrap justify-between gap-x-2 gap-y-1 text-caption text-muted-foreground tabular-nums">
          <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-1">
            {hours?.enabled && run?.quiet && !update.isPending && (
              <span className="inline-flex items-center gap-1 whitespace-nowrap">
                <Moon aria-hidden className="size-3.5" />{t(($) => $.wakeup.quiet_active)}
              </span>
            )}
            {overdue ? t(($) => $.wakeup.overdue) : next && !update.isPending
              ? t(($) => $.wakeup.next_checkin, { time: next })
              : t(($) => $.wakeup.scheduled)}
            {otherZone && localNext && !overdue && !update.isPending && (
              <span>({t(($) => $.wakeup.local_time, { time: localNext })})</span>
            )}
          </span>
          {lastSkip && !running && !update.isPending && (
            <span>
              {lastScheduled === "skipped_no_change" && checkedAt && `${t(($) => $.wakeup.last, { time: checkedAt })} · `}
              {lastSkip}
            </span>
          )}
        </div>
      )}
      {wsPaths && (
        <div className="mt-3 flex items-center justify-end border-t border-surface-border/70 pt-3">
          <AppLink
            href={wsPaths.autopilots()}
            className="inline-flex items-center gap-1 whitespace-nowrap text-micro text-muted-foreground transition-colors hover:text-foreground"
          >
            <span>{tAutopilots(($) => $.automation.popover.all_automation)}</span>
            <ArrowRight aria-hidden className="size-3" />
          </AppLink>
        </div>
      )}
    </section>
  );
}
