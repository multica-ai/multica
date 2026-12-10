import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { WSClient } from "../api/ws-client";
import { refreshIssueTableQueries, refreshSidebarIssueQueries } from "../issues/projection-refresh";
import { workspaceListOptions } from "../workspace/queries";
import { eventLeavesCopyCurrent } from "./events";
import { getLocalSearchIndex } from "./instance";
import { isLocalIssueTableQuery } from "./table";

/**
 * Keeps the local search index attached to the workspace this tab shows and
 * nudges it to catch up after realtime events, reconnects, and returning to
 * the tab. The worker also catches up on its own every few minutes; when such
 * a catch-up changes issues, the issue table queries answered from the copy
 * refresh (MUL-10738).
 */
export function useLocalSearchIndexSync(
  wsClient: WSClient | null,
  userId: string | null,
  workspaceId: string | null,
  workspaceSlug: string | null,
): void {
  const qc = useQueryClient();

  useEffect(() => {
    if (!userId || !workspaceId || !workspaceSlug) return;
    const index = getLocalSearchIndex();
    index.attach({ userId, workspaceId, workspaceSlug });
    return () => index.detach();
  }, [userId, workspaceId, workspaceSlug]);

  // Membership is the only access boundary, so the workspace list says which
  // copies may stay on this device. This catches every way access can end,
  // including ones this client never saw an event for (removed while offline,
  // deleted from another device).
  const { data: workspaces } = useQuery({ ...workspaceListOptions(), enabled: !!userId });
  useEffect(() => {
    if (!userId || !workspaces) return;
    void getLocalSearchIndex().prune(
      userId,
      workspaces.map((workspace) => workspace.id),
    );
  }, [userId, workspaces]);

  useEffect(() => {
    if (!wsClient) return;
    const dirty = () => getLocalSearchIndex().markDirty();
    // onAny runs after every per-event handler of the same message, and a
    // table query those handlers invalidate checks freshness a microtask
    // later, so it always sees this mark.
    const unsubscribes = [
      wsClient.onAny((message) => {
        if (!eventLeavesCopyCurrent(message.type)) dirty();
      }),
      wsClient.onReconnect(dirty),
    ];
    return () => unsubscribes.forEach((unsubscribe) => unsubscribe());
  }, [wsClient]);

  useEffect(() => {
    if (!workspaceId) return;
    return getLocalSearchIndex().onChanged(() => {
      if (!getLocalSearchIndex().isTableServing(workspaceId)) return;
      refreshIssueTableQueries(qc, workspaceId, isLocalIssueTableQuery);
      refreshSidebarIssueQueries(qc, workspaceId, isLocalIssueTableQuery);
    });
  }, [qc, workspaceId]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const onVisible = () => {
      if (document.visibilityState === "visible") getLocalSearchIndex().poke();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, []);
}
