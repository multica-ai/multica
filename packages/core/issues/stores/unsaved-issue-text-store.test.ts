/**
 * @vitest-environment jsdom
 */
import { beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { defaultStorage } from "../../platform/storage";

/** Another window of the app: its own memory, the same storage. */
async function openWindow() {
  vi.resetModules();
  const store = await import("./unsaved-issue-text-store");
  const { clearAllWorkspaceStorage, clearWorkspaceStorage } = await import("../../platform/storage-cleanup");
  const { resetAllRegisteredDrafts } = await import("../../drafts/cleanup-registry");
  return {
    ...store,
    clearWorkspace: (slug: string) => clearWorkspaceStorage(defaultStorage, slug),
    signOut: () => {
      resetAllRegisteredDrafts();
      clearAllWorkspaceStorage(defaultStorage);
    },
  };
}

const storedKeys = () => defaultStorage.keys!().filter((key) => key.startsWith("multica_unsaved_issue_text"));

// Two issues, each in a workspace of its own.
const ONE_TITLE = "multica_unsaved_issue_text:acme:issue-1:title";
const ONE_DESCRIPTION = "multica_unsaved_issue_text:acme:issue-1:description";
const TWO_TITLE = "multica_unsaved_issue_text:acme-two:issue-2:title";
const TWO_DESCRIPTION = "multica_unsaved_issue_text:acme-two:issue-2:description";
const TITLE = { text: "My title", base: "Title" };
const DESCRIPTION = { text: "My description", base: "Description", baseRevision: 4, attachmentIds: ["a-1"], failed: true };

// Loading everything the first time can outlast a test on a busy machine.
beforeAll(openWindow, 60_000);
beforeEach(() => window.localStorage.clear());

describe("unsaved issue text", () => {
  it("keeps what several windows leave behind", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText(ONE_TITLE, TITLE);
    two.setUnsavedIssueText(TWO_DESCRIPTION, DESCRIPTION);
    two.setUnsavedIssueText(ONE_DESCRIPTION, DESCRIPTION);

    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText(ONE_TITLE)).toEqual(TITLE);
    expect(reloaded.getUnsavedIssueText(ONE_DESCRIPTION)).toEqual(DESCRIPTION);
    expect(reloaded.getUnsavedIssueText(TWO_DESCRIPTION)).toEqual(DESCRIPTION);
  });

  it("clears one field without touching what another window kept", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText(ONE_TITLE, TITLE);
    two.setUnsavedIssueText(ONE_DESCRIPTION, DESCRIPTION);
    one.setUnsavedIssueText(ONE_TITLE, null);

    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText(ONE_TITLE)).toBeUndefined();
    expect(reloaded.getUnsavedIssueText(ONE_DESCRIPTION)).toEqual(DESCRIPTION);
  });

  it("loses only the text of a workspace that is cleared", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText(ONE_TITLE, TITLE);
    one.setUnsavedIssueText(ONE_DESCRIPTION, DESCRIPTION);
    two.setUnsavedIssueText(TWO_TITLE, TITLE);
    one.clearWorkspace("acme");

    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText(ONE_TITLE)).toBeUndefined();
    expect(reloaded.getUnsavedIssueText(ONE_DESCRIPTION)).toBeUndefined();
    expect(reloaded.getUnsavedIssueText(TWO_TITLE)).toEqual(TITLE);
  });

  it("leaves nothing behind after signing out, another window's text included", async () => {
    const one = await openWindow();
    const two = await openWindow();
    one.setUnsavedIssueText(ONE_TITLE, TITLE);
    two.setUnsavedIssueText(TWO_DESCRIPTION, DESCRIPTION);
    expect(storedKeys()).toEqual([ONE_TITLE, TWO_DESCRIPTION]);
    one.signOut();

    expect(one.getUnsavedIssueText(ONE_TITLE)).toBeUndefined();
    expect(storedKeys()).toEqual([]);
    const reloaded = await openWindow();
    expect(reloaded.getUnsavedIssueText(TWO_DESCRIPTION)).toBeUndefined();
  });

  it("still works in memory when the browser blocks storage", async () => {
    const storage = Object.getOwnPropertyDescriptor(globalThis, "localStorage")!;
    Object.defineProperty(globalThis, "localStorage", {
      configurable: true,
      get: () => { throw new DOMException("denied", "SecurityError"); },
    });
    try {
      expect(storedKeys).toThrow("denied");
      const { getUnsavedIssueText, setUnsavedIssueText } = await openWindow();
      setUnsavedIssueText(ONE_TITLE, TITLE);
      expect(getUnsavedIssueText(ONE_TITLE)).toEqual(TITLE);
      setUnsavedIssueText(ONE_TITLE, null);
      expect(getUnsavedIssueText(ONE_TITLE)).toBeUndefined();
    } finally {
      Object.defineProperty(globalThis, "localStorage", storage);
    }
  });

  it("starts empty when what is stored cannot be read", async () => {
    window.localStorage.setItem(ONE_TITLE, "{");
    window.localStorage.setItem(TWO_TITLE, "null");
    const { getUnsavedIssueText } = await openWindow();
    expect(getUnsavedIssueText(ONE_TITLE)).toBeUndefined();
    expect(getUnsavedIssueText(TWO_TITLE)).toBeUndefined();
  });
});
