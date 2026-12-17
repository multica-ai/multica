import type { QueryClient } from "@tanstack/react-query";
import { markForCoalescedRefresh } from "../realtime/coalesced-refresh";
import { intentKeys } from "./queries";

/**
 * Event prefixes that change what the war table and intent details show
 * without naming an intent: issue state, hand-back comments, live runs.
 */
const BOARD_EVENT_PREFIXES = new Set(["issue", "comment", "task", "issue_intent", "intent"]);

/** Whether a realtime event should refresh the intent board projections. */
export function affectsIntentBoards(eventType: string): boolean {
  // task:usage repeats on a timer for as long as a run lasts; token totals on
  // the board can wait for the run's next lifecycle event.
  if (eventType === "task:usage" || eventType === "task:message") return false;
  return BOARD_EVENT_PREFIXES.has(eventType.split(":")[0] ?? "");
}

/**
 * Ask for a coalesced refetch of the board and every open detail. A burst of
 * events (an agent editing many issues) becomes one request per window, and
 * nothing is fetched unless a board is on screen.
 */
export function markIntentBoardsForRefresh(qc: QueryClient, wsId: string) {
  markForCoalescedRefresh(qc, wsId, [{ queryKey: intentKeys.boards(wsId) }]);
}

/** intent:* and issue_intent:* change the catalog and per-issue assignments too. */
export function invalidateIntentCatalog(qc: QueryClient, wsId: string) {
  qc.invalidateQueries({ queryKey: intentKeys.list(wsId) });
  qc.invalidateQueries({ queryKey: [...intentKeys.all(wsId), "issue"] });
}
