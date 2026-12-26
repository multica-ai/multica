import type { IssueAssigneeType, IssuePriority, IssueStatus } from "./issue";

export type InboxSeverity = "action_required" | "attention" | "info";

export type InboxItemType =
  | "issue_assigned"
  | "issue_subscribed"
  // Personal snooze reminder created from outside the inbox (MUL-11141).
  | "issue_snoozed"
  // A new issue in a project the recipient subscribes to.
  | "issue_created"
  | "unassigned"
  | "assignee_changed"
  | "status_changed"
  | "priority_changed"
  | "start_date_changed"
  | "due_date_changed"
  | "new_comment"
  | "mentioned"
  // A new comment in a doc discussion the recipient wrote in, or one that
  // mentions them. Details carry doc_id, thread_id and the quoted text.
  | "doc_comment"
  | "doc_mentioned"
  | "task_failed"
  | "reaction_added"
  // No longer written, but older servers wrote them and those rows remain;
  // keep their labels and filter groups so history still reads and filters.
  | "review_requested"
  | "task_completed"
  | "agent_blocked"
  | "agent_completed"
  | "quick_create_done"
  | "quick_create_failed"
  // Quick create whose outcome could not be verified. Distinct from
  // quick_create_failed because it must NOT be rendered with failure framing:
  // the issue may actually have been created.
  | "quick_create_unconfirmed"
  // Quick create that was cancelled before creating an issue; carries the
  // original prompt and fields so the requester can resubmit.
  | "quick_create_cancelled"
  // System notifications are intentionally issue-less. Keep them in the
  // same Inbox model so read/archive/realtime behavior remains consistent.
  | "autopilot_paused"
  | "autopilot_quota_exceeded"
  // The workspace used its monthly app tool calls; sent to owners and admins.
  | "app_tool_calls_quota_exceeded"
  // Sub-issues of an issue assigned to the recipient closed (the child_done
  // system rule notifies a member assignee instead of waking an agent).
  | "children_done"
  | "blockers_done"
  // A workspace owner added themselves to a private project the recipient is
  // a member of. Issue-less: details carry project_id, project_title and
  // joined_by (the owner's name).
  | "project_owner_joined"
  // Connected Apps (MUL-8516): an agent waits on the recipient to confirm an
  // app call, or to connect their account.
  | "app_action_requested"
  | "agent_question"
  // Dismissed without an answer. The existing personal action stays in Inbox.
  | "question_follow_up"
  | "app_action_reminder"
  | "app_connect_requested"
  | "app_action_result";

/**
 * One workspace's unread inbox count in the cross-workspace summary
 * (`GET /api/inbox/unread-summary`). The sidebar uses this to light a dot on
 * the workspace switcher when a workspace OTHER than the active one has
 * unread items.
 */
export interface InboxWorkspaceUnread {
  workspace_id: string;
  count: number;
}

/**
 * Outcome of restoring a notification: `count` covers its issue's whole group,
 * and is null when the server did not say.
 */
export interface InboxUnarchiveResult {
  archived: boolean;
  count: number | null;
}

export interface InboxItem {
  id: string;
  workspace_id: string;
  recipient_type: "member" | "agent";
  recipient_id: string;
  actor_type: "member" | "agent" | "system" | null;
  actor_id: string | null;
  type: InboxItemType;
  severity: InboxSeverity;
  issue_id: string | null;
  /**
   * The linked issue's identifier (MUL-123). Links use it so they open the
   * canonical issue URL directly; a UUID URL is rewritten after load, which
   * mounts the issue page twice on web. Absent on older servers.
   */
  issue_identifier?: string | null;
  title: string;
  body: string | null;
  issue_status: IssueStatus | null;
  /**
   * Current priority of the linked issue. Optional so an installed Desktop
   * client remains compatible with an older backend that predates this Inbox
   * projection; null also covers notifications without a linked issue.
   */
  issue_priority?: IssuePriority | null;
  /**
   * The linked issue's fields the inbox filters match on. Optional for the
   * same reason as `issue_priority`; a server that has them always sends
   * `issue_label_ids` as an array.
   */
  issue_project_id?: string | null;
  issue_assignee_type?: IssueAssigneeType | null;
  issue_assignee_id?: string | null;
  issue_due_date?: string | null;
  issue_label_ids?: string[] | null;
  /**
   * Current title of the linked issue. `title` is a snapshot taken when the
   * notification was written and goes stale once the issue is renamed.
   * Optional for the same older-backend reason as `issue_priority`.
   */
  issue_title?: string | null;
  read: boolean;
  archived: boolean;
  created_at: string;
  details: Record<string, string> | null;
  /**
   * Archived rows only: `details.comment_id` is the newest comment another
   * notification on the issue points at, because this one points at none.
   * Absent on older servers, which do not tell the two apart.
   */
  comment_id_borrowed?: boolean;
  /**
   * When the issue came back from a snooze. A listed row only carries a time
   * that has passed: a snoozed issue is left out of the list until then.
   * Absent on servers that predate snooze.
   */
  snoozed_until?: string | null;
  /** When that snooze began. */
  snoozed_at?: string | null;
  /**
   * When the viewer put an agent to work on the issue after this row arrived,
   * which settles what it asked of them. Absent on servers that do not record it.
   */
  settled_at?: string | null;
  /**
   * When a handoff the viewer followed live became its request's result: it is
   * news since then, not since `created_at`. Absent on servers that do not record it.
   */
  result_at?: string | null;
  /**
   * Whether a failed/cancelled quick-create carrying a source context can
   * still be retried in place. `false` once retried, attached, or cleaned up;
   * omitted on older servers or unrelated rows.
   */
  source_context_retry_available?: boolean | null;
}

