// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore, type StoreApi } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { EMPTY_ISSUE_WORKFLOW } from "@multica/core/api/schemas";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import {
  BUILT_IN_STATUS_CATEGORY,
  BUILT_IN_STATUS_ORDER,
} from "@multica/core/issues/config";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider, useViewStore } from "@multica/core/issues/stores/view-store-context";
import { createFilterCondition, createFilterGroup } from "@multica/core/issues/stores/filter-tree";
import { baselineFromQuery, type IssueViewBaseline } from "@multica/core/issue-views/baseline";
import type { IssueProperty, IssueStatus, IssueStatusEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ColumnStatusesProvider } from "../surface/column-statuses-context";
import { IssueDisplayControls, IssueFilterMenu } from "./issues-header";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

function renderAdvancedFilterMenu(setup?: (store: StoreApi<IssueViewState>) => void, withProperty = false, propertyType = "number") {
  setApiInstance({
    listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    listProperties: async () => ({ properties: withProperty ? [{
      id: "estimate", workspace_id: "ws-1", name: "Estimate", type: propertyType,
      config: {}, position: 1, archived: false, created_at: "", updated_at: "",
    }] : [] }),
    listMembers: async () => [],
    listAgents: async () => [
      { id: "agent-lambda", name: "Lambda", archived_at: null, owner_id: "u-1" },
      { id: "agent-eve", name: "Eve", archived_at: null, owner_id: "u-1" },
    ],
    listSquads: async () => [],
    listProjects: async () => ({ projects: [
      { id: "project-launch", title: "Launch Plan" },
      { id: "project-maintenance", title: "Maintenance" },
    ], total: 2 }),
    listLabels: async () => ({ labels: [
      { id: "label-bug", name: "Bug", color: "#f00" },
      { id: "label-feature", name: "Feature", color: "#00f" },
    ], total: 2 }),
  } as unknown as ApiClient);
  registerAuthStore(
    createAuthStore({
      api: {} as ApiClient,
      storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    }),
  );
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  const store = createStore<IssueViewState>()(viewStoreSlice);
  setup?.(store);
  renderWithI18n(
    <QueryClientProvider client={qc}>
      <ViewStoreProvider store={store}>
        <IssueFilterMenu trigger={<button type="button">Filter</button>} />
      </ViewStoreProvider>
    </QueryClientProvider>,
  );
  return store;
}

describe("IssueFilterMenu search", () => {
  it.each([
    { field: "Assignee", query: "Lam", match: "Lambda", other: "Eve", key: "assigneeFilters", value: { type: "agent", id: "agent-lambda" } },
    { field: "Creator", query: "Lam", match: "Lambda", other: "Eve", key: "creatorFilters", value: { type: "agent", id: "agent-lambda" } },
    { field: "Project", query: "Launch Pl", match: "Launch Plan", other: "Maintenance", key: "projectFilters", value: "project-launch" },
    { field: "Label", query: "Bu", match: "Bug", other: "Feature", key: "labelFilters", value: "label-bug" },
  ] as const)("keeps typed search and editing keys in the $field submenu", async ({ field, query, match, other, key, value }) => {
    const user = userEvent.setup();
    const store = renderAdvancedFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    const trigger = await screen.findByRole("menuitem", { name: field });
    fireEvent.click(trigger);
    const search = await screen.findByPlaceholderText("Filter...");
    await screen.findByRole("menuitemcheckbox", { name: other });

    await user.type(search, query);
    expect(search).toHaveValue(query);
    expect(search).toHaveFocus();
    expect(screen.queryByRole("menuitemcheckbox", { name: other })).not.toBeInTheDocument();

    // Left/right edit the query instead of closing the submenu.
    await user.keyboard("{ArrowLeft}{ArrowRight}{Backspace}");
    expect(search).toHaveValue(query.slice(0, -1));
    expect(search).toHaveFocus();
    expect(store.getState()[key]).toEqual([]);

    await user.keyboard("{ArrowDown}");
    expect(screen.getByRole("menuitemradio", { name: "is not" })).toHaveFocus();
    await user.keyboard("{ArrowDown}");
    const option = screen.getByRole("menuitemcheckbox", { name: match });
    expect(option).toHaveFocus();
    await user.keyboard("{Enter}");
    expect(store.getState()[key]).toEqual([value]);

    await user.click(search);
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByPlaceholderText("Filter...")).not.toBeInTheDocument());
    expect(trigger).toHaveFocus();
  });

  it("offers values as conditions and toggles them", async () => {
    const store = renderAdvancedFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    const search = await screen.findByRole("textbox", { name: "Filter by field or value..." });
    await userEvent.type(search, "lamb");

    const row = await screen.findByRole("menuitemcheckbox", { name: /Assignee\s*is\s*Lambda/ });
    fireEvent.click(row);
    expect(store.getState().assigneeFilters).toEqual([{ type: "agent", id: "agent-lambda" }]);
    // Creator offers the same agent as its own condition.
    expect(screen.getByRole("menuitemcheckbox", { name: /Creator\s*is\s*Lambda/ })).toBeInTheDocument();
  });

  it("matches fields by name and buckets by label", async () => {
    const store = renderAdvancedFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    const search = await screen.findByRole("textbox", { name: "Filter by field or value..." });
    await userEvent.type(search, "overdue");
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Due date\s*is\s*Overdue/ }));
    expect(store.getState().dueDateFilters).toEqual(["overdue"]);

    await userEvent.clear(search);
    await userEvent.type(search, "due");
    expect(await screen.findByRole("menuitem", { name: /Due date/ })).toBeInTheDocument();
  });
});

