"use client";

import { Clock, Layers, Moon, Pause } from "@multica/ui/icons";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { resolveEffectiveQuietHours } from "@multica/core/autopilots";
import { useUpdateProject } from "@multica/core/projects/mutations";
import { useWorkspacePaths } from "@multica/core/paths";
import type { CheckinQuietHours, Project } from "@multica/core/types";
import { formatDeadlineClock } from "../../chat/components/chat-wakeups";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { AppLink } from "../../navigation";
import { formatQuietHoursWindow } from "./automation-silence-sheet";

export type RoutineCarrierFilter = "all" | "project" | "agent" | "workspace";

function outcomeDotClass(outcome: string | null | undefined, enabled: boolean): string {
  if (!enabled) return "bg-warning";
  switch (outcome) {
    case "triggered":
      return "bg-success";
    case "skipped_no_change":
      return "bg-muted-foreground/45";
    case "skipped_offline":
    case "paused_idle":
    case "paused_closed":
    case "paused_permission":
      return "bg-warning";
    default:
      return "bg-muted-foreground/45";
  }
}

export function isProjectCheckinVisibleInRoutines(project: Project): boolean {
  if (project.archived_at) return false;
  if (project.status === "completed" || project.status === "cancelled") return false;
  return Boolean(
    project.checkin_enabled ||
      project.checkin_paused_reason ||
      project.checkin_last_checked_at,
  );
}

/**
 * Surfaces Project periodic check-ins inside the Multica 1.0 unified Routines
 * view so users no longer have to hunt across individual projects to inspect
 * or pause recurring project check-ins.
 */
export function V1ProjectCheckinsSection({
  projects,
  workspaceDefaultQuiet,
  scope,
}: {
  projects: Project[];
  workspaceDefaultQuiet: CheckinQuietHours | null;
  scope: "all" | "active" | "paused";
}) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const paths = useWorkspacePaths();
  const updateProject = useUpdateProject();

  const rows = projects.filter((p) => {
    if (!isProjectCheckinVisibleInRoutines(p)) return false;
    if (scope === "active") return Boolean(p.checkin_enabled);
    if (scope === "paused") return !p.checkin_enabled;
    return true;
  });

  if (rows.length === 0) return null;

  return (
    <section
      data-slot="v1-project-checkins-section"
      className="border-b border-surface-border px-5 py-3.5"
    >
      <div className="mb-2 flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
          <Layers className="size-3.5 text-brand" />
          <span>
            {t(($) => $.automation.routines.project_checkins_heading, {
              count: rows.length,
            })}
          </span>
        </span>
        <span className="text-micro text-faint-foreground">
          {t(($) => $.automation.routines.project_checkins_hint)}
        </span>
      </div>

      <div className="divide-y divide-surface-border/70 overflow-hidden rounded-lg border border-surface-border bg-surface/40">
        {rows.map((project) => {
          const enabled = Boolean(project.checkin_enabled);
          const interval = project.checkin_interval_seconds ?? 14400;
          const intervalKey =
            interval === 1800 || interval === 3600 || interval === 14400 || interval === 86400
              ? interval
              : 14400;
          const cadenceText =
            intervalKey === 86400
              ? tProjects(($) => $.wakeup.daily_checkin)
              : tProjects(($) => $.wakeup.cadence, {
                  interval: tProjects(($) => $.wakeup.intervals[intervalKey]),
                });
          const { hours: effQuiet, inherited } = resolveEffectiveQuietHours(
            project.checkin_quiet_hours,
            workspaceDefaultQuiet,
          );
          const quietLabel = effQuiet?.enabled
            ? inherited
              ? t(($) => $.automation.quiet.inherited_short, {
                  window: formatQuietHoursWindow(effQuiet),
                })
              : t(($) => $.automation.quiet.custom_short, {
                  window: formatQuietHoursWindow(effQuiet),
                })
            : t(($) => $.automation.quiet.always_on);
          const nextClock = enabled ? formatDeadlineClock(project.checkin_next_at, locale) : "";
          const lastOutcomeKey = project.checkin_last_outcome;
          const lastOutcomeText =
            lastOutcomeKey === "skipped_no_change" ||
            lastOutcomeKey === "triggered" ||
            lastOutcomeKey === "skipped_offline" ||
            lastOutcomeKey === "paused_idle"
              ? tProjects(($) => $.wakeup.outcomes[lastOutcomeKey])
              : project.checkin_last_note || "";

          return (
            <div
              key={project.id}
              className={cn(
                "flex items-center justify-between gap-4 px-4 py-2.5 transition-colors hover:bg-surface-hover/50",
                !enabled && "opacity-75",
              )}
            >
              <AppLink
                href={paths.projectDetail(project.id)}
                className="flex min-w-0 flex-1 items-center gap-4"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-1.5">
                    <Layers className="size-3.5 shrink-0 text-brand" />
                    <span className="truncate text-label font-medium text-foreground">
                      {project.title}
                    </span>
                    <span className="shrink-0 text-caption text-muted-foreground">
                      · {t(($) => $.automation.routines.project_checkin_title)}
                    </span>
                    {!enabled && (
                      <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-warning-soft px-1.5 py-0.5 text-micro font-medium text-warning">
                        <Pause className="size-2.5" />
                        {t(($) => $.status.paused)}
                      </span>
                    )}
                  </div>
                  <div className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-0.5 text-caption text-muted-foreground tabular-nums">
                    <span className="inline-flex items-center gap-1">
                      <Clock className="size-3 shrink-0" />
                      <span>{cadenceText}</span>
                    </span>
                    <span className="inline-flex items-center gap-1">
                      {effQuiet?.enabled && <Moon className="size-3 shrink-0 text-faint-foreground" />}
                      <span>{quietLabel}</span>
                    </span>
                    {project.checkin_last_checked_at && (
                      <span className="inline-flex items-center gap-1">
                        <span
                          className={cn(
                            "size-1.5 shrink-0 rounded-full",
                            outcomeDotClass(project.checkin_last_outcome, enabled),
                          )}
                        />
                        <span>
                          {lastOutcomeText
                            ? `${lastOutcomeText} · ${timeAgo(project.checkin_last_checked_at)}`
                            : timeAgo(project.checkin_last_checked_at)}
                        </span>
                      </span>
                    )}
                  </div>
                </div>

                <div className="hidden shrink-0 text-right text-caption tabular-nums text-foreground sm:block">
                  {nextClock || "—"}
                </div>
              </AppLink>

              <Switch
                size="sm"
                checked={enabled}
                disabled={updateProject.isPending || !project.lead_agent_id}
                aria-label={`${project.title} · ${t(($) => $.automation.routines.project_checkin_title)}`}
                onCheckedChange={(checked) => {
                  void updateProject
                    .mutateAsync({
                      id: project.id,
                      checkin_enabled: checked,
                      checkin_interval_seconds: intervalKey,
                    })
                    .catch(() => toast.error(tProjects(($) => $.wakeup.update_failed)));
                }}
              />
            </div>
          );
        })}
      </div>
    </section>
  );
}
