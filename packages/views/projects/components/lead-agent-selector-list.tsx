"use client";

import { useId, useMemo, useRef, useState } from "react";
import { isImeComposing } from "@multica/core/utils";
import { useQuery } from "@tanstack/react-query";
import { Check, Plus, Search } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { matchesPinyin } from "../../editor/extensions/pinyin-match";
import { deriveAgentPresenceDetail } from "@multica/core/agents";
import { useCurrentMember } from "@multica/core/permissions";
import { canAssignAgentToIssue } from "@multica/core/permissions/rules";
import { agentListOptions } from "@multica/core/workspace/queries";
import { runtimeListOptions } from "@multica/core/runtimes";
import { projectMembersOptions } from "@multica/core/projects/queries";
import type { Agent, Project } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";

const RECENT_LEAD_AGENTS_STORAGE_PREFIX = "multica_recent_project_lead_agents:";
const MAX_RECENT_LEAD_AGENTS = 3;

export function readRecentLeadAgentIds(wsId: string): string[] {
  if (!wsId || typeof window === "undefined") return [];
  try {
    const raw = window.localStorage.getItem(`${RECENT_LEAD_AGENTS_STORAGE_PREFIX}${wsId}`);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((id): id is string => typeof id === "string").slice(0, MAX_RECENT_LEAD_AGENTS);
  } catch {
    return [];
  }
}

export function recordRecentLeadAgentId(wsId: string, agentId: string): void {
  if (!wsId || !agentId || typeof window === "undefined") return;
  try {
    const prev = readRecentLeadAgentIds(wsId).filter((id) => id !== agentId);
    const next = [agentId, ...prev].slice(0, MAX_RECENT_LEAD_AGENTS);
    window.localStorage.setItem(`${RECENT_LEAD_AGENTS_STORAGE_PREFIX}${wsId}`, JSON.stringify(next));
  } catch {
    // Ignore storage write failures in private contexts.
  }
}

export interface WorkbenchLeadAgentOption {
  agent: Agent;
  isOnline: boolean;
  providerLabel: string | null;
  subtitle: string;
}

export interface WorkbenchLeadAgents {
  options: WorkbenchLeadAgentOption[];
  /** This person has agents, but none whose owner is in this private project. */
  onlyOutsideProject: boolean;
  /** Agents this person could pick if their owner were in this private project. */
  outsideProject: Agent[];
  /** Only an initial read failure blocks selection. Keep cached options on refresh errors. */
  retryLoad: (() => void) | null;
  isPending: boolean;
}

/**
 * The agents this person may pick as their Lead Agent; the server refuses any
 * other. `privateTo` is who is in a private project: an agent works there only
 * if its owner is one of them. Null means the project is open to the workspace.
 */
export function useWorkbenchLeadAgents(
  wsId: string,
  privateTo: readonly string[] | null,
): WorkbenchLeadAgents {
  const { data: agents = [], isPending: agentsPending, isLoadingError, refetch } = useQuery(agentListOptions(wsId));
  const { data: runtimes = [], isPending: runtimesPending } = useQuery(runtimeListOptions(wsId));
  const { userId, role, isLoading: memberLoading } = useCurrentMember(wsId);
  const isPending = agentsPending || runtimesPending || memberLoading;

  return useMemo(() => {
    const runtimeById = new Map(runtimes.map((rt) => [rt.id, rt]));
    const usable = agents.filter(
      (a) => !a.archived_at && canAssignAgentToIssue(a, { userId, role }).allowed,
    );
    const inProject = (a: Agent) => !privateTo || !a.owner_id || privateTo.includes(a.owner_id);
    const active = usable
      .filter(inProject)
      .map((agent) => {
        const runtime = agent.runtime_id ? runtimeById.get(agent.runtime_id) : undefined;
        // Also right for a teammate's agent on a runtime this person cannot see.
        const isOnline =
          deriveAgentPresenceDetail({ agent, runtime: runtime ?? null, tasks: [], now: Date.now() })
            .availability === "online";
        const providerLabel = runtime?.provider
          ? runtime.provider.charAt(0).toUpperCase() + runtime.provider.slice(1)
          : null;
        const desc = agent.description?.trim() || "";
        const subtitle = desc || providerLabel || "";
        return { agent, isOnline, providerLabel, subtitle };
      });
    active.sort((a, b) => {
      if (a.isOnline !== b.isOnline) return a.isOnline ? -1 : 1;
      return a.agent.name.localeCompare(b.agent.name);
    });
    return {
      options: active,
      onlyOutsideProject: active.length === 0 && usable.length > 0,
      outsideProject: usable.filter((a) => !inProject(a)),
      isPending,
      retryLoad: isLoadingError ? () => { void refetch(); } : null,
    };
  }, [agents, runtimes, userId, role, privateTo, isPending, isLoadingError, refetch]);
}

