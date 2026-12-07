// @vitest-environment node
import { describe, expect, it } from "vitest";
import type {
  IssueTableFacetsRequest,
  IssueTableGroupsRequest,
  IssueTableQuerySpec,
  IssueTableRowsRequest,
  Label,
  SearchIndexIssue,
} from "../types";
import {
  IssueTableEngine,
  isLocalTableCursor,
  readsOnlyLocalData,
  type IssueTableContext,
  type IssueTableStatus,
} from "./table-engine";
import { tableIssueRecord } from "./testing";

// Engine semantics mirror server/internal/handler/issue_table_*.go; each case
// names the server rule it pins.

const BUILT_INS: IssueTableStatus[] = [
  { key: "backlog", name: "Backlog", category: "unstarted", position: 0, is_system: true },
  { key: "todo", name: "Todo", category: "unstarted", position: 1, is_system: true },
  { key: "in_progress", name: "In Progress", category: "started", position: 0, is_system: true },
  { key: "in_review", name: "In Review", category: "started", position: 1, is_system: true },
  { key: "blocked", name: "Blocked", category: "started", position: 2, is_system: true },
  { key: "done", name: "Done", category: "done", position: 0, is_system: true },
  { key: "cancelled", name: "Cancelled", category: "closed", position: 0, is_system: true },
];

function label(id: string, name: string): Label {
  return { id, workspace_id: "ws", resource_type: "issue", name, color: "#000000", created_at: "t", updated_at: "t" };
}

function context(overrides: Partial<IssueTableContext> = {}): IssueTableContext {
  return {
    userId: "me",
    issuePrefix: "MUL",
    statuses: [...BUILT_INS, { key: "qa", name: "QA", category: "started", position: 1.5, is_system: false }],
    labels: [label("l-bug", "bug"), label("l-api", "API")],
    myAgentIds: ["agent-1"],
    mySquadIds: [],
    ...overrides,
  };
}

function engineWith(records: SearchIndexIssue[]): IssueTableEngine {
  const engine = new IssueTableEngine();
  records.forEach((record) => engine.upsertIssue(record));
  return engine;
}

function query(overrides: Partial<IssueTableQuerySpec> = {}): IssueTableQuerySpec {
  return { scope: { kind: "workspace" }, filters: {}, sort: { field: "position", direction: "asc" }, ...overrides };
}

function rowsRequest(overrides: Partial<IssueTableRowsRequest> = {}): IssueTableRowsRequest {
  return { query: query(), group: { kind: "none" }, group_key: null, hierarchy: { enabled: false }, parent_id: null, ...overrides };
}

function ids(engine: IssueTableEngine, request: IssueTableRowsRequest, ctx = context()): string[] | null {
  const plan = engine.rows(request, ctx);
  return plan ? plan.rows.map((row) => row.id) : null;
}

