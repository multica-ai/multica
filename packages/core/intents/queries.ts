import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";

/** The detail route's id for the bucket of open issues with no intent. */
export const UNASSIGNED_INTENT_ID = "unassigned";

export const intentKeys = {
  all: (wsId: string) => ["intents", wsId] as const,
  list: (wsId: string) => [...intentKeys.all(wsId), "list"] as const,
  /** Server-computed projections (the board and every detail) that issue,
   *  comment and run events change without naming the intent. */
  boards: (wsId: string) => [...intentKeys.all(wsId), "board"] as const,
  warTable: (wsId: string) => [...intentKeys.boards(wsId), "war-table"] as const,
  detail: (wsId: string, id: string) => [...intentKeys.boards(wsId), "detail", id] as const,
  issue: (wsId: string, issueId: string) => [...intentKeys.all(wsId), "issue", issueId] as const,
};

export function intentListOptions(wsId: string, enabled = true) {
  return queryOptions({
    queryKey: intentKeys.list(wsId),
    queryFn: () => api.listIntents(),
    select: (data) => data.intents,
    enabled: enabled && Boolean(wsId),
  });
}

export function intentWarTableOptions(wsId: string, enabled = true) {
  return queryOptions({
    queryKey: intentKeys.warTable(wsId),
    queryFn: () => api.getIntentWarTable(),
    enabled: enabled && Boolean(wsId),
  });
}

export function intentDetailOptions(wsId: string, id: string, enabled = true) {
  return queryOptions({
    queryKey: intentKeys.detail(wsId, id),
    queryFn: () => api.getIntentDetail(id),
    enabled: enabled && Boolean(wsId) && Boolean(id),
  });
}

export function issueIntentOptions(wsId: string, issueId: string, enabled = true) {
  return queryOptions({
    queryKey: intentKeys.issue(wsId, issueId),
    queryFn: () => api.getIssueIntent(issueId),
    enabled: enabled && Boolean(wsId) && Boolean(issueId),
  });
}
