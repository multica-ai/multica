"use client";

import { useMemo, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlertCircle, ExternalLink, Layers, Moon, Play, Webhook } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { DropdownMenuItem } from "@multica/ui/components/ui/dropdown-menu";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import { isRunSkippedByLimit } from "@multica/core/billing";
import { parseWorkspaceAutomationSettings, useUpdateAutopilot } from "@multica/core/autopilots";
import { autopilotListOptions } from "@multica/core/autopilots/queries";
import { useAutopilotsViewStore, type AutopilotListFilters } from "@multica/core/autopilots/stores";
import { useWorkspaceId } from "@multica/core/hooks";
import { groupByMetadata, matchesMetadataFilter } from "@multica/core/metadata";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useRunProjectCheckin, useUpdateProject } from "@multica/core/projects/mutations";
import { projectListOptions } from "@multica/core/projects/queries";
import type { Autopilot, CheckinQuietHours, Project } from "@multica/core/types";
import { useT } from "../../i18n";
import {
  AutopilotLimitBanner,
  useAutopilotLimit,
  useFormatLimitDate,
} from "../../billing/autopilot-limit";
import { useNavigation } from "../../navigation";
import { CollectionNoMatches, CollectionPageState } from "../../layout/collection-page";
import { CollectionRowMenu } from "../../layout/collection-list";
import { checkinErrorText, intervalOf } from "../../projects/components/project-checkin-control";
import { formatQuietHoursWindow } from "./automation-silence-sheet";
import { AutomationList, AutomationListSkeleton, AutomationRow, AutomationSection } from "./automation-row";
import { useAutomationTime } from "./automation-time";
import { AutopilotRowActions } from "./autopilot-list-actions";
import { actorFilterValue, countActiveFilterDimensions, matchesAutopilotFilters } from "./autopilot-list-toolbar";
import type { AutopilotTemplate } from "./autopilot-templates";
import { AutopilotsIntro } from "./autopilots-intro";
import { quietHoursException, useScheduleReadback, useScheduleSummary } from "./routine-summary";
import { getDefaultScheduleConfig } from "./schedule-editor/model";
import { useRunAutopilotNow } from "./use-run-autopilot-now";

type Routine =
  | { kind: "autopilot"; id: string; title: string; on: boolean; nextAt: string | null; autopilot: Autopilot }
  | { kind: "checkin"; id: string; title: string; on: boolean; nextAt: string | null; project: Project };

/** A project belongs in the list once its check-in was ever turned on. */
function hasCheckin(project: Project): boolean {
  if (project.archived_at || project.status === "completed" || project.status === "cancelled") return false;
  return Boolean(project.checkin_enabled || project.checkin_paused_reason || project.checkin_last_checked_at);
}

// A check-in runs on a schedule under the project's lead; it has no mode,
// creator or metadata, so filtering by any of them leaves it out.
function matchesCheckinFilters(project: Project, filters: AutopilotListFilters): boolean {
  if (filters.modes.length > 0 || filters.creators.length > 0) return false;
  if (!matchesMetadataFilter(undefined, filters.metadata)) return false;
  if (filters.triggerKinds.length > 0 && !filters.triggerKinds.includes("schedule")) return false;
  return (
    filters.assignees.length === 0 ||
    (!!project.lead_agent_id && filters.assignees.includes(actorFilterValue("agent", project.lead_agent_id)))
  );
}

function byNextRun(a: Routine, b: Routine): number {
  const at = (r: Routine) => (r.nextAt ? Date.parse(r.nextAt) : Number.POSITIVE_INFINITY);
  return at(a) === at(b) ? a.title.localeCompare(b.title) : at(a) - at(b);
}

