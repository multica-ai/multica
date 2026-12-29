import { describe, expect, it } from "vitest";
import { createStore } from "zustand/vanilla";
import { viewStoreSlice, type IssueViewState } from "../issues/stores/view-store";
import {
  isIssueViewModified,
  isIssueViewUndefined,
  issueViewDefinitionFromState,
  issueViewSeedDefinition,
  modifiedFilterDimensions,
} from "./definition";

function liveStateFor(view: { query: Record<string, unknown>; display: Record<string, unknown> }) {
  const store = createStore<IssueViewState>()(viewStoreSlice);
  const seed = issueViewSeedDefinition(view);
  store.setState({ ...seed.query, ...seed.display } as Partial<IssueViewState>);
  return store;
}

describe("isIssueViewModified", () => {
  const view = {
    query: { statusFilters: ["todo"] },
    display: { viewMode: "list", sortBy: "priority" },
  };

  it("reports a freshly opened view as unmodified, even with sparse definitions", () => {
    expect(isIssueViewModified(view, liveStateFor(view).getState())).toEqual({
      filters: false,
      display: false,
    });
  });

  it("separates filter edits from display edits", () => {
    const store = liveStateFor(view);
    store.setState({ priorityFilters: ["high"] });
    expect(isIssueViewModified(view, store.getState())).toEqual({ filters: true, display: false });
    store.setState({ priorityFilters: [], viewMode: "board" });
    expect(isIssueViewModified(view, store.getState())).toEqual({ filters: false, display: true });
  });

  it("round-trips the column workflow as display only and resets to a legacy view", () => {
    const id = "0194de10-65f0-707d-81fa-2135939522f0";
    const store = liveStateFor(view);
    store.setState({ columnWorkflowId: id });
    const saved = issueViewDefinitionFromState(store.getState());
    expect(saved.display.columnWorkflowId).toBe(id);
    expect(saved.query).not.toHaveProperty("columnWorkflowId");
    expect(issueViewSeedDefinition({ query: { columnWorkflowId: id }, display: {} }).display.columnWorkflowId).toBeNull();
    expect(isIssueViewModified(view, store.getState())).toEqual({ filters: false, display: true });
    const reopened = liveStateFor(JSON.parse(JSON.stringify(saved)));
    expect(reopened.getState().columnWorkflowId).toBe(id);
    expect(isIssueViewModified(saved, reopened.getState()).display).toBe(false);
    reopened.setState(issueViewSeedDefinition(view).display);
    expect(reopened.getState().columnWorkflowId).toBeNull();
    expect(isIssueViewModified(view, reopened.getState()).display).toBe(false);
  });

  it.each([null, "", "invalid", 42, {}])("ignores an invalid column workflow %j", (id) => {
    const state = liveStateFor({ ...view, display: { columnWorkflowId: id, viewMode: "list" } });
    expect(state.getState()).toMatchObject({ columnWorkflowId: null, viewMode: "list" });
  });

  it("treats 'is not' on an empty dimension as no change", () => {
    const store = liveStateFor(view);
    store.getState().setFilterNegated("label", true);
    expect(isIssueViewModified(view, store.getState()).filters).toBe(false);
    store.getState().setFilterNegated("status", true);
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
  });

  it("round-trips a negated view without reporting it modified", () => {
    const negatedView = {
      query: { statusFilters: ["done"], negatedFilters: ["status"], relationFilters: ["assigned"] },
      display: {},
    };
    const store = liveStateFor(negatedView);
    expect(store.getState().negatedFilters).toEqual(["status"]);
    expect(isIssueViewModified(negatedView, store.getState()).filters).toBe(false);
    expect(issueViewDefinitionFromState(store.getState()).query).toMatchObject({
      negatedFilters: ["status"],
      relationFilters: ["assigned"],
    });
  });
});

