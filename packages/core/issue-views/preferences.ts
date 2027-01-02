"use client";

import { useCallback, useEffect } from "react";
import { hashKey, queryOptions, useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { IssueViewPreference } from "../api/schemas";
import { useWorkspaceSlug } from "../paths/hooks";
import { getCurrentSlug } from "../platform/workspace-storage";
import type { IssueViewScope } from "./queries";

/**
 * A preference container: a view surface, the user's starred sidebar views,
 * the sidebar's Projects section, or the All Projects page.
 */
export type IssueViewPreferenceScope =
  | IssueViewScope
  | {
      scope_type:
        | "sidebar"
        | "sidebar_projects"
        | "projects_page"
        | "v1_sidebar"
        | "v1_projects"
        | "runtime_quota";
      scope_id?: null;
    };

export interface ViewBarPrefs {
  hidden: string[];
  order: string[];
}

export const EMPTY_VIEW_BAR_PREFS: ViewBarPrefs = { hidden: [], order: [] };

/** A whole preference document; scopes other than view bars add their own keys. */
export type IssueViewPreferenceDoc = Partial<ViewBarPrefs> & Record<string, unknown>;

const PREFS_KEY = "issue-view-prefs";

export const issueViewPrefKeys = {
  all: (wsId: string) => [PREFS_KEY, wsId] as const,
  scope: (wsId: string, scope: IssueViewPreferenceScope) =>
    [...issueViewPrefKeys.all(wsId), scope.scope_type, scope.scope_id ?? null] as const,
};

export function issueViewPreferenceOptions(wsId: string, scope: IssueViewPreferenceScope) {
  return queryOptions({
    queryKey: issueViewPrefKeys.scope(wsId, scope),
    queryFn: () => api.getIssueViewPreference(scope),
    enabled: !!wsId,
  });
}

interface PreferenceWrite {
  prefs: IssueViewPreferenceDoc;
  changedKeys: string[];
  workspaceId: string;
  workspaceSlug?: string;
}

/** Top-level keys of `next` whose value differs from `base`. */
function changedPreferenceKeys(base: IssueViewPreferenceDoc, next: IssueViewPreferenceDoc): string[] {
  return Object.keys(next).filter((key) => hashKey([base[key]]) !== hashKey([next[key]]));
}

/**
 * Upsert with an optimistic patch: show/hide toggles and drag-reorder are the
 * canonical optimistic case (locally predictable, same screen, trivial
 * rollback). Returns `save(prefs, base)`: `prefs` is the whole document, and
 * the server takes from it only what differs from `base`, so a change made in
 * another tab meanwhile survives. `base` defaults to the cached document; a
 * caller that fills in defaults passes the document it started from. The
 * promise resolves once that write has settled, saved or rolled back; it never
 * rejects.
 */
export function useUpdateIssueViewPreference(
  wsId: string,
  scope: IssueViewPreferenceScope,
  options?: { onError?: () => void; skipOptimistic?: boolean },
) {
  const queryClient = useQueryClient();
  const routeSlug = useWorkspaceSlug();
  const queryKey = issueViewPrefKeys.scope(wsId, scope);
  const { mutateAsync } = useMutation({
    mutationKey: queryKey,
    // Each write builds on the one before it, so writes to one document go out
    // one at a time, in order: run side by side, an older write could land last
    // and undo a newer one.
    scope: { id: queryKey.join(":") },
    // A queued write can go out after the user has switched workspace, so the
    // write names its own workspace rather than inherit the current one.
    mutationFn: ({ prefs, changedKeys, workspaceSlug }: PreferenceWrite) =>
      api.putIssueViewPreference({ ...scope, prefs, changed_keys: changedKeys }, workspaceSlug),
    onMutate: async ({ prefs, workspaceId }) => {
      if (options?.skipOptimistic) return { previous: undefined };
      const key = issueViewPrefKeys.scope(workspaceId, scope);
      await queryClient.cancelQueries({ queryKey: key });
      const previous = queryClient.getQueryData<IssueViewPreference>(key);
      const optimistic: IssueViewPreference = {
        scope_type: scope.scope_type,
        scope_id: scope.scope_id ?? null,
        // Non-empty: an empty updated_at means "never saved" to readers.
        updated_at: previous?.updated_at || new Date().toISOString(),
        prefs: { ...EMPTY_VIEW_BAR_PREFS, ...prefs },
      };
      queryClient.setQueryData<IssueViewPreference>(key, optimistic);
      return { previous };
    },
    onError: (_err, { workspaceId }, context) => {
      if (!options?.skipOptimistic) {
        const key = issueViewPrefKeys.scope(workspaceId, scope);
        if (context?.previous !== undefined) {
          queryClient.setQueryData(key, context.previous);
        } else {
          void queryClient.resetQueries({ queryKey: key, exact: true });
        }
      }
      options?.onError?.();
    },
    onSettled: (_data, _err, { workspaceId }) => {
      if (options?.skipOptimistic) return;
      const key = issueViewPrefKeys.scope(workspaceId, scope);
      // A later write still queued refetches when it settles; refetching now
      // could paint this older document over its optimistic one.
      if (queryClient.isMutating({ mutationKey: key, exact: true }) === 1) {
        void queryClient.invalidateQueries({ queryKey: key });
      }
    },
  });
  return useCallback(
    (prefs: IssueViewPreferenceDoc, base?: IssueViewPreferenceDoc): Promise<void> => {
      const key = issueViewPrefKeys.scope(wsId, scope);
      const from = base ?? queryClient.getQueryData<IssueViewPreference>(key)?.prefs ?? {};
      return mutateAsync({
        prefs,
        changedKeys: changedPreferenceKeys(from, prefs),
        workspaceId: wsId,
        workspaceSlug: routeSlug ?? getCurrentSlug() ?? undefined,
      }).then(
        () => undefined,
        () => undefined,
      );
    },
    [mutateAsync, queryClient, scope, wsId, routeSlug],
  );
}

/** Calls `onFailed` each time a preference write fails and its change is undone. */
export function useIssueViewPreferenceSaveFailed(
  onFailed: (scopeType?: string) => void,
): void {
  const queryClient = useQueryClient();
  useEffect(
    () =>
      queryClient.getMutationCache().subscribe((event) => {
        if (event.type !== "updated" || event.action.type !== "error") return;
        const key = event.mutation.options.mutationKey;
        if (key?.[0] === PREFS_KEY) {
          onFailed(typeof key[2] === "string" ? key[2] : undefined);
        }
      }),
    [queryClient, onFailed],
  );
}

/**
 * Compose the view bar: apply the user's order, drop hidden items, keep the
 * anchor built-in ("builtin:" first item) always visible so nobody locks
 * themselves out of a surface. Unknown ids in prefs (deleted views) are
 * ignored; items absent from `order` append in their natural position.
 */
export function applyViewBarPrefs<T extends { barItemId: string }>(
  items: T[],
  prefs: ViewBarPrefs | undefined,
  anchorId: string,
): { visible: T[]; hiddenSet: Set<string>; ordered: T[] } {
  const order = prefs?.order ?? [];
  const hiddenSet = new Set(prefs?.hidden ?? []);
  hiddenSet.delete(anchorId);

  const byId = new Map(items.map((item) => [item.barItemId, item]));
  const ordered: T[] = [];
  for (const id of order) {
    const item = byId.get(id);
    if (item) {
      ordered.push(item);
      byId.delete(id);
    }
  }
  for (const item of items) {
    if (byId.has(item.barItemId)) ordered.push(item);
  }

  return {
    ordered,
    hiddenSet,
    visible: ordered.filter((item) => !hiddenSet.has(item.barItemId)),
  };
}
