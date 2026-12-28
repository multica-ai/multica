// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";
import {
  selectMobileExpandedHandoffs,
  useMobileHandoffExpandStore,
} from "./handoff-expand-store";

vi.mock("expo-secure-store", () => ({
  getItemAsync: vi.fn().mockResolvedValue(null),
  setItemAsync: vi.fn().mockResolvedValue(undefined),
}));

describe("useMobileHandoffExpandStore", () => {
  beforeEach(() => {
    useMobileHandoffExpandStore.setState({
      autoFoldAgentHandoffs: true,
      prefHydrated: true,
      expandedByIssue: {},
    });
  });

  it("preserves state reference and avoids subscriber notifications on no-op setExpanded / expandAll", () => {
    const notifications = vi.fn();
    const unsub = useMobileHandoffExpandStore.subscribe(notifications);

    // Collapsing IDs that are not expanded is a no-op.
    const initialState = useMobileHandoffExpandStore.getState();
    initialState.setExpanded("issue-1", ["c1", "c2"], false);
    expect(notifications).toHaveBeenCalledTimes(0);
    expect(useMobileHandoffExpandStore.getState()).toBe(initialState);

    // First expand updates once.
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["c1", "c2"], true);
    expect(notifications).toHaveBeenCalledTimes(1);
    const expandedState = useMobileHandoffExpandStore.getState();
    const expandedSet = selectMobileExpandedHandoffs("issue-1")(expandedState);
    expect(expandedSet.has("c1")).toBe(true);
    expect(expandedSet.has("c2")).toBe(true);

    // Repeating expand with the same or subset IDs is a no-op (no new Set allocation).
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["c1", "c2"], true);
    useMobileHandoffExpandStore.getState().expandAll("issue-1", ["c1"]);
    expect(notifications).toHaveBeenCalledTimes(1);
    expect(useMobileHandoffExpandStore.getState()).toBe(expandedState);
    expect(selectMobileExpandedHandoffs("issue-1")(useMobileHandoffExpandStore.getState())).toBe(
      expandedSet,
    );

    // Collapsing removes the entry and repeating collapse is a no-op.
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["c1", "c2"], false);
    expect(notifications).toHaveBeenCalledTimes(2);
    const collapsedState = useMobileHandoffExpandStore.getState();
    useMobileHandoffExpandStore.getState().setExpanded("issue-1", ["c1"], false);
    expect(notifications).toHaveBeenCalledTimes(2);
    expect(useMobileHandoffExpandStore.getState()).toBe(collapsedState);

    unsub();
  });
});