describe("isIssueViewUndefined", () => {
  const created = { ...issueViewSeedDefinition({ query: {}, display: {} }), scope_variant: null };

  it("holds for a view as it is created: no conditions, default display", () => {
    expect(isIssueViewUndefined(created)).toBe(true);
    expect(isIssueViewUndefined({ query: {}, display: {}, scope_variant: "any" })).toBe(true);
  });

  it("ignores 'is not' on a dimension with no values", () => {
    expect(isIssueViewUndefined({ ...created, query: { negatedFilters: ["label"] } })).toBe(true);
  });

  it("stops holding once the view saves a condition, a display or a narrower scope", () => {
    expect(isIssueViewUndefined({ ...created, query: { labelFilters: ["bug"] } })).toBe(false);
    expect(isIssueViewUndefined({ ...created, query: { agentRunningFilter: true } })).toBe(false);
    expect(isIssueViewUndefined({ ...created, display: { viewMode: "list" } })).toBe(false);
    expect(isIssueViewUndefined({ ...created, scope_variant: "agents" })).toBe(false);
    expect(isIssueViewUndefined({ ...created, scope_variant: "assigned" })).toBe(false);
  });
});

describe("modifiedFilterDimensions", () => {
  const view = {
    query: { statusFilters: ["done"], negatedFilters: ["status"], priorityFilters: ["high"] },
    display: {},
  };

  it("names the dimensions whose values or relation changed", () => {
    const store = liveStateFor(view);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual([]);
    store.getState().toggleRelationFilter("created");
    store.getState().setFilterNegated("status", false);
    store.getState().setPropertyFilterValues("prop-1", ["x"]);
    expect([...modifiedFilterDimensions(view, store.getState())].sort()).toEqual(
      ["property:prop-1", "relation", "status"],
    );
  });
});

describe("agent running in a saved view", () => {
  it("round-trips Idle and tracks switching to Running as one changed dimension", () => {
    const idle = { query: { agentIdleFilter: true }, display: {} };
    const store = liveStateFor(idle);
    expect(issueViewDefinitionFromState(store.getState()).query).toMatchObject({ agentIdleFilter: true, agentRunningFilter: false });
    expect(isIssueViewModified(idle, store.getState()).filters).toBe(false);
    store.getState().toggleAgentRunningFilter();
    expect(store.getState().agentIdleFilter).toBe(false);
    expect([...modifiedFilterDimensions(idle, store.getState())]).toEqual(["agentRunning"]);
  });

  const view = { query: { agentRunningFilter: true }, display: {} };

  it("saves the filter and opens with it on, unmodified", () => {
    const store = liveStateFor(view);
    expect(store.getState().agentRunningFilter).toBe(true);
    expect(issueViewDefinitionFromState(store.getState()).query).toMatchObject({
      agentRunningFilter: true,
    });
    expect(isIssueViewModified(view, store.getState()).filters).toBe(false);
  });

  it("reports turning it off as a modified filter", () => {
    const store = liveStateFor(view);
    store.getState().toggleAgentRunningFilter();
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual(["agentRunning"]);
  });

  it("treats a view saved before the filter existed as off", () => {
    const legacy = { query: { statusFilters: ["todo"] }, display: {} };
    const store = liveStateFor(legacy);
    expect(store.getState().agentRunningFilter).toBe(false);
    expect(isIssueViewModified(legacy, store.getState()).filters).toBe(false);
  });
});

describe("unread in a saved view", () => {
  const view = { query: { unreadFilter: true }, display: {} };

  it("saves the filter and opens with it on, unmodified", () => {
    const store = liveStateFor(view);
    expect(store.getState().unreadFilter).toBe(true);
    expect(issueViewDefinitionFromState(store.getState()).query).toMatchObject({
      unreadFilter: true,
    });
    expect(isIssueViewModified(view, store.getState()).filters).toBe(false);
  });

  it("reports turning it off as a modified filter", () => {
    const store = liveStateFor(view);
    store.getState().toggleUnreadFilter();
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual(["unread"]);
  });

  it("treats a view saved before the filter existed as off", () => {
    const legacy = { query: { statusFilters: ["todo"] }, display: {} };
    const store = liveStateFor(legacy);
    expect(store.getState().unreadFilter).toBe(false);
    expect(isIssueViewModified(legacy, store.getState()).filters).toBe(false);
  });
});