describe("IssueFilterMenu advanced mode", () => {
  it("turns property filters into conditions and offers properties as fields", async () => {
    const store = renderAdvancedFilterMenu((s) => {
      s.getState().setPropertyFilterValues("estimate", ["3"]);
      s.getState().togglePriorityFilter("urgent");
    }, true);
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    expect(await screen.findByRole("menuitem", { name: /Estimate/ })).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("menuitem", { name: /Switch to advanced filter/ }));
    await screen.findByTestId("advanced-filter-panel");

    expect(store.getState().propertyFilters).toEqual({});
    expect(store.getState().advancedFilter?.children).toMatchObject([
      { field: "priority", values: ["urgent"] },
      { field: "property:estimate", values: ["3"] },
    ]);
    const rows = screen.getAllByTestId("advanced-filter-row");
    expect(rows).toHaveLength(2);
    expect(rows[1]).toHaveTextContent("Estimate");
    expect(screen.queryByRole("button", { name: "Add property filter" })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: /^Add condition$/ }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Estimate/ }));
    expect(store.getState().advancedFilter?.children[2]).toMatchObject({
      field: "property:estimate",
      values: [],
    });

    fireEvent.click(screen.getByRole("button", { name: "Clear all" }));
    expect(store.getState().advancedFilter?.children).toEqual([]);
    expect(screen.getByRole("button", { name: "Clear all" })).toBeDisabled();
  });

  it.each([
    ["standard", { key: "Enter", isComposing: true, keyCode: 13 }],
    ["Safari", { key: "Enter", isComposing: false, keyCode: 229 }],
  ])("keeps the advanced text condition unchanged on %s IME confirmation", async (_label, event) => {
    const store = renderAdvancedFilterMenu((s) => s.getState().setAdvancedFilter(
      createFilterGroup("all", [createFilterCondition("property:estimate", ["original"])]),
    ), true, "text");
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    const input = await screen.findByRole("textbox", { name: "Values" });
    fireEvent.compositionStart(input);
    fireEvent.change(input, { target: { value: "zhong" } });
    fireEvent.keyDown(input, event);
    expect(store.getState().advancedFilter?.children).toMatchObject([{ values: ["original"] }]);
    expect(input).toHaveValue("zhong");
    expect(screen.getByTestId("advanced-filter-panel")).toBeInTheDocument();

    fireEvent.compositionEnd(input, { data: "中" });
    fireEvent.change(input, { target: { value: "中" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(store.getState().advancedFilter?.children).toMatchObject([{ values: ["中"] }]);
    fireEvent.change(input, { target: { value: "blurred" } });
    fireEvent.blur(input);
    expect(store.getState().advancedFilter?.children).toMatchObject([{ values: ["blurred"] }]);
  });

  it("edits a number property with a typed value and its own operators", async () => {
    const store = renderAdvancedFilterMenu(
      (s) =>
        s.getState().setAdvancedFilter(
          createFilterGroup("all", [createFilterCondition("property:estimate", [])]),
        ),
      true,
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    const input = await screen.findByRole("spinbutton", { name: "Values" });
    fireEvent.change(input, { target: { value: "3" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(store.getState().advancedFilter?.children).toMatchObject([
      { field: "property:estimate", negated: false, values: ["3"] },
    ]);

    await userEvent.click(screen.getByRole("combobox", { name: "Match" }));
    await userEvent.click(await screen.findByRole("option", { name: ">" }));
    expect(store.getState().advancedFilter?.children).toMatchObject([
      { values: [{ op: "gt", value: "3" }] },
    ]);

    await userEvent.click(screen.getByRole("combobox", { name: "Match" }));
    await userEvent.click(await screen.findByRole("option", { name: "is empty" }));
    expect(store.getState().advancedFilter?.children).toMatchObject([{ values: ["__none__"] }]);
    expect(screen.queryByRole("spinbutton", { name: "Values" })).not.toBeInTheDocument();
    // A plain "is empty" property condition is still a simple filter.
    expect(screen.getByRole("button", { name: "Switch to simple filter" })).toBeEnabled();
  });

  it("lists actor values under their headings", async () => {
    const store = renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(createFilterGroup("all", [createFilterCondition("assignee", [])])),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    fireEvent.click(screen.getByRole("button", { name: "Values" }));
    expect(await screen.findByText("Agents")).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: /Lambda/ }));
    expect(store.getState().advancedFilter?.children).toMatchObject([{ values: ["agent:agent-lambda"] }]);
  });

  it("names set operators for labels", async () => {
    renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(createFilterGroup("all", [createFilterCondition("label", ["label-bug"])])),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    expect(screen.getByRole("combobox", { name: "Match" })).toHaveTextContent("includes any of");
  });

  it("adds an empty group and opens its add menu", async () => {
    const store = renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(createFilterGroup("all", [createFilterCondition("status", ["todo"])])),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    fireEvent.click(screen.getByRole("button", { name: "Add condition group" }));

    expect(store.getState().advancedFilter?.children[1]).toMatchObject({ type: "group", match: "any", children: [] });
    expect(screen.getByTestId("advanced-filter-group")).toHaveTextContent(/joined with “or”/);
    expect(await screen.findByText("Add to group")).toBeInTheDocument();
    fireEvent.click(await screen.findByRole("menuitem", { name: /Priority/ }));
    expect(store.getState().advancedFilter?.children[1]).toMatchObject({
      type: "group",
      children: [{ field: "priority", values: [] }],
    });
  });

  it("turns a row into a group", async () => {
    const store = renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(
        createFilterGroup("all", [
          createFilterCondition("label", ["label-bug"]),
          createFilterCondition("priority", ["urgent"]),
        ]),
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");

    const rows = screen.getAllByTestId("advanced-filter-row");
    fireEvent.click(within(rows[1]!).getByRole("button", { name: "Condition actions" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Turn into group" }));
    expect(store.getState().advancedFilter?.children[1]).toMatchObject({
      type: "group",
      match: "any",
      children: [{ field: "priority", values: ["urgent"] }],
    });
    expect(await screen.findByTestId("advanced-filter-group")).toBeInTheDocument();
  });

  it("switches to advanced with the current filters and opens the panel", async () => {
    const store = renderAdvancedFilterMenu((s) => {
      s.getState().togglePriorityFilter("urgent");
      s.getState().toggleLabelFilter("label-bug");
    });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Switch to advanced filter/ }));

    expect(store.getState().priorityFilters).toEqual([]);
    expect(store.getState().advancedFilter?.children).toHaveLength(2);
    const panel = await screen.findByTestId("advanced-filter-panel");
    expect(panel).toHaveTextContent("Advanced filter");
    expect(screen.getAllByTestId("advanced-filter-row")).toHaveLength(2);
    // Two plain "and" rows are still simple filters.
    expect(screen.getByRole("button", { name: "Switch to simple filter" })).toBeEnabled();
  });

  it("disables switching back when the tree has a group", async () => {
    renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(
        createFilterGroup("all", [
          createFilterCondition("project", ["p1"]),
          createFilterGroup("any", [
            createFilterCondition("priority", ["urgent"]),
            createFilterCondition("label", ["label-bug"]),
          ]),
        ]),
      ),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    expect(screen.getByTestId("advanced-filter-group")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Switch to simple filter" })).toBeDisabled();
    expect(screen.queryByText(/Simple filters can't show groups/)).not.toBeInTheDocument();
  });

  it("goes back to the simple menu with the same filters", async () => {
    const store = renderAdvancedFilterMenu((s) =>
      s.getState().setAdvancedFilter(createFilterGroup("all", [createFilterCondition("status", ["todo"], true)])),
    );
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByTestId("advanced-filter-panel");
    fireEvent.click(screen.getByRole("button", { name: "Switch to simple filter" }));
    await waitFor(() => expect(store.getState().advancedFilter).toBeNull());
    expect(store.getState().statusFilters).toEqual(["todo"]);
    expect(store.getState().negatedFilters).toEqual(["status"]);
  });
});

// The Display menu's Columns section: the only place to bring back a hidden
// status column, now that boards no longer render a hidden-columns panel
// (MUL-8160).
describe("Display columns", () => {
  const workflows = [
    { ...EMPTY_ISSUE_WORKFLOW, id: "0194de10-65f0-707d-81fa-2135939522f1", is_default: true },
    { ...EMPTY_ISSUE_WORKFLOW, id: "0194de10-65f0-707d-81fa-2135939522f0", name: "Delivery" },
  ];

  function renderDisplay(
    columns: IssueStatus[] | null,
    setup: (store: StoreApi<IssueViewState>) => void = () => {},
  ) {
    setApiInstance(
      new Proxy({}, { get: () => async () => ({}) }) as unknown as ApiClient,
    );
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    setup(store);
    const controls = <IssueDisplayControls scopedIssues={[]} hideViewToggle />;
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          {columns ? (
            <ColumnStatusesProvider statuses={columns} workflows={workflows}>{controls}</ColumnStatusesProvider>
          ) : (
            controls
          )}
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Display" }));
    return store;
  }

  it("selects and clears a workflow without losing hidden columns", async () => {
    const store = renderDisplay(["todo", "done", "cancelled"], (s) => s.getState().hideStatus("done"));
    const trigger = await screen.findByRole("combobox", { name: "Column workflow" });
    expect(trigger).toHaveTextContent("Automatic");
    await userEvent.click(trigger);
    await userEvent.click(await screen.findByRole("option", { name: "Delivery" }));
    expect(store.getState().columnWorkflowId).toBe(workflows[1]!.id);
    expect(trigger).toHaveTextContent("Delivery");
    expect(store.getState().hiddenStatuses).toEqual(["cancelled", "done"]);
    await userEvent.click(trigger);
    await userEvent.click(await screen.findByRole("option", { name: "Automatic" }));
    expect(store.getState().columnWorkflowId).toBeNull();
    expect(trigger).toHaveTextContent("Automatic");
    expect(store.getState().hiddenStatuses).toEqual(["cancelled", "done"]);
  });

  it("can clear an unavailable workflow without silently resetting it", async () => {
    const missing = "0194de10-65f0-707d-81fa-2135939522ff";
    const store = renderDisplay(["todo"], (s) => s.getState().setColumnWorkflowId(missing));
    const trigger = await screen.findByRole("combobox", { name: "Column workflow" });
    expect(trigger).toHaveTextContent("Using automatic");
    await userEvent.click(trigger);
    expect(store.getState().columnWorkflowId).toBe(missing);
    await userEvent.click(await screen.findByRole("option", { name: "Automatic" }));
    expect(store.getState().columnWorkflowId).toBeNull();
  });

  it("lists the surface's columns in order and reflects hidden ones", async () => {
    renderDisplay(["todo", "in_progress", "done", "cancelled"], (store) =>
      store.getState().setViewMode("board"),
    );

    await screen.findByText("Columns");
    const chips = ["Todo", "In Progress", "Done", "Cancelled"].map((name) =>
      screen.getByRole("button", { name }),
    );
    expect(chips.map((chip) => chip.getAttribute("aria-pressed"))).toEqual([
      "true",
      "true",
      "true",
      "false",
    ]);
    expect(screen.queryByRole("button", { name: "Backlog" })).toBeNull();
  });

  it("hides and restores a column from its chip", async () => {
    const store = renderDisplay(["todo", "done", "cancelled"], (s) => s.getState().setViewMode("list"));

    fireEvent.click(await screen.findByRole("button", { name: "Done" }));
    expect(store.getState().hiddenStatuses).toContain("done");

    fireEvent.click(screen.getByRole("button", { name: "Cancelled" }));
    expect(store.getState().hiddenStatuses).not.toContain("cancelled");
  });

  it("locks the chips while a status filter picks the columns", async () => {
    const store = renderDisplay(["todo", "done", "cancelled"], (s) => {
      s.getState().setViewMode("board");
      s.getState().toggleStatusFilter("todo");
    });

    const todo = await screen.findByRole("button", { name: "Todo" });
    expect(todo).toBeDisabled();
    fireEvent.click(todo);
    expect(store.getState().hiddenStatuses).not.toContain("todo");
    expect(screen.getByText("Clear the status filter to show or hide columns.")).toBeInTheDocument();
  });

  it("is absent where columns are not statuses", async () => {
    renderDisplay(["todo", "done"], (store) => {
      store.getState().setViewMode("board");
      store.getState().setGrouping("assignee");
    });

    await screen.findByText("Ordering");
    expect(screen.queryByText("Columns")).toBeNull();
  });

  it("is absent outside an issue surface", async () => {
    renderDisplay(null, (store) => store.getState().setViewMode("list"));

    await screen.findByText("Ordering");
    expect(screen.queryByText("Columns")).toBeNull();
  });
});

describe("Display layout", () => {
  function renderDisplayLayout(
    props: { allowGantt?: boolean; iconOnly?: boolean } = {},
    setup: (store: StoreApi<IssueViewState>) => void = () => {},
  ) {
    setApiInstance(
      new Proxy({}, { get: () => async () => ({}) }) as unknown as ApiClient,
    );
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    setup(store);
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <IssueDisplayControls scopedIssues={[]} {...props} />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Display" }));
    return store;
  }

  it("switches the layout from inside the panel", async () => {
    const store = renderDisplayLayout({}, (s) => s.getState().setViewMode("board"));

    const layouts = await screen.findByRole("group", { name: "View" });
    expect(
      within(layouts).getAllByRole("button").map((button) => button.textContent),
    ).toEqual(["Board", "List", "Table", "Swimlane"]);
    expect(within(layouts).getByRole("button", { name: "Board" })).toHaveAttribute(
      "aria-pressed",
      "true",
    );
    expect(screen.getByText("Board options")).toBeInTheDocument();

    fireEvent.click(within(layouts).getByRole("button", { name: "Table" }));

    expect(store.getState().viewMode).toBe("table");
    expect(await screen.findByText("Table options")).toBeInTheDocument();
  });

  it("keeps the default button icon size in full view headers", () => {
    renderDisplayLayout({ iconOnly: true });

    const display = screen.getByRole("button", { name: "Display" });
    expect(display).toHaveAttribute("data-size", "icon-sm");
    expect(display.querySelector("svg")).not.toHaveClass("size-4");
  });

  it("offers Gantt only where the surface renders it", async () => {
    renderDisplayLayout({ allowGantt: true });

    const layouts = await screen.findByRole("group", { name: "View" });
    expect(within(layouts).getByRole("button", { name: "Gantt" })).toBeInTheDocument();
  });

  it("keeps the table's grouping and columns in the panel", async () => {
    renderDisplayLayout({}, (s) => s.getState().setViewMode("table"));

    await screen.findByText("Table options");
    expect(screen.getAllByRole("combobox", { name: "Grouping" })).toHaveLength(1);
    expect(screen.getByRole("button", { name: /shown$/ })).toBeInTheDocument();
    expect(screen.getByText("Hierarchy")).toBeInTheDocument();
  });
});

describe("IssueFilterMenu opened by its host", () => {
  function Host() {
    const [open, setOpen] = useState(false);
    return (
      <>
        <button type="button" onClick={() => setOpen(true)}>
          Open from host
        </button>
        <span data-testid="host-open">{String(open)}</span>
        <IssueFilterMenu trigger={<button type="button">Filter</button>} open={open} onOpenChange={setOpen} />
      </>
    );
  }

  function renderHost() {
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <Host />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  it("opens without a click and keeps rows in place while a filter lands", async () => {
    const store = renderHost();
    fireEvent.click(screen.getByRole("button", { name: "Open from host" }));
    expect(await screen.findByRole("textbox", { name: "Filter by field or value..." })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: /^Agent status/ }));
    fireEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Running" }));
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(true));
    expect(screen.queryByText("Active")).toBeNull();
  });

  it("reports closing back to the host", async () => {
    renderHost();
    fireEvent.click(screen.getByRole("button", { name: "Open from host" }));
    const search = await screen.findByRole("textbox", { name: "Filter by field or value..." });

    fireEvent.keyDown(search, { key: "Escape" });
    await waitFor(() => expect(screen.getByTestId("host-open")).toHaveTextContent("false"));
  });

  it("opens the advanced panel in advanced mode, and closes it on leaving that mode", async () => {
    const store = renderHost();
    act(() => store.getState().enterAdvancedFilter());
    fireEvent.click(screen.getByRole("button", { name: "Open from host" }));
    expect(await screen.findByTestId("advanced-filter-panel")).toBeInTheDocument();

    act(() => store.getState().exitAdvancedFilter());
    await waitFor(() => expect(screen.getByTestId("host-open")).toHaveTextContent("false"));
    expect(screen.queryByTestId("advanced-filter-panel")).toBeNull();
    expect(screen.queryByRole("textbox", { name: "Filter by field or value..." })).toBeNull();
  });
});

// ---------------------------------------------------------------------------
// Agent status & read state
// ---------------------------------------------------------------------------

describe("IssueFilterMenu agent status and read state", () => {
  function renderFilterMenu(
    initial: Partial<IssueViewState> = {},
    viewBaseline?: IssueViewBaseline,
  ) {
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.setState(initial);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <IssueFilterMenu
            trigger={<button type="button">Filter</button>}
            viewBaseline={viewBaseline}
          />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  const agentStatusRow = () => screen.getByRole("menuitem", { name: /^Agent status/ });
  const readStateRow = () => screen.getByRole("menuitem", { name: /^Read state/ });

  async function openAgentStatus() {
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Agent status/ }));
    return screen.findByRole("menuitemcheckbox", { name: "Running" });
  }

  async function openReadState() {
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Read state/ }));
    return screen.findByRole("menuitemcheckbox", { name: "Unread" });
  }

  it("switches between Idle and Running and clears the selection", async () => {
    const store = renderFilterMenu();
    const running = await openAgentStatus();
    const idle = screen.getByRole("menuitemcheckbox", { name: "Idle" });
    fireEvent.click(idle);
    await waitFor(() => expect(store.getState()).toMatchObject({ agentIdleFilter: true, agentRunningFilter: false }));
    expect(agentStatusRow().textContent).toBe("Agent statusisIdle");
    fireEvent.click(running);
    await waitFor(() => expect(store.getState()).toMatchObject({ agentIdleFilter: false, agentRunningFilter: true }));
    fireEvent.click(idle);
    fireEvent.click(idle);
    await waitFor(() => expect(store.getState()).toMatchObject({ agentIdleFilter: false, agentRunningFilter: false }));
  });

  it("keeps both choices fixed when the saved view requires Idle", async () => {
    const baseline = baselineFromQuery({ agentIdleFilter: true });
    renderFilterMenu({ agentIdleFilter: true }, baseline);
    const running = await openAgentStatus();
    expect(running).toHaveAttribute("aria-disabled", "true");
    expect(screen.getByRole("menuitemcheckbox", { name: "Idle" })).toHaveAttribute("aria-checked", "true");
    expect(screen.getByRole("menuitemcheckbox", { name: "Idle" })).toHaveAttribute("aria-disabled", "true");
  });

  it("is a field like the others, right below Status", async () => {
    renderFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Status/ });

    const rows = screen.getAllByRole("menuitem").map((el) => el.textContent?.trim());
    expect(rows.slice(0, 4)).toEqual(["Status", "Agent status", "Read state", "Priority"]);
  });

  it("filters on Running from its submenu and reads as a sentence", async () => {
    const store = renderFilterMenu();
    const running = await openAgentStatus();

    fireEvent.click(running);
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(true));
    expect(running).toHaveAttribute("aria-checked", "true");
    expect(agentStatusRow().textContent).toBe("Agent statusisRunning");

    fireEvent.click(running);
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(false));
  });

  it("is listed under Active when on, and Reset turns it off", async () => {
    const store = renderFilterMenu({ agentRunningFilter: true });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByText("Active");

    expect(screen.getAllByRole("menuitem")[0]?.textContent).toBe("Agent statusisRunning");
    fireEvent.click(screen.getByRole("menuitem", { name: "Reset all filters" }));
    await waitFor(() => expect(store.getState().agentRunningFilter).toBe(false));
  });

  it("is found by searching for its value", async () => {
    renderFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Status/ });

    fireEvent.change(screen.getByRole("textbox", { name: /Filter by field or value/ }), {
      target: { value: "running" },
    });

    await waitFor(() => expect(agentStatusRow()).toBeInTheDocument());
    expect(screen.queryByRole("menuitem", { name: /^Status/ })).toBeNull();
  });

  it("is fixed inside a saved view that filters on it", async () => {
    const baseline = baselineFromQuery({ agentRunningFilter: true });
    const store = renderFilterMenu({ agentRunningFilter: true }, baseline);
    const running = await openAgentStatus();

    expect(running).toHaveAttribute("aria-checked", "true");
    expect(running).toHaveAttribute("aria-disabled", "true");
    expect(store.getState().agentRunningFilter).toBe(true);
  });

  it("filters on Unread from its submenu and reads as a sentence", async () => {
    const store = renderFilterMenu();
    const unread = await openReadState();

    fireEvent.click(unread);
    await waitFor(() => expect(store.getState().unreadFilter).toBe(true));
    expect(unread).toHaveAttribute("aria-checked", "true");
    expect(readStateRow().textContent).toBe("Read stateisUnread");

    fireEvent.click(unread);
    await waitFor(() => expect(store.getState().unreadFilter).toBe(false));
  });

  it("lists Unread under Active when on, and Reset turns it off", async () => {
    const store = renderFilterMenu({ unreadFilter: true });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByText("Active");

    expect(screen.getAllByRole("menuitem")[0]?.textContent).toBe("Read stateisUnread");
    fireEvent.click(screen.getByRole("menuitem", { name: "Reset all filters" }));
    await waitFor(() => expect(store.getState().unreadFilter).toBe(false));
  });

  it("keeps Unread fixed inside a saved view that filters on it", async () => {
    const baseline = baselineFromQuery({ unreadFilter: true });
    const store = renderFilterMenu({ unreadFilter: true }, baseline);
    const unread = await openReadState();

    expect(unread).toHaveAttribute("aria-checked", "true");
    expect(unread).toHaveAttribute("aria-disabled", "true");
    expect(store.getState().unreadFilter).toBe(true);
  });
});