const QUICK_CREATE_FILE_CARD_RE = /!file\[((?:\\.|[^\]\\\r\n])*)\]\(([^)\r\n]+)\)/g;
const QUICK_CREATE_IMAGE_RE = /!\[((?:\\.|[^\]\\\r\n])*)\]\(([^)\r\n]+)\)/g;

function unescapeMarkdownPreviewLabel(value: string): string {
  return value.replace(/\\([\\[\]()])/g, "$1").trim();
}

function previewFilenameFromUrl(rawUrl: string): string {
  const token = rawUrl.trim().split(/\s+/, 1)[0] ?? "";
  const pathOnly = token.split(/[?#]/, 1)[0] ?? "";
  const segment = pathOnly.slice(pathOnly.lastIndexOf("/") + 1);
  if (!segment) return "";
  let decoded = segment;
  try {
    decoded = decodeURIComponent(segment);
  } catch {
    // Keep the raw segment if percent-decoding fails on malformed input.
  }
  const normalized = decoded.trim();
  if (!normalized || normalized.toLowerCase() === "download") return "";
  return normalized;
}

/**
 * Replaces serialized attachment/image markdown (`!file[name](url)` and
 * `![alt](url)`) with readable single-line filename labels for notification
 * row/hover previews without modifying stored `details.original_prompt`.
 */
export function formatQuickCreatePromptPreview(prompt: string | null | undefined): string {
  const raw = prompt ?? "";
  if (!raw || (!raw.includes("!file[") && !raw.includes("!["))) {
    return raw;
  }
  const formatAttachment = (label: string, url: string): string => {
    const name = unescapeMarkdownPreviewLabel(label) || previewFilenameFromUrl(url);
    return name ? `📎 ${name}` : "";
  };
  return raw
    .replace(QUICK_CREATE_FILE_CARD_RE, (_, label: string, url: string) => formatAttachment(label, url))
    .replace(QUICK_CREATE_IMAGE_RE, (_, alt: string, url: string) => formatAttachment(alt, url));
}

/**
 * Non-success quick-create outcomes. They share a row shape (original
 * prompt + recovery affordance) while keeping failure, cancellation, and
 * unconfirmed wording distinct.
 */
export function isQuickCreateOutcome(type: InboxItemType): boolean {
  return (
    type === "quick_create_failed" ||
    type === "quick_create_cancelled" ||
    type === "quick_create_unconfirmed"
  );
}

/**
 * Quick-create outcomes confirmed not to have created an issue, so in-place
 * retry and resubmit actions are safe without risking a duplicate.
 * Deliberately excludes `quick_create_unconfirmed`.
 */
export function isQuickCreateRetryableOutcome(type: InboxItemType): boolean {
  return type === "quick_create_failed" || type === "quick_create_cancelled";
}

/** One snoozed issue in the viewer's inbox (`GET /api/inbox/snoozed`). */
export interface SnoozedInboxIssue {
  issue_id: string;
  /** The issue's identifier (MUL-123) to link to; absent from older servers. */
  issue_identifier?: string | null;
  /** The issue's title and status; absent from older servers, which leave the row to fetch the issue. */
  issue_title?: string | null;
  issue_status?: IssueStatus | null;
  /** The issue's newest notification: the id the snooze endpoints take. */
  item_id: string;
  snoozed_until: string;
  snoozed_at: string;
  /** Notifications that arrived on the issue while it was snoozed. */
  updates: number;
  /** True when the snooze is a standalone reminder with no real inbox notifications. */
  standalone?: boolean;
}


export interface ArchivedInboxPage {
  items: InboxItem[];
  nextCursor: string | null;
  hasMore: boolean;
}

export interface ArchivedInboxFacets {
  statuses: Record<string, number>;
  priorities: Record<string, number>;
  actors: Record<string, number>;
  types: Record<string, number>;
  projects: Record<string, number>;
  assignees: Record<string, number>;
  labels: Record<string, number>;
  unreadCount: number;
}
