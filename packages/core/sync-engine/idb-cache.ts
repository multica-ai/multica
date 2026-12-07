import type { QueryClient, QueryKey } from "@tanstack/react-query";
import type { Issue, User, Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { projectKeys } from "../projects/queries";
import { runtimeKeys } from "../runtimes/queries";
import { issueStatusKeys } from "../issue-statuses/queries";
import { issueViewKeys } from "../issue-views/queries";
import { pinKeys } from "../pins/queries";
import { inboxKeys } from "../inbox/queries";
import { agentTaskSnapshotKeys } from "../agents/queries";
import { issueKeys } from "../issues/queries";

const IDB_NAME = "multica-query-cache-v1";
const IDB_STORE = "entries";
const MAX_PERSISTED_ENTRIES = 600;
const MAX_ENTRY_AGE_MS = 24 * 60 * 60 * 1000; // 24h
const CACHED_USER_KEY = "multica_sync_user_v1";
const SYNC_CURSOR_PREFIX = "multica_sync_cursor_v1:";

export interface BootstrapPayload {
  sync_cursor?: string;
  workspace_id?: string;
  workspace_slug?: string;
  me?: User;
  workspaces?: Workspace[];
  unread_summary?: unknown;
  members?: unknown;
  agents?: unknown;
  runtimes?: unknown;
  squads?: unknown;
  projects?: unknown;
  issue_statuses?: unknown;
  issue_views?: unknown;
  pins?: unknown;
  agent_task_snapshot?: unknown;
  issues_recent?: { issues?: Issue[]; total?: number };
}

export interface SyncDeltaPayload {
  cursor: string;
  has_changes: boolean;
  issues: Issue[];
  inbox_count: number;
}

interface PersistedEntry {
  keyHash: string;
  queryKey: QueryKey;
  data: unknown;
  updatedAt: number;
}

const PERSISTABLE_ROOTS = new Set([
  "workspaces",
  "projects",
  "runtimes",
  "issue-statuses",
  "issue-views",
  "pins",
  "inbox",
  "issues",
  "properties",
  "labels",
  "chat",
  "invitations",
]);

function isPersistableKey(key: QueryKey): boolean {
  if (!Array.isArray(key) || key.length === 0) return false;
  const root = key[0];
  if (typeof root !== "string" || !PERSISTABLE_ROOTS.has(root)) return false;
  // Avoid persisting huge binary/transient previews or trigger previews
  const serialized = JSON.stringify(key);
  if (serialized.includes("trigger-preview") || serialized.includes("archived-facets")) {
    return false;
  }
  return true;
}

function openCacheDB(): Promise<IDBDatabase | null> {
  if (typeof indexedDB === "undefined") return Promise.resolve(null);
  return new Promise((resolve) => {
    try {
      const req = indexedDB.open(IDB_NAME, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(IDB_STORE)) {
          db.createObjectStore(IDB_STORE, { keyPath: "keyHash" });
        }
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => resolve(null);
    } catch {
      resolve(null);
    }
  });
}

let dbPromise: Promise<IDBDatabase | null> | null = null;
function getCacheDB(): Promise<IDBDatabase | null> {
  if (!dbPromise) dbPromise = openCacheDB();
  return dbPromise;
}

export function getCachedUser(): User | null {
  if (typeof localStorage === "undefined") return null;
  try {
    const raw = localStorage.getItem(CACHED_USER_KEY);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as { user?: User; ts?: number };
    if (!parsed?.user?.id) return null;
    if (parsed.ts && Date.now() - parsed.ts > MAX_ENTRY_AGE_MS) return null;
    return parsed.user;
  } catch {
    return null;
  }
}

export function setCachedUser(user: User | null): void {
  if (typeof localStorage === "undefined") return;
  try {
    if (!user) {
      localStorage.removeItem(CACHED_USER_KEY);
      return;
    }
    localStorage.setItem(CACHED_USER_KEY, JSON.stringify({ user, ts: Date.now() }));
  } catch {
    // ignore quota errors
  }
}

export function getWorkspaceSyncCursor(wsId: string): string | null {
  if (typeof localStorage === "undefined" || !wsId) return null;
  try {
    return localStorage.getItem(SYNC_CURSOR_PREFIX + wsId);
  } catch {
    return null;
  }
}

export function setWorkspaceSyncCursor(wsId: string, cursor: string | undefined): void {
  if (typeof localStorage === "undefined" || !wsId || !cursor) return;
  try {
    localStorage.setItem(SYNC_CURSOR_PREFIX + wsId, cursor);
  } catch {
    // ignore
  }
}

export function clearIDBQueryCache(): void {
  setCachedUser(null);
  if (typeof localStorage !== "undefined") {
    try {
      const toRemove: string[] = [];
      for (let i = 0; i < localStorage.length; i++) {
        const k = localStorage.key(i);
        if (k && k.startsWith(SYNC_CURSOR_PREFIX)) toRemove.push(k);
      }
      toRemove.forEach((k) => localStorage.removeItem(k));
    } catch {
      // ignore
    }
  }
  void getCacheDB().then((db) => {
    if (!db) return;
    try {
      const tx = db.transaction(IDB_STORE, "readwrite");
      tx.objectStore(IDB_STORE).clear();
    } catch {
      // ignore
    }
  });
}

/**
 * Hydrates React Query from IndexedDB in one getAll() transaction (~2-5ms),
 * giving warm reloads and workspace switches instant local-first rendering.
 */
export async function hydrateQueryClientFromIDB(qc: QueryClient): Promise<number> {
  const db = await getCacheDB();
  if (!db) return 0;
  return new Promise((resolve) => {
    try {
      const tx = db.transaction(IDB_STORE, "readonly");
      const req = tx.objectStore(IDB_STORE).getAll();
      req.onsuccess = () => {
        const rows = (req.result as PersistedEntry[] | undefined) ?? [];
        const cutoff = Date.now() - MAX_ENTRY_AGE_MS;
        let hydrated = 0;
        for (const row of rows) {
          if (!row?.queryKey || row.updatedAt < cutoff) continue;
          // Do not overwrite fresher in-memory data if already fetched
          const existing = qc.getQueryState(row.queryKey);
          if (existing?.dataUpdatedAt && existing.dataUpdatedAt >= row.updatedAt) {
            continue;
          }
          qc.setQueryData(row.queryKey, row.data, { updatedAt: row.updatedAt });
          hydrated++;
        }
        resolve(hydrated);
      };
      req.onerror = () => resolve(0);
    } catch {
      resolve(0);
    }
  });
}

/**
 * Subscribes to React Query cache updates and persists eligible entries to
 * IndexedDB in debounced 200ms batches (zero main-thread blocking).
 */
export function attachIDBQueryPersistence(qc: QueryClient): () => void {
  if (typeof indexedDB === "undefined") return () => {};

  const pending = new Map<string, PersistedEntry>();
  let flushTimer: ReturnType<typeof setTimeout> | null = null;

  const flush = () => {
    flushTimer = null;
    if (pending.size === 0) return;
    const batch = Array.from(pending.values());
    pending.clear();

    void getCacheDB().then((db) => {
      if (!db) return;
      try {
        const tx = db.transaction(IDB_STORE, "readwrite");
        const store = tx.objectStore(IDB_STORE);
        for (const item of batch) {
          try {
            store.put(item);
          } catch {
            // Skip non-structured-cloneable values
          }
        }
        // Best-effort cap check
        const countReq = store.count();
        countReq.onsuccess = () => {
          if (countReq.result > MAX_PERSISTED_ENTRIES) {
            const allReq = store.getAll();
            allReq.onsuccess = () => {
              const all = (allReq.result as PersistedEntry[]).sort((a, b) => a.updatedAt - b.updatedAt);
              const excess = all.length - Math.floor(MAX_PERSISTED_ENTRIES * 0.8);
              for (let i = 0; i < excess; i++) {
                store.delete(all[i]!.keyHash);
              }
            };
          }
        };
      } catch {
        // ignore IDB errors
      }
    });
  };

  const unsub = qc.getQueryCache().subscribe((event) => {
    if (event.type !== "updated" || event.action?.type !== "success") return;
    const q = event.query;
    if (q.state.data === undefined || !isPersistableKey(q.queryKey)) return;
    pending.set(q.queryHash, {
      keyHash: q.queryHash,
      queryKey: q.queryKey,
      data: q.state.data,
      updatedAt: q.state.dataUpdatedAt || Date.now(),
    });
    if (!flushTimer) {
      flushTimer = setTimeout(flush, 200);
    }
  });

  return () => {
    unsub();
    if (flushTimer) {
      clearTimeout(flushTimer);
      flush();
    }
  };
}

/**
 * Seeds all workspace shell query caches from one GET /api/bootstrap response.
 */
export function hydrateFromBootstrap(qc: QueryClient, data: BootstrapPayload): void {
  const now = Date.now();
  if (data.me) setCachedUser(data.me);
  if (Array.isArray(data.workspaces)) {
    qc.setQueryData(workspaceKeys.list(), data.workspaces, { updatedAt: now });
  }
  if (Array.isArray(data.unread_summary)) {
    qc.setQueryData(inboxKeys.unreadSummary(), data.unread_summary, { updatedAt: now });
  }

  const wsId = data.workspace_id;
  if (!wsId) return;
  if (data.sync_cursor) {
    setWorkspaceSyncCursor(wsId, data.sync_cursor);
  }
  if (Array.isArray(data.members)) {
    qc.setQueryData(workspaceKeys.members(wsId), data.members, { updatedAt: now });
  }
  if (Array.isArray(data.agents)) {
    qc.setQueryData(workspaceKeys.agents(wsId), data.agents, { updatedAt: now });
  }
  if (Array.isArray(data.runtimes)) {
    qc.setQueryData(runtimeKeys.list(wsId), data.runtimes, { updatedAt: now });
  }
  if (Array.isArray(data.squads)) {
    qc.setQueryData(workspaceKeys.squads(wsId), data.squads, { updatedAt: now });
  }
  if (data.projects && typeof data.projects === "object") {
    qc.setQueryData(projectKeys.list(wsId), data.projects, { updatedAt: now });
  }
  if (data.issue_statuses && typeof data.issue_statuses === "object") {
    qc.setQueryData(issueStatusKeys.list(wsId), data.issue_statuses, { updatedAt: now });
  }
  if (Array.isArray(data.issue_views)) {
    qc.setQueryData(issueViewKeys.everywhere(wsId), data.issue_views, { updatedAt: now });
  }
  if (Array.isArray(data.pins) && data.me?.id) {
    qc.setQueryData(pinKeys.list(wsId, data.me.id), data.pins, { updatedAt: now });
  }
  if (Array.isArray(data.agent_task_snapshot)) {
    qc.setQueryData(agentTaskSnapshotKeys.list(wsId), data.agent_task_snapshot, { updatedAt: now });
  }
}

/**
 * Reconciles a warm workspace via one lightweight GET /api/sync/delta call
 * instead of firing 38 invalidations on workspace switch or WS reconnect.
 * Returns true if delta reconciliation succeeded; false tells caller to fall
 * back to full invalidation.
 */
export async function reconcileWorkspaceDelta(
  qc: QueryClient,
  fetchDelta: (cursor: string) => Promise<SyncDeltaPayload>,
  wsId: string,
): Promise<boolean> {
  const cursor = getWorkspaceSyncCursor(wsId);
  if (!cursor) return false;
  try {
    const delta = await fetchDelta(cursor);
    if (delta.cursor) {
      setWorkspaceSyncCursor(wsId, delta.cursor);
    }
    if (!delta.has_changes) {
      return true;
    }
    // Patch changed issues into any matching detail caches & refresh projections if needed
    if (delta.issues.length > 0) {
      for (const issue of delta.issues) {
        const existing = qc.getQueryData<Issue>(issueKeys.detail(wsId, issue.id));
        if (existing) {
          qc.setQueryData(issueKeys.detail(wsId, issue.id), {
            ...existing,
            ...issue,
            description: issue.description ?? existing.description,
          });
        }
      }
      void qc.invalidateQueries({ queryKey: issueKeys.tableAll(wsId) });
    }
    if (delta.inbox_count > 0) {
      void qc.invalidateQueries({ queryKey: inboxKeys.list(wsId) });
      void qc.invalidateQueries({ queryKey: inboxKeys.unreadSummary() });
    }
    return true;
  } catch {
    return false;
  }
}
