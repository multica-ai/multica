// Import only dependency-free modules: this file runs inside the search index
// worker, and the issues barrels pull in React and the API client.
import { BUILT_IN_STATUS_CATEGORY, BUILT_IN_STATUS_ORDER } from "../issues/config/status";
import type {
  Issue,
  IssueBlocker,
  IssueTableFacet,
  IssueTableFacetSpec,
  IssueTableFacetsRequest,
  IssueTableFacetsResponse,
  IssueTableFilterGroup,
  IssueTableFilterNode,
  IssueTableFilters,
  IssueTableGroupDescriptor,
  IssueTableGroupSpec,
  IssueTableGroupsRequest,
  IssueTableGroupsResponse,
  IssueTableGroupValue,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
  IssueTableRowsResponse,
  Label,
  SearchIndexIssue,
  SearchIndexProject,
} from "../types";
import { splitSearchTerms, timestampMicros } from "./engine";

/**
 * The issue table endpoints (`/api/issues/table/{rows,groups,facets}`)
 * answered from one workspace's local index (MUL-10738).
 *
 * Filtering, ordering, grouping, paging and counting mirror the server's
 * (server/internal/handler/issue_table_*.go) so a surface shows the rows the
 * server would. A request that needs data the copy does not hold (custom
 * properties, subscriptions, blockers as a filter, agent tasks) is declined
 * with null and goes to the server. Names order by Intl.Collator, which
 * matches the database's en_US collation for plain text but not everywhere
 * (see `collate`), so only the order of such names can differ.
 *
 * Only the fields queries read live here; full records are read back from the
 * store for the page being returned and finished by `hydrateIssue`.
 */

/** What the tab knows that the copy does not. Every field is the viewer's. */
export interface IssueTableContext {
  userId: string;
  issuePrefix: string;
  /** The status catalog, archived entries included. */
  statuses: IssueTableStatus[];
  /** The workspace's issue labels. */
  labels: Label[];
  /** Agents the viewer owns, archived included. */
  myAgentIds: string[];
  /** Squads led by an agent the viewer owns. */
  mySquadIds: string[];
  /**
   * Display names keyed `type:id`, for ordering assignee groups. Absent when
   * the request does not group by assignee.
   */
  actorNames?: Record<string, string>;
}

export interface IssueTableStatus {
  key: string;
  name: string;
  category: string;
  position: number;
  is_system: boolean;
}

export type IssueTableRequest =
  | { op: "rows"; request: IssueTableRowsRequest }
  | { op: "groups"; request: IssueTableGroupsRequest }
  | { op: "facets"; request: IssueTableFacetsRequest };

export type IssueTableResponse = IssueTableRowsResponse | IssueTableGroupsResponse | IssueTableFacetsResponse;

/** A rows answer before its issues are read back from the store. */
export interface IssueTableRowsPlan {
  response: Omit<IssueTableRowsResponse, "rows">;
  rows: { id: string; direct_child_count: number }[];
}

interface Row {
  id: string;
  number: number;
  title: string;
  titleLower: string;
  status: string;
  priority: string;
  assigneeType: string | null;
  assigneeId: string | null;
  creatorType: string;
  creatorId: string;
  requesterId: string | null;
  parentId: string | null;
  projectId: string | null;
  position: number;
  stage: number | null;
  startDate: string | null;
  dueDate: string | null;
  createdAt: number;
  updatedAt: number;
  lastActivityAt: number | null;
  labelIds: string[];
}

interface ProjectRow {
  id: string;
  title: string;
  status: string;
}

type Predicate = (row: Row) => boolean;

/** A request this engine cannot answer; the caller asks the server. */
class Unsupported extends Error {}

const LOCAL_CURSOR_PREFIX = "local1.";
const DEFAULT_PAGE_LIMIT = 50;
const MAX_PAGE_LIMIT = 100;
const UNKNOWN_STATUS_RANK = 100_000;
const CATEGORY_RANK: Record<string, number> = { unstarted: 0, started: 1, done: 2, closed: 3 };
const PRIORITY_RANK: Record<string, number> = { urgent: 0, high: 1, medium: 2, low: 3 };
const ACTOR_TYPES = new Set(["member", "agent", "squad"]);
const WIRE_CATEGORY: Record<string, string> = {
  unstarted: "todo",
  started: "in_progress",
  done: "done",
  closed: "cancelled",
};
const MEMO_SIZE = 24;

/**
 * Whether a request reads only what the copy holds. A cheap check on the
 * request alone, so the tab can send the rest to the server right away;
 * answering may still decline (an unknown status key, a missing name).
 */
export function readsOnlyLocalData(request: IssueTableRequest): boolean {
  if (!queryReadsOnlyLocalData(request.request.query)) return false;
  switch (request.op) {
    case "groups":
      return request.request.group.kind !== "property";
    case "facets":
      return request.request.facets.every((facet) => facet.kind !== "property" && facet.kind !== "working_agents");
    case "rows":
      return request.request.group.kind !== "property";
  }
}

const LOCAL_RELATIONS = new Set(["assigned", "created", "my_agents"]);

function queryReadsOnlyLocalData(query: IssueTableQuerySpec): boolean {
  const filters = query.filters ?? {};
  if (query.sort?.field?.startsWith("property:")) return false;
  if (filters.properties && Object.keys(filters.properties).length > 0) return false;
  if (filters.working_only || filters.idle_only) return false;
  if (filters.relations?.some((relation) => !LOCAL_RELATIONS.has(relation))) return false;
  const advancedLocal = (node: IssueTableFilterNode): boolean =>
    isCondition(node)
      ? !node.field.startsWith("property:") &&
        (node.field !== "relations" || node.values.every((value) => typeof value === "string" && LOCAL_RELATIONS.has(value.trim())))
      : (node.children ?? []).every(advancedLocal);
  return !filters.advanced || advancedLocal(filters.advanced);
}

/** Whether a cursor came from this engine rather than the server. */
export function isLocalTableCursor(cursor: string | null | undefined): boolean {
  return !!cursor && cursor.startsWith(LOCAL_CURSOR_PREFIX);
}

// Approximates the database's glibc en_US collation: punctuation and spaces
// are ignored at first, then (deterministic collation) bytes decide. ICU and
// glibc still disagree on emoji, on non-Latin scripts against Latin, and on
// names that differ only in punctuation; that changes order, never which
// rows match or how many.
const collator = new Intl.Collator("en-US", { ignorePunctuation: true });

export function collate(a: string, b: string): number {
  return collator.compare(a, b) || (a < b ? -1 : a > b ? 1 : 0);
}

