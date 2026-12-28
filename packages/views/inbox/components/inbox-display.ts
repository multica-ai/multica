import { inboxItemTarget } from "@multica/core/inbox/group";
import { inboxRowKey } from "@multica/core/inbox/open-row";
import { issueRouteRef, type IssueRouteRef, type WorkspacePaths } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { inboxTabHref, type InboxTab } from "./inbox-view";

function singleLine(value: string | null | undefined): string {
  return (value ?? "").replace(/\s+/g, " ").trim();
}

function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

export function stripQuickCreatePrefix(title: string, identifier?: string): string {
  const normalized = singleLine(title);
  if (!normalized) return "";

  if (identifier) {
    const exactPrefix = new RegExp(
      `^Created\\s+${escapeRegExp(identifier)}:\\s*`,
      "i",
    );
    const withoutExactPrefix = normalized.replace(exactPrefix, "");
    if (withoutExactPrefix !== normalized) return withoutExactPrefix.trim();
  }

  return normalized.replace(/^Created\s+[A-Z][A-Z0-9]*-\d+:\s*/i, "").trim();
}

/**
 * The kind of a Telepathy inbox item: the `kind` detail when the server sent
 * one, else read from the severity the server gives each kind (an ask needs
 * the person, a share only informs them). Null when neither says.
 */
export function telepathyInboxKind(item: Pick<InboxItem, "type" | "details" | "severity">): "ask" | "share" | null {
  if (item.type !== "telepathy") return null;
  const kind = item.details?.kind;
  if (kind === "ask" || kind === "share") return kind;
  if (item.severity === "action_required") return "ask";
  if (item.severity === "info") return "share";
  return null;
}

// The issue's current title when the server sent one, else the snapshot the
// notification was written with. Issue-backed notification titles are that
// issue's title, so a rename must not wait for the next notification.
function currentTitle(item: InboxItem): string {
  return item.issue_title || item.title;
}

export function getInboxDisplayTitle(item: InboxItem): string {
  const details = item.details ?? {};

  if (item.type === "quick_create_done") {
    // The live issue title never carries the "Created MUL-1:" wrapper; only
    // the notification snapshot does, so clean just the fallback.
    const issueTitle = singleLine(item.issue_title);
    if (issueTitle) return issueTitle;
    const cleanedTitle = stripQuickCreatePrefix(item.title, details.identifier);
    if (cleanedTitle) return cleanedTitle;

    const prompt = singleLine(details.original_prompt);
    if (prompt) return prompt;
  }

  if (isQuickCreateOutcome(item.type)) {
    // The whole prompt can run to a thousand characters; a title
    // (tab name, delete dialog, kept-row toast) only needs enough to tell
    // which request it was. CSS truncation alone did not cover those surfaces.
    const prompt = truncateTitle(singleLine(details.original_prompt));
    if (prompt) return prompt;
  }

  return currentTitle(item);
}

/** Longest quick-create prompt shown as a notification title. */
export const QUICK_CREATE_TITLE_MAX = 80;

function truncateTitle(value: string): string {
  const chars = Array.from(value);
  if (chars.length <= QUICK_CREATE_TITLE_MAX) return value;
  return `${chars.slice(0, QUICK_CREATE_TITLE_MAX).join("").trimEnd()}…`;
}

/** The raw runtime error of a failed quick-create. */
export function getQuickCreateFailureTechnicalDetail(item: InboxItem): string {
  const details = item.details ?? {};
  return (details.error || item.body || "").trim();
}

/** Longest failure reason shown inline instead of under "Technical details". */
export const QUICK_CREATE_REASON_MAX = 160;

/**
 * The failure reason when it is one short line a person can read, such as
 * "an active issue already exists: JKY-30". Multi-line or long output (stack
 * traces) returns "" and stays folded under "Technical details", as does any
 * error carrying a stderr tail: the daemon joins one onto a single line
 * ("…; codex stderr: …"), so length alone does not catch it.
 */
