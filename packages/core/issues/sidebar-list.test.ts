import { describe, expect, it } from "vitest";
import type { Project } from "../types";
import {
  noProjectCountRequest,
  noProjectSidebarRequest,
  projectSidebarRequest,
  shownSidebarStatuses,
  builtinSidebarRequest,
  sidebarCountRequest,
  sidebarProjects,
  noProjectRowIndex,
  NO_PROJECT_ORDER_ID,
  viewSidebarRequest,
} from "./sidebar-list";
import {
  DEFAULT_SIDEBAR_ISSUE_SETTINGS,
  DEFAULT_SIDEBAR_PROJECT_SETTINGS,
  type SidebarIssueSettings,
  type SidebarProjectSettings,
} from "./stores/sidebar-tree-store";

const STATUSES = [
  { key: "backlog", category: "unstarted" },
  { key: "todo", category: "unstarted" },
  { key: "in_progress", category: "started" },
  { key: "merged", category: "started" },
  { key: "done", category: "done" },
  { key: "cancelled", category: "closed" },
] as const;

describe("projectSidebarRequest", () => {
  it("leaves out finished statuses and sorts by update time by default", () => {
    expect(projectSidebarRequest("p1", DEFAULT_SIDEBAR_ISSUE_SETTINGS, STATUSES, "u1")).toEqual({
      table: {
        scope: { kind: "project", project_id: "p1" },
        filters: { statuses: ["backlog", "todo", "in_progress", "merged"], include_sub_issues: true },
        sort: { field: "updated_at", direction: "desc" },
      },
    });
  });

  it("maps every assignee setting onto table relations", () => {
    const relations = (assignee: SidebarIssueSettings["assignee"]) =>
      projectSidebarRequest("p1", { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, assignee }, STATUSES, "u1")?.table.filters
        .relations;
    expect(relations("anyone")).toBeUndefined();
    expect(relations("me")).toEqual(["assigned"]);
    expect(relations("my_agents")).toEqual(["my_agents"]);
    expect(relations("me_and_my_agents")).toEqual(["assigned", "my_agents"]);
    const settings: SidebarIssueSettings = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, assignee: "me" };
    expect(projectSidebarRequest("p1", settings, STATUSES, undefined)).toBeNull();
  });

  it("maps the sub-issue setting", () => {
    const settings: SidebarIssueSettings = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, hiddenStatuses: [], showSubIssues: false };
    expect(projectSidebarRequest("p1", settings, STATUSES, "u1")?.table.filters).toEqual({ include_sub_issues: false });
  });

  it("lists nothing when every status is hidden", () => {
    const settings = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, hiddenStatuses: STATUSES.map((s) => s.key) };
    expect(shownSidebarStatuses(settings, STATUSES)).toEqual([]);
    expect(projectSidebarRequest("p1", settings, STATUSES, "u1")).toBeNull();
  });
});

describe("No project", () => {
  it("lists issues outside every project with the project rows' settings", () => {
    const settings: SidebarIssueSettings = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, assignee: "me" };
    expect(noProjectSidebarRequest(settings, STATUSES, "u1")).toEqual({
      table: {
        scope: { kind: "workspace" },
        filters: {
          include_no_project: true,
          statuses: ["backlog", "todo", "in_progress", "merged"],
          relations: ["assigned"],
          include_sub_issues: true,
        },
        sort: { field: "updated_at", direction: "desc" },
      },
    });
  });

  it("counts open issues, sub-issues included, as a project's count does", () => {
    expect(noProjectCountRequest(STATUSES)).toEqual({
      query: {
        scope: { kind: "workspace" },
        filters: { statuses: ["backlog", "todo", "in_progress", "merged"], include_sub_issues: true },
        sort: { field: "position", direction: "asc" },
      },
      facets: [{ kind: "project" }],
      include_total: false,
    });
  });
});

