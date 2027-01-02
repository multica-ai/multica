"use client";

import { useCallback, useMemo, useRef } from "react";
import {
  hashKey,
  useQuery,
  useQueryClient,
  type QueryClient,
  type QueryKey,
} from "@tanstack/react-query";
import type { IssueViewPreference } from "../api/schemas";
import {
  issueViewPreferenceOptions,
  useUpdateIssueViewPreference,
} from "../issue-views/preferences";

export const RUNTIME_QUOTA_PREFS_SCOPE = {
  scope_type: "runtime_quota",
} as const;

export const RUNTIME_QUOTA_SAVE_FAILED_TOAST_ID =
  "runtime-quota-pref-save-failed";

export interface RuntimeQuotaPrefs {
  hiddenRuntimeIds: string[];
}

export const EMPTY_RUNTIME_QUOTA_PREFS: RuntimeQuotaPrefs = {
  hiddenRuntimeIds: [],
};

function normalizeRuntimeIds(value: unknown): string[] {
  if (!Array.isArray(value)) return [];
  const seen = new Set<string>();
  const ids: string[] = [];
  for (const item of value) {
    if (typeof item !== "string") continue;
    const trimmed = item.trim();
    if (!trimmed || seen.has(trimmed)) continue;
    seen.add(trimmed);
    ids.push(trimmed);
  }
  return ids;
}

export function runtimeQuotaPrefsFromDoc(doc: unknown): RuntimeQuotaPrefs {
  if (!doc || typeof doc !== "object" || Array.isArray(doc)) {
    return EMPTY_RUNTIME_QUOTA_PREFS;
  }
  const hiddenRuntimeIds = normalizeRuntimeIds(
    (doc as Record<string, unknown>).hidden_runtime_ids,
  );
  return hiddenRuntimeIds.length > 0
    ? { hiddenRuntimeIds }
    : EMPTY_RUNTIME_QUOTA_PREFS;
}

export function runtimeQuotaPrefsToDoc(
  prefs: RuntimeQuotaPrefs,
): Record<string, unknown> {
  return { hidden_runtime_ids: normalizeRuntimeIds(prefs.hiddenRuntimeIds) };
}

export function computeHideRuntimeQuota(
  prefs: RuntimeQuotaPrefs,
  runtimeId: string,
): RuntimeQuotaPrefs {
  const id = runtimeId.trim();
  if (!id || prefs.hiddenRuntimeIds.includes(id)) return prefs;
  return { hiddenRuntimeIds: [...prefs.hiddenRuntimeIds, id] };
}

export function computeRestoreRuntimeQuota(
  prefs: RuntimeQuotaPrefs,
  runtimeId: string,
): RuntimeQuotaPrefs {
  const id = runtimeId.trim();
  if (!id || !prefs.hiddenRuntimeIds.includes(id)) return prefs;
  return {
    hiddenRuntimeIds: prefs.hiddenRuntimeIds.filter((item) => item !== id),
  };
}

export function computeRestoreAllRuntimeQuotas(): RuntimeQuotaPrefs {
  return EMPTY_RUNTIME_QUOTA_PREFS;
}

function prefsFromSaved(
  saved: IssueViewPreference | undefined,
): RuntimeQuotaPrefs {
  return saved?.updated_at
    ? runtimeQuotaPrefsFromDoc(saved.prefs)
    : EMPTY_RUNTIME_QUOTA_PREFS;
}

function sameRuntimeIds(a: RuntimeQuotaPrefs, b: RuntimeQuotaPrefs): boolean {
  return (
    a.hiddenRuntimeIds.length === b.hiddenRuntimeIds.length &&
    a.hiddenRuntimeIds.every((id, i) => id === b.hiddenRuntimeIds[i])
  );
}

/**
 * Cross-device cloud-synced per-user hidden runtime IDs for the Runtime Quotas
 * popover. Stored under `issue_view_preference` (`scope_type = 'runtime_quota'`)
 * with no localStorage mirror so switching accounts never leaks state.
 */
export function useRuntimeQuotaPrefs(
  wsId: string,
  options?: { enabled?: boolean },
): RuntimeQuotaPrefs & {
  hiddenSet: Set<string>;
  isLoading: boolean;
  isSuccess: boolean;
} {
  const enabled = Boolean(wsId) && (options?.enabled ?? true);
  const { data, isLoading, isSuccess } = useQuery({
    ...issueViewPreferenceOptions(wsId, RUNTIME_QUOTA_PREFS_SCOPE),
    enabled,
    retry: false,
  });
  const prefs = useMemo(() => prefsFromSaved(data), [data]);
  const hiddenSet = useMemo(
    () => new Set(prefs.hiddenRuntimeIds),
    [prefs.hiddenRuntimeIds],
  );
  return {
    ...prefs,
    hiddenSet,
    isLoading,
    isSuccess,
  };
}

