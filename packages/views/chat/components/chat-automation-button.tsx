"use client";

import { useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { AlarmClock, ArrowRight, Clock, Play, X } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Button } from "@multica/ui/components/ui/button";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@multica/ui/components/ui/collapsible";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Switch } from "@multica/ui/components/ui/switch";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { cn } from "@multica/ui/lib/utils";
import { parseWorkspaceAutomationSettings } from "@multica/core/autopilots";
import { useUpdateAutopilot, useUpdateAutopilotTrigger } from "@multica/core/autopilots/mutations";
import { autopilotDetailOptions, autopilotListOptions } from "@multica/core/autopilots/queries";
import { isRunSkippedByLimit } from "@multica/core/billing";
import { useFireChatWakeup } from "@multica/core/chat/mutations";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import type { Autopilot, ChatWakeup } from "@multica/core/types";
import { useAutomationTime } from "../../autopilots/components/automation-time";
import { followupTime } from "../../autopilots/components/followup-filters";
import { useScheduleSummary } from "../../autopilots/components/routine-summary";
import { parseCron, toCron } from "../../autopilots/components/schedule-editor/cron-mapping";
import { getDefaultScheduleConfig, type ScheduleConfig } from "../../autopilots/components/schedule-editor/model";
import { ScheduleEditor } from "../../autopilots/components/schedule-editor/schedule-editor";
import { useCancelChatFollowup } from "../../autopilots/components/use-cancel-followup";
import { useAutopilotRunsStatus, useFormatLimitDate } from "../../billing/autopilot-limit";
import { browserTimezone } from "../../common/timezone-select";
import { useLocale, useT } from "../../i18n";
import { AppLink } from "../../navigation";
import { WakeupTimingEditor } from "./chat-wakeup-timing-editor";
import {
  activeWakeupsByDeadline,
  ChatWakeupStrip,
  EndedWakeups,
  isWakeupRunningOut,
  relativeTime,
  useNow,
  WakeupIssueList,
} from "./chat-wakeups";

const ROUTINES_SHOWN = 4;

/**
 * Multica 1.0's one place for what brings this agent back: the conversation's
 * follow-ups, then the agent's own routines. Hidden while there is neither.
 */
export function ChatAutomationButton({
  sessionId,
  wakeups,
  agentId,
}: {
  sessionId: string;
  wakeups: ChatWakeup[];
  agentId: string;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const [open, setOpen] = useState(false);
  const { data: autopilots = [] } = useQuery({ ...autopilotListOptions(wsId), enabled: !!wsId });
  const routines = useMemo(
    () =>
      autopilots
        .filter((a) => a.status !== "archived" && a.assignee_type === "agent" && a.assignee_id === agentId)
        .sort((a, b) => Number(b.status === "active") - Number(a.status === "active")),
    [autopilots, agentId],
  );
  if (wakeups.length === 0 && routines.length === 0) return null;
  const waiting = wakeups.filter((w) => w.status === "active").length;
  const label = t(($) => $.automation.popover.title);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        aria-label={waiting > 0 ? `${label} · ${waiting}` : label}
        className={cn(
          "flex h-7 items-center gap-1 rounded-md px-2 text-caption outline-none transition-colors focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
          waiting > 0
            ? "bg-brand/10 text-foreground ring-1 ring-brand/30 hover:bg-brand/15 data-popup-open:bg-brand/15"
            : "text-muted-foreground hover:bg-accent data-popup-open:bg-accent",
        )}
      >
        <AlarmClock aria-hidden className={cn("size-3.5", waiting > 0 && "text-brand")} />
        {waiting > 0 && <span className="tabular-nums">{waiting}</span>}
      </PopoverTrigger>
      <PopoverContent
        align="end"
        sideOffset={6}
        aria-label={label}
        className="max-h-[min(32rem,var(--available-height))] w-[344px] gap-0 overflow-hidden p-0"
      >
        <AutomationPanel>
          <ChatFollowupPanel sessionId={sessionId} wakeups={wakeups} />
          <AgentRoutines routines={routines} onNavigate={() => setOpen(false)} />
        </AutomationPanel>
      </PopoverContent>
    </Popover>
  );
}