function byteCompare(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

/** Go's ParseCategory: lifecycle categories, the two spellings, and behaviors. */
function parseCategory(value: string): string | null {
  if (value in CATEGORY_RANK) return value;
  if (value === "completed") return "done";
  if (value === "canceled") return "closed";
  return Object.hasOwn(BUILT_IN_STATUS_CATEGORY, value)
    ? BUILT_IN_STATUS_CATEGORY[value as keyof typeof BUILT_IN_STATUS_CATEGORY]
    : null;
}

function isBuiltInStatus(status: string): boolean {
  return Object.hasOwn(BUILT_IN_STATUS_CATEGORY, status);
}

/** Catalog lookups every query of one request shares. */
class StatusCatalog {
  /** Server `issueTableStatusOrder`: the order status columns and sorts use. */
  readonly order: Map<string, number>;
  /** Non-system keys, archived included, to their category. */
  readonly custom: Map<string, string>;
  readonly byKey: Map<string, IssueTableStatus>;

  constructor(statuses: IssueTableStatus[]) {
    this.byKey = new Map(statuses.map((s) => [s.key, s]));
    this.custom = new Map(statuses.filter((s) => !s.is_system).map((s) => [s.key, s.category]));
    const rows = statuses.map((s) => ({ ...s }));
    for (const key of BUILT_IN_STATUS_ORDER) {
      if (!this.byKey.has(key)) {
        rows.push({ key, name: "", category: BUILT_IN_STATUS_CATEGORY[key], position: 0, is_system: true });
      }
    }
    const builtInRank = new Map<string, number>(BUILT_IN_STATUS_ORDER.map((key, i) => [key, i]));
    rows.sort((a, b) => {
      const ca = CATEGORY_RANK[parseCategory(a.category) ?? ""] ?? 0;
      const cb = CATEGORY_RANK[parseCategory(b.category) ?? ""] ?? 0;
      if (ca !== cb) return ca - cb;
      if (a.position !== b.position) return a.position - b.position;
      if (a.is_system !== b.is_system) return a.is_system ? -1 : 1;
      if (a.is_system) {
        const rank = (builtInRank.get(a.key) ?? 0) - (builtInRank.get(b.key) ?? 0);
        if (rank !== 0) return rank;
      }
      return byteCompare(a.key, b.key);
    });
    this.order = new Map(rows.map((row, i) => [row.key, i + 1]));
  }

  rank(status: string): number {
    return this.order.get(status) ?? UNKNOWN_STATUS_RANK;
  }

  /** Lifecycle category of a key, or null for a key the catalog does not hold. */
  lifecycle(status: string): string | null {
    if (isBuiltInStatus(status)) return BUILT_IN_STATUS_CATEGORY[status as keyof typeof BUILT_IN_STATUS_CATEGORY];
    const category = this.custom.get(status);
    return category ? (parseCategory(category) ?? category) : null;
  }

  /** The seven-value category the server puts on a row (`WireCategory`). */
  wire(status: string): string | null {
    if (isBuiltInStatus(status)) return status;
    const category = this.custom.get(status);
    if (!category) return null;
    const lifecycle = parseCategory(category) ?? category;
    return WIRE_CATEGORY[lifecycle] ?? lifecycle;
  }

  /** Done or closed, the way blockers and the blocked filter read it. */
  closed(status: string): boolean {
    if (status === "done" || status === "cancelled") return true;
    const category = this.byKey.get(status)?.category;
    return category === "done" || category === "closed";
  }
}

export class IssueTableEngine {
  private readonly issues = new Map<string, Row>();
  /** Parent id to child ids, for stage blockers. */
  private readonly children = new Map<string, Set<string>>();
  private readonly projects = new Map<string, ProjectRow>();
  /** Records lacking what the table needs (from a server before MUL-10738). */
  private readonly incomplete = new Set<string>();
  private version = 0;
  private readonly memo = new Map<string, Row[]>();

  /** Whether every issue carries the fields the table needs. */
  get complete(): boolean {
    return this.incomplete.size === 0;
  }

  clear(): void {
    this.issues.clear();
    this.children.clear();
    this.projects.clear();
    this.incomplete.clear();
    this.touch();
  }

  upsertIssue(issue: SearchIndexIssue): void {
    const labels = Array.isArray(issue.labels) ? issue.labels : null;
    if (!labels || !issue.search_created_at) this.incomplete.add(issue.id);
    else this.incomplete.delete(issue.id);
    this.unlinkChild(issue.id);
    const parentId = issue.parent_issue_id ?? null;
    if (parentId) {
      let siblings = this.children.get(parentId);
      if (!siblings) this.children.set(parentId, (siblings = new Set()));
      siblings.add(issue.id);
    }
    this.issues.set(issue.id, {
      id: issue.id,
      number: issue.number,
      title: issue.title,
      titleLower: issue.title.toLowerCase(),
      status: issue.status,
      priority: issue.priority,
      assigneeType: issue.assignee_type ?? null,
      assigneeId: issue.assignee_id ?? null,
      creatorType: issue.creator_type,
      creatorId: issue.creator_id,
      requesterId: issue.requester_id ?? null,
      parentId: issue.parent_issue_id ?? null,
      projectId: issue.project_id ?? null,
      position: issue.position,
      stage: issue.stage ?? null,
      startDate: issue.start_date ?? null,
      dueDate: issue.due_date ?? null,
      createdAt: timestampMicros(issue.search_created_at || issue.created_at),
      updatedAt: timestampMicros(issue.search_updated_at || issue.updated_at),
      lastActivityAt: issue.last_activity_at ? timestampMicros(issue.last_activity_at) : null,
      labelIds: (labels ?? []).map((label) => label.id),
    });
    this.touch();
  }

  deleteIssues(ids: readonly string[]): void {
    if (ids.length === 0) return;
    for (const id of ids) {
      this.unlinkChild(id);
      this.issues.delete(id);
      this.incomplete.delete(id);
    }
    this.touch();
  }

  private unlinkChild(id: string): void {
    const parentId = this.issues.get(id)?.parentId;
    if (!parentId) return;
    const siblings = this.children.get(parentId);
    siblings?.delete(id);
    if (siblings?.size === 0) this.children.delete(parentId);
  }

  upsertProject(project: SearchIndexProject): void {
    this.projects.set(project.id, { id: project.id, title: project.title, status: project.status });
    this.touch();
  }

  deleteProject(id: string): void {
    this.projects.delete(id);
    this.touch();
  }

  private touch(): void {
    this.version++;
    this.memo.clear();
  }

  /** The rows page, without the issues themselves; null when unsupported. */
  rows(request: IssueTableRowsRequest, ctx: IssueTableContext): IssueTableRowsPlan | null {
    return this.attempt(() => this.computeRows(request, ctx));
  }

  groups(request: IssueTableGroupsRequest, ctx: IssueTableContext): IssueTableGroupsResponse | null {
    return this.attempt(() => this.computeGroups(request, ctx));
  }

  facets(request: IssueTableFacetsRequest, ctx: IssueTableContext): IssueTableFacetsResponse | null {
    return this.attempt(() => this.computeFacets(request, ctx));
  }

  private attempt<T>(fn: () => T): T | null {
    try {
      return fn();
    } catch (err) {
      if (err instanceof Unsupported) return null;
      throw err;
    }
  }

  /**
   * The server row for one issue record: derived fields (labels, status
   * category and name, blockers, duplicate mark, identifier) are recomputed
   * from the current copy and catalogs, because writes elsewhere change them
   * without touching these issues.
   */
  hydrateIssues(records: SearchIndexIssue[], ctx: IssueTableContext): Issue[] {
    const catalog = new StatusCatalog(ctx.statuses);
    const labelsById = new Map(ctx.labels.map((label) => [label.id, label]));
    return records.map((record) => this.hydrateIssue(record, ctx, catalog, labelsById));
  }

  private hydrateIssue(
    record: SearchIndexIssue,
    ctx: IssueTableContext,
    catalog: StatusCatalog,
    labelsById: Map<string, Label>,
  ): Issue {
    const {
      search_updated_at: _updated,
      search_created_at: _created,
      description_revision: _descriptionRevision,
      ...issue
    } = record;
    const prefix = ctx.issuePrefix;
    const identifier = (number: number) => `${prefix}-${number}`;
    const out: Issue = { ...issue, identifier: identifier(record.number) };

    const wire = catalog.wire(record.status);
    if (wire) out.status_category = wire as Issue["status_category"];
    else delete out.status_category;
    out.status_name = isBuiltInStatus(record.status) ? "" : (catalog.byKey.get(record.status)?.name ?? "");

    out.labels = (record.labels ?? [])
      .map((label) => labelsById.get(label.id))
      .filter((label): label is Label => !!label)
      .map(serverLabel)
      .sort((a, b) => collate(a.name.toLowerCase(), b.name.toLowerCase()));

    const recorded = record.blocked_by ?? [];
    const row = this.issues.get(record.id);
    const refs: IssueBlocker[] = [];
    const ref = (blocker: Row, via: string): IssueBlocker => ({
      id: blocker.id,
      identifier: identifier(blocker.number),
      title: blocker.title,
      status: blocker.status,
      via,
      closed: catalog.closed(blocker.status),
    });
    const stageBlockers = new Set<string>();
    if (row?.parentId && row.stage !== null) {
      for (const id of this.children.get(row.parentId) ?? []) {
        const sibling = this.issues.get(id);
        if (sibling && sibling.stage !== null && sibling.stage < row.stage) {
          stageBlockers.add(sibling.id);
          refs.push(ref(sibling, "stage"));
        }
      }
    }
    for (const blocker of recorded) {
      if (blocker.via !== "manual" || stageBlockers.has(blocker.id)) continue;
      const current = this.issues.get(blocker.id);
      // A blocker missing from the copy was deleted, which removes the edge.
      if (current) refs.push(ref(current, "manual"));
    }
    refs.sort((a, b) => byteCompare(a.via, b.via) || this.numberOf(a.id) - this.numberOf(b.id));
    // Blockers the viewer cannot see are counted but not listed; that count
    // is the one part the copy cannot refresh.
    const hiddenOpen = Math.max(0, (record.blocked_count ?? 0) - recorded.filter((b) => !b.closed).length);
    out.blocked_by = refs;
    out.blocked_count = hiddenOpen + refs.filter((b) => !b.closed).length;

    const original = record.duplicate_of ? this.issues.get(record.duplicate_of.id) : undefined;
    if (record.status === "cancelled" && original) {
      out.duplicate_of = {
        id: original.id,
        identifier: identifier(original.number),
        title: original.title,
        status: original.status,
      };
    } else {
      out.duplicate_of = null;
    }
    return out;
  }

  private numberOf(id: string): number {
    return this.issues.get(id)?.number ?? 0;
  }

  // ---------------------------------------------------------------- rows

  private computeRows(request: IssueTableRowsRequest, ctx: IssueTableContext): IssueTableRowsPlan {
    const catalog = new StatusCatalog(ctx.statuses);
    const query = this.compile(request.query, ctx);
    const { limit, cursor } = page(request.page, query.fingerprint);
    const group = resolveGroup(request.group, catalog, true);
    const groupKey = request.group_key ?? null;
    if (group.kind === "none" ? groupKey !== null && groupKey !== "" : !groupKey) throw new Unsupported();
    const parentId = request.parent_id ?? null;
    const hierarchy = !!request.hierarchy?.enabled;
    if (parentId !== null && !hierarchy) throw new Unsupported();
    const sort = resolveSort(request.query.sort, catalog);
    if (cursor && (cursor.g !== (groupKey ?? null) || cursor.p !== parentId || !!cursor.h !== hierarchy)) {
      throw new Unsupported();
    }

    const membership = this.membership(query);
    const groupPredicate = group.predicate(groupKey ?? "", this);
    let branch: Row[];
    const childCounts = new Map<string, number>();
    if (hierarchy) {
      const grouped = membership.filter(groupPredicate);
      const ids = new Set(grouped.map((row) => row.id));
      for (const row of grouped) {
        if (row.parentId && ids.has(row.parentId)) childCounts.set(row.parentId, (childCounts.get(row.parentId) ?? 0) + 1);
      }
      branch =
        parentId === null
          ? grouped.filter((row) => !row.parentId || !ids.has(row.parentId))
          : ids.has(parentId)
            ? grouped.filter((row) => row.parentId === parentId)
            : [];
    } else if (group.promotesParents) {
      const promoted = promotedParents(membership, group.visibleKeys);
      branch = membership.filter((row) => groupPredicate(row) && !(row.parentId === null && promoted.has(row.id)));
    } else {
      branch = membership.filter(groupPredicate);
    }

    branch = [...branch].sort(sort.compare);
    let start = 0;
    if (cursor) {
      const after = cursor.k;
      while (start < branch.length && sort.compareKey(sort.key(branch[start]!), after as SortKey) <= 0) start++;
    }
    const pageRows = branch.slice(start, start + limit);
    const hasMore = start + limit < branch.length;
    const last = pageRows[pageRows.length - 1];
    const total = !cursor && group.kind === "none" && parentId === null ? membership.length : 0;
    return {
      response: {
        query_fingerprint: query.fingerprint,
        group_key: groupKey,
        parent_id: parentId,
        total,
        branch_total: pageRows.length,
        next_cursor:
          hasMore && last
            ? encodeCursor({ f: query.fingerprint, g: groupKey, p: parentId, h: hierarchy, k: sort.key(last) })
            : null,
      },
      rows: pageRows.map((row) => ({ id: row.id, direct_child_count: hierarchy ? (childCounts.get(row.id) ?? 0) : 0 })),
    };
  }

  // -------------------------------------------------------------- groups

  private computeGroups(request: IssueTableGroupsRequest, ctx: IssueTableContext): IssueTableGroupsResponse {
    const catalog = new StatusCatalog(ctx.statuses);
    const query = this.compile(request.query, ctx);
    const { limit, cursor } = page(request.page, query.fingerprint);
    const group = resolveGroup(request.group, catalog, false);
    if (cursor && cursor.g !== groupIdentity(request.group)) throw new Unsupported();
    const membership = this.membership(query);

    interface Bucket {
      value: string;
      count: number;
      visible: number;
      secondary: Map<string, number>;
    }
    const buckets = new Map<string, Bucket>();
    const promoted = group.promotesParents ? promotedParents(membership, group.visibleKeys) : null;
    for (const row of membership) {
      const value = group.value(row);
      let bucket = buckets.get(value);
      if (!bucket) {
        bucket = { value, count: 0, visible: 0, secondary: new Map() };
        buckets.set(value, bucket);
      }
      if (group.kind !== "compound") {
        bucket.count++;
        bucket.visible++;
        continue;
      }
      // A parent header promoted into its own lane counts in no cell.
      if (promoted && row.parentId === null && promoted.has(row.id)) continue;
      const secondary = group.secondaryValue(row);
      bucket.count++;
      bucket.secondary.set(secondary, (bucket.secondary.get(secondary) ?? 0) + 1);
      if (!group.secondaryFiltered || group.visibleSecondary.has(secondary)) bucket.visible++;
    }
    let list = [...buckets.values()];
    if (group.kind === "compound" && group.secondaryFiltered) list = list.filter((bucket) => bucket.visible > 0);
    if (group.expected) {
      const actual = buckets;
      const expected = group.expected.map((value) => actual.get(value) ?? { value, count: 0, visible: 0, secondary: new Map() });
      const expectedSet = new Set(group.expected);
      list = [...expected, ...list.filter((bucket) => !expectedSet.has(bucket.value))];
    }

    const sorted = list.map((bucket) => ({
      bucket,
      order: group.order(bucket.value),
      sort: group.sortText(bucket.value, this, ctx),
    }));
    sorted.sort((a, b) => a.order - b.order || collate(a.sort, b.sort) || collate(a.bucket.value, b.bucket.value));
    const total = sorted.reduce((sum, entry) => sum + entry.bucket.visible, 0);

    let start = 0;
    if (cursor) {
      const [order, sort, value] = cursor.k as [number, string, string];
      while (start < sorted.length) {
        const entry = sorted[start]!;
        const cmp = entry.order - order || collate(entry.sort, sort) || collate(entry.bucket.value, value);
        if (cmp > 0) break;
        start++;
      }
    }
    const pageEntries = sorted.slice(start, start + limit);
    const last = pageEntries[pageEntries.length - 1];
    const hasMore = start + limit < sorted.length;
    return {
      query_fingerprint: query.fingerprint,
      total,
      groups: pageEntries.map((entry) => group.descriptor(entry.bucket.value, entry.bucket.count, entry.bucket.secondary, this, ctx)),
      next_cursor:
        hasMore && last
          ? encodeCursor({
              f: query.fingerprint,
              g: groupIdentity(request.group),
              p: null,
              k: [last.order, last.sort, last.bucket.value],
            })
          : null,
    };
  }

  // -------------------------------------------------------------- facets

  private computeFacets(request: IssueTableFacetsRequest, ctx: IssueTableContext): IssueTableFacetsResponse {
    const facets = request.facets ?? [];
    if (facets.length === 0 || facets.length > 32) throw new Unsupported();
    const seen = new Set<string>();
    for (const facet of facets) {
      if (facet.kind === "property" || facet.kind === "working_agents") throw new Unsupported();
      if (seen.has(facet.kind)) throw new Unsupported();
      seen.add(facet.kind);
    }
    const base = this.compile(request.query, ctx);
    const baseMembership = this.membership(base);
    const knownLabels = new Set(ctx.labels.map((label) => label.id));
    const out: IssueTableFacet[] = facets.map((facet) => {
      const membership = facetBatchable(request.query.filters, facet)
        ? baseMembership
        : this.membership(this.compile(withoutFacet(request.query, facet), ctx));
      const counts = new Map<string, number>();
      const add = (key: string) => counts.set(key, (counts.get(key) ?? 0) + 1);
      for (const row of membership) {
        switch (facet.kind) {
          case "status":
            add(row.status);
            break;
          case "priority":
            add(row.priority);
            break;
          case "assignee":
            add(row.assigneeType && row.assigneeId ? `${row.assigneeType}:${row.assigneeId}` : "__none__");
            break;
          case "creator":
            add(`${row.creatorType}:${row.creatorId}`);
            break;
          case "project":
            add(row.projectId ?? "__none__");
            break;
          case "label":
            for (const id of new Set(row.labelIds)) if (knownLabels.has(id)) add(id);
            break;
        }
      }
      return {
        kind: facet.kind,
        values: [...counts.entries()]
          .sort(([a], [b]) => byteCompare(a, b))
          .map(([key, count]) => ({ key, count })),
      };
    });
    return {
      query_fingerprint: base.fingerprint,
      total: request.include_total === false ? 0 : baseMembership.length,
      facets: out,
    };
  }

  // ------------------------------------------------------------- queries

  private membership(query: CompiledQuery): Row[] {
    const cached = this.memo.get(query.memoKey);
    if (cached) return cached;
    const out: Row[] = [];
    for (const row of this.issues.values()) if (query.match(row)) out.push(row);
    if (this.memo.size >= MEMO_SIZE) this.memo.delete(this.memo.keys().next().value!);
    this.memo.set(query.memoKey, out);
    return out;
  }

  projectTitle(id: string): string | null {
    return this.projects.get(id)?.title ?? null;
  }

  issue(id: string): Row | undefined {
    return this.issues.get(id);
  }

  private compile(query: IssueTableQuerySpec, ctx: IssueTableContext): CompiledQuery {
    const predicates: Predicate[] = [];
    const user = ctx.userId;
    const myAgents = new Set(ctx.myAgentIds);
    const mySquads = new Set(ctx.mySquadIds);
    const knownLabels = new Set(ctx.labels.map((label) => label.id));
    const relation = (name: string): Predicate => {
      switch (name) {
        case "assigned":
          return (row) => row.assigneeType === "member" && row.assigneeId === user;
        case "created":
          return (row) => (row.creatorType === "member" && row.creatorId === user) || row.requesterId === user;
        case "my_agents":
        case "involved":
          return (row) =>
            (row.assigneeType === "agent" && myAgents.has(row.assigneeId!)) ||
            (row.assigneeType === "squad" && mySquads.has(row.assigneeId!));
        default:
          // subscribed and blocked read tables the copy does not hold.
          throw new Unsupported();
      }
    };
    const anyOf = (list: Predicate[]): Predicate => (row) => list.some((p) => p(row));

    const scope = query.scope;
    switch (scope?.kind) {
      case "workspace":
      case "project": {
        if (scope.kind === "project") {
          const projectId = scope.project_id;
          predicates.push((row) => row.projectId === projectId);
        }
        if (scope.assignee_types?.length) {
          for (const type of scope.assignee_types) if (!ACTOR_TYPES.has(type)) throw new Unsupported();
          const types = new Set<string>(scope.assignee_types);
          predicates.push((row) => row.assigneeType !== null && types.has(row.assigneeType));
        }
        break;
      }
      case "assignee":
      case "creator": {
        const actor = scope.actor;
        if (!actor) throw new Unsupported();
        predicates.push(
          scope.kind === "assignee"
            ? (row) => row.assigneeType === actor.type && row.assigneeId === actor.id
            : (row) => row.creatorType === actor.type && row.creatorId === actor.id,
        );
        break;
      }
      case "my": {
        const name = scope.relation || "any";
        predicates.push(
          name === "any" ? anyOf([relation("assigned"), relation("created"), relation("involved")]) : relation(name),
        );
        break;
      }
      default:
        throw new Unsupported();
    }

    const filters: IssueTableFilters = query.filters ?? {};
    const negated = new Set<string>(filters.negate ?? []);
    const add = (dimension: string, predicate: Predicate) => {
      predicates.push(negated.has(dimension) ? (row) => !predicate(row) : predicate);
    };
    if (filters.statuses?.length) {
      const set = new Set<string>(filters.statuses);
      add("statuses", (row) => set.has(row.status));
    }
    if (filters.priorities?.length) {
      const set = new Set<string>(filters.priorities);
      add("priorities", (row) => set.has(row.priority));
    }
    if (filters.assignees != null || filters.include_no_assignee) {
      const set = new Set((filters.assignees ?? []).map((a) => `${a.type}:${a.id}`));
      const none = !!filters.include_no_assignee;
      add("assignees", (row) =>
        row.assigneeType === null || row.assigneeId === null ? none : set.has(`${row.assigneeType}:${row.assigneeId}`),
      );
    }
    if (filters.creators?.length) {
      const set = new Set(filters.creators.map((a) => `${a.type}:${a.id}`));
      add("creators", (row) => set.has(`${row.creatorType}:${row.creatorId}`));
    }
    if (filters.relations?.length) {
      add("relations", anyOf(filters.relations.map(relation)));
    }
    if (filters.project_ids?.length || filters.include_no_project) {
      const set = new Set(filters.project_ids ?? []);
      const none = !!filters.include_no_project;
      add("project_ids", (row) => (row.projectId === null ? none : set.has(row.projectId)));
    }
    if (filters.project_statuses?.length) {
      add("project_statuses", this.projectStatusPredicate(filters.project_statuses));
    }
    if (filters.label_ids?.length) {
      add("label_ids", labelPredicate(filters.label_ids, knownLabels));
    }
    if (filters.due_dates?.length) {
      const today = filters.today;
      if (!today || !isDateOnly(today)) throw new Unsupported();
      add("due_dates", anyOf(filters.due_dates.map((bucket) => dueDatePredicate(bucket, today))));
    }
    if (filters.advanced) {
      const advanced = this.compileAdvanced(filters.advanced, filters.today, relation, knownLabels);
      if (advanced) predicates.push(advanced);
    }
    if (filters.properties && Object.keys(filters.properties).length > 0) throw new Unsupported();
    if (filters.date) {
      const { field, start, end } = filters.date;
      if (field !== "created_at" && field !== "updated_at") throw new Unsupported();
      if (!isInstant(start) || !isInstant(end)) throw new Unsupported();
      const from = timestampMicros(start);
      const to = timestampMicros(end);
      if (!(from < to)) throw new Unsupported();
      predicates.push(
        field === "created_at"
          ? (row) => row.createdAt >= from && row.createdAt < to
          : (row) => row.updatedAt >= from && row.updatedAt < to,
      );
    }
    if (filters.working_only || filters.idle_only) throw new Unsupported();
    if (filters.working_issue_ids != null) {
      const set = new Set(filters.working_issue_ids);
      predicates.push((row) => set.has(row.id));
    }
    if (filters.unread_issue_ids != null) {
      const set = new Set(filters.unread_issue_ids);
      predicates.push((row) => set.has(row.id));
    }
    if (filters.include_sub_issues === false) {
      predicates.push((row) => row.parentId === null);
    }
    const search = query.search?.trim();
    if (search) predicates.push(searchPredicate(search));

    return {
      fingerprint: `local:${hash(JSON.stringify(query))}`,
      memoKey: JSON.stringify([query, user, ctx.myAgentIds, ctx.mySquadIds, [...knownLabels]]),
      match: (row) => {
        for (const predicate of predicates) if (!predicate(row)) return false;
        return true;
      },
    };
  }

  private projectStatusPredicate(statuses: readonly string[]): Predicate {
    const set = new Set(statuses);
    return (row) => {
      if (row.projectId === null) return false;
      const project = this.projects.get(row.projectId);
      return !!project && set.has(project.status);
    };
  }

  /** Server `issueTableFilterCompiler`; null for a tree that constrains nothing. */
  private compileAdvanced(
    root: IssueTableFilterGroup,
    today: string | undefined,
    relation: (name: string) => Predicate,
    knownLabels: Set<string>,
  ): Predicate | null {
    if (isCondition(root)) throw new Unsupported();
    const group = (node: IssueTableFilterGroup, depth: number): Predicate | null => {
      const any = node.match === "any";
      if (node.match && node.match !== "all" && node.match !== "any") throw new Unsupported();
      const parts: Predicate[] = [];
      for (const child of node.children ?? []) {
        let part: Predicate | null;
        if (!isCondition(child)) {
          if (depth > 0) throw new Unsupported();
          part = group(child, depth + 1);
        } else {
          part = condition(child);
        }
        if (part) parts.push(part);
      }
      if (parts.length === 0) return null;
      if (parts.length === 1) return parts[0]!;
      return any ? (row) => parts.some((p) => p(row)) : (row) => parts.every((p) => p(row));
    };
    const condition = (node: Extract<IssueTableFilterNode, { field: string }>): Predicate | null => {
      if (node.field.startsWith("property:")) throw new Unsupported();
      if (!node.values || node.values.length === 0) return null;
      const values: string[] = [];
      for (const raw of node.values) {
        if (typeof raw !== "string") throw new Unsupported();
        const value = raw.trim();
        if (value !== "" && !values.includes(value)) values.push(value);
      }
      if (values.length === 0) return null;
      let predicate: Predicate;
      switch (node.field) {
        case "statuses": {
          const set = new Set(values);
          predicate = (row) => set.has(row.status);
          break;
        }
        case "priorities": {
          const set = new Set(values);
          predicate = (row) => set.has(row.priority);
          break;
        }
        case "assignees": {
          const none = values.includes("none");
          const set = new Set(values.filter((v) => v !== "none"));
          predicate = (row) =>
            row.assigneeType === null || row.assigneeId === null ? none : set.has(`${row.assigneeType}:${row.assigneeId}`);
          break;
        }
        case "creators": {
          const set = new Set(values);
          predicate = (row) => set.has(`${row.creatorType}:${row.creatorId}`);
          break;
        }
        case "project_ids": {
          const none = values.includes("none");
          const set = new Set(values.filter((v) => v !== "none"));
          predicate = (row) => (row.projectId === null ? none : set.has(row.projectId));
          break;
        }
        case "project_statuses":
          predicate = this.projectStatusPredicate(values);
          break;
        case "label_ids":
          predicate = labelPredicate(values, knownLabels);
          break;
        case "relations": {
          const list = values.map(relation);
          predicate = (row) => list.some((p) => p(row));
          break;
        }
        case "due_dates": {
          if (!today || !isDateOnly(today)) throw new Unsupported();
          const list = values.map((bucket) => dueDatePredicate(bucket, today));
          predicate = (row) => list.some((p) => p(row));
          break;
        }
        default:
          throw new Unsupported();
      }
      return node.negate ? (row) => !predicate(row) : predicate;
    };
    return group(root, 0);
  }
}

interface CompiledQuery {
  /** Identifies the query; responses and cursors carry it. */
  fingerprint: string;
  /** Identifies the matching set: the query and the context it reads. */
  memoKey: string;
  match: Predicate;
}

function isCondition(node: IssueTableFilterNode): node is Extract<IssueTableFilterNode, { field: string }> {
  return typeof (node as { field?: unknown }).field === "string" && (node as { field: string }).field !== "";
}

function labelPredicate(ids: readonly string[], knownLabels: Set<string>): Predicate {
  // A label the catalog lacks may be one created a moment ago; its issues
  // carry it, but only the server can be sure.
  if (ids.some((id) => !knownLabels.has(id))) throw new Unsupported();
  const set = new Set(ids);
  return (row) => row.labelIds.some((id) => set.has(id));
}

/** Go's time.DateOnly parse, which rejects a day the month does not have. */
function isDateOnly(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false;
  const time = Date.parse(`${value}T00:00:00Z`);
  return !Number.isNaN(time) && new Date(time).toISOString().slice(0, 10) === value;
}

/** An RFC 3339 instant the server's time.Parse accepts. */
function isInstant(value: string): boolean {
  const match = /^(\d{4}-\d{2}-\d{2})T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})$/.exec(value);
  return !!match && isDateOnly(match[1]!) && !Number.isNaN(Date.parse(value));
}