interface PendingQuotaOp {
  updater: (prev: RuntimeQuotaPrefs) => RuntimeQuotaPrefs;
  execute: (
    nextDoc: Record<string, unknown>,
    baseDoc: Record<string, unknown>,
  ) => Promise<boolean>;
  onFailed?: () => void;
  resolve: (ok: boolean) => void;
}

interface QuotaMutationQueue {
  running: boolean;
  confirmed: IssueViewPreference | undefined;
  pending: PendingQuotaOp[];
}

/**
 * Per-(QueryClient, queryKey) FIFO intent queue. Operations are stored as
 * updater functions instead of precomputed snapshots so a failed write drops
 * only its own intent and queued operations recompute against the confirmed
 * server state instead of resurrecting the failed change.
 */
const mutationQueues = new WeakMap<
  QueryClient,
  Map<string, QuotaMutationQueue>
>();

function getOrCreateQueue(
  qc: QueryClient,
  queryKey: QueryKey,
): { map: Map<string, QuotaMutationQueue>; key: string; queue: QuotaMutationQueue } {
  let map = mutationQueues.get(qc);
  if (!map) {
    map = new Map();
    mutationQueues.set(qc, map);
  }
  const key = hashKey(queryKey);
  let queue = map.get(key);
  if (!queue) {
    queue = { running: false, confirmed: undefined, pending: [] };
    map.set(key, queue);
  }
  return { map, key, queue };
}

function foldQuotaOps(
  base: RuntimeQuotaPrefs,
  ops: readonly PendingQuotaOp[],
): RuntimeQuotaPrefs {
  let current = base;
  for (const op of ops) {
    current = op.updater(current);
  }
  return current;
}

function buildProjectedDoc(
  confirmed: IssueViewPreference | undefined,
  prefs: RuntimeQuotaPrefs,
): IssueViewPreference {
  const existingPrefs =
    confirmed?.prefs && typeof confirmed.prefs === "object" && !Array.isArray(confirmed.prefs)
      ? confirmed.prefs
      : {};
  return {
    scope_type: RUNTIME_QUOTA_PREFS_SCOPE.scope_type,
    scope_id: confirmed?.scope_id ?? null,
    updated_at: confirmed?.updated_at || new Date().toISOString(),
    prefs: {
      hidden: [],
      order: [],
      ...existingPrefs,
      ...runtimeQuotaPrefsToDoc(prefs),
    },
  };
}

function applyOptimisticProjection(
  qc: QueryClient,
  queryKey: QueryKey,
  queue: QuotaMutationQueue,
): void {
  if (queue.pending.length === 0) {
    if (queue.confirmed !== undefined) {
      qc.setQueryData<IssueViewPreference>(queryKey, queue.confirmed);
    } else {
      void qc.resetQueries({ queryKey, exact: true });
    }
    return;
  }
  const projected = foldQuotaOps(prefsFromSaved(queue.confirmed), queue.pending);
  qc.setQueryData<IssueViewPreference>(
    queryKey,
    buildProjectedDoc(queue.confirmed, projected),
  );
}