describe("a created or updated date in a saved view", () => {
  const view = { query: { dateFilter: { field: "created_at", preset: "today" } }, display: {} };

  it("saves the preset, not the day, and opens with it unmodified", () => {
    const store = liveStateFor(view);
    expect(store.getState().dateFilter).toEqual({ field: "created_at", preset: "today" });
    expect(issueViewDefinitionFromState(store.getState()).query).toMatchObject({
      dateFilter: { field: "created_at", preset: "today" },
    });
    expect(isIssueViewModified(view, store.getState()).filters).toBe(false);
  });

  it("counts as a condition, so a date-only view is defined", () => {
    expect(isIssueViewUndefined({ ...view, scope_variant: null })).toBe(false);
  });

  it("reports changing the date as a modified date filter", () => {
    const store = liveStateFor(view);
    store.getState().setDateFilter({ field: "created_at", preset: "last_7_days" });
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual(["date"]);
  });

  it("drops a date it cannot represent", () => {
    const broken = { query: { dateFilter: { field: "created_at", preset: "someday" } }, display: {} };
    expect(liveStateFor(broken).getState().dateFilter).toBeNull();
  });
});

describe("assignee type in a saved view (scope_variant)", () => {
  it("reports unmodified when assigneeTypeFilter matches scope_variant and modified when it diverges", () => {
    const view = { query: {}, display: {}, scope_variant: "agents" };
    const store = liveStateFor(view);
    store.getState().setAssigneeTypeFilter("agents");

    expect(isIssueViewModified(view, store.getState()).filters).toBe(false);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual([]);

    store.getState().setAssigneeTypeFilter("members");
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual(["assigneeType"]);

    store.getState().setAssigneeTypeFilter("all");
    expect(isIssueViewModified(view, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(view, store.getState())]).toEqual(["assigneeType"]);
  });

  it("reports setting assigneeTypeFilter on a variant-free view as modified, and ignores my-view variants", () => {
    const workspaceView = { query: {}, display: {}, scope_variant: null };
    const store = liveStateFor(workspaceView);
    expect(isIssueViewModified(workspaceView, store.getState()).filters).toBe(false);

    store.getState().setAssigneeTypeFilter("agents");
    expect(isIssueViewModified(workspaceView, store.getState()).filters).toBe(true);
    expect([...modifiedFilterDimensions(workspaceView, store.getState())]).toEqual(["assigneeType"]);

    // My-issues views carry a relation variant ("assigned"), never an assignee type.
    const myView = { query: {}, display: {}, scope_variant: "assigned" };
    const myStore = liveStateFor(myView);
    expect(isIssueViewModified(myView, myStore.getState()).filters).toBe(false);
  });
});

describe("listGrouping in a saved view", () => {
  it("round-trips ungrouped list views and detects display edits cleanly", () => {
    const view = {
      query: {},
      display: { viewMode: "list", listGrouping: "none", sortBy: "updated_at", sortDirection: "desc" },
    };
    const store = liveStateFor(view);
    expect(store.getState().listGrouping).toBe("none");
    expect(issueViewDefinitionFromState(store.getState()).display).toMatchObject({
      viewMode: "list",
      listGrouping: "none",
    });
    expect(isIssueViewModified(view, store.getState())).toEqual({ filters: false, display: false });
    expect(isIssueViewUndefined({ ...view, scope_variant: null })).toBe(false);

    store.getState().setListGrouping("status");
    expect(isIssueViewModified(view, store.getState())).toEqual({ filters: false, display: true });
  });

  it("treats legacy saved views without listGrouping as status-grouped and unmodified", () => {
    const legacy = { query: { statusFilters: ["todo"] }, display: { viewMode: "list" } };
    const store = liveStateFor(legacy);
    expect(store.getState().listGrouping).toBe("status");
    expect(isIssueViewModified(legacy, store.getState())).toEqual({ filters: false, display: false });
  });
});
