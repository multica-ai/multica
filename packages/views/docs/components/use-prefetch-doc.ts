"use client";
import { useCallback, useEffect, useRef } from "react";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { docCommentsOptions, docDetailOptions } from "@multica/core/docs";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useWS } from "@multica/core/realtime";
import { useWarmRoute } from "../../navigation";
import { findDocSession, liveEditingOff, prefetchDocLive } from "./doc-live-session";

/** A pointer passing over a list is not heading for every row in it. */
const HOVER_INTENT_MS = 80;

/**
 * Prefetches what the doc page opens with: detail, discussions, and (when live
 * editing is available) its collab ticket and saved state.
 */
export function prefetchDocData(
  qc: QueryClient,
  wsId: string,
  docId: string,
  options?: { collabUrl?: string | null; userId?: string },
): void {
  if (!wsId || !docId) return;
  void qc.prefetchQuery(docDetailOptions(wsId, docId));
  void qc.prefetchQuery(docCommentsOptions(wsId, docId));
  const collabUrl = options?.collabUrl ?? "";
  const userId = options?.userId ?? "";
  if (!collabUrl || liveEditingOff.has(collabUrl) || findDocSession(collabUrl, docId, userId)) return;
  prefetchDocLive(collabUrl, docId, userId).catch(() => undefined);
}

/** Loads the doc page's code before the first doc is opened (see `useWarmRoute`). */
export function useWarmDocPage(docId: string | undefined) {
  const p = useWorkspacePaths();
  useWarmRoute("doc", docId ? p.docDetail(docId) : null);
}

/**
 * Hover and focus handlers for a link to a doc: they fetch what the doc page
 * opens with (the doc, its discussions, its live session's ticket and saved
 * state), so the page usually paints in full on the click.
 */
export function usePrefetchDoc() {
  const qc = useQueryClient();
  const wsId = useWorkspaceId();
  const { collabUrl } = useWS();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => {
    if (timer.current) clearTimeout(timer.current);
  }, []);

  const prefetch = useCallback(
    (docId: string) => {
      prefetchDocData(qc, wsId, docId, { collabUrl, userId });
    },
    [qc, wsId, collabUrl, userId],
  );

  return useCallback(
    (docId: string) => ({
      onMouseEnter: () => {
        if (timer.current) clearTimeout(timer.current);
        timer.current = setTimeout(() => prefetch(docId), HOVER_INTENT_MS);
      },
      onMouseLeave: () => {
        if (timer.current) clearTimeout(timer.current);
        timer.current = null;
      },
      onFocus: () => prefetch(docId),
    }),
    [prefetch],
  );
}
