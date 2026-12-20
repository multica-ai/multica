import { api, ApiError } from "@multica/core/api";
import { attachmentToDraftUpload, type DraftUpload } from "@multica/core/drafts";
import { useModalStore } from "@multica/core/modals";
import { getCurrentWsId } from "@multica/core/platform";
import type { InboxItem } from "@multica/core/types";
import {
  quickCreateRecoveryActor,
  quickCreateRecoveryAttachmentIds,
  quickCreateRecoveryFields,
} from "./quick-create-failed-notice";

type InboxDetails = Record<string, unknown>;

function detailsOf(item: InboxItem): InboxDetails {
  return (item.details ?? {}) as InboxDetails;
}

function promptOf(details: InboxDetails): string {
  const prompt = details.original_prompt;
  return typeof prompt === "string" ? prompt : "";
}

/**
 * Loads the original request's attachments so the recovery dialog can start
 * with them in its isolated draft. An attachment that can no longer be read
 * (deleted, or no longer visible) is skipped rather than blocking recovery.
 * A transient failure must not open a draft that silently omits an upload.
 */
async function loadRecoveryAttachments(ids: string[]): Promise<DraftUpload[]> {
  const loaded = await Promise.all(ids.map(async (id) => {
    try {
      const attachment = await api.getAttachment(id);
      // Lenient API parsing can return an empty fallback for malformed data.
      // That is not proof that the original upload was deleted or hidden.
      if (attachment.id !== id) throw new Error("Original attachment metadata is unavailable");
      return attachment;
    } catch (error: unknown) {
      if (error instanceof ApiError && (error.status === 403 || error.status === 404)) return null;
      throw error;
    }
  }));
  return loaded
    .filter((a): a is NonNullable<typeof a> => !!a && !!a.id)
    .map(attachmentToDraftUpload);
}

type ParentLookup = { parentIdentifier?: string; parentGone?: boolean };

/**
 * The agent create dialog labels the parent chip from
 * `parent_issue_identifier` only, so look the identifier up for a recovered
 * `parent_issue_id`. A parent that was deleted or is no longer visible
 * (404/403) is dropped, because the server would reject the create. On any
 * other error the sub-issue link is kept and the chip stays unlabelled.
 */
async function loadParent(details: InboxDetails): Promise<ParentLookup> {
  const parentId = quickCreateRecoveryFields(details).parent_issue_id;
  if (typeof parentId !== "string") return {};
  try {
    const parent = await api.getIssue(parentId);
    return { parentIdentifier: parent?.identifier || undefined };
  } catch (err) {
    const gone = err instanceof ApiError && (err.status === 404 || err.status === 403);
    return gone ? { parentGone: true } : {};
  }
}

type RecoveryExtras = ParentLookup & { attachments: DraftUpload[] };

async function loadRecoveryExtras(details: InboxDetails): Promise<RecoveryExtras> {
  const [attachments, parent] = await Promise.all([
    loadRecoveryAttachments(quickCreateRecoveryAttachmentIds(details)),
    loadParent(details),
  ]);
  return { attachments, ...parent };
}

function needsLookup(details: InboxDetails): boolean {
  return (
    quickCreateRecoveryAttachmentIds(details).length > 0 ||
    typeof quickCreateRecoveryFields(details).parent_issue_id === "string"
  );
}

/** The original request's fields, minus a parent that no longer exists. */
function recoveredFields(details: InboxDetails, extras: RecoveryExtras): Record<string, unknown> {
  const fields = quickCreateRecoveryFields(details);
  if (extras.parentGone) delete fields.parent_issue_id;
  if (extras.parentIdentifier) fields.parent_issue_identifier = extras.parentIdentifier;
  return fields;
}

// Bumped on every recovery click. The lookups are async, so only the latest
// click may open a dialog, and only while its workspace is still current: a
// double click or a workspace switch must not open a stale one.
let latestRecovery = 0;

function recover(
  item: InboxItem,
  open: (details: InboxDetails, extras: RecoveryExtras) => void,
  onError: () => void,
): void {
  const details = detailsOf(item);
  const run = ++latestRecovery;
  // Without attachments or a parent the dialog opens right away, as it always has.
  if (!needsLookup(details)) {
    open(details, { attachments: [] });
    return;
  }
  void loadRecoveryExtras(details).then((extras) => {
    if (run !== latestRecovery || getCurrentWsId() !== item.workspace_id) return;
    open(details, extras);
  }).catch(() => {
    if (run !== latestRecovery || getCurrentWsId() !== item.workspace_id) return;
    onError();
  });
}

/** "Submit again": reopen the agent create dialog with the original request. */
export function resubmitQuickCreate(item: InboxItem, onError: () => void): void {
  recover(item, openResubmit, onError);
}

function openResubmit(details: InboxDetails, extras: RecoveryExtras): void {
  const attachments = extras.attachments;
  const actor = quickCreateRecoveryActor(details);
  useModalStore.getState().open("quick-create-issue", {
    isolated_draft: true,
    prompt: promptOf(details),
    ...recoveredFields(details, extras),
    ...(actor ? { [`${actor.kind}_id`]: actor.id } : {}),
    ...(attachments.length > 0 ? { initial_attachments: attachments } : {}),
  });
}

/**
 * "Open full form": open the manual create dialog in an isolated draft seeded
 * with the original request, so it neither overwrites an unsent draft nor
 * inherits fields from one (#12639).
 */
export function openQuickCreateFullForm(item: InboxItem, onError: () => void): void {
  recover(item, openFullForm, onError);
}

function openFullForm(details: InboxDetails, extras: RecoveryExtras): void {
  const attachments = extras.attachments;
  const actor = quickCreateRecoveryActor(details);
  useModalStore.getState().open("create-issue", {
    isolated_draft: true,
    initial_description: promptOf(details),
    ...recoveredFields(details, extras),
    ...(actor ? { assignee_type: actor.kind, assignee_id: actor.id } : {}),
    ...(attachments.length > 0 ? { initial_attachments: attachments } : {}),
  });
}
