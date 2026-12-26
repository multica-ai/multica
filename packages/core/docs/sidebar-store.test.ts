// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setCurrentWorkspace } from "../platform/workspace-storage";
import { useDocSidebarStore } from "./sidebar-store";

describe("useDocSidebarStore", () => {
  beforeEach(() => {
    localStorage.clear();
    setCurrentWorkspace("ws-a", "id-a");
    useDocSidebarStore.setState({
      expandedFolderIds: [],
      sort: "manual",
      showCount: false,
      lastRevealedKey: null,
    });
  });

  afterEach(() => {
    setCurrentWorkspace(null, null);
  });

  it("toggles, expands, and collapses folders cleanly", () => {
    const store = useDocSidebarStore.getState();
    store.setFolderExpanded("f1", true);
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["f1"]);

    store.setFolderExpanded("f1", true);
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["f1"]);

    store.expandFolders(["f1", "f2", "f3"]);
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["f1", "f2", "f3"]);

    store.setFolderExpanded("f2", false);
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["f1", "f3"]);

    store.collapseAllFolders();
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual([]);

    store.expandAllFolders(["f1", "f2", "f1"]);
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["f1", "f2"]);
  });

  it("persists state per workspace and isolates across workspace switches", async () => {
    useDocSidebarStore.getState().setFolderExpanded("specs", true);
    useDocSidebarStore.getState().setSort("updated");
    useDocSidebarStore.getState().setShowCount(true);

    // Switch to ws-b: must reset to defaults instead of leaking ws-a's state.
    setCurrentWorkspace("ws-b", "id-b");
    await Promise.resolve();
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual([]);
    expect(useDocSidebarStore.getState().sort).toBe("manual");
    expect(useDocSidebarStore.getState().showCount).toBe(false);

    // Switch back to ws-a: must restore ws-a's persisted state.
    setCurrentWorkspace("ws-a", "id-a");
    await Promise.resolve();
    expect(useDocSidebarStore.getState().expandedFolderIds).toEqual(["specs"]);
    expect(useDocSidebarStore.getState().sort).toBe("updated");
    expect(useDocSidebarStore.getState().showCount).toBe(true);
  });
});