// ---------------------------------------------------------------------------
// Assignee type
// ---------------------------------------------------------------------------

describe("IssueFilterMenu assignee type", () => {
  function renderAssigneeTypeMenu(
    initial: Partial<IssueViewState> = {},
    options: { showAssigneeType?: boolean; viewBaseline?: IssueViewBaseline } = {},
  ) {
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.setState(initial);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <IssueFilterMenu
            trigger={<button type="button">Filter</button>}
            showAssigneeType={options.showAssigneeType ?? true}
            viewBaseline={options.viewBaseline}
          />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  const assigneeTypeRow = () => screen.getByRole("menuitem", { name: /^Assignee type/ });

  async function openAssigneeType() {
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^Assignee type/ }));
    return screen.findByRole("menuitemradio", { name: "Assigned to agents" });
  }

  it("switches assignee type in place without dropping existing filters or layout", async () => {
    const store = renderAssigneeTypeMenu({ priorityFilters: ["high"], viewMode: "list" });
    const agents = await openAssigneeType();

    fireEvent.click(agents);
    await waitFor(() => expect(store.getState().assigneeTypeFilter).toBe("agents"));
    expect(store.getState().priorityFilters).toEqual(["high"]);
    expect(store.getState().viewMode).toBe("list");
    expect(assigneeTypeRow().textContent).toBe("Assignee typeisAssigned to agents");

    fireEvent.click(screen.getByRole("menuitemradio", { name: "Assigned to members" }));
    await waitFor(() => expect(store.getState().assigneeTypeFilter).toBe("members"));
    expect(store.getState().priorityFilters).toEqual(["high"]);
    expect(store.getState().viewMode).toBe("list");
  });

  it("is listed under Active when narrowed, and Reset all filters clears it", async () => {
    const store = renderAssigneeTypeMenu({ assigneeTypeFilter: "agents" });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByText("Active");

    expect(screen.getAllByRole("menuitem")[0]?.textContent).toBe("Assignee typeisAssigned to agents");
    fireEvent.click(screen.getByRole("menuitem", { name: "Reset all filters" }));
    await waitFor(() => expect(store.getState().assigneeTypeFilter).toBe("all"));
  });

  it("is found by searching for its value", async () => {
    renderAssigneeTypeMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Assignee type/ });

    fireEvent.change(screen.getByRole("textbox", { name: /Filter by field or value/ }), {
      target: { value: "agents" },
    });

    await waitFor(() => expect(assigneeTypeRow()).toBeInTheDocument());
    expect(screen.queryByRole("menuitem", { name: /^Status/ })).toBeNull();
  });

  it("stays hidden when showAssigneeType is false", async () => {
    renderAssigneeTypeMenu({ assigneeTypeFilter: "agents" }, { showAssigneeType: false });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Status/ });

    expect(screen.queryByRole("menuitem", { name: /^Assignee type/ })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Reset all filters" })).toBeNull();
  });

  it("respects a baseline-fixed assignee type", async () => {
    const baseline = baselineFromQuery({}, "agents");
    const store = renderAssigneeTypeMenu({ assigneeTypeFilter: "agents" }, { viewBaseline: baseline });
    const agents = await openAssigneeType();

    expect(agents).toHaveAttribute("aria-checked", "true");
    expect(agents).toHaveAttribute("aria-disabled", "true");
    expect(store.getState().assigneeTypeFilter).toBe("agents");
  });
});

