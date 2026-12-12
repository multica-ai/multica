import { api, ApiError } from "../api";
import type { Issue, IssueSummary } from "../types";

export const ISSUE_SUMMARY_BATCH_WINDOW_MS = 20;
export const ISSUE_SUMMARY_MAX_BATCH_SIZE = 100;
export const ISSUE_SUMMARY_FALLBACK_TTL_MS = 60_000;

interface SummaryWaiter {
  resolve: (value: IssueSummary | null) => void;
  reject: (reason: unknown) => void;
}

interface PendingEntry {
  rawKey: string;
  waiters: SummaryWaiter[];
}

interface WorkspaceBatchQueue {
  ids: Map<string, PendingEntry>;
  identifiers: Map<string, PendingEntry>;
  timer: ReturnType<typeof setTimeout> | null;
}

const queues = new Map<string, WorkspaceBatchQueue>();
let fallbackUntil = 0;

export function toIssueSummary(issue: Issue): IssueSummary {
  return {
    id: issue.id,
    workspace_id: issue.workspace_id,
    number: issue.number,
    identifier: issue.identifier,
    title: issue.title,
    status: issue.status,
    status_category: issue.status_category,
    status_name: issue.status_name,
    priority: issue.priority,
    assignee_type: issue.assignee_type,
    assignee_id: issue.assignee_id,
    project_id: issue.project_id,
    revision: issue.revision,
  };
}

function getOrCreateQueue(wsId: string): WorkspaceBatchQueue {
  let queue = queues.get(wsId);
  if (!queue) {
    queue = {
      ids: new Map(),
      identifiers: new Map(),
      timer: null,
    };
    queues.set(wsId, queue);
  }
  return queue;
}

function resolveAll(waiters: SummaryWaiter[], value: IssueSummary | null): void {
  for (const waiter of waiters) {
    waiter.resolve(value);
  }
}

function rejectAll(waiters: SummaryWaiter[], reason: unknown): void {
  for (const waiter of waiters) {
    waiter.reject(reason);
  }
}

function fallbackSingleFetches(
  wsId: string,
  ids: Map<string, PendingEntry>,
  identifiers: Map<string, PendingEntry>,
): void {
  const entries = [...ids.values(), ...identifiers.values()];
  for (const entry of entries) {
    void api
      .getIssue(entry.rawKey, { workspaceId: wsId })
      .then((issue) => {
        resolveAll(entry.waiters, toIssueSummary(issue));
      })
      .catch((err: unknown) => {
        if (err instanceof ApiError && err.status === 404) {
          resolveAll(entry.waiters, null);
          return;
        }
        rejectAll(entry.waiters, err);
      });
  }
}

function flushWorkspace(wsId: string): void {
  const queue = queues.get(wsId);
  if (!queue) return;
  if (queue.timer !== null) {
    clearTimeout(queue.timer);
    queue.timer = null;
  }
  queues.delete(wsId);

  const { ids, identifiers } = queue;
  if (ids.size === 0 && identifiers.size === 0) return;

  if (Date.now() < fallbackUntil) {
    fallbackSingleFetches(wsId, ids, identifiers);
    return;
  }

  const rawIds = Array.from(ids.values(), (entry) => entry.rawKey);
  const rawIdentifiers = Array.from(identifiers.values(), (entry) => entry.rawKey);

  // Batch requests are intentionally not bound to any single component's
  // AbortSignal so one unmounting chip does not cancel sibling lookups.
  void api
    .getIssueSummaries(wsId, { ids: rawIds, identifiers: rawIdentifiers })
    .then((response) => {
      const byId = new Map<string, IssueSummary>();
      const byIdentifier = new Map<string, IssueSummary>();
      for (const summary of response.summaries) {
        byId.set(summary.id.toLowerCase(), summary);
        byIdentifier.set(summary.identifier.toUpperCase(), summary);
      }
      for (const [normId, entry] of ids) {
        resolveAll(entry.waiters, byId.get(normId) ?? null);
      }
      for (const [normIdentifier, entry] of identifiers) {
        resolveAll(entry.waiters, byIdentifier.get(normIdentifier) ?? null);
      }
    })
    .catch((err: unknown) => {
      // Rolling-deploy fallback: an older backend pod without
      // POST /api/issues/summaries answers 404 or 405.
      if (err instanceof ApiError && (err.status === 404 || err.status === 405)) {
        fallbackUntil = Date.now() + ISSUE_SUMMARY_FALLBACK_TTL_MS;
        fallbackSingleFetches(wsId, ids, identifiers);
        return;
      }
      for (const entry of ids.values()) {
        rejectAll(entry.waiters, err);
      }
      for (const entry of identifiers.values()) {
        rejectAll(entry.waiters, err);
      }
    });
}

function enqueue(
  wsId: string,
  kind: "id" | "identifier",
  rawKey: string,
): Promise<IssueSummary | null> {
  const trimmed = rawKey.trim();
  if (!wsId || !trimmed) {
    return Promise.resolve(null);
  }

  return new Promise<IssueSummary | null>((resolve, reject) => {
    const queue = getOrCreateQueue(wsId);
    const map = kind === "id" ? queue.ids : queue.identifiers;
    const normalizedKey = kind === "id" ? trimmed.toLowerCase() : trimmed.toUpperCase();
    const existing = map.get(normalizedKey);
    if (existing) {
      existing.waiters.push({ resolve, reject });
    } else {
      map.set(normalizedKey, {
        rawKey: trimmed,
        waiters: [{ resolve, reject }],
      });
    }

    if (queue.ids.size + queue.identifiers.size >= ISSUE_SUMMARY_MAX_BATCH_SIZE) {
      flushWorkspace(wsId);
      return;
    }

    if (queue.timer === null) {
      queue.timer = setTimeout(() => {
        flushWorkspace(wsId);
      }, ISSUE_SUMMARY_BATCH_WINDOW_MS);
    }
  });
}

export function batchFetchIssueSummaryById(
  wsId: string,
  id: string,
): Promise<IssueSummary | null> {
  return enqueue(wsId, "id", id);
}

export function batchFetchIssueSummaryByIdentifier(
  wsId: string,
  identifier: string,
): Promise<IssueSummary | null> {
  return enqueue(wsId, "identifier", identifier);
}

export function resetIssueSummaryBatcherForTest(): void {
  for (const queue of queues.values()) {
    if (queue.timer !== null) {
      clearTimeout(queue.timer);
    }
  }
  queues.clear();
  fallbackUntil = 0;
}
