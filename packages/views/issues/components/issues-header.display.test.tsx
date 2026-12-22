// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore, type StoreApi } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import {
  type IssueViewState,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import type { IssueStatus } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ColumnStatusesProvider } from "../surface/column-statuses-context";
import { IssueDisplayControls, IssueFilterMenu } from "./issues-header";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

// The Display menu's Columns section: the only place to bring back a hidden
// status column, now that boards no longer render a hidden-columns panel
// (MUL-8160).
describe("Display columns", () => {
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
            <ColumnStatusesProvider statuses={columns}>{controls}</ColumnStatusesProvider>
          ) : (
            controls
          )}
        </ViewStoreProvider>
      </QueryClientProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Display" }));
    return store;
  }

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
    props: { allowGantt?: boolean } = {},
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
