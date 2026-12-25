"use client";

import { useCallback, useEffect, useRef, useState } from "react";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { SearchIssueResult, SearchProjectResult } from "@multica/core/types";
import { isLocalSearchReady, searchIssues, searchProjects } from "@multica/core/search-index";

export interface SearchResults {
  /**
   * The trimmed query these rows answer. Rows outlive the query that fetched
   * them — they stay painted while the next request is in flight — so every
   * result set carries the question it is the answer to, and anything that can
   * act on a row checks that it still matches what the user typed.
   */
  query: string;
  issues: SearchIssueResult[];
  projects: SearchProjectResult[];
  /** Comments were not fully searched: an issue that matches in one may be missing. */
  commentsIncomplete: boolean;
  /** The search did not complete, so the empty rows say nothing about what exists. */
  failed: boolean;
}

export const NO_RESULTS: SearchResults = {
  query: "",
  issues: [],
  projects: [],
  commentsIncomplete: false,
  failed: false,
};

/**
 * Whether a trimmed query is a full identifier in this workspace ("MUL-123").
 * The server answers those with one indexed read, so they skip the debounce;
 * a partial one ("MUL-") is among the costliest text searches and keeps it.
 */
export function isWorkspaceIdentifier(q: string, prefix: string | undefined): boolean {
  if (!prefix) return false;
  const head = `${prefix}-`;
  if (q.length <= head.length || q.slice(0, head.length).toUpperCase() !== head.toUpperCase()) return false;
  const digits = q.slice(head.length);
  return /^\d{1,9}$/.test(digits) && Number(digits) > 0;
}

/**
 * Issue (and optionally project) search for the palette. An empty query
 * clears the results without a request.
 */
export function useServerSearch(query: string, options: { projects: boolean }) {
  const [results, setResults] = useState<SearchResults>(NO_RESULTS);
  const [isLoading, setIsLoading] = useState(false);
  const [attempt, setAttempt] = useState(0);
  const withProjects = options.projects;
  const debounceRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const abortRef = useRef<AbortController | null>(null);
  const q = query.trim();
  const issuePrefix = useCurrentWorkspace()?.issue_prefix;

  useEffect(() => {
    if (debounceRef.current) clearTimeout(debounceRef.current);
    if (abortRef.current) abortRef.current.abort();

    if (!q) {
      setResults(NO_RESULTS);
      setIsLoading(false);
      return;
    }

    setIsLoading(true);
    // The debounce spares the server a request per keystroke; the local index
    // and a full identifier answer in milliseconds, so they search at once.
    const delay = isLocalSearchReady() || isWorkspaceIdentifier(q, issuePrefix) ? 0 : 300;
    debounceRef.current = setTimeout(async () => {
      const controller = new AbortController();
      abortRef.current = controller;
      try {
        const [issueRes, projectRes] = await Promise.all([
          searchIssues({ q, limit: 20, include_closed: true, allow_partial: true, signal: controller.signal }),
          withProjects
            ? searchProjects({ q, limit: 10, include_closed: true, include_archived: true, signal: controller.signal })
            : Promise.resolve({ projects: [] as SearchProjectResult[] }),
        ]);
        if (!controller.signal.aborted) {
          setResults({
            query: q,
            issues: issueRes.issues,
            projects: projectRes.projects,
            commentsIncomplete: issueRes.comments_incomplete === true,
            failed: false,
          });
          setIsLoading(false);
        }
      } catch {
        if (!controller.signal.aborted) {
          // Drop the previous query's rows rather than leaving them on screen
          // permanently greyed out: the request that would have replaced them
          // is never coming.
          setResults({ ...NO_RESULTS, query: q, failed: true });
          setIsLoading(false);
        }
      }
    }, delay);
  }, [q, withProjects, issuePrefix, attempt]);

  useEffect(
    () => () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
      if (abortRef.current) abortRef.current.abort();
    },
    [],
  );

  // Rows answering an earlier query are still painted while the next request
  // is in flight — that is what keeps the list from strobing on every
  // keystroke — but they must not be actionable: cmdk re-selects the first
  // valid item whenever the input changes, so a live stale row turns the next
  // Enter into a jump to a result the user has already typed past.
  const stale = results.query !== q;
  /** Runs the current query again, after a failure. */
  const retry = useCallback(() => setAttempt((n) => n + 1), []);
  return { results, isLoading, stale, retry };
}

export type ServerSearch = ReturnType<typeof useServerSearch>;