describe("IssueTableEngine", () => {
  it("negates a predicate the way IS NOT TRUE does, keeping rows without a value", () => {
    const engine = engineWith([
      tableIssueRecord(1, { assignee_type: "member", assignee_id: "me", position: 1 }),
      tableIssueRecord(2, { assignee_type: "member", assignee_id: "other", position: 2 }),
      tableIssueRecord(3, { position: 3 }),
    ]);
    const negated = query({ filters: { assignees: [{ type: "member", id: "me" }], negate: ["assignees"] } });
    expect(ids(engine, rowsRequest({ query: negated }))).toEqual(["issue-2", "issue-3"]);
    // An explicit empty assignee list matches nothing (server compiles FALSE).
    expect(ids(engine, rowsRequest({ query: query({ filters: { assignees: [] } }) }))).toEqual([]);
  });

  it("ties on the sort value break by created_at DESC, then id DESC, whatever the direction", () => {
    const at = "2026-01-01T00:00:00.000001Z";
    const engine = engineWith([
      tableIssueRecord(1, { id: "a", priority: "high", search_created_at: at }),
      tableIssueRecord(2, { id: "b", priority: "high", search_created_at: at }),
      tableIssueRecord(3, { id: "c", priority: "high", search_created_at: "2026-01-01T00:00:00.000002Z" }),
      tableIssueRecord(4, { id: "d", priority: "urgent" }),
    ]);
    const sorted = (direction: "asc" | "desc") =>
      ids(engine, rowsRequest({ query: query({ sort: { field: "priority", direction } }) }));
    expect(sorted("asc")).toEqual(["d", "c", "b", "a"]);
    expect(sorted("desc")).toEqual(["c", "b", "a", "d"]);
  });

  it("searches every title word, or the issue number the way Go parses it", () => {
    const engine = engineWith([
      tableIssueRecord(1, { title: "Release plan draft", position: 1 }),
      tableIssueRecord(12, { title: "Unrelated", position: 2 }),
    ]);
    const search = (q: string) => ids(engine, rowsRequest({ query: query({ search: q }) }));
    expect(search("plan release")).toEqual(["issue-1"]);
    expect(search("MUL-12")).toEqual(["issue-12"]);
    expect(search("+12")).toEqual(["issue-12"]);
    expect(search("012")).toEqual(["issue-12"]);
  });

  it("orders position ascending even when asked for descending", () => {
    const engine = engineWith([tableIssueRecord(1, { position: 2 }), tableIssueRecord(2, { position: 1 })]);
    const request = rowsRequest({ query: query({ sort: { field: "position", direction: "desc" } }) });
    expect(ids(engine, request)).toEqual(["issue-2", "issue-1"]);
  });

  it("puts missing last activity last in both directions and breaks ties by id only", () => {
    const engine = engineWith([
      tableIssueRecord(1, { id: "a", last_activity_at: null }),
      tableIssueRecord(2, { id: "b", last_activity_at: "2026-02-01T00:00:00Z" }),
      tableIssueRecord(3, { id: "c", last_activity_at: "2026-03-01T00:00:00Z" }),
    ]);
    const sorted = (direction: string) =>
      ids(engine, rowsRequest({ query: query({ sort: { field: "last_activity", direction: direction as "asc" } }) }));
    // An empty direction defaults to descending for last activity.
    expect(sorted("")).toEqual(["c", "b", "a"]);
    expect(sorted("asc")).toEqual(["b", "c", "a"]);
  });

  it("pages with local cursors that only this engine accepts", () => {
    const engine = engineWith([1, 2, 3, 4, 5].map((n) => tableIssueRecord(n, { position: n })));
    const first = engine.rows(rowsRequest({ page: { limit: 2 } }), context())!;
    expect(first.rows.map((row) => row.id)).toEqual(["issue-1", "issue-2"]);
    expect(first.response.total).toBe(5);
    expect(isLocalTableCursor(first.response.next_cursor)).toBe(true);
    const second = engine.rows(rowsRequest({ page: { limit: 2, cursor: first.response.next_cursor } }), context())!;
    expect(second.rows.map((row) => row.id)).toEqual(["issue-3", "issue-4"]);
    // Continuation pages carry no total, like the server's.
    expect(second.response.total).toBe(0);
    // A server cursor, or one from another query, is not ours to continue.
    expect(engine.rows(rowsRequest({ page: { limit: 2, cursor: "eyJ2IjoxfQ" } }), context())).toBeNull();
    const other = rowsRequest({ query: query({ search: "issue" }), page: { limit: 2, cursor: first.response.next_cursor } });
    expect(engine.rows(other, context())).toBeNull();
  });

  it("promotes a child whose parent does not match to a root and counts only matching children", () => {
    const engine = engineWith([
      tableIssueRecord(1, { status: "done", position: 1 }),
      tableIssueRecord(2, { parent_issue_id: "issue-1", status: "todo", position: 2 }),
      tableIssueRecord(3, { status: "todo", position: 3 }),
      tableIssueRecord(4, { parent_issue_id: "issue-3", status: "todo", position: 4 }),
      tableIssueRecord(5, { parent_issue_id: "issue-3", status: "done", position: 5 }),
    ]);
    const todo = query({ filters: { statuses: ["todo"] } });
    const roots = engine.rows(rowsRequest({ query: todo, hierarchy: { enabled: true } }), context())!;
    expect(roots.rows).toEqual([
      { id: "issue-2", direct_child_count: 0 },
      { id: "issue-3", direct_child_count: 1 },
    ]);
    expect(ids(engine, rowsRequest({ query: todo, hierarchy: { enabled: true }, parent_id: "issue-3" }))).toEqual(["issue-4"]);
    // The branch of a parent outside the result is empty.
    expect(ids(engine, rowsRequest({ query: todo, hierarchy: { enabled: true }, parent_id: "issue-1" }))).toEqual([]);
  });

  it("orders status groups by the catalog, custom statuses included", () => {
    const engine = engineWith([
      tableIssueRecord(1, { status: "done" }),
      tableIssueRecord(2, { status: "qa" }),
      tableIssueRecord(3, { status: "in_review" }),
      tableIssueRecord(4, { status: "in_review" }),
    ]);
    const request: IssueTableGroupsRequest = { query: query(), group: { kind: "status" } };
    const groups = engine.groups(request, context())!;
    expect(groups.groups.map((g) => [g.key, g.count])).toEqual([
      ["status:in_review", 2],
      ["status:qa", 1],
      ["status:done", 1],
    ]);
    expect(groups.total).toBe(4);
  });

  it("orders assignee groups by type, then name, and declines a name it does not know", () => {
    const engine = engineWith([
      tableIssueRecord(1, { assignee_type: "agent", assignee_id: "agent-1" }),
      tableIssueRecord(2, { assignee_type: "member", assignee_id: "zed" }),
      tableIssueRecord(3, { assignee_type: "member", assignee_id: "amy" }),
      tableIssueRecord(4),
    ]);
    const request: IssueTableGroupsRequest = { query: query(), group: { kind: "assignee" } };
    const names = { "member:zed": "Zed", "member:amy": "amy", "agent:agent-1": "Bot" };
    const groups = engine.groups(request, context({ actorNames: names }))!;
    expect(groups.groups.map((g) => g.key)).toEqual([
      "assignee:member:amy",
      "assignee:member:zed",
      "assignee:agent:agent-1",
      "assignee:unassigned",
    ]);
    expect(engine.groups(request, context({ actorNames: { "member:zed": "Zed" } }))).toBeNull();
  });

  it("lists every status in each swimlane and leaves promoted parents out of the cells", () => {
    const engine = engineWith([
      tableIssueRecord(1, { status: "todo" }),
      tableIssueRecord(2, { parent_issue_id: "issue-1", status: "todo" }),
      tableIssueRecord(3, { status: "done" }),
    ]);
    const request: IssueTableGroupsRequest = {
      query: query(),
      group: { kind: "compound", primary: "parent", secondary: "status", secondary_values: ["todo"] },
    };
    const groups = engine.groups(request, context())!;
    // issue-1 heads its own lane, so it counts in no cell of the root lane;
    // the root lane keeps only issue-3, which is in no visible cell.
    expect(groups.groups.map((g) => [g.key, g.count])).toEqual([["parent:issue-1", 1]]);
    const cells = groups.groups[0]!.secondary_groups!;
    expect(cells.map((cell) => cell.value)).toEqual(
      ["backlog", "todo", "in_progress", "in_review", "blocked", "done", "cancelled", "qa"].map((status) =>
        expect.objectContaining({ kind: "status", status }),
      ),
    );
    expect(groups.total).toBe(1);
  });

  it("counts each facet without its own filter, except where the server batches it", () => {
    const engine = engineWith([
      tableIssueRecord(1, { status: "todo", priority: "high" }),
      tableIssueRecord(2, { status: "done", priority: "high", labels: [label("l-bug", "bug"), label("l-gone", "gone")] }),
      tableIssueRecord(3, { status: "done", priority: "low" }),
    ]);
    const request: IssueTableFacetsRequest = {
      query: query({ filters: { statuses: ["done"] } }),
      facets: [{ kind: "status" }, { kind: "priority" }, { kind: "label" }],
    };
    const facets = engine.facets(request, context())!;
    expect(facets.total).toBe(2);
    expect(facets.facets[0]!.values).toEqual([
      { key: "done", count: 2 },
      { key: "todo", count: 1 },
    ]);
    expect(facets.facets[1]!.values).toEqual([
      { key: "high", count: 1 },
      { key: "low", count: 1 },
    ]);
    // A label the catalog no longer has is not counted.
    expect(facets.facets[2]!.values).toEqual([{ key: "l-bug", count: 1 }]);
    // An explicit empty assignee list batches over the unmodified (empty) query.
    const empty = engine.facets({ query: query({ filters: { assignees: [] } }), facets: [{ kind: "assignee" }] }, context())!;
    expect(empty.facets[0]!.values).toEqual([]);
  });

  it("declines requests that need data the copy does not hold", () => {
    const engine = engineWith([tableIssueRecord(1)]);
    const declined = [
      query({ filters: { properties: { prop: ["x"] } } }),
      query({ filters: { relations: ["subscribed"] } }),
      query({ filters: { working_only: true } }),
      query({ sort: { field: "property:prop", direction: "asc" } }),
      query({ filters: { advanced: { match: "all", children: [{ field: "property:prop", values: ["x"] }] } } }),
    ];
    for (const q of declined) {
      expect(engine.rows(rowsRequest({ query: q }), context())).toBeNull();
      expect(readsOnlyLocalData({ op: "rows", request: rowsRequest({ query: q }) })).toBe(false);
    }
    expect(readsOnlyLocalData({ op: "rows", request: rowsRequest({ query: query({ filters: { relations: ["my_agents"] } }) }) })).toBe(true);
    expect(engine.groups({ query: query(), group: { kind: "property", property_id: "prop" } }, context())).toBeNull();
    expect(engine.facets({ query: query(), facets: [{ kind: "working_agents" }] }, context())).toBeNull();
  });

  it("rebuilds derived fields from the current copy and catalogs", () => {
    const blocked = tableIssueRecord(3, {
      status: "qa",
      status_name: "Old name",
      identifier: "OLD-3",
      labels: [label("l-bug", "stale name"), label("l-api", "API"), label("l-gone", "gone")],
      // Synced while issue-1 was open; one more open blocker is hidden.
      blocked_by: [{ id: "issue-1", identifier: "OLD-1", title: "t", status: "todo", via: "manual", closed: false }],
      blocked_count: 2,
    });
    const engine = engineWith([
      tableIssueRecord(1, { title: "Blocker", status: "done" }),
      tableIssueRecord(2, { title: "Original" }),
      blocked,
      tableIssueRecord(4, { status: "cancelled", duplicate_of: { id: "issue-2", identifier: "OLD-2", title: "x", status: "todo" } }),
    ]);
    const [issue, duplicate] = engine.hydrateIssues([blocked, tableIssueRecord(4, { status: "cancelled", duplicate_of: { id: "issue-2", identifier: "OLD-2", title: "x", status: "todo" } })], context());
    expect(issue).toMatchObject({ identifier: "MUL-3", status_category: "in_progress", status_name: "QA" });
    expect(issue!.labels!.map((l) => l.name)).toEqual(["API", "bug"]);
    expect(issue!.blocked_by).toEqual([
      { id: "issue-1", identifier: "MUL-1", title: "Blocker", status: "done", via: "manual", closed: true },
    ]);
    expect(issue!.blocked_count).toBe(1);
    expect(issue).not.toHaveProperty("search_created_at");
    expect(duplicate!.duplicate_of).toEqual({ id: "issue-2", identifier: "MUL-2", title: "Original", status: "todo" });
  });

  it("derives stage blockers from siblings", () => {
    const engine = engineWith([
      tableIssueRecord(1),
      tableIssueRecord(2, { parent_issue_id: "issue-1", stage: 1, status: "todo" }),
      tableIssueRecord(3, { parent_issue_id: "issue-1", stage: 2 }),
    ]);
    const [issue] = engine.hydrateIssues([tableIssueRecord(3, { parent_issue_id: "issue-1", stage: 2 })], context());
    expect(issue!.blocked_by).toEqual([
      { id: "issue-2", identifier: "MUL-2", title: "Issue 2", status: "todo", via: "stage", closed: false },
    ]);
    expect(issue!.blocked_count).toBe(1);
  });

  it("is incomplete while any issue lacks the fields a newer server sends", () => {
    const engine = engineWith([tableIssueRecord(1)]);
    expect(engine.complete).toBe(true);
    const { labels: _labels, ...withoutLabels } = tableIssueRecord(2);
    engine.upsertIssue(withoutLabels as SearchIndexIssue);
    expect(engine.complete).toBe(false);
    engine.deleteIssues(["issue-2"]);
    expect(engine.complete).toBe(true);
  });
});
