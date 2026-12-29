// @vitest-environment jsdom
import { beforeAll, beforeEach, afterEach, describe, expect, it } from "vitest";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { setCurrentWorkspace } from "../../platform/workspace-storage";
import { ViewStoreProvider, useViewStore } from "./view-store-context";
import {
  ISSUE_SURFACE_VIEW_STORAGE_KEY,
  clearIssueSurfaceViewState,
  getIssueSurfaceViewStateRegistrySnapshot,
  getIssueSurfaceViewStore,
  pruneIssueSurfaceViewStates,
  seedIssueSurfaceViewState,
} from "./surface-view-store";

const flush = async () => {
  await new Promise((resolve) => queueMicrotask(() => resolve(null)));
  await new Promise((resolve) => queueMicrotask(() => resolve(null)));
};

beforeAll(() => {
  if (typeof globalThis.localStorage?.clear !== "function") {
    const values = new Map<string, string>();
    const storage: Storage = {
      get length() {
        return values.size;
      },
      clear: () => values.clear(),
      getItem: (key) => values.get(key) ?? null,
      key: (index) => Array.from(values.keys())[index] ?? null,
      removeItem: (key) => {
        values.delete(key);
      },
      setItem: (key, value) => {
        values.set(key, value);
      },
    };
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      value: storage,
    });
    Object.defineProperty(window, "localStorage", {
      configurable: true,
      value: storage,
    });
  }
});

beforeEach(async () => {
  localStorage.clear();
  pruneIssueSurfaceViewStates([]);
  setCurrentWorkspace(null, null);
  await flush();
});

afterEach(async () => {
  cleanup();
  pruneIssueSurfaceViewStates([]);
  setCurrentWorkspace(null, null);
  await flush();
});