function addDays(date: string, days: number): string {
  const d = new Date(`${date}T00:00:00Z`);
  d.setUTCDate(d.getUTCDate() + days);
  return d.toISOString().slice(0, 10);
}

/** Server `issueTableDueDatePredicate`; weeks run Monday to Sunday. */
function dueDatePredicate(bucket: string, today: string): Predicate {
  switch (bucket) {
    case "overdue":
      return (row) => row.dueDate !== null && row.dueDate < today;
    case "today":
      return (row) => row.dueDate === today;
    case "this_week": {
      const weekday = new Date(`${today}T00:00:00Z`).getUTCDay();
      const monday = addDays(today, -((weekday + 6) % 7));
      const next = addDays(monday, 7);
      return (row) => row.dueDate !== null && row.dueDate >= monday && row.dueDate < next;
    }
    case "next_7_days": {
      const end = addDays(today, 7);
      return (row) => row.dueDate !== null && row.dueDate >= today && row.dueDate < end;
    }
    case "none":
      return (row) => row.dueDate === null;
    default:
      throw new Unsupported();
  }
}

/** Server `issueTableSearchPredicate`: every word in the title, or the number. */
function searchPredicate(search: string): Predicate {
  const words = splitSearchTerms(search.toLowerCase());
  const match = /^[a-z][a-z0-9]*-(\d+)$/i.exec(search) ?? /^\+?(\d+)$/.exec(search);
  let number: number | null = null;
  if (match) {
    const n = Number(match[1]);
    if (Number.isInteger(n) && n > 0 && n <= 2_147_483_647) number = n;
  }
  return (row) => (words.length > 0 && words.every((word) => row.titleLower.includes(word))) || row.number === number;
}