// ---------------------------------------------------------------------------
// Date presets
// ---------------------------------------------------------------------------

describe("IssueFilterMenu date", () => {
  function DateFilterMenu() {
    const dateFilter = useViewStore((s) => s.dateFilter);
    const setDateFilter = useViewStore((s) => s.setDateFilter);
    return (
      <IssueFilterMenu
        trigger={<button type="button">Filter</button>}
        dateFilter={dateFilter}
        onDateFilterChange={setDateFilter}
      />
    );
  }

  function renderDateFilterMenu(setup?: (store: StoreApi<IssueViewState>) => void) {
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);
    registerAuthStore(
      createAuthStore({
        api: {} as ApiClient,
        storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
      }),
    );
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    setup?.(store);
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <DateFilterMenu />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  it.each([
    ["Today", "today"],
    ["Last 3 days", "last_3_days"],
    ["Last 7 days", "last_7_days"],
  ] as const)("stores %s as a preset that follows the calendar", async (label, preset) => {
    const store = renderDateFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: "Date" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: label }));

    expect(store.getState().dateFilter).toEqual({ field: "created_at", preset });
    await waitFor(() =>
      expect(screen.getByRole("menuitem", { name: new RegExp(`Created: ${label}`) })).toBeInTheDocument(),
    );
  });

  it("keeps the preset when the field changes", async () => {
    const store = renderDateFilterMenu((s) => s.getState().setDateFilter({ field: "created_at", preset: "today" }));
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await screen.findByRole("menuitem", { name: /Date/ }));
    fireEvent.click(await screen.findByRole("menuitemradio", { name: "Updated" }));

    expect(store.getState().dateFilter).toEqual({ field: "updated_at", preset: "today" });
  });
});

