"use client";

import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { issueKeys } from "@multica/core/issues/queries";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { Issue } from "@multica/core/types";
import { extractMentionedIssueRefs, resolveMentionedIssueIds } from "../surface/mentioned-issues";
import type { IssuePeekActions } from "../surface/peek-context";

interface MentionSource {
  readonly content?: string | null;
}

function buildResolvedBareMap(
  queryClient: QueryClient,
  wsId: string,
  bareIdentifiers: readonly string[],
): Map<string, string> {
  const resolved = new Map<string, string>();
  if (!wsId || bareIdentifiers.length === 0) return resolved;

  let unresolved: Set<string> | null = null;
  for (const identifier of bareIdentifiers) {
    const cached = queryClient.getQueryData<Issue | null>(
      issueKeys.identifier(wsId, identifier),
    );
    if (cached !== undefined) {
      if (cached?.id) resolved.set(identifier, cached.id);
      continue;
    }
    if (!unresolved) unresolved = new Set();
    unresolved.add(identifier);
  }

  // Single linear scan over cached UUID detail entries only if at least one
  // bare identifier had no dedicated identifier cache entry yet.
  if (unresolved) {
    for (const [key, data] of queryClient.getQueriesData<Issue>({
      queryKey: [...issueKeys.all(wsId), "detail"],
    })) {
      if (!data?.identifier || !unresolved.has(data.identifier)) continue;
      if (key[key.length - 1] !== data.id) continue;
      resolved.set(data.identifier, data.id);
      unresolved.delete(data.identifier);
      if (unresolved.size === 0) break;
    }
  }

  return resolved;
}

/**
 * Publishes other issues mentioned in an issue's description and comments to an
 * enclosing `IssuePeekHost` so J / K and header arrows step through them in
 * reading order.
 *
 * Mounted only while the enclosing peek panel is actually open, and resolves
 * bare workspace identifiers directly from TanStack Query's cache via a single
 * `QueryCache` subscription instead of creating per-identifier `useQueries`
 * observers (MUL-12344).
 */
export const IssuePeekMentionPublisher = memo(function IssuePeekMentionPublisher({
  issueId,
  wsId,
  description,
  sources,
  outerPeek,
}: {
  issueId: string;
  wsId: string;
  description: string | null | undefined;
  sources: readonly MentionSource[];
  outerPeek: IssuePeekActions;
}) {
  const queryClient = useQueryClient();
  const workspace = useCurrentWorkspace();
  const issuePrefix = workspace?.issue_prefix;

  const mentionRefs = useMemo(
    () =>
      extractMentionedIssueRefs(
        [description, ...sources.map((entry) => entry.content)],
        { issuePrefix },
      ),
    [description, sources, issuePrefix],
  );

  const bareIdentifierSet = useMemo(
    () => new Set(mentionRefs.bareIdentifiers),
    [mentionRefs.bareIdentifiers],
  );

  const resolveIds = useCallback(() => {
    const resolvedBareMap = buildResolvedBareMap(
      queryClient,
      wsId,
      mentionRefs.bareIdentifiers,
    );
    return resolveMentionedIssueIds(mentionRefs.tokens, {
      excludeId: issueId,
      resolveIdentifier: (identifier) => resolvedBareMap.get(identifier),
    });
  }, [mentionRefs.tokens, mentionRefs.bareIdentifiers, issueId, queryClient, wsId]);

  // Track the published key in a ref so cache events only republish when the
  // resolved sequence actually changes — avoiding redundant host re-renders.
  const publishedKeyRef = useRef<string | null>(null);
  const publishCurrent = useCallback(() => {
    const ids = resolveIds();
    const key = ids.join(",");
    if (publishedKeyRef.current === key) return;
    publishedKeyRef.current = key;
    outerPeek.publishColumns(ids.length > 0 ? [ids] : null);
  }, [resolveIds, outerPeek]);

  // Publish synchronously before paint so the very first frame of an opened
  // side peek already carries `In this issue N / M` and `data-issue-peek-nav`.
  useLayoutEffect(() => {
    publishCurrent();
  }, [publishCurrent]);

  // Clear published columns when the peek closes or the host unmounts.
  useEffect(() => {
    return () => {
      publishedKeyRef.current = null;
      outerPeek.publishColumns(null);
    };
  }, [outerPeek]);

  // Stay reactive when `RichContent` resolves bare workspace identifiers into
  // the QueryCache after this component has already mounted — using ONE shared
  // cache listener instead of per-identifier `QueryObserver`s.
  useEffect(() => {
    if (!wsId || bareIdentifierSet.size === 0) return;
    publishCurrent();
    const identifierSample = issueKeys.identifier(wsId, "");
    const detailSample = issueKeys.detail(wsId, "");
    return queryClient.getQueryCache().subscribe((event) => {
      if (
        event.type !== "added" &&
        event.type !== "updated" &&
        event.type !== "removed"
      ) {
        return;
      }
      const key = event.query.queryKey;
      if (
        key.length === identifierSample.length &&
        key[0] === identifierSample[0] &&
        key[1] === identifierSample[1] &&
        key[2] === identifierSample[2] &&
        typeof key[3] === "string" &&
        bareIdentifierSet.has(key[3])
      ) {
        publishCurrent();
        return;
      }
      if (
        key.length === detailSample.length &&
        key[0] === detailSample[0] &&
        key[1] === detailSample[1] &&
        key[2] === detailSample[2]
      ) {
        const data = event.query.state.data as Issue | undefined;
        if (data?.identifier && bareIdentifierSet.has(data.identifier)) {
          publishCurrent();
        }
      }
    });
  }, [queryClient, wsId, bareIdentifierSet, publishCurrent]);

  return null;
});
