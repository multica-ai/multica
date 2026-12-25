// @vitest-environment node
import { beforeEach, describe, expect, it } from "vitest";
import { selectExpandedHandoffs, useHandoffExpandStore } from "./handoff-expand-store";

describe("useHandoffExpandStore", () => {
  beforeEach(() => {
    useHandoffExpandStore.setState({ expandedByIssue: {} });
  });

  it("expands and collapses comment IDs per issue without collapsing siblings", () => {
    const store = useHandoffExpandStore.getState();
    store.setExpanded("issue-1", ["c4", "c5", "c6"], true);
    expect([...selectExpandedHandoffs("issue-1")(useHandoffExpandStore.getState())]).toEqual(["c4", "c5", "c6"]);

    // Removing one id keeps its siblings expanded
    store.setExpanded("issue-1", ["c4"], false);
    expect([...selectExpandedHandoffs("issue-1")(useHandoffExpandStore.getState())]).toEqual(["c5", "c6"]);

    // Unrelated issue stays empty and returns stable empty set reference
    const empty1 = selectExpandedHandoffs("issue-2")(useHandoffExpandStore.getState());
    const empty2 = selectExpandedHandoffs("issue-2")(useHandoffExpandStore.getState());
    expect(empty1).toBe(empty2);
    expect(empty1.size).toBe(0);

    store.collapseAll("issue-1");
    expect(selectExpandedHandoffs("issue-1")(useHandoffExpandStore.getState()).size).toBe(0);
  });

  it("expandAll merges all provided IDs", () => {
    const store = useHandoffExpandStore.getState();
    store.setExpanded("issue-1", ["c1"], true);
    store.expandAll("issue-1", ["c1", "c2", "c3"]);
    expect([...selectExpandedHandoffs("issue-1")(useHandoffExpandStore.getState())]).toEqual(["c1", "c2", "c3"]);
  });
});