export function getQuickCreateFailureReason(item: InboxItem): string {
  const detail = getQuickCreateFailureTechnicalDetail(item);
  if (!detail || /[\r\n]/.test(detail) || /\bstderr:/i.test(detail)) return "";
  return Array.from(detail).length <= QUICK_CREATE_REASON_MAX ? detail : "";
}

/**
 * The two non-success quick-create outcomes. They share a row shape (original
 * prompt + recovery affordance) but must never share failure wording: the
 * unconfirmed outcome means we could not verify the result, not that it failed.
 */
export function isQuickCreateOutcome(type: InboxItem["type"]): boolean {
  return type === "quick_create_failed" || type === "quick_create_unconfirmed";
}

export function isAutopilotQuotaNotice(type: InboxItem["type"]): boolean {
  return type === "autopilot_quota_exceeded";
}

/**
 * Limit notices whose stored title is English fallback copy; the reader's
 * locale titles them from the type instead.
 */
export function isQuotaNotice(type: InboxItem["type"]): boolean {
  return type === "autopilot_quota_exceeded" || type === "app_tool_calls_quota_exceeded";
}

export function getQuickCreateOutcomeDetail(item: InboxItem): string {
  const details = item.details ?? {};
  return singleLine(details.error) || singleLine(item.body);
}

/**
 * Which row the detail pane renders while its selection lags the list's.
 *
 * The pane's key is deferred (`useDeferredValue`) so mounting the issue
 * detail runs at transition priority instead of blocking the click, which
 * means there is a window where the list highlight has already moved and the
 * pane has not. Normally the pane should keep showing the row it is still on
 * — that is the whole point, and it is what the progress bar is covering.
 *
 * The exception is a stale key that no longer resolves: archive advances the
 * selection to the neighbour and drops the actioned row in the same commit,
 * so there is nothing left to hold. Rendering the miss would blink the empty
 * state between the two issues, so that case jumps straight to the live
 * selection instead.
 */
export function resolveDetailItem(
  visibleItems: InboxItem[],
  selectedKey: string,
  detailKey: string,
): InboxItem | null {
  const byKey = (key: string) =>
    visibleItems.find((i) => (i.issue_id ?? i.id) === key) ?? null;
  const deferred = detailKey ? byKey(detailKey) : null;
  if (deferred) return deferred;
  // No stale row to hold: either the pane is empty (nothing selected yet) or
  // the row it was on is gone. Only the second case falls forward.
  if (!detailKey || detailKey === selectedKey) return null;
  return selectedKey ? byKey(selectedKey) : null;
}

/**
 * How a notification addresses its issue in a link: the identifier when the
 * server sent one, so the issue route opens without rewriting its URL (a
 * rewrite mounts the whole issue page again on web), else the UUID.
 */
export function inboxIssueRef(item: Pick<InboxItem, "issue_identifier">, issueId: string): IssueRouteRef {
  return issueRouteRef({ id: issueId, identifier: item.issue_identifier });
}

/** A notification's issue on its own page, at the comment, run or app request it is about. */
export function inboxItemIssueHref(p: Pick<WorkspacePaths, "issueDetail">, item: InboxItem, issueId: string): string {
  const { commentId, appRequestId } = inboxItemTarget(item);
  const hash = appRequestId ? `#app-request-${appRequestId}` : commentId ? `#comment-${commentId}` : "";
  return `${p.issueDetail(inboxIssueRef(item, issueId))}${hash}`;
}

/**
 * Where a notification row leads: the Inbox page with it open, on `tab`. The
 * page lands on the comment or app request the notification is about, and
 * the issue's own page is one click away from there.
 */
export function inboxRowHref(p: WorkspacePaths, item: InboxItem, tab: InboxTab = "inbox"): string {
  return inboxTabHref(p, tab, inboxRowKey(item));
}
