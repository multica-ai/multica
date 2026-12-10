// @vitest-environment jsdom

/**
 * The filter menu's created/updated date, against the real Base UI
 * primitives (see issues-header.advanced-filter.test.tsx).
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createStore, type StoreApi } from "zustand/vanilla";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { createAuthStore, registerAuthStore } from "@multica/core/auth";
import { type IssueViewState, viewStoreSlice } from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider, useViewStore } from "@multica/core/issues/stores/view-store-context";
import { renderWithI18n } from "../../test/i18n";
import { IssueFilterMenu } from "./issues-header";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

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

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
  vi.restoreAllMocks();
});

describe("IssueFilterMenu date", () => {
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
