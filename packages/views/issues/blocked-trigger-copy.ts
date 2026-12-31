import type { CommentTriggerOutcome } from "@multica/core/types";
import type { useT } from "../i18n";

// Shared blocked-trigger labels for preview and post-send feedback.
// Do not infer more than reason_code guarantees: invocation_not_allowed covers
// both an inaccessible target and one that does not resolve. Labels disclose no
// target identity beyond the caller's existing mention markup.
//
// Keep remedies distinct for an unbound agent, an offline runtime, an unusable CLI,
// denied runtime access, and a missing runtime profile.
type IssuesT = ReturnType<typeof useT<"issues">>["t"];

// Full sentence — for tooltips and other surfaces with room to explain.
export function blockedReasonLabel(reasonCode: string, t: IssuesT): string {
  switch (reasonCode) {
    case "invocation_not_allowed":
      return t(($) => $.comment.trigger_blocked_invocation_not_allowed);
    case "target_unavailable":
      return t(($) => $.comment.trigger_blocked_target_unavailable);
    case "runtime_offline":
      return t(($) => $.comment.trigger_blocked_runtime_offline);
    case "runtime_unusable":
      return t(($) => $.comment.trigger_blocked_runtime_unusable);
    case "runtime_profile_missing":
      return t(($) => $.comment.trigger_blocked_runtime_profile_missing);
    case "agent_runtime_required":
      return t(($) => $.comment.trigger_blocked_agent_runtime_required);
    case "runtime_access_denied":
      return t(($) => $.comment.trigger_blocked_runtime_access_denied);
    case "issue_agent_consecutive_failures":
      return t(($) => $.comment.trigger_blocked_issue_agent_consecutive_failures);
    default:
      return t(($) => $.comment.trigger_blocked_generic);
  }
}

// Short badge — for the inline chip and toast where the target name carries the
// "who" and the reason only needs to say why in a couple of words.
export function blockedShortReasonLabel(reasonCode: string, t: IssuesT): string {
  switch (reasonCode) {
    case "invocation_not_allowed":
      return t(($) => $.comment.trigger_blocked_short_invocation_not_allowed);
    case "target_unavailable":
      return t(($) => $.comment.trigger_blocked_short_target_unavailable);
    case "runtime_offline":
      return t(($) => $.comment.trigger_blocked_short_runtime_offline);
    case "runtime_unusable":
      return t(($) => $.comment.trigger_blocked_short_runtime_unusable);
    case "runtime_profile_missing":
      return t(($) => $.comment.trigger_blocked_short_runtime_profile_missing);
    case "agent_runtime_required":
      return t(($) => $.comment.trigger_blocked_short_agent_runtime_required);
    case "runtime_access_denied":
      return t(($) => $.comment.trigger_blocked_short_runtime_access_denied);
    case "issue_agent_consecutive_failures":
      return t(($) => $.comment.trigger_blocked_short_issue_agent_consecutive_failures);
    default:
      return t(($) => $.comment.trigger_blocked_short_generic);
  }
}

export type ImplicitRefusalSource = "issue_assignee" | "thread_parent";

// A refusal by an agent the comment never named: the issue's assignee, or the
// agent being replied to. Unlike a refused mention, that agent is known to
// exist, so the copy can say outright that the author may not use it. An
// unknown source gets the generic wording.
export function implicitRefusalSource(outcome: CommentTriggerOutcome): ImplicitRefusalSource | null {
  const { source } = outcome;
  return source === "issue_assignee" || source === "thread_parent" ? source : null;
}

export function implicitRefusalLabel(source: ImplicitRefusalSource, t: IssuesT): string {
  return source === "issue_assignee"
    ? t(($) => $.comment.trigger_blocked_implicit_label_issue_assignee)
    : t(($) => $.comment.trigger_blocked_implicit_label_thread_parent);
}

export function implicitRefusalToast(source: ImplicitRefusalSource, t: IssuesT): string {
  const reason = t(($) => $.comment.trigger_blocked_short_implicit_not_allowed);
  return source === "issue_assignee"
    ? t(($) => $.comment.posted_implicit_refusal_issue_assignee, { reason })
    : t(($) => $.comment.posted_implicit_refusal_thread_parent, { reason });
}
