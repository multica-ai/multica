"use client";

import { useQuery } from "@tanstack/react-query";
import { ApiError, errorCode } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { projectCheckinOptions } from "@multica/core/projects/queries";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { toast } from "sonner";
import { useRunProjectCheckin, useUpdateProject } from "@multica/core/projects/mutations";
import { useState } from "react";
import { InputGroup, InputGroupAddon, InputGroupTimeInput } from "@multica/ui/components/ui/input-group";
import { TimezonePicker } from "../../autopilots/components/pickers/timezone-picker";
import { browserTimezone, timezoneOptions } from "../../common/timezone-select";
import { formatInTimeZone } from "../../common/format-in-time-zone";
import { CalendarClock, Clock, Moon } from "@multica/ui/icons";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Switch } from "@multica/ui/components/ui/switch";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { failureReasonLabel, FAILURE_REASON_I18N_KEYS } from "../../agents/components/tabs/task-failure";
import { RichContent } from "../../rich-content";
import { useLocale, useT } from "../../i18n";
import type { CheckinQuietHours, Project, ProjectCheckinStatus } from "@multica/core/types";

const INTERVALS = [1800, 3600, 14400, 86400] as const;
const DEFAULT_INTERVAL = 14400;

function intervalOf(project: Project) {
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

// The compact project page has no workbench header. Keep the dialog outside
// the menu so closing the menu cannot unmount an in-flight request.
export function ProjectCheckinMenuItem({ disabled, onOpen }: { disabled: boolean; onOpen: () => void }) {
  const { t } = useT("projects");
  return (
    <DropdownMenuItem disabled={disabled} data-testid="project-checkin-menu" onClick={onOpen}>
      <CalendarClock className="size-3.5" />
      {t(($) => $.wakeup.project)}
    </DropdownMenuItem>
  );
}

export function ProjectCheckinDialog({ project, open, onOpenChange }: {
  project: Project;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="gap-0 p-0">
        <ProjectCheckinSection project={project} dialog />
      </DialogContent>
    </Dialog>
  );
}

function useCheckinFeedback(run: ProjectCheckinStatus | undefined, error: unknown) {
  const { t } = useT("projects");
  const { t: agents } = useT("agents");
  const time = formatDeadlineClock(run?.at, useLocale());
  if (error) {
    switch (errorCode(error)) {
      case "chat_busy": return t(($) => $.wakeup.busy);
      case "lead_offline": return t(($) => $.wakeup.outcomes.skipped_offline);
      case "checkin_unavailable":
      case "checkin_forbidden": return t(($) => $.wakeup.unavailable);
      default: return t(($) => $.wakeup.failed);
    }
  }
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

export function ProjectCheckinSection({ project, dialog = false }: { project: Project; dialog?: boolean }) {
  const { t } = useT("projects");
  const reduceMotion = useReducedMotion();
  const locale = useLocale();
  const update = useUpdateProject();
  const enabled = Boolean(project.checkin_enabled);
  const interval = intervalOf(project);
  const sessionId = project.chat_session_id ?? "";
  const closed = !!project.archived_at || project.status === "completed" || project.status === "cancelled";
  const wsId = useWorkspaceId();
  const status = useQuery(projectCheckinOptions(wsId, project.id, closed ? "" : sessionId));
  const start = useRunProjectCheckin(project.id, sessionId);
  const forbidden = status.error instanceof ApiError && [403, 404].includes(status.error.status);
  const disabled = update.isPending || closed || forbidden || !sessionId;
  // Never show a cached brief after a permission change or while reopening.
  const run = status.isFetchedAfterMount && !status.isError ? status.data : undefined;
  const running = start.isPending || run?.status === "running";
  const issue = running || start.context?.previousRunAt !== run?.at ? null : start.error;
  const refresh = status.isError || run?.status === "unknown";
  const retry = refresh || !!issue || ["offline", "failed", "cancelled", "timeout"].includes(run?.status ?? "");
  const feedback = useCheckinFeedback(start.isPending ? undefined : run, issue);
  const hours = project.checkin_quiet_hours;
  const otherZone = hours?.enabled && hours.timezone !== browserTimezone();
  const localNext = otherZone && run?.next_at
    ? formatInTimeZone(run.next_at, undefined, locale)
    : formatDeadlineClock(run?.next_at, locale);
  const next = otherZone && run?.next_at ? formatInTimeZone(run.next_at, hours.timezone, locale) : localNext;
  const overdue = !update.isPending && run?.overdue;
  const Title = dialog ? DialogTitle : "h3";
  const lastScheduled = project.checkin_last_outcome;
  const checkedAt = formatDeadlineClock(project.checkin_last_checked_at, locale);
  const lastSkip = lastScheduled === "skipped_offline" || lastScheduled === "skipped_no_change"
    ? t(($) => $.wakeup.outcomes[lastScheduled])
    : "";

  function save(checked: boolean, seconds: number) {
    if (disabled || (checked === enabled && seconds === interval)) return;
    void update.mutateAsync({
      id: project.id,
      checkin_enabled: checked,
      checkin_interval_seconds: seconds,
    }).catch(() => toast.error(t(($) => $.wakeup.update_failed)));
  }

  return (
    <section className={cn("shrink-0 p-3.5", !dialog && "border-t border-surface-border")}>
      <div className={cn("flex items-center justify-between gap-2", dialog && "pr-8")}>
        <Title className="text-label font-medium text-foreground">{t(($) => $.wakeup.project)}</Title>
        {!closed && !forbidden && (
          <Button
            data-testid="project-checkin-run"
            variant="outline"
            size="sm"
            className="gap-1.5 px-2 text-caption font-normal"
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
      <div role="status" className="mt-1 text-caption leading-relaxed text-muted-foreground tabular-nums">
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
      <div className="mt-3.5 flex items-center justify-between gap-2">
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
        <p className="mt-1 text-caption text-muted-foreground">{t(($) => $.wakeup.idle)}</p>
      )}
      {enabled && (
        <>
          <Tabs value={interval} onValueChange={(value) => save(true, Number(value))} className="mt-2.5">
            <TabsList aria-label={t(($) => $.wakeup.frequency)} className="w-full">
              {INTERVALS.map((seconds) => (
                <TabsTrigger
                  key={seconds}
                  value={seconds}
                  disabled={disabled}
                  data-testid={`project-checkin-interval-${seconds}`}
                  className="min-w-0 px-1 text-caption font-normal data-active:font-medium"
                >
                  {t(($) => $.wakeup.intervals[seconds])}
                </TabsTrigger>
              ))}
            </TabsList>
          </Tabs>
          <QuietHoursControl
            hours={hours}
            disabled={disabled}
            save={(value) => {
              void update.mutateAsync({ id: project.id, checkin_quiet_hours: value })
                .catch(() => toast.error(t(($) => $.wakeup.update_failed)));
            }}
          />
          <div className="mt-2.5 flex flex-wrap justify-between gap-x-2 gap-y-1 text-caption text-muted-foreground tabular-nums">
            <span className="inline-flex flex-wrap items-center gap-x-1.5 gap-y-1">
              {hours?.enabled && run?.quiet && !update.isPending && (
                <span className="inline-flex items-center gap-1">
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
        </>
      )}
    </section>
  );
}

function QuietHoursControl({ hours, disabled, save }: {
  hours?: CheckinQuietHours;
  disabled: boolean;
  save: (value: CheckinQuietHours) => void;
}) {
  const { t } = useT("projects");
  const { t: schedule } = useT("autopilots");
  const reduceMotion = useReducedMotion();
  const saved = hours ?? { enabled: false, start: "23:00", end: "08:00", timezone: browserTimezone() };
  const [draft, setDraft] = useState<Pick<CheckinQuietHours, "start" | "end">>();
  const { start, end } = draft ?? saved;
  const equal = start === end;

  function commit() {
    if (!draft || equal || disabled) return;
    if (start !== saved.start || end !== saved.end) save({ ...saved, start, end });
    setDraft(undefined);
  }

  return (
    <Collapsible open={saved.enabled}>
      <div className="mt-3.5 flex items-center justify-between gap-2">
        <span className="text-label text-foreground">{t(($) => $.wakeup.quiet_hours)}</span>
        <Switch
          checked={saved.enabled}
          disabled={disabled}
          aria-label={t(($) => $.wakeup.quiet_hours)}
          data-testid="project-quiet-hours"
          onCheckedChange={(enabled) => {
            setDraft(undefined);
            save({ ...saved, enabled });
          }}
        />
      </div>
      <CollapsibleContent className={reduceMotion ? "transition-none" : undefined}>
        <div className="flex flex-wrap items-center gap-2 pt-2.5">
          <InputGroup
            className="h-7 min-w-[174px] flex-1 rounded-md"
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
              value={start}
              hourLabel={schedule(($) => $.schedule_editor.a11y.window_start_hour)}
              minuteLabel={schedule(($) => $.schedule_editor.a11y.window_start_minute)}
              onChange={(value) => setDraft({ start: value, end })}
            />
            <span className="text-caption text-muted-foreground">{start > end ? t(($) => $.wakeup.overnight) : "–"}</span>
            <InputGroupTimeInput
              className="gap-0 px-1 [&_input]:w-5 [&_input]:text-label"
              disabled={disabled}
              showIcon={false}
              value={end}
              hourLabel={schedule(($) => $.schedule_editor.a11y.window_end_hour)}
              minuteLabel={schedule(($) => $.schedule_editor.a11y.window_end_minute)}
              onChange={(value) => setDraft({ start, end: value })}
            />
          </InputGroup>
          <TimezonePicker
            className="h-7 w-auto max-w-full gap-1 border-transparent px-1 text-caption text-muted-foreground dark:bg-transparent [&>svg:first-child]:hidden"
            value={saved.timezone}
            options={timezoneOptions(saved.timezone)}
            disabled={disabled || equal}
            ariaLabel={schedule(($) => $.schedule_editor.a11y.timezone)}
            onChange={(timezone) => {
              if (timezone !== saved.timezone) save({ ...saved, timezone });
            }}
          />
        </div>
        {equal && <p role="alert" className="mt-1 text-caption text-destructive">{t(($) => $.wakeup.quiet_equal)}</p>}
      </CollapsibleContent>
    </Collapsible>
  );
}
