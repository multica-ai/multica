"use client";

import { useEffect, useMemo, useState, type MouseEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { ArrowUpRight, ChevronUp } from "@multica/ui/icons";
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  agentTaskSnapshotOptions,
  workspaceWorkingAgentsOptions,
} from "@multica/core/agents";
import { issueDetailOptions, issueListOptions } from "@multica/core/issues/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { AgentTask, Issue, WorkspaceWorkingAgent } from "@multica/core/types";
import { AgentAvatarStack } from "../../agents/components/agent-avatar-stack";
import { CHAT_COLUMN, CHAT_GUTTER } from "../../chat/components/chat-column";
import { CollapsibleSlot } from "../../chat/components/collapsible-slot";
import { formatElapsedSecs } from "../../chat/lib/format";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import {
  useIssuePeekActions,
  useIssuePeekPreferPlainClick,
} from "../../issues/surface/peek-context";
import { AppLink } from "../../navigation";

const EMPTY_WORKING_AGENTS: WorkspaceWorkingAgent[] = [];
const EMPTY_TASK_SNAPSHOT: AgentTask[] = [];
const EMPTY_ISSUES: Issue[] = [];

export interface RunningAgentIssueEntry {
  key: string;
  agentId: string;
  agentName: string;
  issueId: string;
  startedAt: string | null;
}

function isPlainPrimaryClick(event: MouseEvent): boolean {
  return (
    event.button === 0 &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.shiftKey &&
    !event.altKey
  );
}

function isPeekClick(event: MouseEvent): boolean {
  return (
    event.button === 0 &&
    event.shiftKey &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.altKey
  );
}

/**
 * Flatten project-scoped working agents into one navigable row per
 * `(agent, issue)` pair so an agent running multiple issues in parallel
 * exposes a direct jump target for each issue.
 */
export function buildRunningAgentIssueEntries(
  workingAgents: readonly WorkspaceWorkingAgent[],
  snapshot: readonly AgentTask[],
): RunningAgentIssueEntry[] {
  if (workingAgents.length === 0) return [];

  const startedAtByPair = new Map<string, string>();
  for (const task of snapshot) {
    if (task.status !== "running" || !task.agent_id || !task.issue_id) continue;
    const timestamp = task.started_at ?? task.created_at;
    if (!timestamp) continue;
    const pairKey = `${task.agent_id}:${task.issue_id}`;
    const existing = startedAtByPair.get(pairKey);
    // When multiple runs exist for the same (agent, issue), keep the earliest
    // active start so elapsed duration reflects the ongoing work continuously.
    if (!existing || timestamp < existing) {
      startedAtByPair.set(pairKey, timestamp);
    }
  }

  const seenKeys = new Set<string>();
  const entries: RunningAgentIssueEntry[] = [];
  for (const agent of workingAgents) {
    if (!Array.isArray(agent.issue_ids)) continue;
    for (const issueId of agent.issue_ids) {
      if (!issueId) continue;
      const key = `${agent.id}:${issueId}`;
      if (seenKeys.has(key)) continue;
      seenKeys.add(key);
      entries.push({
        key,
        agentId: agent.id,
        agentName: agent.name,
        issueId,
        startedAt: startedAtByPair.get(key) ?? null,
      });
    }
  }
  return entries;
}

function formatRunningElapsed(startedAt: string | null, nowMs: number): string | null {
  if (!startedAt) return null;
  const startedMs = Date.parse(startedAt);
  if (Number.isNaN(startedMs)) return null;
  const elapsedSecs = Math.max(0, Math.floor((nowMs - startedMs) / 1000));
  return formatElapsedSecs(elapsedSecs);
}

