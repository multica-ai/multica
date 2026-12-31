import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";
import { markForCoalescedRefresh } from "../realtime/coalesced-refresh";
import { projectKeys } from "./queries";

/**
 * A project's last_activity_at is the newest activity among its issues, so
 * every event that advances an issue's activity can move it. The Projects
 * page, open pickers and a sidebar ordered by activity show it, while the project
 * list stays mounted almost everywhere and recomputes stats for every project
 * on each request. So the list is refreshed for activity only while a view
 * that shows it is mounted; otherwise the workspace is noted, and the list is
 * refreshed once such a view appears.
 */
interface ActivityState {
  /** Workspace -> mounted views that show its projects' recent activity. */
  viewers: Map<string, number>;
  /** Workspaces whose activity moved while no view showed it. */
  stale: Set<string>;
}

const states = new WeakMap<QueryClient, ActivityState>();

function stateOf(qc: QueryClient): ActivityState {
  let state = states.get(qc);
  if (!state) {
    state = { viewers: new Map(), stale: new Set() };
    states.set(qc, state);
  }
  return state;
}

export function isProjectActivityShown(qc: QueryClient, wsId: string): boolean {
  return (states.get(qc)?.viewers.get(wsId) ?? 0) > 0;
}

/** An issue's activity moved in `wsId`. Agents comment and edit in bursts, so a shown view takes the coalesced refresh. */
export function refreshProjectActivity(qc: QueryClient, wsId: string) {
  if (isProjectActivityShown(qc, wsId)) markForCoalescedRefresh(qc, wsId, [{ queryKey: projectKeys.list(wsId) }]);
  else stateOf(qc).stale.add(wsId);
}

/** Declare that the calling component shows `wsId`'s projects' recent activity while `shown`. */
export function useShowsProjectActivity(wsId: string | undefined, shown = true) {
  const qc = useQueryClient();
  useEffect(() => {
    if (!wsId || !shown) return;
    const { viewers, stale } = stateOf(qc);
    viewers.set(wsId, (viewers.get(wsId) ?? 0) + 1);
    // Joins a request already in flight, such as the view's own first load.
    if (stale.delete(wsId)) void qc.invalidateQueries({ queryKey: projectKeys.list(wsId) }, { cancelRefetch: false });
    return () => {
      viewers.set(wsId, (viewers.get(wsId) ?? 1) - 1);
    };
  }, [qc, wsId, shown]);
}