// ---------------------------------------------------------------------------
// Status section, active dimensions, and operator switch
// ---------------------------------------------------------------------------

describe("IssueFilterMenu status, active dimensions, and negation", () => {
  function entry(overrides: Partial<IssueStatusEntry>): IssueStatusEntry {
    return {
      id: `s-${overrides.key}`,
      workspace_id: "ws-1",
      key: "todo",
      name: "Todo",
      description: "",
      category: "unstarted",
      color: "#888888",
      is_system: true,
      position: 0,
      archived_at: null,
      created_at: "",
      updated_at: "",
      ...overrides,
    } as IssueStatusEntry;
  }

  const BUILT_INS = BUILT_IN_STATUS_ORDER.map((key) =>
    entry({ key, name: key, category: BUILT_IN_STATUS_CATEGORY[key], is_system: true }),
  );

  const HUMAN_REVIEW = entry({
    key: "human_review",
    name: "Human Review",
    category: "started",
    color: "#8b5cf6",
    is_system: false,
    position: 1,
  });

  function renderStatusMenu(
    statuses: IssueStatusEntry[],
    initial: Partial<IssueViewState> = {},
    menuProps: { summaryTitle?: string } = {},
  ) {
    setApiInstance({
      listIssueStatuses: async () => ({
        statuses,
        categories: [],
        total: statuses.length,
      }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);

    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Infinity } },
    });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.setState(initial);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <IssueFilterMenu trigger={<button type="button">Filter</button>} {...menuProps} />
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  async function openStatusSubmenu() {
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    const statusTrigger = await screen.findByRole("menuitem", { name: /^Status/ });
    fireEvent.click(statusTrigger);
    await waitFor(() =>
      expect(screen.getByRole("menuitemcheckbox", { name: /In Review/ })).toBeInTheDocument(),
    );
  }

  const dimensionRows = () =>
    screen.getAllByRole("menuitem").map((el) => el.textContent?.trim() ?? "");

  it("lists a custom status inline, with no category heading", async () => {
    renderStatusMenu([...BUILT_INS, HUMAN_REVIEW]);
    await openStatusSubmenu();

    expect(document.querySelector("[data-slot='dropdown-menu-label']")).toBeNull();
    expect(
      screen.getAllByRole("menuitemcheckbox").map((el) => el.textContent?.trim()),
    ).toEqual([
      "Backlog",
      "Todo",
      "In Progress",
      "In Review",
      "Blocked",
      "Human Review",
      "Done",
      "Cancelled",
    ]);
  });

  it("lists the 7 built-ins for a workspace with no custom statuses", async () => {
    renderStatusMenu(BUILT_INS);
    await openStatusSubmenu();

    expect(document.querySelector("[data-slot='dropdown-menu-label']")).toBeNull();
    expect(screen.getAllByRole("menuitemcheckbox")).toHaveLength(BUILT_IN_STATUS_ORDER.length);
  });

  it("lists the dimensions already filtering first, with their values", async () => {
    renderStatusMenu(BUILT_INS, { priorityFilters: ["high"] });

    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByText("Active");

    const rows = dimensionRows();
    expect(rows[0]).toBe("PriorityisHigh");
    expect(rows.slice(1, 5)).toEqual(["Status", "Agent status", "Read state", "Assignee"]);
  });

  it("keeps a dimension in place while the menu stays open", async () => {
    renderStatusMenu(BUILT_INS);

    await openStatusSubmenu();
    expect(screen.queryByText("Active")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: /In Review/ }));

    await waitFor(() =>
      expect(screen.getByRole("menuitem", { name: /^Status/ }).textContent).toContain("In Review"),
    );
    expect(screen.queryByText("Active")).not.toBeInTheDocument();
    expect(dimensionRows()[0]).toMatch(/^Status/);
  });

  it("keeps the same trigger node when the first filter lands", async () => {
    renderStatusMenu(BUILT_INS, {}, { summaryTitle: "All issues" });
    const trigger = screen.getByRole("button", { name: "Filter" });

    await openStatusSubmenu();
    fireEvent.click(screen.getByRole("menuitemcheckbox", { name: /In Review/ }));
    await waitFor(() =>
      expect(screen.getByRole("menuitem", { name: /^Status/ }).textContent).toContain("In Review"),
    );

    expect(screen.getByRole("button", { name: "Filter" })).toBe(trigger);
  });

  it("flips a dimension to is not without closing its submenu", async () => {
    const store = renderStatusMenu(BUILT_INS, { statusFilters: ["in_review"] });

    await openStatusSubmenu();
    fireEvent.click(screen.getByRole("menuitemradio", { name: "is not" }));

    await waitFor(() => expect(store.getState().negatedFilters).toEqual(["status"]));
    expect(screen.getByRole("menuitemcheckbox", { name: /In Review/ })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: /^Status/ }).textContent).toBe(
      "Statusis notIn Review",
    );

    fireEvent.click(screen.getByRole("menuitemradio", { name: "is" }));
    await waitFor(() => expect(store.getState().negatedFilters).toEqual([]));
  });
});

