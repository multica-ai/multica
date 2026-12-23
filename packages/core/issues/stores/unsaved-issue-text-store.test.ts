/**
 * @vitest-environment jsdom
 */
import { beforeEach, describe, expect, it, vi } from "vitest";

/** Another window of the app: its own memory, the same storage. */
async function openWindow() {
  vi.resetModules();
  const store = await import("./unsaved-issue-text-store");
  const { clearAllWorkspaceStorage } = await import("../../platform/storage-cleanup");
  const { resetAllRegisteredDrafts } = await import("../../drafts/cleanup-registry");
  const { defaultStorage } = await import("../../platform/storage");
  return {
    ...store,
    signOut: () => {
      resetAllRegisteredDrafts();
      clearAllWorkspaceStorage(defaultStorage);
    },
  };
}

const TITLE = { text: "My title", base: "Title" };
const DESCRIPTION = { text: "My description", base: "Description", baseRevision: 4, attachmentIds: ["a-1"], failed: true };

beforeEach(() => window.localStorage.clear());

describe("unsaved issue text", () => {
  it("keeps what several windows leave behind", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText("issue-1", "title", TITLE);
    two.setUnsavedIssueText("issue-2", "description", DESCRIPTION);
    two.setUnsavedIssueText("issue-1", "description", DESCRIPTION);

    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText("issue-1", "title")).toEqual(TITLE);
    expect(reloaded.getUnsavedIssueText("issue-1", "description")).toEqual(DESCRIPTION);
    expect(reloaded.getUnsavedIssueText("issue-2", "description")).toEqual(DESCRIPTION);
  });

  it("clears one field without touching what another window kept", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText("issue-1", "title", TITLE);
    two.setUnsavedIssueText("issue-1", "description", DESCRIPTION);
    one.setUnsavedIssueText("issue-1", "title", null);

    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText("issue-1", "title")).toBeUndefined();
    expect(reloaded.getUnsavedIssueText("issue-1", "description")).toEqual(DESCRIPTION);
  });

  it("leaves nothing behind after signing out, another window's text included", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText("issue-1", "title", TITLE);
    two.setUnsavedIssueText("issue-2", "description", DESCRIPTION);
    one.signOut();

    expect(one.getUnsavedIssueText("issue-1", "title")).toBeUndefined();
    expect(Object.keys(window.localStorage).filter((key) => key.includes("unsaved_issue_text"))).toEqual([]);
    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText("issue-2", "description")).toBeUndefined();
  });

  it("still works in memory when the browser blocks storage", async () => {
    const blocked = vi.spyOn(window, "localStorage", "get").mockImplementation(() => { throw new DOMException("denied", "SecurityError"); });
    try {
      const { getUnsavedIssueText, setUnsavedIssueText } = await openWindow();
      setUnsavedIssueText("issue-1", "title", TITLE);
      expect(getUnsavedIssueText("issue-1", "title")).toEqual(TITLE);
      setUnsavedIssueText("issue-1", "title", null);
      expect(getUnsavedIssueText("issue-1", "title")).toBeUndefined();
    } finally {
      blocked.mockRestore();
    }
  });

  it("starts empty when what is stored cannot be read", async () => {
    window.localStorage.setItem("multica_unsaved_issue_text:issue-1:title", "{");
    window.localStorage.setItem("multica_unsaved_issue_text:issue-2:title", "null");
    const { getUnsavedIssueText } = await openWindow();
    expect(getUnsavedIssueText("issue-1", "title")).toBeUndefined();
    expect(getUnsavedIssueText("issue-2", "title")).toBeUndefined();
  });
});
