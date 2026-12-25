"use client";

import { useMemo, type ReactNode } from "react";
import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlarmClock,
  AlertCircle,
  BellOff,
  CircleDot,
  Layers,
  MessageSquare,
  Play,
  RotateCcw,
  TriangleAlert,
  X,
} from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@multica/ui/components/ui/dropdown-menu";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { useFireChatWakeup, useRetryChatWakeup } from "@multica/core/chat/mutations";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  useDisableIssueWakeup,
  useEnableIssueWakeup,
  useTriggerIssueWakeup,
  workspaceWakeupsInfiniteOptions,
} from "@multica/core/issues/wakeups";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import type { ChatWakeup, WorkspaceWakeup } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { wakeupReportState } from "../../chat/components/chat-wakeups";
import { useT, useTimeAgo } from "../../i18n";
import { WakeupControl } from "../../issues/components/wakeup-control";
import { isActiveWakeupRun, useWakeupText } from "../../issues/components/wakeup-presentation";
import { CollectionFilterButton, CollectionNoMatches, CollectionPageState } from "../../layout/collection-page";
import { AutomationDefaultRulesNote } from "./automation-default-rules";
import { AutomationList, AutomationListSkeleton, AutomationRow, AutomationSection } from "./automation-row";
import { useAutomationTime } from "./automation-time";
import {
  countFollowupFilters,
  DEFAULT_FOLLOWUP_FILTERS,
  filterConversationFollowups,
  followupTime,
  type FollowupFilters,
} from "./followup-filters";
import { useCancelChatFollowup, useCancelIssueFollowup } from "./use-cancel-followup";
import { WakeupsIntro } from "./wakeups-intro";
import { wakeupCountsOptions } from "./wakeups-tab";
import { FilterSub, SystemWakeupControl, useSystemTitle, wakeupRowId, WAKEUP_SCOPES } from "./workspace-wakeups";

const PAGE_SIZE = 100;

/** When the rule comes back, if a time decides that. On an event rule
 *  `next_fire_at` is when the platform next checks its condition. */
function issueFollowupTime(row: WorkspaceWakeup): string | null {
  return row.kind === "event" ? null : row.next_fire_at;
}

type Followup =
  | { kind: "chat"; id: string; at: string | null; wakeup: ChatWakeup }
  | { kind: "issue"; id: string; at: string | null; row: WorkspaceWakeup };

function useIssueFollowups(filters: FollowupFilters) {
  const wsId = useWorkspaceId();
  return useInfiniteQuery(workspaceWakeupsInfiniteOptions(wsId, { ...filters, search: "", limit: PAGE_SIZE }));
}

