import type { QueryClient } from "@tanstack/react-query";
import type { Agent, AgentDetail, AgentName, AgentStatus } from "../types";
import { workspaceKeys } from "./queries";

const VALID_AGENT_STATUSES: ReadonlySet<string> = new Set<AgentStatus>([
  "idle",
  "working",
  "blocked",
  "error",
  "offline",
]);

interface StatusOnlyAgentPatch {
  id: string;
  status: AgentStatus;
  updatedAt: string;
  updatedAtMs: number;
}

function parseStatusOnlyAgentPatch(payload: unknown): StatusOnlyAgentPatch | null {
  if (!payload || typeof payload !== "object") return null;
  const record = payload as Record<string, unknown>;
  if (record.status_only !== true) return null;

  const agent = record.agent;
  if (!agent || typeof agent !== "object") return null;
  const fields = agent as Record<string, unknown>;
  if (typeof fields.id !== "string" || !fields.id) return null;
  if (typeof fields.status !== "string" || !VALID_AGENT_STATUSES.has(fields.status)) {
    return null;
  }
  if (typeof fields.updated_at !== "string" || !fields.updated_at) return null;
  const updatedAtMs = Date.parse(fields.updated_at);
  if (Number.isNaN(updatedAtMs)) return null;

  return {
    id: fields.id,
    status: fields.status as AgentStatus,
    updatedAt: fields.updated_at,
    updatedAtMs,
  };
}

type AgentPatchOutcome<T extends Agent> =
  | { kind: "noop" }
  | { kind: "ambiguous" }
  | { kind: "update"; next: T };

function evaluateAgentStatusPatch<T extends Agent>(
  agent: T,
  patch: StatusOnlyAgentPatch,
): AgentPatchOutcome<T> {
  const existingMs = Date.parse(agent.updated_at);
  if (!Number.isNaN(existingMs)) {
    if (existingMs > patch.updatedAtMs) {
      return { kind: "noop" };
    }
    // `updated_at` is serialized at second precision (RFC3339). A same-second
    // status difference is ambiguous (e.g. a task starts and completes within
    // the same second and events arrive out of order), so fall back to a
    // coalesced refetch instead of risking a stale status sticking in cache.
    if (existingMs === patch.updatedAtMs) {
      return agent.status === patch.status
        ? { kind: "noop" }
        : { kind: "ambiguous" };
    }
  }
  if (agent.status === patch.status && agent.updated_at === patch.updatedAt) {
    return { kind: "noop" };
  }
  return {
    kind: "update",
    next: {
      ...agent,
      status: patch.status,
      updated_at: patch.updatedAt,
    },
  };
}

/** The agents an event shows to everyone who can read the content it is about. */
function agentsShownByEvent(type: string, payload: unknown): (string | null | undefined)[] {
  const p = payload as {
    comment?: { author_type?: string; author_id?: string };
    issue?: {
      assignee_type?: string | null;
      assignee_id?: string | null;
      creator_type?: string;
      creator_id?: string;
    };
    agent_id?: string;
    issue_id?: string;
    doc_id?: string;
  } | null;
  switch (type) {
    case "comment:created":
      return p?.comment?.author_type === "agent" ? [p.comment.author_id] : [];
    case "issue:created":
    case "issue:updated":
      return [
        p?.issue?.assignee_type === "agent" ? p.issue.assignee_id : null,
        // Not on updates: a creator deleted since has no name to fetch, and
        // every edit would ask again.
        type === "issue:created" && p?.issue?.creator_type === "agent" ? p.issue.creator_id : null,
      ];
    case "task:queued":
    case "task:dispatch":
      return p?.issue_id || p?.doc_id ? [p.agent_id] : [];
    default:
      return [];
  }
}

/**
 * Whether an event shows an agent that neither the directory nor the cached
 * names know: someone's private agent the viewer meets for the first time, so
 * the names are out of date.
 */
export function showsUnnamedAgent(qc: QueryClient, wsId: string, type: string, payload: unknown): boolean {
  const shown = agentsShownByEvent(type, payload).filter((id) => !!id);
  if (shown.length === 0) return false;
  const agents = qc.getQueryData<Agent[]>(workspaceKeys.agents(wsId));
  const names = qc.getQueryData<AgentName[] | null>(workspaceKeys.agentNames(wsId));
  // Null names: the server has no such endpoint, so asking again is no use.
  if (!agents || !names) return false;
  return shown.some((id) => !agents.some((a) => a.id === id) && !names.some((a) => a.id === id));
}

/**
 * Patches cached workspace agent list and detail entries in place when an
 * `agent:status` event carries `status_only: true` (task start/completion
 * reconciliation). Returns `true` when the cache is fully handled and no full
 * list refetch is needed; returns `false` to fall back to the coalesced
 * refetch path (e.g. older servers, config edits, unknown agents, same-second
 * status conflicts, or queries that are currently fetching or already
 * invalidated).
 */
export function patchAgentStatusFromEvent(
  qc: QueryClient,
  wsId: string,
  payload: unknown,
): boolean {
  const patch = parseStatusOnlyAgentPatch(payload);
  if (!patch) return false;

  const cache = qc.getQueryCache();
  const listKey = workspaceKeys.agents(wsId);
  const detailKey = workspaceKeys.agent(wsId, patch.id);
  const listQuery = cache.find<Agent[]>({ queryKey: listKey, exact: true });
  const detailQuery = cache.find<AgentDetail>({ queryKey: detailKey, exact: true });

  // Fall back when a query is already fetching (a pre-event response could
  // overwrite this patch) or already invalidated (setQueryData would clear
  // the invalidated flag before the pending refetch lands).
  for (const query of [listQuery, detailQuery]) {
    if (!query) continue;
    if (query.state.fetchStatus === "fetching" || query.state.isInvalidated) {
      return false;
    }
  }

  const listData = listQuery?.state.data;
  let listIdx = -1;
  let listOutcome: AgentPatchOutcome<Agent> | undefined;
  if (Array.isArray(listData)) {
    listIdx = listData.findIndex((item) => item.id === patch.id);
    if (listIdx === -1) {
      return false;
    }
    listOutcome = evaluateAgentStatusPatch(listData[listIdx]!, patch);
    if (listOutcome.kind === "ambiguous") {
      return false;
    }
  }

  const detailData = detailQuery?.state.data;
  let detailOutcome: AgentPatchOutcome<AgentDetail> | undefined;
  if (detailData) {
    detailOutcome = evaluateAgentStatusPatch(detailData, patch);
    if (detailOutcome.kind === "ambiguous") {
      return false;
    }
  }

  // Preserve the previous dataUpdatedAt on local patches so agentListOptions'
  // refetchInterval keeps its deadline anchored to the last server fetch.
  if (listQuery && Array.isArray(listData) && listOutcome?.kind === "update") {
    const prevUpdatedAt = listQuery.state.dataUpdatedAt;
    const nextList = listData.map((item, idx) =>
      idx === listIdx ? listOutcome.next : item,
    );
    qc.setQueryData<Agent[]>(
      listKey,
      nextList,
      prevUpdatedAt > 0 ? { updatedAt: prevUpdatedAt } : undefined,
    );
  }

  if (detailQuery && detailOutcome?.kind === "update") {
    const prevUpdatedAt = detailQuery.state.dataUpdatedAt;
    qc.setQueryData<AgentDetail>(
      detailKey,
      detailOutcome.next,
      prevUpdatedAt > 0 ? { updatedAt: prevUpdatedAt } : undefined,
    );
  }

  return true;
}
