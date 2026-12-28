// @vitest-environment jsdom
import { beforeEach, describe, expect, it } from "vitest";
import { useIssueTreeViewStore } from "./issue-tree-view-store";

const STORAGE_KEY = "multica_issue_tree_view";

describe("issue tree view store", () => {
  beforeEach(() => {
    localStorage.removeItem(STORAGE_KEY);
    useIssueTreeViewStore.setState({ direction: "vertical" });
  });

  it("restores the saved direction", async () => {
    useIssueTreeViewStore.getState().setDirection("horizontal");
    const saved = localStorage.getItem(STORAGE_KEY)!;
    useIssueTreeViewStore.setState({ direction: "vertical" });
    localStorage.setItem(STORAGE_KEY, saved);

    await useIssueTreeViewStore.persist.rehydrate();

    expect(useIssueTreeViewStore.getState().direction).toBe("horizontal");
  });

  it("falls back to top-to-bottom for an unknown saved direction", async () => {
    useIssueTreeViewStore.setState({ direction: "horizontal" });
    localStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({ state: { direction: "diagonal" }, version: 0 }),
    );

    await useIssueTreeViewStore.persist.rehydrate();

    expect(useIssueTreeViewStore.getState().direction).toBe("vertical");
  });
});
