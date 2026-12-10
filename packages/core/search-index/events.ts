/**
 * Whether a realtime event can leave the local copy behind: every event that
 * may write issues or projects (directly, or in bulk like squad deletion
 * reassigning issues) marks it so, and issue table queries catch up before
 * answering (MUL-10738). Listed are the ones that never write either; an
 * event type added later counts as a write until it is listed here.
 */
export function eventLeavesCopyCurrent(type: string): boolean {
  return CURRENT_PREFIXES.some((prefix) => type.startsWith(prefix)) || CURRENT_EVENTS.has(type);
}

const CURRENT_PREFIXES = [
  "task:",
  "chat:",
  "daemon:",
  "inbox:",
  "doc:",
  "doc_comment:",
  "doc_folder:",
  "pin:",
  "invitation:",
  "skill:",
  "github_installation:",
  "pull_request:",
  "issue_view:",
  "issue_view_preference:",
];

const CURRENT_EVENTS = new Set([
  "activity:created",
  "agent:status",
  "app_call:created",
  "app_request:changed",
  "environment:changed",
  "issue_unread:changed",
  "reaction:added",
  "reaction:removed",
  "subscriber:added",
  "subscriber:removed",
]);
