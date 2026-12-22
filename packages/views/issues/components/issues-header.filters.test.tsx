// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore, type StoreApi } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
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
import { baselineFromQuery, type IssueViewBaseline } from "@multica/core/issue-views/baseline";
import type { IssueStatusEntry } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { IssueFilterMenu } from "./issues-header";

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