describe("sidebarCountRequest", () => {
  it("totals what the row lists, whatever its ordering", () => {
    const request = builtinSidebarRequest("subscribed", DEFAULT_SIDEBAR_ISSUE_SETTINGS, STATUSES)!;
    expect(sidebarCountRequest(request)).toEqual({
      query: { ...request.table, sort: { field: "position", direction: "asc" } },
      facets: [{ kind: "priority" }],
      include_total: true,
    });
  });

  it("facets on a dimension the request leaves unfiltered", () => {
    const request = viewSidebarRequest(
      { query: { priorityFilters: ["high"] }, display: {}, scope_type: "workspace", scope_variant: null },
      "2026-03-11",
    )!;
    expect(sidebarCountRequest(request).facets).toEqual([{ kind: "creator" }]);
  });
});

describe("viewSidebarRequest", () => {
  const TODAY = "2026-03-11";
  const workspace = { display: {}, scope_type: "workspace" as const, scope_variant: null };

  it("carries the view's own filters, variant and ordering", () => {
    expect(
      viewSidebarRequest(
        {
          query: { statusFilters: ["todo"], labelFilters: ["l1"], priorityFilters: ["bogus"] },
          display: { sortBy: "due_date", sortDirection: "desc", showSubIssues: false },
          scope_variant: "agents",
        },
        TODAY,
      ),
    ).toEqual({
      table: {
        scope: { kind: "workspace", assignee_types: ["agent", "squad"] },
        filters: { statuses: ["todo"], label_ids: ["l1"], include_sub_issues: false },
        sort: { field: "due_date", direction: "desc" },
      },
    });
  });

  it("resolves a date preset against the viewer's day", () => {
    const filters = viewSidebarRequest(
      { ...workspace, query: { dateFilter: { field: "created_at", preset: "today" } } },
      TODAY,
    )?.table.filters;
    expect(filters?.date).toEqual({
      field: "created_at",
      start: new Date(2026, 2, 11).toISOString(),
      end: new Date(2026, 2, 12).toISOString(),
    });
  });

  it("keeps the conditions the plain list endpoint could not express", () => {
    const filters = (query: Record<string, unknown>) => viewSidebarRequest({ ...workspace, query }, TODAY)?.table.filters;
    expect(filters({ relationFilters: ["assigned"] })).toMatchObject({ relations: ["assigned"] });
    expect(filters({ statusFilters: ["done"], negatedFilters: ["status"] })).toMatchObject({
      statuses: ["done"],
      negate: ["statuses"],
    });
    expect(filters({ dueDateFilters: ["overdue"] })).toMatchObject({ due_dates: ["overdue"], today: TODAY });
    expect(filters({ projectStatusFilters: ["completed"] })).toMatchObject({ project_statuses: ["completed"] });
    expect(
      filters({
        advancedFilter: {
          type: "group",
          id: "root",
          match: "any",
          children: [{ type: "condition", id: "c1", field: "priority", negated: false, values: ["urgent"] }],
        },
      }),
    ).toMatchObject({ advanced: { match: "any", children: [{ field: "priorities", values: ["urgent"] }] } });
    expect(filters({ agentRunningFilter: true })).toMatchObject({ working_only: true });
    expect(filters({ agentIdleFilter: true })).toMatchObject({ idle_only: true });
    expect(filters({ unreadFilter: true })).toMatchObject({ unread_issue_ids: [] });
    expect(
      viewSidebarRequest({ ...workspace, query: { unreadFilter: true } }, TODAY, ["b", "a"])?.table.filters,
    ).toMatchObject({ unread_issue_ids: ["a", "b"] });
    expect(
      viewSidebarRequest({ ...workspace, query: {} }, TODAY, ["a"])?.table.filters,
    ).not.toHaveProperty("unread_issue_ids");
    // "Is not" with nothing selected is not a condition, and no due-date rule needs no day.
    expect(filters({ negatedFilters: ["status"] })).toEqual({ include_sub_issues: true });
  });

  it("scopes project and my views like the page they open", () => {
    const base = { query: {}, display: {} };
    const scope = (view: Parameters<typeof viewSidebarRequest>[0]) => viewSidebarRequest(view, TODAY)?.table.scope;
    expect(scope({ ...base, scope_type: "project", scope_id: "p1", scope_variant: null })).toEqual({
      kind: "project",
      project_id: "p1",
    });
    expect(scope({ ...base, scope_type: "my", scope_id: null, scope_variant: "created" })).toEqual({
      kind: "my",
      relation: "created",
    });
    expect(scope({ ...base, scope_type: "my", scope_id: null, scope_variant: null })).toEqual({
      kind: "my",
      relation: "any",
    });
    expect(scope({ ...base, scope_type: "project", scope_id: null, scope_variant: null })).toBeUndefined();
  });

  it("drops the dimension the scope already fixes", () => {
    const project = viewSidebarRequest(
      { query: { projectFilters: ["p2"], negatedFilters: ["project"] }, display: {}, scope_type: "project", scope_id: "p1", scope_variant: null },
      TODAY,
    );
    expect(project?.table.filters).toEqual({ include_sub_issues: true });
    const mine = viewSidebarRequest(
      { query: { relationFilters: ["created"] }, display: {}, scope_type: "my", scope_id: null, scope_variant: "assigned" },
      TODAY,
    );
    expect(mine?.table.filters).toEqual({ include_sub_issues: true });
  });
});

