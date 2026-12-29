import { resolveFailureReasonKey } from "@multica/core/agents";

/**
 * Three-tier emotional & operational taxonomy for Chat turn failures:
 * - `stopped`: user-initiated stop / cancel — quiet neutral state, never red.
 * - `action`: configuration, permission, quota, model, host-environment, or
 *   context-window blockers where blindly retrying the same turn will not help.
 * - `transient`: network cuts, rate limits, timeouts, restarts, or unknown
 *   runner faults where retrying can succeed.
 */
export type ChatFailureCategory = "stopped" | "action" | "transient";

/**
 * Primary recovery affordance paired with a Chat failure card.
 * - `agent_settings`: opens the agent's settings page (model, auth, quota, runtime).
 * - `new_chat`: starts a fresh chat session (context overflow / poisoned history).
 * - `retry`: retries the turn (user prompt, wakeup report, or project check-in).
 * - `none`: user acts outside chat (host folder/machine or rephrasing prompt).
 */
export type ChatFailureRecoveryKind = "agent_settings" | "new_chat" | "retry" | "none";

export type ChatFailureCopyKey =
  | "agent_error"
  | "timeout"
  | "codex_semantic_inactivity"
  | "runtime_offline"
  | "runtime_reconnect_timeout"
  | "runtime_access_denied"
  | "runtime_access_revoked"
  | "runtime_recovery"
  | "manual"
  | "skill_bundle_unavailable"
  | "runtime_cli_timeout"
  | "environment_prepare_failed"
  | "local_directory_missing"
  | "local_directory_error"
  | "cleanup_unconfirmed"
  | "cleanup_blocked"
  | "queued_expired"
  | "iteration_limit"
  | "api_invalid_request"
  | "codex_resume_oversized"
  | "session_resume_failed"
  | "provider_network"
  | "provider_content_filter"
  | "provider_auth_or_access"
  | "provider_quota_limit"
  | "provider_capacity_or_rate_limit"
  | "provider_server_error"
  | "process_failure"
  | "empty_or_unparseable_output"
  | "agent_timeout"
  | "context_overflow"
  | "missing_config"
  | "model_not_found_or_unavailable"
  | "runtime_missing_executable"
  | "runtime_version_unsupported"
  | "fallback";

export interface ChatFailureMeta {
  copyKey: ChatFailureCopyKey;
  category: ChatFailureCategory;
  recovery: ChatFailureRecoveryKind;
  /**
   * Whether a secondary retry action still makes sense after the user fixes
   * external/agent settings (e.g., invalid model or expired key) vs. turns
   * where retrying the same payload/session is guaranteed to fail again
   * (context overflow, content filter).
   */
  allowSecondaryRetry: boolean;
}

const REASON_TO_COPY_KEY: Record<string, ChatFailureCopyKey> = {
  // Coarse & platform-side reasons.
  agent_error: "agent_error",
  timeout: "timeout",
  codex_semantic_inactivity: "codex_semantic_inactivity",
  runtime_offline: "runtime_offline",
  runtime_reconnect_timeout: "runtime_reconnect_timeout",
  runtime_access_denied: "runtime_access_denied",
  runtime_access_revoked: "runtime_access_revoked",
  runtime_recovery: "runtime_recovery",
  manual: "manual",
  cancelled: "manual",
  user_cancelled: "manual",
  skill_bundle_unavailable: "skill_bundle_unavailable",
  runtime_cli_timeout: "runtime_cli_timeout",
  environment_prepare_failed: "environment_prepare_failed",
  local_directory_missing: "local_directory_missing",
  local_directory_error: "local_directory_error",
  cleanup_unconfirmed: "cleanup_unconfirmed",
  cleanup_blocked: "cleanup_blocked",
  queued_expired: "queued_expired",
  iteration_limit: "iteration_limit",
  api_invalid_request: "api_invalid_request",
  codex_resume_oversized: "codex_resume_oversized",

  // Refined agent_error.* taxonomy.
  "agent_error.provider_network": "provider_network",
  "agent_error.provider_content_filter": "provider_content_filter",
  "agent_error.provider_auth_or_access": "provider_auth_or_access",
  "agent_error.provider_quota_limit": "provider_quota_limit",
  "agent_error.provider_capacity_or_rate_limit": "provider_capacity_or_rate_limit",
  "agent_error.provider_server_error": "provider_server_error",
  "agent_error.session_resume_failed": "session_resume_failed",
  "agent_error.process_failure": "process_failure",
  "agent_error.empty_or_unparseable_output": "empty_or_unparseable_output",
  "agent_error.agent_timeout": "agent_timeout",
  "agent_error.context_overflow": "context_overflow",
  "agent_error.missing_config": "missing_config",
  "agent_error.model_not_found_or_unavailable": "model_not_found_or_unavailable",
  "agent_error.runtime_missing_executable": "runtime_missing_executable",
  "agent_error.runtime_version_unsupported": "runtime_version_unsupported",
};

