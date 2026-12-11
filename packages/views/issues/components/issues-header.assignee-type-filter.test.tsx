// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import { baselineFromQuery, type IssueViewBaseline } from "@multica/core/issue-views/baseline";
import { renderWithI18n } from "../../test/i18n";
import { IssueFilterMenu } from "./issues-header";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

function renderFilterMenu(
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

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("IssueFilterMenu assignee type", () => {
  it("switches assignee type in place without dropping existing filters or layout", async () => {
    const store = renderFilterMenu({ priorityFilters: ["high"], viewMode: "list" });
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
    const store = renderFilterMenu({ assigneeTypeFilter: "agents" });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByText("Active");

    expect(screen.getAllByRole("menuitem")[0]?.textContent).toBe("Assignee typeisAssigned to agents");
    fireEvent.click(screen.getByRole("menuitem", { name: "Reset all filters" }));
    await waitFor(() => expect(store.getState().assigneeTypeFilter).toBe("all"));
  });

  it("is found by searching for its value", async () => {
    renderFilterMenu();
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Assignee type/ });

    fireEvent.change(screen.getByRole("textbox", { name: /Filter by field or value/ }), {
      target: { value: "agents" },
    });

    await waitFor(() => expect(assigneeTypeRow()).toBeInTheDocument());
    expect(screen.queryByRole("menuitem", { name: /^Status/ })).toBeNull();
  });

  it("stays hidden when showAssigneeType is false", async () => {
    renderFilterMenu({ assigneeTypeFilter: "agents" }, { showAssigneeType: false });
    fireEvent.click(screen.getByRole("button", { name: "Filter" }));
    await screen.findByRole("menuitem", { name: /^Status/ });

    expect(screen.queryByRole("menuitem", { name: /^Assignee type/ })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Reset all filters" })).toBeNull();
  });

  it("respects a baseline-fixed assignee type", async () => {
    const baseline = baselineFromQuery({}, "agents");
    const store = renderFilterMenu({ assigneeTypeFilter: "agents" }, { viewBaseline: baseline });
    const agents = await openAssigneeType();

    expect(agents).toHaveAttribute("aria-checked", "true");
    expect(agents).toHaveAttribute("aria-disabled", "true");
    expect(store.getState().assigneeTypeFilter).toBe("agents");
  });
});
