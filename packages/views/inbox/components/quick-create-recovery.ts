import { api } from "@multica/core/api";
import { attachmentToDraftUpload, type DraftUpload } from "@multica/core/drafts";
import { useModalStore } from "@multica/core/modals";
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
 */
async function loadRecoveryAttachments(ids: string[]): Promise<DraftUpload[]> {
  const loaded = await Promise.all(ids.map((id) => api.getAttachment(id).catch(() => null)));
  return loaded
    .filter((a): a is NonNullable<typeof a> => !!a && !!a.id)
    .map(attachmentToDraftUpload);
}

/**
 * The agent create dialog labels the parent chip from
 * `parent_issue_identifier` only, so look the identifier up for a recovered
 * `parent_issue_id`. If the parent can no longer be read, the chip stays
 * unlabelled but the sub-issue link itself is kept.
 */
async function loadParentIdentifier(details: InboxDetails): Promise<string | undefined> {
  const fields = quickCreateRecoveryFields(details);
  const parentId = fields.parent_issue_id;
  if (typeof parentId !== "string") return undefined;
  try {
    const parent = await api.getIssue(parentId);
    return parent?.identifier || undefined;
  } catch {
    return undefined;
  }
}

type RecoveryExtras = { attachments: DraftUpload[]; parentIdentifier?: string };

async function loadRecoveryExtras(details: InboxDetails): Promise<RecoveryExtras> {
  const [attachments, parentIdentifier] = await Promise.all([
    loadRecoveryAttachments(quickCreateRecoveryAttachmentIds(details)),
    loadParentIdentifier(details),
  ]);
  return { attachments, parentIdentifier };
}

function needsLookup(details: InboxDetails): boolean {
  return (
    quickCreateRecoveryAttachmentIds(details).length > 0 ||
    typeof quickCreateRecoveryFields(details).parent_issue_id === "string"
  );
}

function parentIdentifierField(extras: RecoveryExtras): Record<string, unknown> {
  return extras.parentIdentifier ? { parent_issue_identifier: extras.parentIdentifier } : {};
}

/** "Submit again": reopen the agent create dialog with the original request. */
export function resubmitQuickCreate(item: InboxItem): void {
  const details = detailsOf(item);
  // Without attachments or a parent the dialog opens right away, as it always has.
  if (!needsLookup(details)) {
    openResubmit(details, { attachments: [] });
    return;
  }
  void loadRecoveryExtras(details).then((extras) => openResubmit(details, extras));
}

function openResubmit(details: InboxDetails, extras: RecoveryExtras): void {
  const attachments = extras.attachments;
  const actor = quickCreateRecoveryActor(details);
  useModalStore.getState().open("quick-create-issue", {
    isolated_draft: true,
    prompt: promptOf(details),
    ...quickCreateRecoveryFields(details),
    ...parentIdentifierField(extras),
    ...(actor ? { [`${actor.kind}_id`]: actor.id } : {}),
    ...(attachments.length > 0 ? { initial_attachments: attachments } : {}),
  });
}

/**
 * "Open full form": open the manual create dialog in an isolated draft seeded
 * with the original request, so it neither overwrites an unsent draft nor
 * inherits fields from one (#12639).
 */
export function openQuickCreateFullForm(item: InboxItem): void {
  const details = detailsOf(item);
  if (!needsLookup(details)) {
    openFullForm(details, { attachments: [] });
    return;
  }
  void loadRecoveryExtras(details).then((extras) => openFullForm(details, extras));
}

function openFullForm(details: InboxDetails, extras: RecoveryExtras): void {
  const attachments = extras.attachments;
  const actor = quickCreateRecoveryActor(details);
  useModalStore.getState().open("create-issue", {
    isolated_draft: true,
    initial_description: promptOf(details),
    ...quickCreateRecoveryFields(details),
    ...parentIdentifierField(extras),
    ...(actor ? { assignee_type: actor.kind, assignee_id: actor.id } : {}),
    ...(attachments.length > 0 ? { initial_attachments: attachments } : {}),
  });
}