/** `useWorkbenchLeadAgents` for a project that exists. */
export function useProjectLeadAgents(
  wsId: string,
  project: Pick<Project, "id" | "visibility">,
): WorkbenchLeadAgents & { isLoading: boolean } {
  const isPrivate = project.visibility === "private";
  const { data, isLoading } = useQuery({
    ...projectMembersOptions(wsId, project.id),
    enabled: isPrivate,
  });
  // A private project always has a member, so an empty list means the read
  // failed: list everything and let the server decide.
  const privateTo = useMemo(
    () => (isPrivate && data?.members.length ? data.members.map((m) => m.user_id) : null),
    [isPrivate, data],
  );
  return { ...useWorkbenchLeadAgents(wsId, privateTo), isLoading };
}

export function LeadAgentLoadError({ onRetry }: { onRetry: () => void }) {
  const { t } = useT("agents");
  const { t: tProjects } = useT("projects");
  return (
    <div className="flex h-12 items-center justify-between gap-3 rounded-lg border border-border px-3 text-caption text-muted-foreground">
      <span role="alert">{t(($) => $.page.list_load_failed)}</span>
      <Button type="button" variant="outline" size="sm" onClick={onRetry}>
        {tProjects(($) => $.access.retry)}
      </Button>
    </div>
  );
}

interface LeadAgentSelectorListProps {
  wsId: string;
  options: WorkbenchLeadAgentOption[];
  selectedId: string | null | undefined;
  onSelect: (agentId: string) => void;
  onCreateAgent?: () => void;
  /** Keep compact height inside popovers vs fuller height inside modals. */
  listMaxHeightClassName?: string;
  autoFocusSearch?: boolean;
  /** Said instead of "no match" when there is nothing to list at all. */
  emptyHint?: string;
}

/**
 * Scales cleanly to 20+ workspace agents: search by name/role, Recently used
 * section on top, scrollable list, and optional "+ Create agent" footer.
 */