function textProperty(id: string, name: string): IssueProperty {
  return {
    id,
    workspace_id: "ws-1",
    name,
    type: "text",
    config: {},
    position: 1,
    archived: false,
    created_at: "",
    updated_at: "",
  };
}

function renderPropertyFilterMenu(props: IssueProperty[], propertyFilters: IssueViewState["propertyFilters"] = {}, onKeyDown?: React.KeyboardEventHandler) {
  setApiInstance({
    listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
    listProperties: async () => ({ properties: props }),
  } as unknown as ApiClient);
  // PropertyFilterOptions reads the signed-in member via useAuthStore to sort
  // actor options; register a minimal store so the menu renders for scalar
  // types too.
  registerAuthStore(
    createAuthStore({
      api: {} as ApiClient,
      storage: {
        getItem: () => null,
        setItem: () => {},
        removeItem: () => {},
      },
    }),
  );

  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  const store = createStore<IssueViewState>()(viewStoreSlice);
  store.setState({ propertyFilters });

  const view = renderWithI18n(
    <QueryClientProvider client={qc}>
      <ViewStoreProvider store={store}>
        <div onKeyDown={onKeyDown}>
          <IssueFilterMenu trigger={<button type="button">Filter</button>} />
        </div>
      </ViewStoreProvider>
    </QueryClientProvider>,
  );
  return { store, ...view };
}