describe("builtinSidebarRequest", () => {
  it("filters All issues like each built-in's page and lists with the sidebar settings", () => {
    const filters = (builtin: Parameters<typeof builtinSidebarRequest>[0], working?: string[]) =>
      builtinSidebarRequest(builtin, { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, hiddenStatuses: [] }, STATUSES, working)
        ?.table.filters;
    expect(builtinSidebarRequest("all_issues", DEFAULT_SIDEBAR_ISSUE_SETTINGS, STATUSES)?.table).toEqual({
      scope: { kind: "workspace" },
      filters: { statuses: ["backlog", "todo", "in_progress", "merged"], include_sub_issues: true },
      sort: { field: "updated_at", direction: "desc" },
    });
    expect(filters("my_work")).toEqual({ relations: ["assigned", "my_agents"], include_sub_issues: true });
    expect(filters("subscribed")).toEqual({ relations: ["subscribed"], include_sub_issues: true });
    expect(filters("working", ["i2", "i1"])).toEqual({ working_issue_ids: ["i1", "i2"], include_sub_issues: true });
    expect(filters("working")).toEqual({ working_issue_ids: [], include_sub_issues: true });
  });

  it("ignores the project-only assignee setting and lists nothing when every status is hidden", () => {
    for (const assignee of ["me", "my_agents", "me_and_my_agents"] as const) {
      const settings = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, hiddenStatuses: [], assignee };
      expect(builtinSidebarRequest("subscribed", settings, STATUSES)?.table.filters).toEqual({
        relations: ["subscribed"],
        include_sub_issues: true,
      });
    }
    const none = { ...DEFAULT_SIDEBAR_ISSUE_SETTINGS, hiddenStatuses: STATUSES.map((s) => s.key) };
    expect(builtinSidebarRequest("all_issues", none, STATUSES)).toBeNull();
  });

  it("keeps Working unfiltered by sidebar hidden statuses and sub-issue preference, while preserving sort", () => {
    const defaultHidden = builtinSidebarRequest("working", DEFAULT_SIDEBAR_ISSUE_SETTINGS, STATUSES, ["i2", "i1"]);
    expect(defaultHidden?.table).toEqual({
      scope: { kind: "workspace" },
      filters: { working_issue_ids: ["i1", "i2"], include_sub_issues: true },
      sort: { field: "updated_at", direction: "desc" },
    });

    const restricted: SidebarIssueSettings = {
      sortBy: "priority",
      sortDirection: "asc",
      hiddenStatuses: STATUSES.map((s) => s.key),
      assignee: "me",
      showSubIssues: false,
    };
    expect(builtinSidebarRequest("working", restricted, STATUSES, ["i1"])?.table).toEqual({
      scope: { kind: "workspace" },
      filters: { working_issue_ids: ["i1"], include_sub_issues: true },
      sort: { field: "priority", direction: "asc" },
    });
  });
});