// ---------------------------------------------------------------- sorting

type SortValue = number | string | null;
type SortKey = [SortValue, number, string];

interface ResolvedSort {
  key: (row: Row) => SortKey;
  compare: (a: Row, b: Row) => number;
  compareKey: (a: SortKey, b: SortKey) => number;
}

/** Server `issueTableOrderBy`: the field, then created_at DESC, id DESC. */
function resolveSort(sort: IssueTableQuerySpec["sort"] | undefined, catalog: StatusCatalog): ResolvedSort {
  const field = sort?.field || "position";
  let direction = (sort?.direction ?? "").trim().toLowerCase();
  if (direction === "") direction = field === "last_activity" ? "desc" : "asc";
  if (direction !== "asc" && direction !== "desc") throw new Unsupported();
  let value: (row: Row) => SortValue;
  let text = false;
  let nullsLast = false;
  let idOnlyTie = false;
  switch (field) {
    case "position":
      value = (row) => row.position;
      direction = "asc";
      break;
    case "title":
      value = (row) => row.title;
      text = true;
      break;
    case "created_at":
      value = (row) => row.createdAt;
      break;
    case "updated_at":
      value = (row) => row.updatedAt;
      break;
    case "last_activity":
      value = (row) => row.lastActivityAt;
      nullsLast = true;
      idOnlyTie = true;
      break;
    case "start_date":
      value = (row) => row.startDate;
      nullsLast = true;
      break;
    case "due_date":
      value = (row) => row.dueDate;
      nullsLast = true;
      break;
    case "status":
      value = (row) => catalog.rank(row.status);
      break;
    case "priority":
      value = (row) => PRIORITY_RANK[row.priority] ?? 4;
      break;
    default:
      // Custom property sorts read values the copy holds but whose ordering
      // depends on definitions it does not.
      throw new Unsupported();
  }
  const desc = direction === "desc";
  const compareValue = (a: SortValue, b: SortValue): number => {
    if (a === null || b === null) {
      if (a === b) return 0;
      // NULLS LAST in either direction.
      return a === null ? 1 : -1;
    }
    const cmp = text ? collate(a as string, b as string) : a < b ? -1 : a > b ? 1 : 0;
    return desc ? -cmp : cmp;
  };
  const compareKey = (a: SortKey, b: SortKey): number => {
    const primary = compareValue(nullsLast ? a[0] : (a[0] ?? 0), nullsLast ? b[0] : (b[0] ?? 0));
    if (primary !== 0) return primary;
    if (!idOnlyTie && a[1] !== b[1]) return b[1] - a[1];
    return byteCompare(b[2], a[2]);
  };
  const key = (row: Row): SortKey => [value(row), row.createdAt, row.id];
  return { key, compareKey, compare: (a, b) => compareKey(key(a), key(b)) };
}