async function drainQueue(
  qc: QueryClient,
  queryKey: QueryKey,
  map: Map<string, QuotaMutationQueue>,
  key: string,
  queue: QuotaMutationQueue,
): Promise<void> {
  queue.running = true;
  try {
    while (queue.pending.length > 0) {
      const op = queue.pending[0]!;
      const basePrefs = prefsFromSaved(queue.confirmed);
      const nextPrefs = op.updater(basePrefs);
      if (sameRuntimeIds(basePrefs, nextPrefs)) {
        queue.pending.shift();
        op.resolve(true);
        continue;
      }
      const ok = await op.execute(
        runtimeQuotaPrefsToDoc(nextPrefs),
        runtimeQuotaPrefsToDoc(basePrefs),
      );
      queue.pending.shift();
      if (ok) {
        const cached = qc.getQueryData<IssueViewPreference>(queryKey);
        const existingPrefs =
          queue.confirmed?.prefs &&
          typeof queue.confirmed.prefs === "object" &&
          !Array.isArray(queue.confirmed.prefs)
            ? queue.confirmed.prefs
            : {};
        queue.confirmed = {
          scope_type: RUNTIME_QUOTA_PREFS_SCOPE.scope_type,
          scope_id: cached?.scope_id ?? queue.confirmed?.scope_id ?? null,
          updated_at:
            cached?.updated_at ||
            queue.confirmed?.updated_at ||
            new Date().toISOString(),
          prefs: {
            hidden: [],
            order: [],
            ...existingPrefs,
            ...runtimeQuotaPrefsToDoc(nextPrefs),
          },
        };
        if (queue.pending.length > 0) {
          applyOptimisticProjection(qc, queryKey, queue);
        }
        op.resolve(true);
      } else {
        // Leave queue.confirmed intact so remaining queued ops recompute on
        // top of the last confirmed state instead of resurrecting this failure.
        applyOptimisticProjection(qc, queryKey, queue);
        op.onFailed?.();
        op.resolve(false);
      }
    }
  } finally {
    queue.running = false;
    if (queue.pending.length === 0) {
      map.delete(key);
      void qc.invalidateQueries({ queryKey, exact: true });
    }
  }
}

export function useRuntimeQuotaActions(
  wsId: string,
  options?: { enabled?: boolean; onSaveFailed?: () => void },
) {
  const enabled = Boolean(wsId) && (options?.enabled ?? true);
  const onSaveFailed = options?.onSaveFailed;
  const qc = useQueryClient();
  // Obtain queryKey via issueViewPreferenceOptions instead of importing
  // issueViewPrefKeys so lightweight test mocks of preferences stay compatible.
  const queryKey = useMemo(
    () => issueViewPreferenceOptions(wsId, RUNTIME_QUOTA_PREFS_SCOPE).queryKey,
    [wsId],
  );
  const saveFailedRef = useRef(false);

  const handleSaveError = useCallback(() => {
    saveFailedRef.current = true;
  }, []);

  const saveRemote = useUpdateIssueViewPreference(
    wsId,
    RUNTIME_QUOTA_PREFS_SCOPE,
    { onError: handleSaveError, skipOptimistic: true },
  );

  const execute = useCallback(
    async (
      nextDoc: Record<string, unknown>,
      baseDoc: Record<string, unknown>,
    ): Promise<boolean> => {
      saveFailedRef.current = false;
      await saveRemote(nextDoc, baseDoc);
      return !saveFailedRef.current;
    },
    [saveRemote],
  );

  const commit = useCallback(
    async (
      updater: (prev: RuntimeQuotaPrefs) => RuntimeQuotaPrefs,
    ): Promise<boolean> => {
      if (!enabled) return false;
      const prefOptions = issueViewPreferenceOptions(
        wsId,
        RUNTIME_QUOTA_PREFS_SCOPE,
      );
      const read = () => {
        const query = qc.getQueryCache().find({ queryKey: prefOptions.queryKey });
        return query?.state.status === "success" ? query : undefined;
      };
      let current = read();
      if (!current) {
        await qc
          .fetchQuery({ ...prefOptions, retry: false, staleTime: 0 })
          .catch(() => undefined);
        current = read();
        if (!current) {
          onSaveFailed?.();
          return false;
        }
      }
      const { map, key, queue } = getOrCreateQueue(qc, queryKey);
      if (!queue.running) {
        await qc.cancelQueries({ queryKey, exact: true });
        if (!queue.running) {
          queue.confirmed = qc.getQueryData<IssueViewPreference>(queryKey);
        }
      }
      const projected = foldQuotaOps(
        prefsFromSaved(queue.confirmed),
        queue.pending,
      );
      if (sameRuntimeIds(projected, updater(projected))) {
        return true;
      }

      return new Promise<boolean>((resolve) => {
        queue.pending.push({
          updater,
          execute,
          onFailed: onSaveFailed,
          resolve,
        });
        applyOptimisticProjection(qc, queryKey, queue);
        if (!queue.running) {
          void drainQueue(qc, queryKey, map, key, queue);
        }
      });
    },
    [enabled, qc, wsId, queryKey, execute, onSaveFailed],
  );

  return useMemo(
    () => ({
      hideRuntime: (runtimeId: string) =>
        commit((prev) => computeHideRuntimeQuota(prev, runtimeId)),
      restoreRuntime: (runtimeId: string) =>
        commit((prev) => computeRestoreRuntimeQuota(prev, runtimeId)),
      restoreAll: () => commit(() => computeRestoreAllRuntimeQuotas()),
    }),
    [commit],
  );
}