export function V1Routines({ onCreate }: { onCreate: (template?: AutopilotTemplate) => void }) {
  const { t } = useT("autopilots");
  const { t: tCommon } = useT("common");
  const wsId = useWorkspaceId();
  const workspaceQuiet = parseWorkspaceAutomationSettings(useCurrentWorkspace()?.settings).quietHours;
  const filters = useAutopilotsViewStore((s) => s.filters);
  const clearFilters = useAutopilotsViewStore((s) => s.clearFilters);
  const groupBy = useAutopilotsViewStore((s) => s.groupBy);
  const { data: autopilots, error, refetch } = useQuery({ ...autopilotListOptions(wsId), enabled: !!wsId });
  const { data: projects = [], isPending: projectsPending } = useQuery({ ...projectListOptions(wsId), enabled: !!wsId });

  const limit = useAutopilotLimit(wsId);

  const { all, listed, routines } = useMemo(() => {
    const listed = (autopilots ?? []).filter((a) => a.status !== "archived");
    const checkins = projects.filter(hasCheckin);
    return {
      all: listed.length + checkins.length,
      listed: listed.length,
      routines: [
        ...listed
          .filter((a) => matchesAutopilotFilters(a, filters))
          .map((a): Routine => ({
            kind: "autopilot",
            id: a.id,
            title: a.title,
            on: a.status === "active",
            nextAt: a.next_run_at ?? null,
            autopilot: a,
          })),
        ...checkins
          .filter((p) => matchesCheckinFilters(p, filters))
          .map((p): Routine => ({
            kind: "checkin",
            id: `checkin:${p.id}`,
            title: p.title,
            on: Boolean(p.checkin_enabled),
            nextAt: p.checkin_next_at ?? null,
            project: p,
          })),
      ].sort(byNextRun),
    };
  }, [autopilots, projects, filters]);

  if (error && !autopilots) {
    return (
      <CollectionPageState
        role="alert"
        tone="destructive"
        icon={AlertCircle}
        title={t(($) => $.automation.routines.load_error)}
        actions={
          <Button type="button" variant="outline" size="sm" onClick={() => void refetch()}>
            {t(($) => $.page.retry)}
          </Button>
        }
      />
    );
  }
  // Check-ins are routines too: without them the first-run page could flash by.
  if (!autopilots || projectsPending) return <AutomationListSkeleton label={t(($) => $.automation.routines.loading)} />;
  if (all === 0) {
    return <AutopilotsIntro onCreate={onCreate} createLabel={t(($) => $.automation.routines.new_routine)} />;
  }
  // Project check-ins have no allowance: alone, they have nothing to say about it.
  const banner = listed > 0 && <AutopilotLimitBanner wsId={wsId} limit={limit} />;
  if (routines.length === 0) {
    return (
      <>
        {banner}
        <CollectionNoMatches
          title={t(($) => $.automation.routines.no_matches)}
          onReset={clearFilters}
          hasFilters={countActiveFilterDimensions(filters) > 0}
        />
      </>
    );
  }

  const active = routines.filter((r) => r.on);
  const paused = routines.filter((r) => !r.on);
  const row = (routine: Routine) =>
    routine.kind === "autopilot" ? (
      <AutopilotRoutine
        key={routine.id}
        autopilot={routine.autopilot}
        workspaceQuiet={workspaceQuiet}
        resumeAt={limit.resumeAt}
      />
    ) : (
      <CheckinRoutine key={routine.id} project={routine.project} workspaceQuiet={workspaceQuiet} />
    );
  // A key nobody uses any more leaves the list in its default sections.
  if (groupBy && autopilots.some((a) => a.status !== "archived" && a.metadata?.[groupBy] !== undefined)) {
    const metadataOf = (r: Routine) => (r.kind === "autopilot" ? r.autopilot.metadata : undefined);
    return (
      <AutomationList>
        {groupByMetadata(routines, groupBy, metadataOf).map((group) => (
          <AutomationSection
            key={group.token}
            label={group.label ?? tCommon(($) => $.metadata.no_value)}
            count={group.rows.length}
            timeLabel={t(($) => $.page.table.next_run)}
            hasSwitch
          >
            {group.rows.map(row)}
          </AutomationSection>
        ))}
      </AutomationList>
    );
  }
  return (
    <>
      {banner}
      <AutomationList>
        {active.length > 0 && (
          <AutomationSection
            label={t(($) => $.automation.routines.active)}
            count={active.length}
            timeLabel={t(($) => $.page.table.next_run)}
            hasSwitch
          >
            {active.map(row)}
          </AutomationSection>
        )}
        {paused.length > 0 && (
          <AutomationSection label={t(($) => $.status.paused)} count={paused.length} hasSwitch>
            {paused.map(row)}
          </AutomationSection>
        )}
      </AutomationList>
    </>
  );
}

function Chip({ tone = "muted", children }: { tone?: "muted" | "brand"; children: ReactNode }) {
  return (
    <span
      className={cn(
        "inline-flex h-5 shrink-0 items-center gap-1 whitespace-nowrap rounded-sm px-1.5 text-micro tabular-nums",
        tone === "brand" ? "bg-brand/10 text-brand" : "bg-muted text-muted-foreground",
      )}
    >
      {children}
    </span>
  );
}

