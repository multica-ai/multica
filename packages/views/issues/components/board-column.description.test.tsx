// @vitest-environment jsdom

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen } from "@testing-library/react";
import { createStore, type StoreApi } from "zustand/vanilla";
import {
  type IssueViewState,
  mergeViewStatePersisted,
  viewStorePersistOptions,
  viewStoreSlice,
} from "@multica/core/issues/stores/view-store";
import { ViewStoreProvider } from "@multica/core/issues/stores/view-store-context";
import { renderWithI18n } from "../../test/i18n";
import { BoardColumn } from "./board-column";

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/issue-statuses/hooks", async () => {
  // vi.mock factories are hoisted above static imports, so load the catalog builder here.
  const { buildIssueStatusCatalog } = await import("@multica/core/issue-statuses/queries");
  const entry = (key: string, name: string, description: string, is_system: boolean) =>
    ({ id: key, workspace_id: "ws-1", key, name, description, category: "started" as const, color: "#6b7280",
      is_system, position: 0, archived_at: null, created_at: "", updated_at: "" });
  const catalog = buildIssueStatusCatalog([
    entry("in_review", "In Review", "Exit when:\n- tests pass\n- a reviewer approved", true),
    entry("qa", "QA", "Verified on staging.", false),
    entry("todo", "Todo", "", true),
    entry("done", "Done", "Completed.", true),
    entry("blank", "Blank", "  \n ", false),
  ]);
  return { useIssueStatuses: () => catalog };
});

vi.mock("@dnd-kit/core", () => ({
  useDroppable: () => ({ setNodeRef: vi.fn(), isOver: false }),
}));

vi.mock("@dnd-kit/sortable", () => ({
  SortableContext: ({ children }: { children: React.ReactNode }) => children,
  verticalListSortingStrategy: {},
}));

function renderColumn(status: string, setup: (store: StoreApi<IssueViewState>) => void = () => {}) {
  const store = createStore<IssueViewState>()(viewStoreSlice);
  setup(store);
  renderWithI18n(
    <ViewStoreProvider store={store}>
      <BoardColumn group={{ id: status, title: status, status }} issueIds={[]} issueMap={new Map()} />
    </ViewStoreProvider>,
  );
  return store;
}

afterEach(() => {
  cleanup();
  document.body.innerHTML = "";
});

describe("board column description", () => {
  it("shows no icon while the setting is off", () => {
    renderColumn("in_review");
    expect(screen.queryByRole("button", { name: "In Review description" })).toBeNull();
  });

  it("shows no icon for an empty or blank description", () => {
    renderColumn("todo", (s) => s.getState().toggleShowColumnDescriptions());
    renderColumn("blank", (s) => s.getState().toggleShowColumnDescriptions());
    expect(screen.queryByRole("button", { name: /description$/ })).toBeNull();
  });

  it("shows no icon for a built-in status that keeps its seeded description", () => {
    renderColumn("done", (s) => s.getState().toggleShowColumnDescriptions());
    expect(screen.queryByRole("button", { name: "Done description" })).toBeNull();
  });

  it("shows a built-in status description verbatim, line breaks included", async () => {
    renderColumn("in_review", (s) => s.getState().toggleShowColumnDescriptions());

    fireEvent.click(screen.getByRole("button", { name: "In Review description" }));

    const text = await screen.findByText(/Exit when:/);
    expect(text.textContent).toBe("Exit when:\n- tests pass\n- a reviewer approved");
    expect(text).toHaveClass("whitespace-pre-wrap");
  });

  it("shows a custom status description", async () => {
    renderColumn("qa", (s) => s.getState().toggleShowColumnDescriptions());

    fireEvent.click(screen.getByRole("button", { name: "QA description" }));

    expect(await screen.findByText("Verified on staging.")).toBeInTheDocument();
  });

  it("persists the setting with the other display options", () => {
    const store = createStore<IssueViewState>()(viewStoreSlice);
    expect(store.getState().showColumnDescriptions).toBe(false);
    store.getState().toggleShowColumnDescriptions();

    const persisted = viewStorePersistOptions("test").partialize(store.getState());
    const restored = mergeViewStatePersisted(
      persisted,
      createStore<IssueViewState>()(viewStoreSlice).getState(),
    );
    expect(restored.showColumnDescriptions).toBe(true);
  });
});