export function LeadAgentSelectorList({
  wsId,
  options,
  selectedId,
  onSelect,
  onCreateAgent,
  listMaxHeightClassName = "max-h-[268px]",
  autoFocusSearch = false,
  emptyHint,
}: LeadAgentSelectorListProps) {
  const { t } = useT("projects");
  const [search, setSearch] = useState("");
  const listId = useId();
  const list = useRef<HTMLDivElement>(null);
  const [highlighted, setHighlighted] = useState<string | null>(null);
  const recentIds = useMemo(() => readRecentLeadAgentIds(wsId), [wsId]);

  const query = search.trim().toLowerCase();
  const filtered = useMemo(() => {
    if (!query) return options;
    return options.filter(
      ({ agent, subtitle, providerLabel }) =>
        agent.name.toLowerCase().includes(query) ||
        matchesPinyin(agent.name, query) ||
        subtitle.toLowerCase().includes(query) ||
        (providerLabel?.toLowerCase().includes(query) ?? false),
    );
  }, [options, query]);

  const { recentOptions, otherOptions } = useMemo(() => {
    if (query) {
      return { recentOptions: [] as WorkbenchLeadAgentOption[], otherOptions: filtered };
    }
    const byId = new Map(filtered.map((item) => [item.agent.id, item]));
    const recent: WorkbenchLeadAgentOption[] = [];
    const seen = new Set<string>();
    for (const id of recentIds) {
      const hit = byId.get(id);
      if (hit) {
        recent.push(hit);
        seen.add(id);
      }
    }
    const others = filtered.filter((item) => !seen.has(item.agent.id));
    return { recentOptions: recent, otherOptions: others };
  }, [filtered, query, recentIds]);

  const ordered = [...recentOptions, ...otherOptions];
  const activeIndex = ordered.findIndex(({ agent }) => agent.id === highlighted);
  const choose = (id: string) => {
    recordRecentLeadAgentId(wsId, id);
    onSelect(id);
  };

  const renderRow = (item: WorkbenchLeadAgentOption) => {
    const selected = item.agent.id === selectedId;
    return (
      <button
        key={item.agent.id}
        type="button"
        data-testid={`lead-agent-option-${item.agent.id}`}
        id={listId + item.agent.id}
        role="option"
        aria-selected={selected}
        tabIndex={-1}
        onMouseMove={() => setHighlighted(item.agent.id)}
        onClick={() => choose(item.agent.id)}
        className={cn(
          "flex w-full items-center gap-2 rounded-lg px-2 py-2 text-left transition-colors cursor-pointer",
          selected && "bg-surface-selected",
          highlighted === item.agent.id && "bg-surface-hover",
        )}
      >
        <ActorAvatar actorType="agent" actorId={item.agent.id} size="sm" showStatusDot />
        <div className="flex min-w-0 flex-1 items-baseline gap-2">
          <span className="max-w-full shrink-0 truncate text-label font-medium text-foreground">{item.agent.name}</span>
          {item.subtitle && (
            <span className="min-w-0 truncate text-caption text-muted-foreground">{item.subtitle}</span>
          )}
        </div>
        {!item.isOnline && (
          <span className="shrink-0 text-caption text-faint-foreground">{t(($) => $.workbench.agent_offline)}</span>
        )}
        {selected && <Check className="size-4 shrink-0 text-foreground" />}
      </button>
    );
  };

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="shrink-0 border-b border-border/70 px-4 py-2">
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-0 size-3.5 text-faint-foreground" />
          <input
            type="text"
            autoFocus={autoFocusSearch}
            value={search}
            role="combobox"
            aria-label={t(($) => $.workbench.lead_picker_search)}
            aria-autocomplete="list"
            aria-expanded
            aria-controls={listId}
            aria-activedescendant={activeIndex < 0 ? undefined : listId + highlighted}
            onChange={(e) => {
              setSearch(e.target.value);
              setHighlighted(null);
              if (list.current) list.current.scrollTop = 0;
            }}
            onKeyDown={(event) => {
              if (isImeComposing(event) || !ordered.length) return;
              if (event.key === "Enter") {
                event.preventDefault();
                event.stopPropagation();
                choose(ordered[Math.max(activeIndex, 0)]!.agent.id);
              } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
                event.preventDefault();
                event.stopPropagation();
                const next = event.key === "ArrowDown"
                  ? (activeIndex + 1) % ordered.length
                  : (activeIndex <= 0 ? ordered.length : activeIndex) - 1;
                const id = ordered[next]!.agent.id;
                setHighlighted(id);
                document.getElementById(listId + id)?.scrollIntoView?.({ block: "nearest" });
              }
            }}
            placeholder={t(($) => $.workbench.lead_picker_search)}
            data-testid="lead-agent-picker-search"
            className="h-7 w-full bg-transparent pl-6 pr-2 text-caption text-foreground placeholder:text-faint-foreground focus:outline-none"
          />
        </div>
      </div>

      <div
        ref={list}
        id={listId}
        role="listbox"
        aria-label={t(($) => $.workbench.lead_picker_choose_title)}
        className={cn("min-h-0 flex-1 overflow-y-auto px-2 py-2", listMaxHeightClassName)}
      >
        {filtered.length === 0 ? (
          <div className="px-2 py-6 text-center text-caption text-muted-foreground">
            {(options.length === 0 && emptyHint) || t(($) => $.workbench.lead_picker_empty)}
          </div>
        ) : recentOptions.length > 0 ? (
          <div className="space-y-3">
            <div className="space-y-0.5">
              <div className="px-2 pb-1 text-micro font-medium text-muted-foreground">
                {t(($) => $.workbench.lead_picker_recent)}
              </div>
              {recentOptions.map(renderRow)}
            </div>
            {otherOptions.length > 0 && (
              <div className="space-y-0.5">
                <div className="px-2 pb-1 text-micro font-medium text-muted-foreground">
                  {t(($) => $.workbench.lead_picker_others)}
                </div>
                {otherOptions.map(renderRow)}
              </div>
            )}
          </div>
        ) : (
          <div className="space-y-0.5">{otherOptions.map(renderRow)}</div>
        )}
      </div>

      {(onCreateAgent || options.length > 0) && (
        <div className="flex shrink-0 items-center justify-between gap-2 border-t border-border/70 px-4 py-3">
          {onCreateAgent ? (
            <button
              type="button"
              data-testid="lead-agent-create-new"
              onClick={onCreateAgent}
              className="inline-flex items-center gap-1.5 text-caption text-foreground transition-colors hover:text-foreground/80 cursor-pointer"
            >
              <Plus className="size-3.5 text-muted-foreground" />
              <span>{t(($) => $.workbench.lead_picker_create_agent)}</span>
            </button>
          ) : (
            <span />
          )}
          <span className="text-micro tabular-nums text-faint-foreground">
            {t(($) => $.workbench.lead_picker_total, { count: options.length })}
          </span>
        </div>
      )}
    </div>
  );
}
