import { beforeEach, describe, expect, it } from "vitest";
import { useIssueOpeningStore } from "@multica/core/issues/stores/issue-opening-store";
import { useIssueDraftStore } from "@multica/core/issues/stores/draft-store";
import { resetAllRegisteredDrafts } from "@multica/core/drafts";
import { getActiveTab, useTabStore } from "./tab-store";
import { issueTabDraft, openIssueTab, replaceIssueTab, trackIssueTabs } from "./issue-tabs";

const store = useTabStore.getState;
const current = () => getActiveTab(store())!;

beforeEach(() => {
  useIssueOpeningStore.getState().setNewTabTarget("create");
  store().reset();
  store().switchWorkspace("acme");
  return trackIssueTabs();
});

describe("desktop issue drafts", () => {
  it("applies the device preference to new tabs only, across workspaces", () => {
    const initial = current();
    openIssueTab();
    const draft = current();
    issueTabDraft(draft.url).getState().setDraft({ title: "Keep me" });
    useIssueOpeningStore.getState().setNewTabTarget("issues");
    expect(current().id).toBe(draft.id);
    openIssueTab();
    expect(current().url).toBe("/acme/issues");
    expect(current().id).not.toBe(initial.id);
    store().closeTab(draft.id);
    store().reopenClosedTab();
    expect(current().url).toBe(draft.url);
    expect(issueTabDraft(draft.url).getState().draft.title).toBe("Keep me");

    store().switchWorkspace("second");
    openIssueTab();
    expect(current().url).toBe("/second/issues");
    useIssueOpeningStore.getState().setNewTabTarget("create");
    openIssueTab();
    expect(current().url).toMatch(/^\/second\/compose\//);
  });

  it("isolates drafts, the create dialog and workspaces, without publishing drafts to browsing history", () => {
    const dialog = useIssueDraftStore.getState().draft;
    openIssueTab();
    const first = current().url;
    const draft = issueTabDraft(first);
    draft.getState().setDraft({ description: "First", projectId: "foo" });
    openIssueTab();
    expect(current().url).not.toBe(first);
    expect(issueTabDraft(current().url).getState().draft.description).toBe("");
    store().switchWorkspace("second");
    openIssueTab();
    expect(current().url).toMatch(/^\/second\/compose\//);
    expect(issueTabDraft(current().url).getState().draft.projectId).toBeUndefined();
    expect(store().byWorkspace.acme.browsingHistory).not.toContain(first);
    expect(issueTabDraft(first).getState().draft.description).toBe("First");
    expect(useIssueDraftStore.getState().draft).toBe(dialog);
  });

  it("keeps closed drafts only in memory and persists them again on undo", async () => {
    openIssueTab();
    const { id, url } = current();
    const draft = issueTabDraft(url);
    const key = draft.persist.getOptions().name!;
    draft.getState().setDraft({ title: "Original" });
    expect(localStorage.getItem(key)).toContain("Original");
    store().closeTab(id);
    await Promise.resolve();
    expect(localStorage.getItem(key)).toBeNull();
    draft.getState().setDraft({ title: "Updated" });
    expect(localStorage.getItem(key)).toBeNull();
    store().reopenClosedTab();
    await Promise.resolve();
    expect(current().url).toBe(url);
    expect(current().id).not.toBe(id);
    expect(issueTabDraft(url).getState().draft.title).toBe("Updated");
    expect(localStorage.getItem(key)).toContain("Updated");
  });

  it("replaces only the originating history entry after navigating away and switching workspaces", () => {
    openIssueTab();
    const source = current().url;
    store().navigateActiveSession("/acme/projects");
    store().switchWorkspace("second");
    const active = current();
    replaceIssueTab("acme", source, "/acme/issues/AC-42");
    expect(current()).toBe(active);
    store().switchWorkspace("acme");
    expect(current().url).toBe("/acme/projects");
    expect(current().history.stack).toEqual(["/acme/issues/AC-42", "/acme/projects"]);
  });

  it("keeps focus on the next draft when a background or closed draft succeeds", () => {
    openIssueTab();
    const first = current();
    openIssueTab();
    const second = current();
    openIssueTab();
    const active = current();
    store().closeTab(second.id);
    replaceIssueTab("acme", first.url, "/acme/issues/AC-1");
    replaceIssueTab("acme", second.url, "/acme/issues/AC-2");
    expect(current().id).toBe(active.id);
    expect(store().byWorkspace.acme.tabs.find((t) => t.id === first.id)?.url).toBe("/acme/issues/AC-1");
    store().reopenClosedTab();
    expect(current().url).toBe("/acme/issues/AC-2");
  });

  it("forgets completed or signed-out stores even if an async callback writes late", async () => {
    openIssueTab();
    const { url } = current();
    const draft = issueTabDraft(url);
    const key = draft.persist.getOptions().name!;
    draft.getState().setDraft({ description: "private" });
    replaceIssueTab("acme", url, "/acme/issues/AC-1");
    await Promise.resolve();
    expect(current().history.stack).toEqual(["/acme/issues/AC-1"]);
    expect(localStorage.getItem(key)).toBeNull();
    openIssueTab();
    const next = issueTabDraft(current().url);
    resetAllRegisteredDrafts();
    next.getState().setDraft({ description: "late" });
    expect(issueTabDraft(current().url).getState().draft.description).toBe("");
  });
});