// --------------------------------------------------------------- grouping

interface ResolvedGroup {
  kind: string;
  /** Raw group value of a row (server `group_value`). */
  value: (row: Row) => string;
  order: (value: string) => number;
  sortText: (value: string, engine: IssueTableEngine, ctx: IssueTableContext) => string;
  descriptor: (
    value: string,
    count: number,
    secondary: Map<string, number>,
    engine: IssueTableEngine,
    ctx: IssueTableContext,
  ) => IssueTableGroupDescriptor;
  /** Rows of the group a `group_key` names. */
  predicate: (key: string, engine: IssueTableEngine) => Predicate;
  secondaryValue: (row: Row) => string;
  secondaryFiltered: boolean;
  visibleSecondary: Set<string>;
  /** Concrete status keys of the visible secondary cells. */
  visibleKeys: Set<string>;
  promotesParents: boolean;
  expected: string[] | null;
}

function groupIdentity(group: IssueTableGroupSpec): string {
  let identity = `group:${group.kind}`;
  if (group.kind === "compound") {
    identity = `group:compound:${group.primary}:${group.secondary}`;
    if (group.secondary_values) identity += `:visible=${group.secondary_values.join(",")}`;
  }
  if (group.kind === "status_category" || (group.kind === "compound" && group.secondary === "status_category")) {
    identity += `:category_format=${group.category_format ?? "legacy"}`;
  }
  return identity;
}