const STOPPED_REASONS: ReadonlySet<string> = new Set([
  "manual",
  "cancelled",
  "user_cancelled",
]);

const AGENT_SETTINGS_KEYS: ReadonlySet<ChatFailureCopyKey> = new Set([
  "model_not_found_or_unavailable",
  "provider_auth_or_access",
  "provider_quota_limit",
  "missing_config",
  "runtime_access_denied",
  "runtime_access_revoked",
  "runtime_missing_executable",
  "runtime_version_unsupported",
]);

const NEW_CHAT_KEYS: ReadonlySet<ChatFailureCopyKey> = new Set([
  "session_resume_failed",
  "context_overflow",
  "codex_resume_oversized",
  "api_invalid_request",
]);

const EXTERNAL_ACTION_KEYS: ReadonlySet<ChatFailureCopyKey> = new Set([
  "provider_content_filter",
  "runtime_cli_timeout",
  "environment_prepare_failed",
  "local_directory_missing",
  "local_directory_error",
  "cleanup_unconfirmed",
  "cleanup_blocked",
]);

const NON_RETRYABLE_EXTERNAL_KEYS: ReadonlySet<ChatFailureCopyKey> = new Set([
  "provider_content_filter",
  "cleanup_unconfirmed",
  "cleanup_blocked",
]);

/** Returns true when `reason` records a user-initiated stop/cancel, not an error. */
export function isStoppedFailureReason(reason: string | null | undefined): boolean {
  return Boolean(reason && STOPPED_REASONS.has(reason));
}

/**
 * Resolve a raw wire `failure_reason` into its localized copy key, visual
 * severity tier, and primary recovery action.
 *
 * Unknown `agent_error.*` subtypes (such as `agent_error.unknown` or future
 * server sub-reasons) degrade cleanly to `agent_error`; unknown non-agent
 * reasons fall back to `fallback`.
 */
export function resolveChatFailureMeta(
  reason: string | null | undefined,
): ChatFailureMeta {
  const matchedWireKey = resolveFailureReasonKey(reason, REASON_TO_COPY_KEY);
  const copyKey: ChatFailureCopyKey = matchedWireKey
    ? REASON_TO_COPY_KEY[matchedWireKey]!
    : "fallback";

  if (copyKey === "manual") {
    return {
      copyKey,
      category: "stopped",
      recovery: "retry",
      allowSecondaryRetry: false,
    };
  }

  if (AGENT_SETTINGS_KEYS.has(copyKey)) {
    return {
      copyKey,
      category: "action",
      recovery: "agent_settings",
      allowSecondaryRetry: true,
    };
  }

  if (NEW_CHAT_KEYS.has(copyKey)) {
    return {
      copyKey,
      category: "action",
      recovery: "new_chat",
      allowSecondaryRetry: false,
    };
  }

  if (EXTERNAL_ACTION_KEYS.has(copyKey)) {
    return {
      copyKey,
      category: "action",
      recovery: "none",
      allowSecondaryRetry: !NON_RETRYABLE_EXTERNAL_KEYS.has(copyKey),
    };
  }

  return {
    copyKey,
    category: "transient",
    recovery: "retry",
    allowSecondaryRetry: false,
  };
}

/**
 * Clean up raw CLI stderr text for human reading without dropping unique
 * diagnostics. Many agent wrappers append `; <cli> stderr: error: <same text>`
 * verbatim after the primary error message; when the stderr tail merely repeats
 * the leading error, collapse the duplicate echo.
 */
export function formatRawErrorForDisplay(rawError: string): string {
  const trimmed = rawError.trim();
  if (!trimmed) return "";

  const stderrMatch = /;\s+[a-z0-9_-]+\s+stderr:\s*/i.exec(trimmed);
  if (!stderrMatch || stderrMatch.index <= 0) {
    return trimmed;
  }

  const head = trimmed.slice(0, stderrMatch.index).trim();
  const tail = trimmed.slice(stderrMatch.index + stderrMatch[0].length).trim();
  if (!head || !tail) return trimmed;

  const normalize = (value: string) =>
    value
      .replace(/^error:\s*/i, "")
      .replace(/\s+/g, " ")
      .trim()
      .toLowerCase();

  const normHead = normalize(head);
  const normTail = normalize(tail);
  if (normHead === normTail || normHead.includes(normTail)) {
    return head;
  }
  if (normTail.includes(normHead)) {
    return tail.replace(/^error:\s*/i, "");
  }
  return trimmed;
}
