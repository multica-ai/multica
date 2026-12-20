"use client";

import { toast } from "sonner";
import { useUpdateProject } from "@multica/core/projects/mutations";
import { CalendarClock } from "@multica/ui/icons";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import { Switch } from "@multica/ui/components/ui/switch";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { useLocale, useT } from "../../i18n";
import type { Project, UpdateProjectRequest } from "@multica/core/types";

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

// The mobile project page has no workbench header.
export function ProjectCheckinMenuItem({
  project,
  disabled = false,
  onUpdate,
}: {
  project: Project;
  disabled?: boolean;
  onUpdate: (data: UpdateProjectRequest) => void;
}) {
  const { t } = useT("projects");
  const enabled = Boolean(project.checkin_enabled);
  const canToggle = !disabled && Boolean(project.lead_agent_id && project.chat_session_id);
  if (!project.lead_agent_id) return null;

  const toggle = () => {
    if (!canToggle) return;
    onUpdate({
      checkin_enabled: !enabled,
      checkin_interval_seconds: intervalOf(project),
    });
  };

  return (
    <DropdownMenuItem
      disabled={!canToggle}
      data-testid="project-checkin-menu-toggle"
      onClick={(e) => {
        e.preventDefault();
        toggle();
      }}
      className="flex items-center justify-between gap-3"
    >
      <span className="flex items-center gap-2">
        <CalendarClock className="h-3.5 w-3.5" />
        <span>{t(($) => $.wakeup.project)}</span>
      </span>
      <Switch
        size="sm"
        checked={enabled}
        disabled={!canToggle}
        aria-label={t(($) => $.wakeup.project)}
        onClick={(e) => e.stopPropagation()}
        onCheckedChange={(checked) => {
          if (!canToggle) return;
          onUpdate({
            checkin_enabled: checked,
            checkin_interval_seconds: intervalOf(project),
          });
        }}
      />
    </DropdownMenuItem>
  );
}

function LastCheck({ project }: { project: Project }) {
  const { t } = useT("projects");
  const time = formatDeadlineClock(project.checkin_last_checked_at, useLocale());
  if (!time) return null;
  const outcome = project.checkin_last_outcome;
  const note = outcome === "skipped_no_change" || outcome === "checked_in_silent" ||
      outcome === "triggered" || outcome === "skipped_offline" || outcome === "paused_idle"
    ? t(($) => $.wakeup.outcomes[outcome])
    : project.checkin_last_note;
  return <span>{t(($) => $.wakeup.last, { time })}{note && ` · ${note}`}</span>;
}

export function ProjectCheckinSection({ project }: { project: Project }) {
  const { t } = useT("projects");
  const locale = useLocale();
  const update = useUpdateProject();
  const enabled = Boolean(project.checkin_enabled);
  const interval = intervalOf(project);
  const disabled = update.isPending || Boolean(project.archived_at);
  const next = formatDeadlineClock(project.checkin_next_at, locale);
  const label = t(($) => $.wakeup.project);

  function save(checked: boolean, seconds: number) {
    if (disabled || (checked === enabled && seconds === interval)) return;
    void update.mutateAsync({
      id: project.id,
      checkin_enabled: checked,
      checkin_interval_seconds: seconds,
    }).catch(() => toast.error(t(($) => $.wakeup.update_failed)));
  }

  return (
    <section className="shrink-0 border-t border-surface-border p-3.5">
      <div className="flex items-center justify-between gap-2">
        <h3 className="text-label font-medium text-foreground">{label}</h3>
        <Switch
          checked={enabled}
          disabled={disabled}
          aria-label={label}
          data-testid="project-checkin-popover-switch"
          onCheckedChange={(checked) => save(checked, interval)}
        />
      </div>
      <p className="mt-1 text-caption leading-relaxed text-muted-foreground">
        {!enabled && project.checkin_paused_reason === "idle_paused"
          ? t(($) => $.wakeup.idle)
          : t(($) => $.wakeup.description)}
      </p>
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
          <div className="mt-2.5 flex flex-wrap items-center justify-between gap-x-2 gap-y-1 text-caption text-muted-foreground tabular-nums">
            <LastCheck project={project} />
            <span className="ml-auto">
              {next && !update.isPending
                ? t(($) => $.wakeup.next_checkin, { time: next })
                : t(($) => $.wakeup.scheduled)}
            </span>
          </div>
        </>
      )}
    </section>
  );
}