/** The submenu's value input, not the menu's own search box. */
function valueInput() {
  const [input] = screen
    .getAllByRole("textbox")
    .filter((element) => !element.closest("[data-filter-search]"));
  if (!input) throw new Error("value input not found");
  return input;
}

/**
 * A menu row found by its visible label, checked to carry `role`. With 52 rows
 * on screen, every role query recomputes jsdom styles and accessible names for
 * the whole menu after each render; finding rows by text instead halves the
 * cap test's run time.
 */
async function menuRow(role: "menuitem" | "menuitemcheckbox", label: string) {
  const row = (await screen.findByText(label)).closest(`[role="${role}"]`);
  if (!(row instanceof HTMLElement)) throw new Error(`"${label}" is not inside a ${role}`);
  return row;
}

async function openPropertySubmenu(name: string) {
  fireEvent.click(screen.getByRole("button", { name: "Filter" }));
  const trigger = await screen.findByRole("menuitem", { name: new RegExp(name) });
  fireEvent.click(trigger);
  await waitFor(() =>
    expect(valueInput()).toBeInTheDocument(),
  );
}

describe("IssueFilterMenu select property filter", () => {
  // Reaching the cap takes 51 real Base UI menu rows, re-rendered on every
  // toggle. Loaded CI shards run this 5-8x slower than a laptop (up to 4s), so
  // the default 5s budget leaves no headroom; nothing here asserts timing.
  const CAP_TEST_TIMEOUT = 15_000;

  it.each(["select", "multi_select"])("caps %s filters at 50 including No value and permits replacement", async (type) => {
    const property = {
      ...textProperty("prop-services", "Services"), type,
      config: {
        options: Array.from({ length: 51 }, (_, i) => ({
          id: `option-${i + 1}`, name: `Service ${i + 1}`, color: "#3b82f6",
        })),
      },
    };
    const selected = property.config.options.slice(0, 50).map((option) => option.id);
    const { store } = renderPropertyFilterMenu([property], { [property.id]: selected });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    fireEvent.click(await menuRow("menuitem", "Services"));
    const extra = await menuRow("menuitemcheckbox", "Service 51");
    const noValue = await menuRow("menuitemcheckbox", "No value");
    expect(extra).toHaveAttribute("aria-disabled", "true");
    expect(noValue).toHaveAttribute("aria-disabled", "true");
    fireEvent.click(extra);
    fireEvent.click(noValue);
    expect(store.getState().propertyFilters[property.id]).toEqual(selected);

    const lastSelected = await menuRow("menuitemcheckbox", "Service 50");
    expect(lastSelected).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(lastSelected);
    expect(noValue).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(noValue);
    expect(store.getState().propertyFilters[property.id]).toEqual([...selected.slice(0, 49), "__none__"]);
    expect(extra).toHaveAttribute("aria-disabled", "true");
    expect(noValue).not.toHaveAttribute("aria-disabled", "true");

    fireEvent.click(noValue);
    expect(extra).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(extra);
    expect(store.getState().propertyFilters[property.id]).toEqual([...selected.slice(0, 49), "option-51"]);
    expect(lastSelected).toHaveAttribute("aria-disabled", "true");
  }, CAP_TEST_TIMEOUT);
});

