import { create } from "zustand";
import { registerDraftCleanup } from "../../drafts/cleanup-registry";
import { defaultStorage } from "../../platform/storage";

export type IssueTextField = "title" | "description";

/** Title or description text the server has not accepted yet. */
export interface UnsavedIssueText {
  text: string;
  /** The server's text this edit started from. */
  base: string;
  /** The issue's `description_revision` when its text was `base`, if known. */
  baseRevision?: number;
  /** Text of an earlier save nobody confirmed. Finding it on the server is not
   *  someone else's change. */
  unconfirmed?: string;
  attachmentIds?: string[];
  /** A save of it failed, rather than being on its way for the first time. */
  failed?: boolean;
  /** Another edit could not be merged with this one; the user picks one. */
  conflict?: boolean;
}

const STORAGE_KEY = "multica_unsaved_issue_text";

/**
 * Names one text, in memory and in storage. It holds the workspace the edit was
 * made in: a save can fail after that was left, and clearing a workspace must
 * not take the text of another one.
 */
export const issueTextKey = (workspaceSlug: string, issueId: string, field: IssueTextField) =>
  `${STORAGE_KEY}:${workspaceSlug}:${issueId}:${field}`;

function storedKeys(): string[] {
  try {
    return defaultStorage.keys?.().filter((key) => key.startsWith(`${STORAGE_KEY}:`)) ?? [];
  } catch {
    // The browser blocks storage. Text is then kept in memory only.
    return [];
  }
}

function readStored(): Record<string, UnsavedIssueText> {
  const entries: Record<string, UnsavedIssueText> = {};
  for (const key of storedKeys()) {
    try {
      const entry = JSON.parse(defaultStorage.getItem(key) ?? "null") as Partial<UnsavedIssueText> | null;
      if (typeof entry?.text === "string" && typeof entry.base === "string") entries[key] = entry as UnsavedIssueText;
    } catch {
      // Unreadable, so there is no text to offer.
    }
  }
  return entries;
}

/**
 * Issue text whose save failed, is waiting for a connection, or had not
 * finished when the page closed. It stays on this device until it is saved or
 * the user discards it. A save that goes through never writes here.
 *
 * Every title and description has a storage key of its own. Windows share the
 * storage but not this memory, and closing the app makes them all write at
 * once, so one key for everything would keep only what the last one knew.
 */
const useUnsavedIssueTextStore = create<{ entries: Record<string, UnsavedIssueText> }>(() => ({ entries: readStored() }));

registerDraftCleanup({
  storageKey: STORAGE_KEY,
  workspaceScoped: true,
  resetInMemory: () => useUnsavedIssueTextStore.setState({ entries: {} }),
});

export function useUnsavedIssueText(key: string): UnsavedIssueText | undefined {
  return useUnsavedIssueTextStore((s) => s.entries[key]);
}

export function getUnsavedIssueText(key: string): UnsavedIssueText | undefined {
  return useUnsavedIssueTextStore.getState().entries[key];
}

export function setUnsavedIssueText(key: string, value: UnsavedIssueText | null) {
  const { [key]: current, ...others } = useUnsavedIssueTextStore.getState().entries;
  if (!value && !current) return;
  useUnsavedIssueTextStore.setState({ entries: value ? { ...others, [key]: value } : others });
  try {
    if (value) defaultStorage.setItem(key, JSON.stringify(value));
    else defaultStorage.removeItem(key);
  } catch {
    // Browser storage is full or blocked. The text is still in memory, so it survives
    // everything but a reload.
  }
}