describe("issue surface view store registry", () => {
  it("migrates legacy defaults without rewriting explicit preferences", async () => {
    localStorage.setItem(
      `${ISSUE_SURFACE_VIEW_STORAGE_KEY}:acme`,
      JSON.stringify({
        version: 0,
        state: {
          surfaces: {
            "workspace:legacy": {
              state: {
                sortBy: "position",
                sortDirection: "asc",
                cardProperties: {
                  priority: true,
                  description: true,
                  assignee: true,
                  startDate: true,
                  dueDate: true,
                  project: true,
                  childProgress: true,
                  labels: true,
                },
                hiddenStatuses: [],
              },
              updatedAt: "2026-01-01T00:00:00Z",
            },
            "workspace:custom": {
              state: {
                sortBy: "title",
                sortDirection: "desc",
                cardProperties: { description: false },
                hiddenStatuses: ["done"],
              },
              updatedAt: "2026-01-01T00:00:00Z",
            },
          },
        },
      }),
    );
    setCurrentWorkspace("acme", "ws_a");
    await flush();

    const legacy = getIssueSurfaceViewStore("workspace:legacy").getState();
    expect([legacy.sortBy, legacy.sortDirection]).toEqual([
      "updated_at",
      "desc",
    ]);
    expect(legacy.cardProperties.description).toBe(false);
    expect(legacy.hiddenStatuses).toEqual(["cancelled"]);

    const custom = getIssueSurfaceViewStore("workspace:custom").getState();
    expect([custom.sortBy, custom.sortDirection]).toEqual(["title", "desc"]);
    expect(custom.cardProperties.description).toBe(false);
    expect(custom.hiddenStatuses).toEqual(["done"]);
  });

  it("omits the redundant project property only on fresh project surfaces", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();

    expect(
      getIssueSurfaceViewStore("project:compact-card").getState().cardProperties
        .project,
    ).toBe(false);
    expect(
      getIssueSurfaceViewStore("workspace:compact-card").getState().cardProperties
        .project,
    ).toBe(true);
  });

  it("isolates view state by surface key inside one workspace registry", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const projectA = getIssueSurfaceViewStore("project:a");
    const projectB = getIssueSurfaceViewStore("project:b");

    projectA.getState().setViewMode("list");
    projectA.getState().togglePriorityFilter("high");

    expect(projectA.getState().viewMode).toBe("list");
    expect(projectB.getState().viewMode).toBe("board");
    expect(projectB.getState().priorityFilters).toEqual([]);

    const raw = localStorage.getItem(`${ISSUE_SURFACE_VIEW_STORAGE_KEY}:acme`);
    expect(raw).not.toBeNull();
    const parsed = JSON.parse(raw as string);
    expect(parsed.state.surfaces["project:a"].state.viewMode).toBe("list");
    expect(parsed.state.surfaces["project:a"].state.priorityFilters).toEqual([
      "high",
    ]);
    expect(parsed.state.surfaces["project:b"]).toBeUndefined();
  });

  it("persists table columns, order, widths, grouping, and calculation per surface", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const projectA = getIssueSurfaceViewStore("project:table-a");
    const projectB = getIssueSurfaceViewStore("project:table-b");

    projectA.getState().setViewMode("table");
    projectA.getState().toggleTableColumn("identifier");
    projectA.getState().toggleTableColumn("property:estimate");
    projectA
      .getState()
      .reorderTableColumn("property:estimate", "identifier");
    projectA.getState().setTableColumnWidth("property:estimate", 184);
    projectA.getState().setTableGrouping("status");
    projectA.getState().setTableCalculation("average");

    expect(projectA.getState().viewMode).toBe("table");
    expect(
      projectA.getState().tableColumns.map((column) => column.key),
    ).toEqual([
      "title",
      "status",
      "priority",
      "assignee",
      "due_date",
      "labels",
      "property:estimate",
      "identifier",
    ]);
    expect(
      projectA
        .getState()
        .tableColumns.find((column) => column.key === "property:estimate")
        ?.width,
    ).toBe(184);
    expect(projectA.getState().tableGrouping).toBe("status");
    expect(projectA.getState().tableCalculation).toBe("average");

    expect(projectB.getState().viewMode).toBe("board");
    expect(
      projectB.getState().tableColumns.some((column) =>
        column.key.startsWith("property:"),
      ),
    ).toBe(false);

    const raw = localStorage.getItem(`${ISSUE_SURFACE_VIEW_STORAGE_KEY}:acme`);
    const parsed = JSON.parse(raw as string);
    expect(
      parsed.state.surfaces["project:table-a"].state.tableColumns,
    ).toContainEqual({ key: "property:estimate", width: 184 });
  });

  it("rehydrates existing surface stores when the workspace changes", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const projectA = getIssueSurfaceViewStore("project:a");
    projectA.getState().setViewMode("list");

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(projectA.getState().viewMode).toBe("board");
    projectA.getState().setViewMode("swimlane");

    setCurrentWorkspace("acme", "ws_a");
    await flush();
    expect(projectA.getState().viewMode).toBe("list");

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(projectA.getState().viewMode).toBe("swimlane");
  });

  // Later opens of a saved view read this local copy, not the definition, so
  // a condition missing here silently drops out of the view.
  it("keeps a saved view's agent running filter across a reload", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    seedIssueSurfaceViewState("view:running", { agentRunningFilter: true });
    const view = getIssueSurfaceViewStore("view:running");
    expect(view.getState().agentRunningFilter).toBe(true);

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(view.getState().agentRunningFilter).toBe(false);

    setCurrentWorkspace("acme", "ws_a");
    await flush();
    expect(view.getState().agentRunningFilter).toBe(true);
  });

  it("persists Idle per workspace and resets it with the other filters", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    seedIssueSurfaceViewState("view:idle", { agentIdleFilter: true });
    const view = getIssueSurfaceViewStore("view:idle");
    expect(view.getState().agentIdleFilter).toBe(true);
    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(view.getState().agentIdleFilter).toBe(false);
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    expect(view.getState().agentIdleFilter).toBe(true);
    view.getState().clearFilters();
    expect(view.getState().agentIdleFilter).toBe(false);
  });

  it("persists assigneeTypeFilter per workspace, clears it with clearFilters, and backfills legacy saved-view snapshots once", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const surface = getIssueSurfaceViewStore("workspace:all");
    surface.getState().setAssigneeTypeFilter("agents");
    surface.getState().togglePriorityFilter("high");
    expect(surface.getState().assigneeTypeFilter).toBe("agents");
    expect(surface.getState().priorityFilters).toEqual(["high"]);

    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(surface.getState().assigneeTypeFilter).toBe("all");

    setCurrentWorkspace("acme", "ws_a");
    await flush();
    expect(surface.getState().assigneeTypeFilter).toBe("agents");
    surface.getState().clearFilters();
    expect(surface.getState().assigneeTypeFilter).toBe("all");
    expect(surface.getState().priorityFilters).toEqual([]);

    // Simulate a pre-migration saved-view snapshot without `assigneeTypeFilter`.
    seedIssueSurfaceViewState("view:legacy-agents", { statusFilters: ["todo"] });
    const snapshot = getIssueSurfaceViewStateRegistrySnapshot()["view:legacy-agents"];
    if (!snapshot) throw new Error("expected seeded snapshot");
    delete (snapshot.state as Partial<typeof snapshot.state>).assigneeTypeFilter;

    seedIssueSurfaceViewState("view:legacy-agents", {
      statusFilters: ["todo"],
      assigneeTypeFilter: "agents",
    });
    const legacyView = getIssueSurfaceViewStore("view:legacy-agents");
    expect(legacyView.getState().assigneeTypeFilter).toBe("agents");

    // Once the user explicitly clears it to "all", re-seeding respects the user's local copy.
    legacyView.getState().setAssigneeTypeFilter("all");
    seedIssueSurfaceViewState("view:legacy-agents", {
      statusFilters: ["todo"],
      assigneeTypeFilter: "agents",
    });
    expect(legacyView.getState().assigneeTypeFilter).toBe("all");
  });

  it("backfills a saved column workflow once and isolates local choices by workspace and view", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const key = "view:delivery";
    const id = "0194de10-65f0-707d-81fa-2135939522f0";
    seedIssueSurfaceViewState(key, { hiddenStatuses: ["done"] });
    const snapshot = getIssueSurfaceViewStateRegistrySnapshot()[key]!;
    delete (snapshot.state as Partial<typeof snapshot.state>).columnWorkflowId;
    seedIssueSurfaceViewState(key, { columnWorkflowId: id });
    const store = getIssueSurfaceViewStore(key);
    expect(store.getState().columnWorkflowId).toBe(id);
    expect(store.getState().hiddenStatuses).toEqual(["done"]);
    expect(getIssueSurfaceViewStore("view:other").getState().columnWorkflowId).toBeNull();
    expect(getIssueSurfaceViewStore("workspace:all").getState().columnWorkflowId).toBeNull();
    setCurrentWorkspace("beta", "ws_b");
    await flush();
    expect(store.getState().columnWorkflowId).toBeNull();
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    expect(store.getState().columnWorkflowId).toBe(id);
    store.getState().setColumnWorkflowId(null);
    seedIssueSurfaceViewState(key, { columnWorkflowId: id });
    expect(store.getState().columnWorkflowId).toBeNull();
  });

  it("clears one surface without touching sibling surfaces", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const projectA = getIssueSurfaceViewStore("project:a");
    const projectB = getIssueSurfaceViewStore("project:b");
    projectA.getState().setViewMode("list");
    projectB.getState().setViewMode("gantt");

    clearIssueSurfaceViewState("project:a");

    expect(projectA.getState().viewMode).toBe("board");
    expect(projectB.getState().viewMode).toBe("gantt");
    expect(getIssueSurfaceViewStateRegistrySnapshot()["project:a"]).toBeUndefined();
    expect(getIssueSurfaceViewStateRegistrySnapshot()["project:b"]?.state.viewMode).toBe(
      "gantt",
    );
  });

  it("prunes invalid surfaces and resets live stores for pruned keys", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const projectA = getIssueSurfaceViewStore("project:a");
    const projectB = getIssueSurfaceViewStore("project:b");
    projectA.getState().setViewMode("list");
    projectB.getState().setViewMode("gantt");

    pruneIssueSurfaceViewStates(["project:a"]);

    expect(projectA.getState().viewMode).toBe("list");
    expect(projectB.getState().viewMode).toBe("board");
    expect(getIssueSurfaceViewStateRegistrySnapshot()["project:a"]?.state.viewMode).toBe(
      "list",
    );
    expect(getIssueSurfaceViewStateRegistrySnapshot()["project:b"]).toBeUndefined();
  });

  it("works as a real StoreApi with ViewStoreProvider subscriptions", async () => {
    setCurrentWorkspace("acme", "ws_a");
    await flush();
    const store = getIssueSurfaceViewStore("project:provider");

    function Probe() {
      const viewMode = useViewStore((state) => state.viewMode);
      const setViewMode = useViewStore((state) => state.setViewMode);
      return (
        <button type="button" onClick={() => setViewMode("list")}>
          {viewMode}
        </button>
      );
    }

    render(
      <ViewStoreProvider store={store}>
        <Probe />
      </ViewStoreProvider>,
    );

    expect(screen.getByRole("button", { name: "board" })).toBeTruthy();
    act(() => {
      fireEvent.click(screen.getByRole("button", { name: "board" }));
    });
    expect(screen.getByRole("button", { name: "list" })).toBeTruthy();
  });
});
