import { createDraftStore } from "../../drafts/create-draft-store";

export type IssueTextField = "title" | "description";

/** Title or description text the server has not accepted yet. */
export interface UnsavedIssueText {
  text: string;
  /** The server's text this edit started from. */
  base: string;
  /** The issue's `description_revision` when its text was `base`, if known. */
  baseRevision?: number;
  attachmentIds?: string[];
  /** A save of it failed, rather than being on its way for the first time. */
  failed?: boolean;
  /** Another edit could not be merged with this one; the user picks one. */
  conflict?: boolean;
}

type UnsavedIssueTexts = Record<string, Partial<Record<IssueTextField, UnsavedIssueText>>>;

/**
 * Issue text whose save failed, is waiting for a connection, or had not
 * finished when the page closed. It stays on this device until it is saved or
 * the user discards it. A save that goes through never writes here.
 */
export const useUnsavedIssueTextStore = createDraftStore<{ entries: UnsavedIssueTexts }>({
  storageKey: "multica_unsaved_issue_text",
  emptyData: { entries: {} },
  hasMeaningful: (data) => Object.keys(data.entries).length > 0,
  // Issue ids are unique everywhere, and a save can fail after its workspace
  // was left, when a per-workspace store would file the text under another.
  workspaceScoped: false,
});

export function getUnsavedIssueText(issueId: string, field: IssueTextField): UnsavedIssueText | undefined {
  return useUnsavedIssueTextStore.getState().draft.entries[issueId]?.[field];
}

export function setUnsavedIssueText(issueId: string, field: IssueTextField, value: UnsavedIssueText | null) {
  const { draft, setDraft } = useUnsavedIssueTextStore.getState();
  if (!value && !draft.entries[issueId]?.[field]) return;
  const { [field]: _replaced, ...rest } = draft.entries[issueId] ?? {};
  const fields = value ? { ...rest, [field]: value } : rest;
  const { [issueId]: _issue, ...others } = draft.entries;
  try {
    setDraft({ entries: Object.keys(fields).length > 0 ? { ...others, [issueId]: fields } : others });
  } catch {
    // Browser storage is full. The text is still in memory, so it survives
    // everything but a reload.
  }
}
