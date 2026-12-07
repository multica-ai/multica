import type { Query, QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { parseWithFallback } from "../api/schema";
import {
  IssueTableFacetsResponseSchema,
  IssueTableGroupsResponseSchema,
  IssueTableRowsResponseSchema,
} from "../api/schemas";
import { issueStatusListOptions } from "../issue-statuses/queries";
import { labelListOptions } from "../labels/queries";
import type {
  IssueTableFacetsRequest,
  IssueTableFacetsResponse,
  IssueTableGroupsRequest,
  IssueTableGroupsResponse,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
  IssueTableRowsResponse,
} from "../types";
import {
  agentListOptions,
  involvedSquadIdsOptions,
  memberListOptions,
  squadListOptions,
  workspaceListOptions,
} from "../workspace/queries";
import { getLocalSearchIndex } from "./instance";
import {
  isLocalTableCursor,
  readsOnlyLocalData,
  type IssueTableContext,
  type IssueTableRequest,
  type IssueTableResponse,
} from "./table-engine";

/**
 * The issue table endpoints, answered from the local index when it holds this
 * workspace and is current, and by the server otherwise (MUL-10738). Answers
 * have the server's shape either way.
 */

export function listIssueTableRows(
  client: QueryClient,
  wsId: string,
  request: IssueTableRowsRequest,
  { serverOnly = false }: { serverOnly?: boolean } = {},
): Promise<IssueTableRowsResponse> {
  const cursor = request.page?.cursor;
  if (serverOnly || !mayAnswerLocally(wsId, { op: "rows", request }, cursor)) return api.listIssueTableRows(request);
  return answerLocally(client, wsId, { op: "rows", request }, cursor).then(
    (local) => parseLocal<IssueTableRowsResponse>(local, IssueTableRowsResponseSchema) ?? api.listIssueTableRows(request),
  );
}

export function listIssueTableGroups(
  client: QueryClient,
  wsId: string,
  request: IssueTableGroupsRequest,
): Promise<IssueTableGroupsResponse> {
  const cursor = request.page?.cursor;
  if (!mayAnswerLocally(wsId, { op: "groups", request }, cursor)) return api.listIssueTableGroups(request);
  return answerLocally(client, wsId, { op: "groups", request }, cursor).then(
    (local) =>
      parseLocal<IssueTableGroupsResponse>(local, IssueTableGroupsResponseSchema) ?? api.listIssueTableGroups(request),
  );
}

export function listIssueTableFacets(
  client: QueryClient,
  wsId: string,
  request: IssueTableFacetsRequest,
): Promise<IssueTableFacetsResponse> {
  if (!mayAnswerLocally(wsId, { op: "facets", request }, null)) return api.listIssueTableFacets(request);
  return answerLocally(client, wsId, { op: "facets", request }, null).then(
    (local) =>
      parseLocal<IssueTableFacetsResponse>(local, IssueTableFacetsResponseSchema) ?? api.listIssueTableFacets(request),
  );
}

/** Whether to try the copy at all; otherwise the server is asked right away. */
function mayAnswerLocally(wsId: string, request: IssueTableRequest, cursor: string | null | undefined): boolean {
  if (cursor) return isLocalTableCursor(cursor);
  return getLocalSearchIndex().isTableServing(wsId) && readsOnlyLocalData(request);
}

/** Local answers pass the server responses' schema, so callers see one shape. */
function parseLocal<T>(local: IssueTableResponse | null, schema: Parameters<typeof parseWithFallback>[1]): T | null {
  if (local === null) return null;
  return parseWithFallback<T | null>(local, schema, null, { endpoint: "local issue table" });
}

/**
 * Whether a cached issue table or sidebar query is one the copy answers; a
 * catch-up refreshes only those, the rest follow realtime events as before.
 */
export function isLocalIssueTableQuery(query: Query): boolean {
  const key = query.queryKey;
  if (key[0] !== "issues") return false;
  if (key[2] === "sidebar") {
    const request = key[4] as { table?: IssueTableQuerySpec } | undefined;
    return !!request?.table && readsOnlyLocalData({ op: "rows", request: rowsOf(request.table) });
  }
  if (key[2] !== "table-query") return false;
  switch (key[3]) {
    case "facets":
      return readsOnlyLocalData({ op: "facets", request: key[4] as IssueTableFacetsRequest });
    case "groups":
      return readsOnlyLocalData({
        op: "groups",
        request: { query: key[4], group: key[5] } as IssueTableGroupsRequest,
      });
    case "rows":
      return readsOnlyLocalData({ op: "rows", request: { ...rowsOf(key[4] as IssueTableQuerySpec), group: key[5] } as IssueTableRowsRequest });
    default:
      return false;
  }
}

function rowsOf(query: IssueTableQuerySpec): IssueTableRowsRequest {
  return { query, group: { kind: "none" }, group_key: null, hierarchy: { enabled: false }, parent_id: null };
}

/** A page after a local cursor the copy can no longer answer. */
export class LocalTableCursorError extends Error {
  constructor() {
    super("This list changed while it was being paged; reload it.");
    this.name = "LocalTableCursorError";
  }
}

async function answerLocally(
  client: QueryClient,
  wsId: string,
  request: IssueTableRequest,
  cursor: string | null | undefined,
): Promise<IssueTableResponse | null> {
  const index = getLocalSearchIndex();
  const continuation = isLocalTableCursor(cursor);
  // A realtime handler can invalidate this query before the handler that
  // marks the copy dirty runs in the same dispatch; let that one run first.
  await Promise.resolve();
  if (!continuation) {
    if (!index.isTableServing(wsId)) return null;
    if (!(await index.awaitFresh())) return null;
  }
  const userId = index.attachedUserId(wsId);
  const context = userId ? await tableContext(client, wsId, userId, request).catch(() => null) : null;
  const result = context ? await index.queryTable(wsId, request, context, continuation) : null;
  if (result === null && continuation) throw new LocalTableCursorError();
  return result;
}

/**
 * What the copy cannot know, read from the catalogs this tab already holds.
 * fetchQuery, not ensureQueryData: a catalog an event just invalidated (a
 * renamed status, a new label) is waited for rather than read stale.
 */
async function tableContext(
  client: QueryClient,
  wsId: string,
  userId: string,
  request: IssueTableRequest,
): Promise<IssueTableContext | null> {
  const ownership = readsOwnership(request.request.query);
  const names = request.op === "groups" && groupsByAssignee(request.request);
  const [workspaces, statuses, labels, agents, squadIds, members, squads] = await Promise.all([
    client.fetchQuery(workspaceListOptions()),
    client.fetchQuery(issueStatusListOptions(wsId)),
    client.fetchQuery(labelListOptions(wsId)),
    ownership || names ? client.fetchQuery(agentListOptions(wsId)) : null,
    ownership ? client.fetchQuery(involvedSquadIdsOptions(wsId)) : null,
    names ? client.fetchQuery(memberListOptions(wsId)) : null,
    names ? client.fetchQuery(squadListOptions(wsId)) : null,
  ]);
  const issuePrefix = workspaces.find((workspace) => workspace.id === wsId)?.issue_prefix;
  if (!issuePrefix) return null;
  let actorNames: Record<string, string> | undefined;
  if (names) {
    actorNames = {};
    for (const member of members ?? []) actorNames[`member:${member.user_id}`] = member.name;
    for (const agent of agents ?? []) actorNames[`agent:${agent.id}`] = agent.name;
    for (const squad of squads ?? []) actorNames[`squad:${squad.id}`] = squad.name;
  }
  return {
    userId,
    issuePrefix,
    statuses: statuses.statuses.map(({ key, name, category, position, is_system }) => ({
      key,
      name,
      category,
      position,
      is_system,
    })),
    labels: labels.labels,
    myAgentIds: (agents ?? []).filter((agent) => agent.owner_id === userId).map((agent) => agent.id),
    mySquadIds: squadIds ?? [],
    actorNames,
  };
}

/** Whether the query asks which agents the viewer owns. */
function readsOwnership(query: IssueTableQuerySpec): boolean {
  if (query.scope?.kind === "my") return true;
  return JSON.stringify(query.filters ?? {}).includes('"my_agents"');
}

function groupsByAssignee(request: IssueTableGroupsRequest): boolean {
  const group = request.group;
  return group.kind === "assignee" || (group.kind === "compound" && group.primary === "assignee");
}