/** Marks a routine that does not follow the workspace's quiet hours. */
function QuietChip({
  override,
  workspaceQuiet,
}: {
  override: CheckinQuietHours | null | undefined;
  workspaceQuiet: CheckinQuietHours | null;
}) {
  const { t } = useT("autopilots");
  const exception = quietHoursException(override, workspaceQuiet);
  if (!exception) return null;
  return (
    <Chip tone="brand">
      {exception.enabled && <Moon aria-hidden="true" className="size-3" />}
      {exception.enabled && <span className="sr-only">{t(($) => $.automation.quiet.column)} </span>}
      {exception.enabled ? (
        // A narrow row keeps the moon and gives the room to the title.
        <span className="sr-only @min-[560px]/automation:not-sr-only">{formatQuietHoursWindow(exception)}</span>
      ) : (
        t(($) => $.automation.quiet.always_on)
      )}
    </Chip>
  );
}

function RunButton({ label, pending, onClick }: { label: string; pending: boolean; onClick: () => void }) {
  return (
    <Button
      type="button"
      variant="ghost"
      size="xs"
      className="hidden @min-[820px]/automation:inline-flex"
      disabled={pending}
      onClick={onClick}
    >
      {pending ? <Spinner aria-hidden="true" className="size-3.5" /> : <Play aria-hidden="true" />}
      {label}
    </Button>
  );
}

/** A switch that says why it cannot be used. */
function RoutineSwitch({
  checked,
  title,
  blocked,
  pending,
  onChange,
}: {
  checked: boolean;
  title: string;
  /** The reason the viewer cannot change it. */
  blocked?: string;
  pending: boolean;
  onChange: (checked: boolean) => void;
}) {
  return (
    <span title={blocked} className="flex">
      <Switch
        checked={checked}
        disabled={!!blocked || pending}
        aria-label={blocked ? `${title} · ${blocked}` : title}
        onCheckedChange={onChange}
      />
    </span>
  );
}

function AutopilotRoutine({
  autopilot,
  workspaceQuiet,
  resumeAt,
}: {
  autopilot: Autopilot;
  workspaceQuiet: CheckinQuietHours | null;
  /** When a used-up run allowance resets; runs due before that are skipped. */
  resumeAt: string | null;
}) {
  const { t } = useT("autopilots");
  const paths = useWorkspacePaths();
  const time = useAutomationTime();
  const summary = useScheduleSummary();
  const update = useUpdateAutopilot();
  const { runNow, isPending: running } = useRunAutopilotNow();
  const active = autopilot.status === "active";
  // Absent on older servers, which stay the gate themselves.
  const canWrite = autopilot.can_write !== false;
  const kinds = autopilot.trigger_kinds ?? [];
  const scheduled = kinds.includes("schedule");
  const eventOnly = !scheduled && kinds.length > 0;
  const { schedule, deferral } = summary(autopilot, workspaceQuiet);
  const formatLimitDate = useFormatLimitDate();
  const skipped = !!autopilot.next_run_at && isRunSkippedByLimit(autopilot.next_run_at, resumeAt);
  const failed = active && autopilot.last_run_status === "failed";
  const lastSkipped = active && autopilot.last_run_status === "skipped";
  const runningNow = active && autopilot.last_run_status === "running";
  const pausedReason =
    autopilot.pause_reason === "agent_runtime_required"
      ? t(($) => $.status.paused_runtime_required)
      : autopilot.pause_reason === "project_archived"
        ? t(($) => $.status.paused_project_archived)
        : null;
  const run = () => void runNow(autopilot.id);
  return (
    <AutomationRow
      leading={
        eventOnly ? (
          <Webhook aria-hidden="true" className="size-4 text-muted-foreground" />
        ) : (
          <span
            aria-hidden="true"
            className={cn(
              "size-2 rounded-full",
              !active
                ? "bg-muted-foreground/40"
                : failed
                  ? "bg-destructive"
                  : lastSkipped
                    ? "bg-warning"
                    : runningNow
                      ? "bg-info"
                      : "bg-success",
            )}
          />
        )
      }
      title={autopilot.title}
      chip={scheduled && <QuietChip override={autopilot.quiet_hours} workspaceQuiet={workspaceQuiet} />}
      href={paths.autopilotDetail(autopilot.id)}
      meta={[
        schedule,
        kinds.includes("webhook") && t(($) => $.automation.routines.webhook),
        kinds.includes("api") && t(($) => $.automation.routines.api),
        kinds.length === 0 && t(($) => $.automation.routines.no_trigger),
        !skipped && deferral,
        runningNow && <span className="text-info">{t(($) => $.run_status.running)}</span>,
        failed && <span className="text-destructive">{t(($) => $.automation.routines.last_failed)}</span>,
        lastSkipped && <span className="text-warning">{t(($) => $.run_status.skipped)}</span>,
        !active && pausedReason && <span className="text-warning">{pausedReason}</span>,
      ]}
      actor={{ type: autopilot.assignee_type, id: autopilot.assignee_id }}
      time={
        !active
          ? t(($) => $.status.paused)
          : skipped
            ? t(($) => $.page.next_run_after, { date: formatLimitDate(resumeAt) })
            : time(autopilot.next_run_at) || (eventOnly ? t(($) => $.automation.routines.on_event) : "–")
      }
      actions={
        canWrite && (
          <>
            {active && <RunButton label={t(($) => $.detail.run_now)} pending={running} onClick={run} />}
            <AutopilotRowActions row={autopilot} onRunNow={active ? run : undefined} />
          </>
        )
      }
      toggle={
        <RoutineSwitch
          checked={active}
          title={autopilot.title}
          blocked={canWrite ? undefined : t(($) => $.automation.routines.read_only)}
          pending={update.isPending}
          onChange={(checked) =>
            void update
              .mutateAsync({ id: autopilot.id, status: checked ? "active" : "paused" })
              .catch((err) => toast.error(err instanceof Error ? err.message : String(err)))
          }
        />
      }
      muted={!active}
    />
  );
}