function AutomationPanel({ children }: { children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  const fade = useScrollFade(ref, 16, "vertical");
  return (
    <div ref={ref} style={fade} className="min-h-0 flex-1 divide-y divide-surface-border overflow-y-auto">
      {children}
    </div>
  );
}

function PanelHeading({ label, count, children }: { label: string; count: number; children?: ReactNode }) {
  return (
    <div className="flex h-7 items-center justify-between gap-2 px-2 text-caption text-muted-foreground">
      <h3 className="min-w-0 truncate">
        {label} {count > 0 && <span className="tabular-nums">{count}</span>}
      </h3>
      {children}
    </div>
  );
}

/** The conversation's follow-ups; the strip above the composer opens the same list. */
function ChatFollowupPanel({
  sessionId,
  wakeups,
  onSettled,
}: {
  sessionId: string;
  wakeups: ChatWakeup[];
  /** Runs once a follow-up is cancelled or woken from here. */
  onSettled?: () => void;
}) {
  const { t } = useT("autopilots");
  const active = activeWakeupsByDeadline(wakeups);
  const [editingId, setEditingId] = useState<string | null>(null);
  return (
    <section className="p-1.5">
      <PanelHeading label={t(($) => $.automation.tabs.followups)} count={active.length} />
      {active.length === 0 && (
        <p className="px-2 pb-1.5 text-caption text-muted-foreground">
          {t(($) => $.automation.popover.followups_empty)}
        </p>
      )}
      {active.map((w) => (
        <FollowupItem
          key={w.id}
          wakeup={w}
          sessionId={sessionId}
          editing={editingId === w.id}
          onEditingChange={(editing) => setEditingId(editing ? w.id : null)}
          onSettled={onSettled}
        />
      ))}
      <EndedWakeups wakeups={wakeups} sessionId={sessionId} />
    </section>
  );
}

/** The strip above the composer, with the same rows and Undo as the header's list. */
export function V1ChatFollowupStrip({ sessionId, wakeups }: { sessionId: string; wakeups: ChatWakeup[] }) {
  const { cancel } = useCancelChatFollowup();
  return (
    <ChatWakeupStrip
      sessionId={sessionId}
      wakeups={wakeups}
      v1={{
        panel: (close) => (
          <AutomationPanel>
            <ChatFollowupPanel sessionId={sessionId} wakeups={wakeups} onSettled={close} />
          </AutomationPanel>
        ),
        onCancel: (wakeup) => void cancel(wakeup),
      }}
    />
  );
}

function FollowupItem({
  wakeup,
  sessionId,
  editing,
  onEditingChange,
  onSettled,
}: {
  wakeup: ChatWakeup;
  sessionId: string;
  editing: boolean;
  onEditingChange: (editing: boolean) => void;
  onSettled?: () => void;
}) {
  const { t } = useT("autopilots");
  const { t: tChat } = useT("chat");
  const locale = useLocale();
  const now = useNow();
  const time = useAutomationTime();
  const fire = useFireChatWakeup();
  const { cancel, isPending: cancelling } = useCancelChatFollowup();
  const at = followupTime(wakeup);
  const progress = wakeup.progress && wakeup.progress.total > 0 ? wakeup.progress : null;
  const due = tChat(($) => $.wakeup.due, { time: time(wakeup.expires_at) });
  // A reminder has one time; anything else also has a deadline it gives up at.
  const timing = [
    progress && tChat(($) => $.wakeup.ready, { ready: progress.ready, total: progress.total }),
    at ? time(at) : null,
    wakeup.kind === "at" ? relativeTime(locale, at, now) : due,
  ].filter(Boolean);
  return (
    <Collapsible
      data-slot="chat-followup-item"
      open={editing}
      onOpenChange={onEditingChange}
      className={cn("rounded-md px-2 py-1.5 transition-colors", editing ? "bg-surface-hover" : "hover:bg-surface-hover")}
    >
      <div className="flex min-w-0 items-center gap-2">
        <AlarmClock aria-hidden className="mt-0.5 size-3.5 shrink-0 self-start text-brand" />
        <div className="min-w-0 flex-1">
          <TruncatedTooltip content={wakeup.title}>
            <div className="truncate text-label font-medium">{wakeup.title}</div>
          </TruncatedTooltip>
          <CollapsibleTrigger
            aria-label={`${tChat(($) => $.wakeup.change_timing)} · ${timing.join(" · ")}`}
            title={tChat(($) => $.wakeup.change_timing)}
            className={cn(
              "block max-w-full truncate rounded-xs text-left text-caption tabular-nums underline-offset-2 outline-none hover:underline focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
              isWakeupRunningOut(wakeup, now) ? "text-warning" : "text-muted-foreground",
            )}
          >
            {timing.join(" · ")}
          </CollapsibleTrigger>
        </div>
        <IconButton
          variant="ghost"
          size="icon-xs"
          className="shrink-0 text-muted-foreground"
          label={tChat(($) => $.wakeup.wake)}
          disabled={fire.isPending || cancelling}
          onClick={() =>
            void fire.mutateAsync({ sessionId, wakeupId: wakeup.id }).then(
              () => onSettled?.(),
              () => toast.error(tChat(($) => $.wakeup.wake_failed)),
            )
          }
        >
          {fire.isPending ? <Spinner aria-hidden className="size-3.5" /> : <Play aria-hidden />}
        </IconButton>
        <IconButton
          variant="ghost"
          size="icon-xs"
          className="shrink-0 text-muted-foreground"
          label={t(($) => $.automation.followups.cancel)}
          disabled={fire.isPending || cancelling}
          onClick={() => {
            void cancel({ ...wakeup, chat_session_id: sessionId });
            onSettled?.();
          }}
        >
          <X aria-hidden />
        </IconButton>
      </div>
      {progress && progress.items.length > 0 && <WakeupIssueList items={progress.items} />}
      <CollapsibleContent>
        <WakeupTimingEditor wakeup={wakeup} sessionId={sessionId} onClose={() => onEditingChange(false)} />
      </CollapsibleContent>
    </Collapsible>
  );
}

function AgentRoutines({ routines, onNavigate }: { routines: Autopilot[]; onNavigate: () => void }) {
  const { t } = useT("autopilots");
  const paths = useWorkspacePaths();
  return (
    <section className="p-1.5">
      <PanelHeading label={t(($) => $.automation.tabs.routines)} count={routines.length}>
        <AppLink
          href={paths.autopilots()}
          onClick={onNavigate}
          className="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-xs transition-colors hover:text-foreground"
        >
          {t(($) => $.automation.popover.all_automation)}
          <ArrowRight aria-hidden className="size-3" />
        </AppLink>
      </PanelHeading>
      {routines.length === 0 && (
        <p className="px-2 pb-1.5 text-caption text-muted-foreground">
          {t(($) => $.automation.popover.routines_empty)}
        </p>
      )}
      {routines.slice(0, ROUTINES_SHOWN).map((routine) => (
        <RoutineItem
          key={routine.id}
          routine={routine}
          href={paths.autopilotDetail(routine.id)}
          onNavigate={onNavigate}
        />
      ))}
    </section>
  );
}

function RoutineItem({
  routine,
  href,
  onNavigate,
}: {
  routine: Autopilot;
  href: string;
  onNavigate: () => void;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const workspaceQuiet = parseWorkspaceAutomationSettings(useCurrentWorkspace()?.settings).quietHours;
  const summary = useScheduleSummary();
  const time = useAutomationTime();
  const update = useUpdateAutopilot();
  const [editing, setEditing] = useState(false);
  const canWrite = routine.can_write !== false;
  const active = routine.status === "active";
  const scheduled = (routine.trigger_kinds ?? []).includes("schedule");
  const { resumeAt } = useAutopilotRunsStatus(wsId);
  const formatLimitDate = useFormatLimitDate();
  const skipped = !!routine.next_run_at && isRunSkippedByLimit(routine.next_run_at, resumeAt);
  const nextTime = skipped
    ? t(($) => $.page.next_run_after, { date: formatLimitDate(resumeAt) })
    : time(routine.next_run_at);
  const next = active ? nextTime : "";
  const meta = [
    summary(routine, workspaceQuiet).schedule ?? (scheduled ? null : t(($) => $.automation.routines.on_event)),
    active ? next && t(($) => $.automation.popover.next_run, { time: next }) : t(($) => $.status.paused),
  ].filter(Boolean);
  const readOnly = canWrite ? undefined : t(($) => $.automation.routines.read_only);
  return (
    <div
      data-slot="chat-routine-item"
      className={cn("rounded-md px-2 py-1.5 transition-colors", editing ? "bg-surface-hover" : "hover:bg-surface-hover")}
    >
      <div className="flex min-w-0 items-center gap-2">
        <div className="min-w-0 flex-1">
          <TruncatedTooltip content={routine.title}>
            <AppLink
              href={href}
              onClick={onNavigate}
              className={cn(
                "block truncate rounded-xs text-label font-medium hover:underline",
                !active && "text-muted-foreground",
              )}
            >
              {routine.title}
            </AppLink>
          </TruncatedTooltip>
          <p className="truncate text-caption tabular-nums text-muted-foreground">{meta.join(" · ")}</p>
        </div>
        {canWrite && scheduled && (
          <IconButton
            variant="ghost"
            size="icon-xs"
            className="shrink-0 text-muted-foreground aria-expanded:bg-surface-selected aria-expanded:text-foreground"
            label={t(($) => $.dialog.section_schedule)}
            aria-expanded={editing}
            onClick={() => setEditing((open) => !open)}
          >
            <Clock aria-hidden />
          </IconButton>
        )}
        <span title={readOnly} className="flex shrink-0">
          <Switch
            checked={active}
            disabled={!canWrite || update.isPending}
            aria-label={readOnly ? `${routine.title} · ${readOnly}` : routine.title}
            onCheckedChange={(checked) =>
              void update
                .mutateAsync({ id: routine.id, status: checked ? "active" : "paused" })
                .catch((err) => toast.error(err instanceof Error ? err.message : String(err)))
            }
          />
        </span>
      </div>
      {canWrite && editing && (
        <RoutineScheduleEditor
          wsId={wsId}
          routineId={routine.id}
          detailHref={href}
          onNavigate={onNavigate}
          onClose={() => setEditing(false)}
        />
      )}
    </div>
  );
}

/** Edits the routine's one schedule in place; more than one is left to its page. */
function RoutineScheduleEditor({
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
  const { t } = useT("autopilots");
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
        className="mt-2 pb-1"
      >
        <p className="text-pretty text-caption text-muted-foreground">
          {t(($) => $.dialog.schedule_multiple_notice, {
            count: scheduleTriggers.length,
          })}
        </p>
        <div className="mt-2 flex items-center justify-end">
          <AppLink
            href={detailHref}
            onClick={onNavigate}
            className="inline-flex items-center gap-1 whitespace-nowrap text-caption font-medium text-brand hover:underline"
          >
            <span>{t(($) => $.detail.edit)}</span>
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
    <div className="mt-3 pb-1">
      <ScheduleEditor
        value={value}
        onChange={setDraft}
        wsId={wsId}
        disabled={updateTrigger.isPending}
        onValidityChange={setValid}
      />
      <div className="mt-2 flex items-center justify-end gap-1.5">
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