describe("IssueFilterMenu scalar property filter", () => {
  const PROP = "prop-note";

  it.each([
    ["standard", { key: "Enter", isComposing: true, keyCode: 13 }],
    ["Safari", { key: "Enter", isComposing: false, keyCode: 229 }],
  ])("keeps the draft and menu intact on %s IME confirmation", async (_label, event) => {
    const onKeyDown = vi.fn();
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")], {}, onKeyDown);
    await openPropertySubmenu("Note");
    const input = valueInput();
    const noValue = screen.getByRole("menuitemcheckbox", { name: "No value" });
    // Highlight the menu action before returning to the input: Enter must
    // neither apply the draft nor reach the menu's selection handlers.
    fireEvent.pointerMove(noValue, { pointerType: "mouse" });
    fireEvent.focus(input);
    fireEvent.compositionStart(input);
    fireEvent.change(input, { target: { value: "zhong" } });
    // Consume propagation without cancelling the IME default action.
    expect(fireEvent.keyDown(input, event)).toBe(true);
    expect(onKeyDown).not.toHaveBeenCalled();
    expect(store.getState().propertyFilters).toEqual({});
    expect(input).toHaveValue("zhong");
    expect(input).toBeInTheDocument();
    expect(noValue).toHaveAttribute("aria-checked", "false");

    fireEvent.compositionEnd(input, { data: "中" });
    fireEvent.change(input, { target: { value: "中" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["中"] });
    expect(noValue).toHaveAttribute("aria-checked", "false");
    expect(input).toBeInTheDocument();
  });

  it("types into the scalar value input", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello");

    // The regression: Base UI's menu popup stops every printable key, so the
    // input swallowed characters — value stayed "".
    expect(input).toHaveValue("hello");
    // Typing alone must not commit; the filter changes only on Enter/blur.
    expect(store.getState().propertyFilters).toEqual({});
  });

  it("commits the value on Enter", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello{Enter}");

    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("commits the value when focus blurs to a non-menu element", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello");
    fireEvent.blur(input);

    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("checking and unchecking No value preserves the committed value", async () => {
    // Regression (review round 2): unchecking "No value" used to drop the
    // committed value because the draft effect wiped it when the set changed.
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    const input = valueInput();
    await userEvent.type(input, "hello{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });

    // "No value" composes OR-style with the value, like every other type.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello", "__none__"] });

    // Unchecking removes only the membership — the committed value survives
    // without any draft round-trip.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });

  it("committing a value preserves an existing No-value membership", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["__none__"] });

    await userEvent.type(valueInput(), "abc{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["abc", "__none__"] });
  });

  it("an uncommitted draft survives checking No value, then commits alongside it", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "abc");
    // Clicking the checkbox blurs the input first; the blur guard must skip the
    // premature commit so the checkbox reads the pre-blur state and the draft
    // stays uncommitted in the input.
    await userEvent.click(screen.getByRole("menuitemcheckbox", { name: /No value/ }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["__none__"] });
    expect(valueInput()).toHaveValue("abc");

    // Enter commits the draft as another member of the OR-set.
    await userEvent.type(valueInput(), "{Enter}");
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["abc", "__none__"] });
  });

  it("picking contains with an empty draft, then typing commits an operator object", async () => {
    // Regression: killing the pending operator on click downgraded the next
    // commit back to equality — the pick silently did nothing.
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    expect(screen.getByRole("radiogroup", { name: "Filter operator" })).toBeInTheDocument();
    expect(screen.getByRole("radio", { name: "is" })).toBeChecked();
    const contains = screen.getByRole("radio", { name: "contains" });
    await userEvent.click(contains);
    expect(contains).toBeChecked();
    await userEvent.type(valueInput(), "hello{Enter}");

    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });
  });

  it("clicking an operator commits the current draft with it immediately", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello");
    await userEvent.click(screen.getByRole("radio", { name: "contains" }));

    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });
  });

  it("switching back to is commits a bare string again", async () => {
    const { store } = renderPropertyFilterMenu([textProperty(PROP, "Note")]);
    await openPropertySubmenu("Note");

    await userEvent.type(valueInput(), "hello");
    await userEvent.click(screen.getByRole("radio", { name: "contains" }));
    expect(store.getState().propertyFilters).toEqual({
      [PROP]: [{ op: "contains", value: "hello" }],
    });

    await userEvent.click(screen.getByRole("radio", { name: "is" }));
    expect(store.getState().propertyFilters).toEqual({ [PROP]: ["hello"] });
  });
});

describe("IssueDisplayControls list grouping", () => {
  function renderListDisplay(setup?: (store: StoreApi<IssueViewState>) => void) {
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.getState().setViewMode("list");
    setup?.(store);
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <ColumnStatusesProvider statuses={["backlog", "todo", "in_progress", "done", "cancelled"]}>
            <IssueDisplayControls scopedIssues={[]} hideFilter />
          </ColumnStatusesProvider>
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    return store;
  }

  it("shows Grouping (Status / No grouping), hides Manual sort when ungrouped, and keeps status visibility chips", async () => {
    const user = userEvent.setup();
    const store = renderListDisplay((s) => {
      s.getState().setSortBy("position");
    });

    await user.click(screen.getByRole("button", { name: "Display" }));
    const groupingTrigger = await screen.findByRole("combobox", { name: "Grouping" });
    expect(groupingTrigger).toHaveTextContent("Status");

    await user.click(groupingTrigger);
    await user.click(await screen.findByRole("option", { name: "No grouping" }));

    expect(store.getState().listGrouping).toBe("none");
    expect(store.getState().sortBy).toBe("updated_at");
    expect(store.getState().sortDirection).toBe("desc");

    // Status visibility chips stay available in ungrouped list so cancelled stays hidden by default.
    const cancelledChip = screen.getByRole("button", { name: /Cancelled/i });
    expect(cancelledChip).toHaveAttribute("aria-pressed", "false");
    await user.click(cancelledChip);
    expect(store.getState().hiddenStatuses).not.toContain("cancelled");

    // Manual ordering is omitted while list is ungrouped.
    const orderingTrigger = screen.getByRole("combobox", { name: "Ordering" });
    await user.click(orderingTrigger);
    expect(screen.queryByRole("option", { name: "Manual" })).not.toBeInTheDocument();
  });

  it("shows status-specific lock copy when a status filter is active in ungrouped list", async () => {
    const user = userEvent.setup();
    renderListDisplay((s) => {
      s.getState().setListGrouping("none");
      s.getState().toggleStatusFilter("todo");
    });

    await user.click(screen.getByRole("button", { name: "Display" }));
    expect(
      await screen.findByText("Clear the status filter to show or hide statuses."),
    ).toBeInTheDocument();
  });

  it("hides Card properties when hideCardProperties is set (compact Project Chat workbench)", async () => {
    const user = userEvent.setup();
    setApiInstance({
      listIssueStatuses: async () => ({ statuses: [], categories: [], total: 0 }),
      listProperties: async () => ({ properties: [] }),
    } as unknown as ApiClient);
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
    const store = createStore<IssueViewState>()(viewStoreSlice);
    store.getState().setViewMode("list");
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ViewStoreProvider store={store}>
          <ColumnStatusesProvider statuses={["todo", "in_progress", "done", "cancelled"]}>
            <IssueDisplayControls
              scopedIssues={[]}
              hideViewToggle
              hideFilter
              hideCardProperties
              iconOnly
              iconClassName="size-4"
            />
          </ColumnStatusesProvider>
        </ViewStoreProvider>
      </QueryClientProvider>,
    );

    const display = screen.getByRole("button", { name: "Display" });
    expect(display).toHaveAttribute("data-size", "icon-sm");
    expect(display.querySelector("svg")).toHaveClass("size-4");
    await user.click(display);
    expect(await screen.findByRole("combobox", { name: "Grouping" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: /Cancelled/i })).toBeInTheDocument();
    expect(screen.queryByText("Card properties")).not.toBeInTheDocument();
  });
});