export function FollowupFilterMenu({
  filters,
  onChange,
}: {
  filters: FollowupFilters;
  onChange: (filters: FollowupFilters) => void;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const { getActorName } = useActorName();
  const query = useIssueFollowups(filters);
  const { data: chatWakeups = [] } = useQuery({ ...myChatWakeupsOptions(wsId), enabled: !!wsId });
  const agents = useMemo(() => {
    const names = new Map(query.data?.pages[0]?.agents.map((a) => [a.id, a.name]));
    for (const w of chatWakeups) if (!names.has(w.agent_id)) names.set(w.agent_id, getActorName("agent", w.agent_id));
    return [...names].map(([value, label]) => ({ value, label })).sort((a, b) => a.label.localeCompare(b.label));
  }, [query.data, chatWakeups, getActorName]);
  const change = (patch: Partial<FollowupFilters>) => onChange({ ...filters, ...patch });
  return (
    <DropdownMenu>
      <DropdownMenuTrigger render={<CollectionFilterButton count={countFollowupFilters(filters)} />} />
      <DropdownMenuContent align="start" className="w-auto min-w-44">
        <FilterSub
          label={t(($) => $.page.table.status)}
          value={filters.scope}
          items={WAKEUP_SCOPES.map((value) => ({ value, label: t(($) => $.automation.followups.scopes[value]) }))}
          onChange={(scope) => change({ scope })}
        />
        <FilterSub
          label={t(($) => $.wakeups.source)}
          value={filters.source}
          items={[
            { value: "", label: t(($) => $.wakeups.sources.all) },
            { value: "member", label: t(($) => $.wakeups.sources.member) },
            { value: "agent", label: t(($) => $.wakeups.sources.agent) },
            { value: "system", label: t(($) => $.wakeups.sources.system) },
          ]}
          onChange={(source) => change({ source })}
        />
        <FilterSub
          label={t(($) => $.wakeups.trigger)}
          value={filters.kind}
          items={[
            { value: "all", label: t(($) => $.wakeups.all_triggers) },
            { value: "event", label: t(($) => $.wakeups.event) },
            { value: "at", label: t(($) => $.wakeups.at) },
            { value: "recurring", label: t(($) => $.wakeups.recurring) },
          ]}
          onChange={(kind) => change({ kind })}
        />
        <FilterSub
          label={t(($) => $.wakeups.target_agent)}
          value={filters.agent_id}
          items={[{ value: "", label: t(($) => $.wakeups.all_agents) }, ...agents]}
          onChange={(agent_id) => change({ agent_id })}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function V1Followups({
  filters,
  onFiltersChange,
  onOpenRules,
}: {
  filters: FollowupFilters;
  onFiltersChange: (filters: FollowupFilters) => void;
  onOpenRules: () => void;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const query = useIssueFollowups(filters);
  const chats = useQuery({ ...myChatWakeupsOptions(wsId), enabled: !!wsId });
  const pages = query.data?.pages;
  const followups = useMemo(() => {
    const rows: Followup[] = filterConversationFollowups(chats.data ?? [], filters).map((wakeup) => ({
      kind: "chat",
      id: wakeup.id,
      at: wakeup.status === "active" ? followupTime(wakeup) : null,
      wakeup,
    }));
    // Offset pages can overlap when rules change between fetches.
    const seen = new Set<string>();
    for (const row of pages?.flatMap((page) => page.items) ?? []) {
      const id = wakeupRowId(row);
      if (seen.has(id)) continue;
      seen.add(id);
      rows.push({ kind: "issue", id, at: row.enabled ? issueFollowupTime(row) : null, row });
    }
    if (filters.scope !== "active") return rows;
    const at = (f: Followup) => (f.at ? Date.parse(f.at) : Number.POSITIVE_INFINITY);
    return rows.sort((a, b) => (at(a) === at(b) ? 0 : at(a) - at(b)));
  }, [chats.data, pages, filters]);

  const retry = () => {
    void query.refetch();
    void chats.refetch();
  };
  const retryButton = (
    <Button type="button" variant="outline" size="sm" onClick={retry}>
      {t(($) => $.page.retry)}
    </Button>
  );
  const failed = query.isError || chats.isError;
  if (failed && followups.length === 0) {
    return (
      <CollectionPageState
        role="alert"
        tone="destructive"
        icon={AlertCircle}
        title={t(($) => $.automation.followups.load_error)}
        actions={retryButton}
      />
    );
  }
  if (!failed && (query.isPending || chats.isPending)) {
    return <AutomationListSkeleton label={t(($) => $.automation.followups.loading)} />;
  }

  const filtered = countFollowupFilters(filters) > 0;
  const none = (pages?.[0]?.counts.all ?? 0) === 0 && (chats.data?.length ?? 0) === 0;
  if (followups.length === 0 && none && !filtered) {
    return <WakeupsIntro />;
  }
  if (followups.length === 0 && filtered) {
    return (
      <CollectionNoMatches
        title={t(($) => $.automation.followups.no_matches)}
        onReset={() => onFiltersChange(DEFAULT_FOLLOWUP_FILTERS)}
        hasFilters
      />
    );
  }

  const loadedIssues = followups.filter((f) => f.kind === "issue").length;
  const count = followups.length - loadedIssues + Math.max(pages?.[0]?.total ?? 0, loadedIssues);
  return (
    <AutomationList>
      <div className="flex flex-col gap-2">
        {failed && (
          <Notice role="alert" action={retryButton}>
            {t(($) => $.automation.followups.load_partial)}
          </Notice>
        )}
        {filters.scope !== "paused" && (
          <PausedNotice onView={() => onFiltersChange({ ...DEFAULT_FOLLOWUP_FILTERS, scope: "paused" })} />
        )}
        {followups.length === 0 ? (
          <div className="flex flex-col items-center gap-1 px-6 py-16 text-center">
            <AlarmClock aria-hidden="true" className="mb-2 size-5 text-muted-foreground" />
            <h2 className="text-body font-medium text-balance">{t(($) => $.automation.followups.empty_title)}</h2>
            <p className="max-w-sm text-pretty text-caption text-muted-foreground">
              {t(($) => $.automation.followups.empty_hint)}
            </p>
          </div>
        ) : (
          <AutomationSection
            label={t(($) => $.automation.followups.scopes[filters.scope])}
            count={count}
            timeLabel={filters.scope === "active" ? t(($) => $.automation.followups.expected) : undefined}
          >
            {followups.map((f) =>
              f.kind === "chat" ? (
                <ChatFollowup key={f.id} wakeup={f.wakeup} />
              ) : (
                <IssueFollowup key={f.id} row={f.row} />
              ),
            )}
          </AutomationSection>
        )}
        {query.hasNextPage && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="self-center text-muted-foreground"
            disabled={query.isFetchingNextPage}
            onClick={() => void query.fetchNextPage()}
          >
            {t(($) => $.automation.followups.load_more)}
          </Button>
        )}
      </div>
      <AutomationDefaultRulesNote onOpen={onOpenRules} />
    </AutomationList>
  );
}

function Notice({ role, action, children }: { role: "alert" | "status"; action: ReactNode; children: ReactNode }) {
  return (
    <div role={role} className="flex items-center gap-2 rounded-lg bg-warning/10 py-1.5 pr-1.5 pl-3 text-caption">
      <TriangleAlert aria-hidden="true" className="size-4 shrink-0 text-warning" />
      <span className="min-w-0 flex-1 text-pretty">{children}</span>
      {action}
    </div>
  );
}

/** Rules the platform stopped on its own need a person, whatever is listed. */
function PausedNotice({ onView }: { onView: () => void }) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const text = useWakeupText();
  const { data } = useQuery({ ...wakeupCountsOptions(wsId), enabled: !!wsId });
  const count = data?.counts.paused ?? 0;
  const latest = data?.items[0];
  if (count === 0 || !latest) return null;
  return (
    <Notice
      role="status"
      action={
        <Button type="button" variant="ghost" size="sm" onClick={onView}>
          {t(($) => $.wakeups.banner_view)}
        </Button>
      }
    >
      {t(($) => $.automation.followups.auto_paused, {
        count,
        issue: latest.issue_identifier,
        reason: text.pausedReason(latest) ?? "",
      })}
    </Notice>
  );
}

function FollowupActions({
  wakeLabel,
  waking,
  onWake,
  cancelling,
  onCancel,
}: {
  wakeLabel: string;
  waking: boolean;
  /** Left out where waking early makes no sense. */
  onWake?: () => void;
  cancelling: boolean;
  onCancel: () => void;
}) {
  const { t } = useT("autopilots");
  const busy = waking || cancelling;
  return (
    <>
      {onWake && (
        <Button type="button" variant="ghost" size="xs" aria-label={wakeLabel} disabled={busy} onClick={onWake}>
          {waking ? <Spinner aria-hidden="true" className="size-3.5" /> : <Play aria-hidden="true" />}
          <span className="hidden @min-[820px]/automation:inline">{wakeLabel}</span>
        </Button>
      )}
      <IconButton
        variant="ghost"
        size="icon-xs"
        className="text-muted-foreground hover:text-foreground"
        label={t(($) => $.automation.followups.cancel)}
        disabled={busy}
        onClick={onCancel}
      >
        <X aria-hidden="true" />
      </IconButton>
    </>
  );
}

function ChatFollowup({ wakeup }: { wakeup: ChatWakeup }) {
  const { t } = useT("autopilots");
  const { t: tChat } = useT("chat");
  const paths = useWorkspacePaths();
  const time = useAutomationTime();
  const timeAgo = useTimeAgo();
  const fire = useFireChatWakeup();
  const retry = useRetryChatWakeup();
  const { cancel, isPending: cancelling } = useCancelChatFollowup();
  const target = { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id };
  const active = wakeup.status === "active";
  const silent = wakeup.end_reason === "silent_dismissed";
  const report = wakeupReportState(wakeup);
  const progress = active && wakeup.progress && wakeup.progress.total > 0 ? wakeup.progress : null;
  const inProject = !!wakeup.is_project_main && !!wakeup.project_id;
  return (
    <AutomationRow
      leading={
        silent ? (
          <BellOff aria-hidden="true" className="size-4 text-muted-foreground" />
        ) : inProject ? (
          <Layers aria-hidden="true" className={active ? "size-4 text-brand" : "size-4 text-muted-foreground"} />
        ) : (
          <MessageSquare aria-hidden="true" className="size-4 text-muted-foreground" />
        )
      }
      title={wakeup.title}
      href={
        inProject
          ? paths.projectDetail(wakeup.project_id!)
          : `${paths.chat()}?session=${encodeURIComponent(wakeup.chat_session_id)}`
      }
      meta={[
        inProject && wakeup.project_title
          ? t(($) => $.automation.carriers.project_chat_named, { project: wakeup.project_title })
          : inProject
            ? t(($) => $.automation.carriers.project_chat)
            : t(($) => $.automation.carriers.agent_chat),
        active && tChat(($) => $.wakeup.kind[wakeup.kind]),
        progress && tChat(($) => $.wakeup.ready, { ready: progress.ready, total: progress.total }),
        active && wakeup.kind !== "at" && tChat(($) => $.wakeup.due, { time: time(wakeup.expires_at) }),
        !active && report && (
          <span className={report === "failed" ? "text-destructive" : undefined}>
            {tChat(($) => $.wakeup.report[report])}
          </span>
        ),
        !active && !report &&
          (silent ? tChat(($) => $.wakeup.status.silent_dismissed) : tChat(($) => $.wakeup.status[wakeup.status])),
        silent && wakeup.last_check_note,
      ]}
      actor={{ type: "agent", id: wakeup.agent_id }}
      time={
        active
          ? time(followupTime(wakeup)) || t(($) => $.automation.followups.on_condition)
          : wakeup.ended_at
            ? timeAgo(wakeup.ended_at)
            : "–"
      }
      actions={
        active && (
          <FollowupActions
            wakeLabel={tChat(($) => $.wakeup.wake)}
            waking={fire.isPending}
            onWake={() =>
              void fire.mutateAsync(target).catch(() => toast.error(tChat(($) => $.wakeup.wake_failed)))
            }
            cancelling={cancelling}
            onCancel={() => void cancel(wakeup)}
          />
        )
      }
      control={
        report === "failed" && (
          <Button
            type="button"
            variant="ghost"
            size="xs"
            disabled={retry.isPending}
            onClick={() =>
              void retry.mutateAsync(target).catch(() => toast.error(tChat(($) => $.wakeup.retry_failed)))
            }
          >
            {retry.isPending ? <Spinner aria-hidden="true" className="size-3.5" /> : <RotateCcw aria-hidden="true" />}
            {tChat(($) => $.wakeup.retry)}
          </Button>
        )
      }
      muted={!active}
    />
  );
}

function IssueFollowup({ row }: { row: WorkspaceWakeup }) {
  const { t } = useT("autopilots");
  const { t: tChat } = useT("chat");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const time = useAutomationTime();
  const text = useWakeupText();
  const systemTitle = useSystemTitle();
  const trigger = useTriggerIssueWakeup(wsId, row.issue_id);
  const { cancel, isPending: cancelling } = useCancelIssueFollowup(row);
  const system = row.source === "system";
  const live = row.enabled && !row.issue_closed;
  const running = isActiveWakeupRun(row.task?.status);
  // The time column already says when a one-off comes back.
  const reason = system ? systemTitle(row) : row.kind === "at" ? text.frequency(row) : text.trigger(row, true);
  return (
    <AutomationRow
      leading={<CircleDot aria-hidden="true" className="size-4 text-muted-foreground" />}
      title={row.issue_title}
      titlePrefix={row.issue_identifier}
      href={paths.issueDetail(issueRouteRef({ id: row.issue_id, identifier: row.issue_identifier }))}
      meta={[
        t(($) => $.automation.carriers.issue),
        reason,
        live && !system && text.ending(row),
        row.last_error && <span className="text-destructive">{tIssues(($) => $.wakeups.needs_attention)}</span>,
      ]}
      actor={row.agent_id ? { type: "agent", id: row.agent_id, name: row.agent_name } : null}
      time={
        running
          ? text.runState(row.task?.status)
          : live
            ? time(issueFollowupTime(row)) || t(($) => $.automation.followups.on_condition)
            : (text.paused(row) ?? text.state(row, row.issue_closed))
      }
      timeTone={running ? "active" : "default"}
      actions={
        live &&
        row.can_manage && (
          <FollowupActions
            wakeLabel={tChat(($) => $.wakeup.wake)}
            waking={trigger.isPending}
            onWake={
              system || running
                ? undefined
                : () =>
                    void trigger
                      .mutateAsync(row.id)
                      .catch((err) => toast.error(text.error(err, tChat(($) => $.wakeup.wake_failed))))
            }
            cancelling={cancelling}
            onCancel={() => void cancel()}
          />
        )
      }
      control={!live && (system ? <SystemWakeupControl row={row} busy={!row.can_manage} /> : <StoppedControl row={row} />)}
      muted={!live && !running}
    />
  );
}

/** Turns a stopped rule back on, or withdraws the run it still has queued. */
function StoppedControl({ row }: { row: WorkspaceWakeup }) {
  const { t } = useT("autopilots");
  const { t: tIssues } = useT("issues");
  const wsId = useWorkspaceId();
  const text = useWakeupText();
  const disable = useDisableIssueWakeup(wsId, row.issue_id);
  const enable = useEnableIssueWakeup(wsId, row.issue_id);
  const blocked = !row.can_manage
    ? t(($) => $.automation.followups.read_only)
    : row.issue_closed
      ? tIssues(($) => $.wakeups.closed_hint)
      : undefined;
  return (
    <span title={blocked} className="flex">
      <WakeupControl
        size="xs"
        wakeup={row}
        task={row.task ?? undefined}
        closed={row.issue_closed}
        pending={!row.can_manage || disable.isPending || enable.isPending}
        onDisable={() =>
          void disable
            .mutateAsync(row.id)
            .catch((err) => toast.error(text.error(err, tIssues(($) => $.wakeups.disable_error))))
        }
        onEnable={async (input = {}) => {
          await enable.mutateAsync({ id: row.id, revision: row.revision ?? 0, ...input });
        }}
      />
    </span>
  );
}
