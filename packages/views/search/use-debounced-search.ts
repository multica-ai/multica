"use client";

import { useEffect, useMemo, useState } from "react";
import { useCurrentWorkspace } from "@multica/core/paths";

export const SEARCH_DEBOUNCE_MS = 300;

/** Server-only sources debounce independently so none hold back local hits. */
export function useDebouncedSearch<T extends object>(
  query: string,
  enabled: boolean,
  search: (params: { q: string; limit: number; signal: AbortSignal }) => Promise<T>,
  empty: T,
) {
  const workspaceId = useCurrentWorkspace()?.id;
  const q = enabled ? query.trim() : "";
  const [results, setResults] = useState<{ workspaceId?: string; query: string; data: T } | null>(null);

  useEffect(() => {
    if (!q) {
      setResults(null);
      return;
    }
    const controller = new AbortController();
    const timer = setTimeout(async () => {
      const data = await search({ q, limit: 10, signal: controller.signal }).catch(() => empty);
      if (!controller.signal.aborted) setResults({ workspaceId, query: q, data });
    }, SEARCH_DEBOUNCE_MS);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [q, workspaceId, search, empty]);

  // Keep earlier hits during a query change, never across workspaces. The
  // object changes only with its content, so a consumer that memoizes on it
  // (useRootModel) is not invalidated by an unrelated re-render.
  const hasQuery = Boolean(q);
  return useMemo(
    () =>
      hasQuery && results && results.workspaceId === workspaceId
        ? { ...results.data, query: results.query }
        : { ...empty, query: "" },
    [hasQuery, results, workspaceId, empty],
  );
}