describe("sidebarProjects", () => {
  const project = (id: string, title: string, status: Project["status"], lead_id: string | null = null) =>
    ({
      id,
      title,
      status,
      lead_type: lead_id ? "member" : null,
      lead_id,
      created_at: `2026-10-0${id.slice(1)}T00:00:00Z`,
      updated_at: `2026-10-0${id.slice(1)}T00:00:00Z`,
    }) as Project;
  const projects = [
    project("p1", "Beta", "in_progress", "u1"),
    project("p2", "Alpha", "planned"),
    project("p3", "Gamma", "completed"),
    project("p4", "Delta", "paused"),
  ];

  it("follows the manual order, then list order for projects it does not name", () => {
    expect(sidebarProjects(projects, DEFAULT_SIDEBAR_PROJECT_SETTINGS, ["p4"], "u1").map((p) => p.id)).toEqual([
      "p4",
      "p1",
      "p2",
    ]);
  });

  it("filters by status and lead, and sorts by name", () => {
    const settings: SidebarProjectSettings = {
      ...DEFAULT_SIDEBAR_PROJECT_SETTINGS,
      ordering: "name",
      statuses: ["completed", "planned"],
    };
    expect(sidebarProjects(projects, settings, [], "u1").map((p) => p.title)).toEqual(["Alpha", "Gamma"]);
    expect(
      sidebarProjects(projects, { ...DEFAULT_SIDEBAR_PROJECT_SETTINGS, onlyMine: true }, [], "u1").map((p) => p.id),
    ).toEqual(["p1"]);
  });

  it("orders by recent activity, issues included, falling back to the project's own edit", () => {
    const settings: SidebarProjectSettings = {
      ...DEFAULT_SIDEBAR_PROJECT_SETTINGS,
      ordering: "updated",
      statuses: ["in_progress", "planned", "paused"],
    };
    const withActivity = [
      { ...projects[0]!, last_activity_at: "2026-10-01T00:00:00.000000Z" },
      { ...projects[1]!, last_activity_at: "2026-10-09T00:00:00Z" },
      projects[3]!,
    ];
    expect(sidebarProjects(withActivity, settings, [], "u1").map((p) => p.id)).toEqual(["p2", "p4", "p1"]);
  });
});

describe("noProjectRowIndex", () => {
  const shown = [{ id: "p1" }, { id: "p2" }, { id: "p3" }];
  const manual = DEFAULT_SIDEBAR_PROJECT_SETTINGS;

  it("puts No project first until it is dragged", () => {
    expect(noProjectRowIndex(shown, manual, [])).toBe(0);
    expect(noProjectRowIndex(shown, manual, ["p2", "p1"])).toBe(0);
  });

  it("follows its place in the manual order, counting only the shown projects before it", () => {
    expect(noProjectRowIndex(shown, manual, ["p1", "p2", NO_PROJECT_ORDER_ID, "p3"])).toBe(2);
    expect(noProjectRowIndex(shown, manual, ["p1", "hidden", NO_PROJECT_ORDER_ID, "p2"])).toBe(1);
    expect(noProjectRowIndex(shown, manual, ["p1", "p2", "p3", NO_PROJECT_ORDER_ID])).toBe(3);
  });

  it("stays first when the projects sort by name or date", () => {
    expect(noProjectRowIndex(shown, { ordering: "name" }, ["p1", "p2", NO_PROJECT_ORDER_ID])).toBe(0);
  });
});