function RunningAgentIssueRow({
  wsId,
  entry,
  cachedIssue,
  nowMs,
  onNavigate,
}: {
  wsId: string;
  entry: RunningAgentIssueEntry;
  cachedIssue: Issue | undefined;
  nowMs: number;
  onNavigate: () => void;
}) {
  const wsPaths = useWorkspacePaths();
  const peek = useIssuePeekActions();
  const preferPlainClick = useIssuePeekPreferPlainClick();
  const { getActorName } = useActorName();

  // Lazily resolve issue metadata only when missing from the workspace issue
  // list cache (e.g. paginated out or newly created). Mounted strictly while
  // the popover is open so collapsed pills trigger zero per-issue fetches.
  const { data: fetchedIssue } = useQuery({
    ...issueDetailOptions(wsId, entry.issueId),
    enabled: Boolean(wsId) && !cachedIssue,
  });

  const issue = cachedIssue ?? fetchedIssue;
  const displayAgentName = getActorName("agent", entry.agentId) || entry.agentName;
  const elapsed = formatRunningElapsed(entry.startedAt, nowMs);
  const href = wsPaths.issueDetail(
    issueRouteRef({ id: entry.issueId, identifier: issue?.identifier }),
  );

  return (
    <AppLink
      href={href}
      data-testid={`project-running-agent-row-${entry.issueId}`}
      onMouseDown={
        peek
          ? (event) => {
              if (isPeekClick(event)) event.preventDefault();
            }
          : undefined
      }
      onClick={(event) => {
        if (peek && preferPlainClick && isPlainPrimaryClick(event)) {
          event.preventDefault();
          onNavigate();
          peek.open(entry.issueId);
          return;
        }
        if (peek && isPeekClick(event)) {
          event.preventDefault();
          onNavigate();
          peek.toggle(entry.issueId);
          return;
        }
        if (isPlainPrimaryClick(event)) {
          onNavigate();
        }
      }}
      className="group flex items-center gap-2.5 rounded-lg px-2.5 py-2 text-left outline-none transition-colors duration-100 ease-ui-out motion-reduce:transition-none hover:bg-surface-hover focus-visible:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
    >
      <ActorAvatar
        actorType="agent"
        actorId={entry.agentId}
        size="sm"
        showStatusDot={false}
        enableHoverCard={false}
        profileLink={false}
      />

      <div className="min-w-0 flex-1">
        {issue?.title ? (
          <div className="truncate text-caption font-medium text-foreground">
            {issue.title}
          </div>
        ) : (
          <Skeleton className="my-0.5 h-3.5 w-36" />
        )}
        <div className="flex min-w-0 items-center gap-1.5">
          {issue?.identifier && (
            <>
              <span className="shrink-0 font-mono text-micro text-muted-foreground">
                {issue.identifier}
              </span>
              <span aria-hidden="true" className="shrink-0 text-micro text-faint-foreground">
                ·
              </span>
            </>
          )}
          <span className="truncate text-micro text-muted-foreground">
            {displayAgentName}
          </span>
        </div>
      </div>

      <div className="flex shrink-0 items-center gap-1.5">
        {elapsed && (
          <span className="font-mono text-micro tabular-nums text-faint-foreground">
            {elapsed}
          </span>
        )}
        <ArrowUpRight
          aria-hidden="true"
          className="size-3.5 text-faint-foreground transition-colors duration-100 ease-ui-out motion-reduce:transition-none group-hover:text-foreground group-focus-visible:text-foreground"
        />
      </div>
    </AppLink>
  );
}

function RunningAgentsPopoverBody({
  wsId,
  entries,
  uniqueAgentCount,
  onNavigate,
}: {
  wsId: string;
  entries: readonly RunningAgentIssueEntry[];
  uniqueAgentCount: number;
  onNavigate: () => void;
}) {
  const { t } = useT("projects");
  const { data: issues = EMPTY_ISSUES } = useQuery({
    ...issueListOptions(wsId),
    enabled: Boolean(wsId),
  });
  const issueById = useMemo(() => {
    const map = new Map<string, Issue>();
    for (const issue of issues) map.set(issue.id, issue);
    return map;
  }, [issues]);

  const [nowMs, setNowMs] = useState(() => Date.now());
  const hasStartTime = entries.some((e) => e.startedAt !== null);
  useEffect(() => {
    if (!hasStartTime) return;
    const id = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(id);
  }, [hasStartTime]);

  return (
    <>
      <div className="flex items-center justify-between gap-2 px-2.5 py-1.5">
        <PopoverTitle className="text-micro font-medium text-muted-foreground">
          {t(($) => $.workbench.running_agents_title)}
        </PopoverTitle>
        <span className="shrink-0 text-micro tabular-nums text-faint-foreground">
          {t(($) => $.workbench.running_agents_agents, { count: uniqueAgentCount })}
        </span>
      </div>
      <div
        data-testid="project-running-agents-list"
        className="max-h-[20.5rem] space-y-0.5 overflow-y-auto"
      >
        {entries.map((entry) => (
          <RunningAgentIssueRow
            key={entry.key}
            wsId={wsId}
            entry={entry}
            cachedIssue={issueById.get(entry.issueId)}
            nowMs={nowMs}
            onNavigate={onNavigate}
          />
        ))}
      </div>
    </>
  );
}

