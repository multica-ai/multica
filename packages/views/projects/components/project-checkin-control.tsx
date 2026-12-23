"use client";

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
import { ArrowRight, Moon } from "@multica/ui/icons";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Switch } from "@multica/ui/components/ui/switch";
import { browserTimezone } from "../../common/timezone-select";
import { formatInTimeZone } from "../../common/format-in-time-zone";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { failureReasonLabel, FAILURE_REASON_I18N_KEYS } from "../../agents/components/tabs/task-failure";
import { QuietHoursOverrideControl } from "../../autopilots/components/automation-silence-sheet";
import { AppLink } from "../../navigation";
import { RichContent } from "../../rich-content";
import { useLocale, useT } from "../../i18n";
import type { Project, ProjectCheckinStatus } from "@multica/core/types";

const INTERVALS = [1800, 3600, 14400, 86400] as const;
const DEFAULT_INTERVAL = 14400;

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

export function ProjectCheckinSection({ project, canRun = true }: { project: Project; canRun?: boolean }) {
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
  const running = start.isPending || run?.status === "running";
  const issue = running || start.context?.previousRunAt !== run?.at ? null : start.error;
  const refresh = status.isError || run?.status === "unknown";
  const retry = refresh || !!issue || ["offline", "failed", "cancelled", "timeout"].includes(run?.status ?? "");
  const feedback = useCheckinFeedback(start.isPending ? undefined : run, issue);
  const { hours } = resolveEffectiveQuietHours(project.checkin_quiet_hours, wsSettings.quietHours);
  const otherZone = hours?.enabled && hours.timezone !== browserTimezone();
  const localNext = otherZone && run?.next_at
    ? formatInTimeZone(run.next_at, undefined, locale)
    : formatDeadlineClock(run?.next_at, locale);
  const next = otherZone && run?.next_at ? formatInTimeZone(run.next_at, hours.timezone, locale) : localNext;
  const overdue = !update.isPending && run?.overdue;
  const lastScheduled = project.checkin_last_outcome;
  const checkedAt = formatDeadlineClock(project.checkin_last_checked_at, locale);
  const lastSkip = lastScheduled === "skipped_offline" || lastScheduled === "skipped_no_change"
    ? t(($) => $.wakeup.outcomes[lastScheduled])
    : "";

  function save(checked: boolean, seconds: number) {
    if (disabled || (checked === enabled && seconds === interval)) return;
    void update.mutateAsync({
      id: project.id,
      expected_lead_agent_id: project.lead_agent_id,
      checkin_enabled: checked,
      checkin_interval_seconds: seconds,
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
          <Tabs value={interval} onValueChange={(value) => save(true, Number(value))} className="mt-3">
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
          <QuietHoursOverrideControl
            compact
            value={project.checkin_quiet_hours ?? null}
            workspaceDefault={wsSettings.quietHours}
            disabled={disabled}
            onSave={(value) => {
              void update.mutateAsync({ id: project.id, checkin_quiet_hours: value })
                .catch(() => toast.error(t(($) => $.wakeup.update_failed)));
            }}
          />
          <div className="mt-3 flex flex-wrap justify-between gap-x-2 gap-y-1 text-caption text-muted-foreground tabular-nums">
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
        </>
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
