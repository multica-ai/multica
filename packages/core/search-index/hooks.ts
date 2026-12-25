import { useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import type { WSClient } from "../api/ws-client";
import type { MemberUpdatedPayload, WSEventType } from "../types";
import { workspaceListOptions } from "../workspace/queries";
import { getLocalSearchIndex } from "./instance";

/** Server events after which the local copy is likely behind. */
const SEARCH_INDEX_EVENTS: WSEventType[] = [
  "issue:created",
  "issue:updated",
  "issue:deleted",
  "issue_metadata:changed",
  "issue_properties:changed",
  "comment:created",
  "comment:updated",
  "comment:deleted",
  "project:created",
  "project:updated",
  "project:deleted",
  "project:members_changed",
  "project:access_revoked",
];

/**
 * Keeps the local search index attached to the workspace this tab shows and
 * nudges it to catch up after realtime events, reconnects, and returning to
 * the tab. The worker also catches up on its own: every few minutes, or every
 * half hour while the realtime connection is up. Guests have no realtime
 * connection, so they always get the shorter interval.
 */
export function useLocalSearchIndexSync(
  wsClient: WSClient | null,
  userId: string | null,
  workspaceId: string | null,
  workspaceSlug: string | null,
  isGuest: boolean,
): void {
  const { data: workspaces } = useQuery({ ...workspaceListOptions(), enabled: !!userId });
  const issuePrefix = workspaces?.find((workspace) => workspace.id === workspaceId)?.issue_prefix;

  useEffect(() => {
    if (!userId || !workspaceId || !workspaceSlug) return;
    const index = getLocalSearchIndex();
    index.attach({ userId, workspaceId, workspaceSlug, issuePrefix });
    return () => index.detach();
    // Becoming a guest or a member changes what the server returns without
    // changing any content. Attaching again syncs, which rebuilds the copy.
  }, [userId, workspaceId, workspaceSlug, issuePrefix, isGuest]);

  // Membership is the only access boundary, so the workspace list says which
  // copies may stay on this device. This catches every way access can end,
  // including ones this client never saw an event for (removed while offline,
  // deleted from another device).
  useEffect(() => {
    if (!userId || !workspaces) return;
    void getLocalSearchIndex().prune(
      userId,
      workspaces.map((workspace) => workspace.id),
    );
  }, [userId, workspaces]);

  useEffect(() => {
    if (!wsClient) return;
    const poke = () => getLocalSearchIndex().poke();
    const unsubscribes = SEARCH_INDEX_EVENTS.map((event) => wsClient.on(event, poke));
    unsubscribes.push(
      wsClient.onReconnect(poke),
      // No other event reports a change to this user's own access. When the
      // server closes the socket instead (a demotion to guest), the worker is
      // back to polling every few minutes.
      wsClient.on("member:updated", (payload) => {
        const { member } = payload as MemberUpdatedPayload;
        if (member?.user_id === userId) getLocalSearchIndex().poke({ now: true });
      }),
    );
    return () => unsubscribes.forEach((unsubscribe) => unsubscribe());
  }, [wsClient, userId]);

  useEffect(() => {
    if (typeof document === "undefined") return;
    const report = () =>
      getLocalSearchIndex().setPageState({
        visible: document.visibilityState === "visible",
        live: wsClient?.getStatus() === "connected",
      });
    const onVisibilityChange = () => {
      report();
      if (document.visibilityState === "visible") getLocalSearchIndex().poke({ now: true });
    };
    report();
    document.addEventListener("visibilitychange", onVisibilityChange);
    const unsubscribeStatus = wsClient?.onStatusChange(report);
    return () => {
      document.removeEventListener("visibilitychange", onVisibilityChange);
      unsubscribeStatus?.();
    };
  }, [wsClient]);
}