interface ProjectRunningAgentsPillProps {
  projectId: string;
  visible?: boolean;
}

/**
 * Compact left-aligned running-issues pill anchored directly above the Project
 * Workbench chat composer (MUL-11895, MUL-11931).
 *
 * Reads the server-authoritative project-scoped `/api/working-agents?type=issue&project=<id>`
 * projection (kept live via WebSocket task invalidation), displays the
 * deduplicated count of running issues alongside participating agent avatars,
 * and opens an upward popover listing each running `(agent, issue)` pair so
 * clicking opens the issue in-place in the right workbench pane without leaving chat.
 */
export function ProjectRunningAgentsPill({
  projectId,
  visible = true,
}: ProjectRunningAgentsPillProps) {
  const wsId = useWorkspaceId();
  const { t } = useT("projects");
  const [open, setOpen] = useState(false);

  const { data: workingAgents = EMPTY_WORKING_AGENTS } = useQuery({
    ...workspaceWorkingAgentsOptions(wsId, "issue", undefined, undefined, projectId),
    enabled: Boolean(wsId && projectId),
  });
  const { data: snapshot = EMPTY_TASK_SNAPSHOT } = useQuery({
    ...agentTaskSnapshotOptions(wsId),
    enabled: Boolean(wsId) && workingAgents.length > 0,
  });

  const entries = useMemo(
    () => buildRunningAgentIssueEntries(workingAgents, snapshot),
    [workingAgents, snapshot],
  );
  const uniqueAgentIds = useMemo(() => {
    const seen = new Set<string>();
    const ids: string[] = [];
    for (const entry of entries) {
      if (seen.has(entry.agentId)) continue;
      seen.add(entry.agentId);
      ids.push(entry.agentId);
    }
    return ids;
  }, [entries]);
  const uniqueIssueCount = useMemo(
    () => new Set(entries.map((entry) => entry.issueId)).size,
    [entries],
  );

  const hasRunning = uniqueIssueCount > 0;

  useEffect(() => {
    if (!hasRunning || !visible) setOpen(false);
  }, [hasRunning, visible]);

  const label = t(($) => $.workbench.running_agents_pill, {
    count: uniqueIssueCount,
  });

  return (
    <CollapsibleSlot slotKey="project-running-agents" visible={hasRunning}>
      <div className={cn(CHAT_GUTTER, "mb-2")}>
        <div className={cn(CHAT_COLUMN, "flex items-center")}>
          <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger
              render={
                <button
                  type="button"
                  data-testid="project-running-agents-trigger"
                  aria-label={label}
                  className={cn(
                    "inline-flex h-7 max-w-full cursor-pointer items-center gap-2 rounded-md border border-surface-border bg-surface px-2.5 text-caption text-foreground shadow-surface outline-none transition-colors duration-150 ease-ui-out motion-reduce:transition-none hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-[popup-open]:border-foreground/20 data-[popup-open]:bg-surface-selected",
                  )}
                />
              }
            >
              <AgentAvatarStack agentIds={uniqueAgentIds} size="xs" max={3} />
              <span className="truncate font-medium tabular-nums">{label}</span>
              <ChevronUp
                aria-hidden="true"
                className={cn(
                  "size-3 shrink-0 text-muted-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  open && "rotate-180 text-foreground",
                )}
              />
            </PopoverTrigger>
            <PopoverContent
              side="top"
              align="start"
              sideOffset={8}
              data-testid="project-running-agents-popover"
              className="w-[min(364px,calc(var(--available-width,364px)-16px))] gap-0 overflow-hidden rounded-xl p-1.5"
            >
              <RunningAgentsPopoverBody
                wsId={wsId}
                entries={entries}
                uniqueAgentCount={uniqueAgentIds.length}
                onNavigate={() => setOpen(false)}
              />
            </PopoverContent>
          </Popover>
        </div>
      </div>
    </CollapsibleSlot>
  );
}
