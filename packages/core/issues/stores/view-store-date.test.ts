// @vitest-environment node
import { describe, expect, it } from "vitest";
import { createStore } from "zustand/vanilla";
import {
  mergeViewStatePersisted,
  viewStorePersistOptions,
  viewStoreSlice,
  type IssueViewState,
} from "./view-store";

function newState(): IssueViewState {
  return createStore<IssueViewState>()((set) => viewStoreSlice(set)).getState();
}

describe("date filter persistence", () => {
  it("persists the date filter so it survives a reload", () => {
    const state = { ...newState(), dateFilter: { field: "created_at", preset: "today" } as const };
    const persisted = viewStorePersistOptions("test").partialize(state);
    expect(persisted.dateFilter).toEqual({ field: "created_at", preset: "today" });
    expect(mergeViewStatePersisted(persisted, newState()).dateFilter).toEqual({
      field: "created_at",
      preset: "today",
    });
  });

  it("keeps the default for snapshots without one and drops one it cannot represent", () => {
    expect(mergeViewStatePersisted({}, newState()).dateFilter).toBeNull();
    expect(
      mergeViewStatePersisted({ dateFilter: { field: "created_at", from: "x", to: "y" } }, newState()).dateFilter,
    ).toBeNull();
  });
});