function CheckinRoutine({
  project,
  workspaceQuiet,
}: {
  project: Project;
  workspaceQuiet: CheckinQuietHours | null;
}) {
  const { t } = useT("autopilots");
  const { t: tProjects } = useT("projects");
  const paths = useWorkspacePaths();
  const { push } = useNavigation();
  const time = useAutomationTime();
  const readback = useScheduleReadback();
  const userId = useAuthStore((s) => s.user?.id);
  const update = useUpdateProject();
  const start = useRunProjectCheckin(project.id, project.chat_session_id ?? "");
  const enabled = Boolean(project.checkin_enabled);
  const seconds = intervalOf(project);
  const interval = tProjects(($) => $.wakeup.intervals[seconds]);
  const daily = seconds === 86400 ? project.checkin_daily_time : null;
  const cadence = daily
    ? readback({ ...getDefaultScheduleConfig(daily.timezone), time: { kind: "at", time: daily.time } })
    : seconds === 86400
      ? interval
      : tProjects(($) => $.wakeup.every, { interval });
  const blocked =
    project.chat_session_owner_id && project.chat_session_owner_id !== userId
      ? t(($) => $.automation.routines.checkin_owner_only)
      : !project.lead_agent_id
        ? t(($) => $.automation.routines.checkin_needs_lead)
        : undefined;
  const run = () =>
    void start.mutateAsync().then(
      () => toast.success(t(($) => $.automation.routines.checkin_started)),
      (err) => toast.error(checkinErrorText(tProjects, err)),
    );
  return (
    <AutomationRow
      leading={<Layers aria-hidden="true" className={cn("size-4", enabled ? "text-brand" : "text-muted-foreground")} />}
      title={project.title}
      chip={
        <>
          <Chip>{tProjects(($) => $.wakeup.project)}</Chip>
          <QuietChip override={project.checkin_quiet_hours} workspaceQuiet={workspaceQuiet} />
        </>
      }
      href={paths.projectDetail(project.id)}
      meta={[
        cadence,
        enabled && project.checkin_last_outcome === "skipped_offline" && (
          <span className="text-warning">{tProjects(($) => $.wakeup.outcomes.skipped_offline)}</span>
        ),
        !enabled && project.checkin_paused_reason === "idle_paused" && tProjects(($) => $.wakeup.idle),
      ]}
      actor={project.lead_agent_id ? { type: "agent", id: project.lead_agent_id } : null}
      time={enabled ? time(project.checkin_next_at) || tProjects(($) => $.wakeup.scheduled) : t(($) => $.status.paused)}
      actions={
        !blocked && (
          <>
            {enabled && (
              <RunButton label={tProjects(($) => $.wakeup.run_now)} pending={start.isPending} onClick={run} />
            )}
            <CollectionRowMenu label={t(($) => $.actions.row_menu)}>
              <DropdownMenuItem onClick={() => push(paths.projectDetail(project.id))}>
                <ExternalLink className="size-3.5" />
                {t(($) => $.detail.open_project)}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={start.isPending} onClick={run}>
                <Play className="size-3.5" />
                {tProjects(($) => $.wakeup.run_now)}
              </DropdownMenuItem>
            </CollectionRowMenu>
          </>
        )
      }
      toggle={
        <RoutineSwitch
          checked={enabled}
          title={`${project.title} · ${tProjects(($) => $.wakeup.project)}`}
          blocked={blocked}
          pending={update.isPending}
          onChange={(checked) =>
            void update
              .mutateAsync({ id: project.id, checkin_enabled: checked, checkin_interval_seconds: seconds })
              .catch(() => toast.error(tProjects(($) => $.wakeup.update_failed)))
          }
        />
      }
      muted={!enabled}
    />
  );
}