function base64url(value: string): string {
  const bytes = new TextEncoder().encode(value);
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

function unbase64url(value: string): string | null {
  try {
    const binary = atob(value.replace(/-/g, "+").replace(/_/g, "/"));
    return new TextDecoder("utf-8", { fatal: true }).decode(Uint8Array.from(binary, (c) => c.charCodeAt(0)));
  } catch {
    return null;
  }
}

function baseGroup(): Omit<ResolvedGroup, "kind" | "value" | "order" | "sortText" | "descriptor" | "predicate"> {
  return {
    secondaryValue: () => "",
    secondaryFiltered: false,
    visibleSecondary: new Set(),
    visibleKeys: new Set(),
    promotesParents: false,
    expected: null,
  };
}

/** A descriptor value as the server writes it: `actor` is always present. */
function groupValue(value: Record<string, unknown>): IssueTableGroupValue {
  return { actor: null, ...value } as unknown as IssueTableGroupValue;
}

function resolveGroup(spec: IssueTableGroupSpec, catalog: StatusCatalog, allowNone: boolean): ResolvedGroup {
  const lifecycleFormat = "category_format" in spec && spec.category_format !== undefined;
  if (lifecycleFormat && (spec as { category_format?: string }).category_format !== "lifecycle") throw new Unsupported();
  switch (spec.kind) {
    case "none":
      if (!allowNone) throw new Unsupported();
      return {
        ...baseGroup(),
        kind: "none",
        value: () => "",
        order: () => 0,
        sortText: () => "",
        descriptor: () => {
          throw new Unsupported();
        },
        predicate: () => () => true,
      };
    case "status":
      return {
        ...baseGroup(),
        kind: "status",
        value: (row) => row.status,
        order: (value) => catalog.rank(value),
        sortText: (value) => value,
        descriptor: (value, count) => ({ key: `status:${value}`, value: groupValue({ kind: "status", status: value }), count }),
        predicate: (key) => {
          const status = key.startsWith("status:") ? key.slice("status:".length) : "";
          if (status === "" || status.length > 64) throw new Unsupported();
          return (row) => row.status === status;
        },
      };
    case "status_category": {
      const legacy = !lifecycleFormat;
      const values = legacy ? [...BUILT_IN_STATUS_ORDER] : ["unstarted", "started", "done", "closed"];
      const bucket = (status: string): string => {
        const value = legacy ? catalog.wire(status) : catalog.lifecycle(status);
        // The server fails the whole response on a key its catalog lacks.
        if (value === null) throw new Unsupported();
        return value;
      };
      return {
        ...baseGroup(),
        kind: "status_category",
        value: (row) => bucket(row.status),
        order: (value) => (legacy ? values.indexOf(value) + 1 || UNKNOWN_STATUS_RANK : (CATEGORY_RANK[value] ?? 4)),
        sortText: (value) => value,
        descriptor: (value, count) => {
          if (!values.includes(value)) throw new Unsupported();
          return { key: `status_category:${value}`, value: groupValue({ kind: "status", status: value }), count };
        },
        predicate: (key) => {
          let category = key.startsWith("status_category:") ? key.slice("status_category:".length) : null;
          if (category !== null && !legacy) category = parseCategory(category);
          if (category === null || !values.includes(category)) throw new Unsupported();
          return (row) => catalog.lifecycle(row.status) !== null && bucket(row.status) === category;
        },
      };
    }
    case "assignee":
      return {
        ...baseGroup(),
        kind: "assignee",
        value: (row) => (row.assigneeType === null || row.assigneeId === null ? "__unassigned__" : `${row.assigneeType}:${row.assigneeId}`),
        order: (value) => {
          const type = value.split(":", 1)[0];
          return type === "member" ? 0 : type === "agent" ? 1 : type === "squad" ? 2 : 3;
        },
        sortText: (value, _engine, ctx) => {
          if (value === "__unassigned__") return "";
          const name = ctx.actorNames?.[value];
          // Ordering needs every name the server would read; a former member
          // or archived squad the tab has not loaded goes to the server.
          if (name === undefined) throw new Unsupported();
          return name.toLowerCase();
        },
        descriptor: (value, count) => {
          if (value === "__unassigned__") return { key: "assignee:unassigned", value: groupValue({ kind: "assignee" }), count };
          const [type, id] = splitOnce(value);
          return { key: `assignee:${value}`, value: groupValue({ kind: "assignee", actor: { type, id } }), count };
        },
        predicate: (key) => {
          if (!key.startsWith("assignee:")) throw new Unsupported();
          const raw = key.slice("assignee:".length);
          if (raw === "unassigned") return (row) => row.assigneeType === null && row.assigneeId === null;
          const [type, id] = splitOnce(raw);
          if (!ACTOR_TYPES.has(type) || !id) throw new Unsupported();
          return (row) => row.assigneeType === type && row.assigneeId === id;
        },
      };
    case "project":
      return {
        ...baseGroup(),
        kind: "project",
        value: (row) => row.projectId ?? "__no_project__",
        order: (value) => (value === "__no_project__" ? 0 : 1),
        sortText: (value, engine) => (value === "__no_project__" ? "" : (engine.projectTitle(value) ?? "").toLowerCase()),
        descriptor: (value, count) =>
          value === "__no_project__"
            ? { key: "project:none", value: groupValue({ kind: "project" }), count }
            : { key: `project:${value}`, value: groupValue({ kind: "project", project_id: value }), count },
        predicate: (key) => {
          if (!key.startsWith("project:")) throw new Unsupported();
          const raw = key.slice("project:".length);
          if (raw === "none") return (row) => row.projectId === null;
          return (row) => row.projectId === raw;
        },
      };
    case "parent":
      return {
        ...baseGroup(),
        kind: "parent",
        value: (row) => row.parentId ?? "__no_parent__",
        order: (value) => (value === "__no_parent__" ? 0 : 1),
        sortText: (value, engine) => (value === "__no_parent__" ? "" : (engine.issue(value)?.title ?? "").toLowerCase()),
        descriptor: (value, count, _secondary, engine, ctx) => {
          if (value === "__no_parent__") {
            return { key: "parent:none", value: groupValue({ kind: "parent", value_state: "unset" }), count };
          }
          const parent = engine.issue(value);
          return {
            key: `parent:${value}`,
            value: groupValue({
              kind: "parent",
              parent_id: value,
              ...(parent
                ? {
                    parent: {
                      id: parent.id,
                      number: parent.number,
                      identifier: `${ctx.issuePrefix}-${parent.number}`,
                      title: parent.title,
                      status: parent.status,
                    },
                    value_state: "value",
                  }
                : { value_state: "unavailable" }),
            }),
            count,
          };
        },
        predicate: (key) => {
          if (!key.startsWith("parent:")) throw new Unsupported();
          const raw = key.slice("parent:".length);
          if (raw === "none") return (row) => row.parentId === null;
          return (row) => row.parentId === raw;
        },
      };
    case "compound": {
      if (spec.primary !== "assignee" && spec.primary !== "project" && spec.primary !== "parent") throw new Unsupported();
      if (spec.secondary !== "status" && spec.secondary !== "status_category") throw new Unsupported();
      const primary = resolveGroup({ kind: spec.primary }, catalog, false);
      const category = spec.secondary === "status_category";
      const legacy = !lifecycleFormat;
      const lifecycleValues = ["unstarted", "started", "done", "closed"];
      const categoryValues = legacy ? [...BUILT_IN_STATUS_ORDER] : lifecycleValues;
      const customKeys = [...catalog.custom.keys()].sort(byteCompare);
      const secondaryList = category ? categoryValues : [...BUILT_IN_STATUS_ORDER, ...customKeys];
      const secondaryOf = (status: string): string => {
        if (!category) return status;
        // The server's CASE leaves a key it does not know unchanged.
        return (legacy ? catalog.wire(status) : catalog.lifecycle(status)) ?? status;
      };
      const keysFor = (value: string): string[] => {
        if (!category) return [value];
        return [...BUILT_IN_STATUS_ORDER, ...customKeys].filter((key) => secondaryOf(key) === value);
      };
      const visible: string[] = [];
      const seen = new Set<string>();
      for (const raw of spec.secondary_values ?? []) {
        if (seen.has(raw)) throw new Unsupported();
        seen.add(raw);
        let value: string = raw;
        if (category && !legacy) value = parseCategory(raw) ?? raw;
        const valid = category ? categoryValues.includes(value) : secondaryList.includes(value);
        if (!valid) throw new Unsupported();
        if (!visible.includes(value)) visible.push(value);
      }
      const filtered = spec.secondary_values != null;
      return {
        ...baseGroup(),
        kind: "compound",
        value: primary.value,
        order: primary.order,
        sortText: primary.sortText,
        secondaryValue: (row) => secondaryOf(row.status),
        secondaryFiltered: filtered,
        visibleSecondary: new Set(visible),
        visibleKeys: new Set(visible.flatMap(keysFor)),
        promotesParents: filtered && spec.primary === "parent",
        descriptor: (value, count, secondary, engine, ctx) => {
          const descriptor = primary.descriptor(value, count, new Map(), engine, ctx);
          descriptor.secondary_groups = secondaryList.map((status) => ({
            key: `compound:${base64url(descriptor.key)}:${category ? "status_category" : "status"}:${status}`,
            value: { kind: "status", status, actor: null } as IssueTableGroupValue,
            count: secondary.get(status) ?? 0,
          }));
          return descriptor;
        },
        predicate: (key, engine) => {
          if (!key.startsWith("compound:")) throw new Unsupported();
          const axis = category ? ":status_category:" : ":status:";
          const rest = key.slice("compound:".length);
          const at = rest.indexOf(axis);
          if (at < 0) throw new Unsupported();
          let status = rest.slice(at + axis.length);
          if (category && !legacy) status = parseCategory(status) ?? status;
          if (!secondaryList.includes(status)) throw new Unsupported();
          const primaryKey = unbase64url(rest.slice(0, at));
          if (primaryKey === null) throw new Unsupported();
          const inPrimary = primary.predicate(primaryKey, engine);
          const keys = new Set(keysFor(status));
          return (row) => inPrimary(row) && keys.has(row.status);
        },
      };
    }
    default:
      // Custom property groups depend on definitions the copy does not hold.
      throw new Unsupported();
  }
}

function splitOnce(value: string): [string, string] {
  const at = value.indexOf(":");
  return at < 0 ? [value, ""] : [value.slice(0, at), value.slice(at + 1)];
}

/** Roots with at least one member child in a visible status (server `promoted_parents`). */
function promotedParents(membership: Row[], visibleKeys: Set<string>): Set<string> {
  const out = new Set<string>();
  for (const row of membership) {
    if (row.parentId !== null && visibleKeys.has(row.status)) out.add(row.parentId);
  }
  return out;
}

// ----------------------------------------------------------------- facets

/** Server `issueTableBaseFacetExpression`'s batchable flag. */
function facetBatchable(filters: IssueTableFilters | undefined, facet: IssueTableFacetSpec): boolean {
  const f = filters ?? {};
  switch (facet.kind) {
    case "status":
      return !f.statuses?.length;
    case "priority":
      return !f.priorities?.length;
    case "assignee":
      return !f.assignees?.length && !f.include_no_assignee;
    case "creator":
      return !f.creators?.length;
    case "project":
      return !f.project_ids?.length && !f.include_no_project;
    default:
      return false;
  }
}

/** Server `issueTableQueryWithoutFacet`: the query minus the facet's own dimension. */
function withoutFacet(query: IssueTableQuerySpec, facet: IssueTableFacetSpec): IssueTableQuerySpec {
  const filters: IssueTableFilters = { ...(query.filters ?? {}) };
  const dropNegate = (field: string) => {
    const kept = (filters.negate ?? []).filter((negated) => negated !== field);
    filters.negate = kept.length > 0 ? kept : undefined;
  };
  switch (facet.kind) {
    case "status":
      delete filters.statuses;
      dropNegate("statuses");
      break;
    case "priority":
      delete filters.priorities;
      dropNegate("priorities");
      break;
    case "assignee":
      delete filters.assignees;
      filters.include_no_assignee = false;
      dropNegate("assignees");
      break;
    case "creator":
      delete filters.creators;
      dropNegate("creators");
      break;
    case "project":
      delete filters.project_ids;
      filters.include_no_project = false;
      dropNegate("project_ids");
      break;
    case "label":
      delete filters.label_ids;
      dropNegate("label_ids");
      break;
  }
  return { ...query, filters };
}

// ------------------------------------------------------------ paging/keys

interface LocalCursor {
  /** Fingerprint of the query the cursor pages. */
  f: string;
  /** Group key (rows) or group identity (groups). */
  g: string | null;
  p: string | null;
  /** Whether the rows page a hierarchy branch. */
  h?: boolean;
  k: unknown[];
}

function encodeCursor(cursor: LocalCursor): string {
  return LOCAL_CURSOR_PREFIX + base64url(JSON.stringify(cursor));
}

function page(
  request: { limit?: number; cursor?: string | null } | undefined,
  fingerprint: string,
): { limit: number; cursor: LocalCursor | null } {
  const raw = request?.limit ?? 0;
  if (raw < 0 || raw > MAX_PAGE_LIMIT) throw new Unsupported();
  const limit = raw === 0 ? DEFAULT_PAGE_LIMIT : raw;
  const token = request?.cursor;
  if (!token) return { limit, cursor: null };
  // A server cursor continues on the server.
  if (!isLocalTableCursor(token)) throw new Unsupported();
  const json = unbase64url(token.slice(LOCAL_CURSOR_PREFIX.length));
  if (json === null) throw new Unsupported();
  let cursor: LocalCursor;
  try {
    cursor = JSON.parse(json) as LocalCursor;
  } catch {
    throw new Unsupported();
  }
  // The copy or the catalogs changed since the cursor was issued; the
  // surface refetches its head page on such changes, so this page is stale.
  if (cursor.f !== fingerprint || !Array.isArray(cursor.k)) throw new Unsupported();
  return { limit, cursor };
}

/** FNV-1a, 53 bits wide; identifies a query, nothing security-related. */
function hash(source: string): string {
  let h1 = 0x811c9dc5;
  let h2 = 0x01000193;
  for (let i = 0; i < source.length; i++) {
    const code = source.charCodeAt(i);
    h1 = Math.imul(h1 ^ code, 0x01000193);
    h2 = Math.imul(h2 ^ code, 0x5bd1e995);
  }
  return ((h1 >>> 0).toString(16).padStart(8, "0") + (h2 >>> 0).toString(16).padStart(8, "0"));
}

/** A label as a table row carries it: row labels never count usage. */
function serverLabel(label: Label): Label {
  return {
    id: label.id,
    workspace_id: label.workspace_id,
    resource_type: label.resource_type,
    name: label.name,
    description: label.description,
    color: label.color,
    usage_count: 0,
    created_at: label.created_at,
    updated_at: label.updated_at,
  };
}
