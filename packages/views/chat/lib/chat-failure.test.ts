// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  formatRawErrorForDisplay,
  isStoppedFailureReason,
  resolveChatFailureMeta,
} from "./chat-failure";

describe("resolveChatFailureMeta", () => {
  it("classifies user-initiated cancellation reasons as stopped (neutral)", () => {
    for (const reason of ["manual", "cancelled", "user_cancelled"]) {
      expect(isStoppedFailureReason(reason)).toBe(true);
      expect(resolveChatFailureMeta(reason)).toEqual({
        copyKey: "manual",
        category: "stopped",
        recovery: "retry",
        allowSecondaryRetry: false,
      });
    }
    expect(isStoppedFailureReason("timeout")).toBe(false);
    expect(isStoppedFailureReason(null)).toBe(false);
  });

  it("classifies config/model/auth/quota/runtime-access failures as action with agent_settings", () => {
    for (const [reason, copyKey] of [
      ["agent_error.model_not_found_or_unavailable", "model_not_found_or_unavailable"],
      ["agent_error.provider_auth_or_access", "provider_auth_or_access"],
      ["agent_error.provider_quota_limit", "provider_quota_limit"],
      ["agent_error.missing_config", "missing_config"],
      ["runtime_access_denied", "runtime_access_denied"],
      ["runtime_access_revoked", "runtime_access_revoked"],
      ["agent_error.runtime_missing_executable", "runtime_missing_executable"],
      ["agent_error.runtime_version_unsupported", "runtime_version_unsupported"],
    ] as const) {
      expect(resolveChatFailureMeta(reason)).toEqual({
        copyKey,
        category: "action",
        recovery: "agent_settings",
        allowSecondaryRetry: true,
      });
    }
  });

  it("routes context overflow and poisoned-session reasons to new_chat without secondary retry", () => {
    for (const [reason, copyKey] of [
      ["agent_error.context_overflow", "context_overflow"],
      ["codex_resume_oversized", "codex_resume_oversized"],
      ["api_invalid_request", "api_invalid_request"],
    ] as const) {
      expect(resolveChatFailureMeta(reason)).toEqual({
        copyKey,
        category: "action",
        recovery: "new_chat",
        allowSecondaryRetry: false,
      });
    }
  });

  it("classifies cleanup_unconfirmed and cleanup_blocked as non-retryable action blockers", () => {
    for (const reason of ["cleanup_unconfirmed", "cleanup_blocked"] as const) {
      expect(resolveChatFailureMeta(reason)).toEqual({
        copyKey: reason,
        category: "action",
        recovery: "none",
        allowSecondaryRetry: false,
      });
    }
  });

  it("classifies transient failures as retryable", () => {
    for (const [reason, copyKey] of [
      ["agent_error.provider_network", "provider_network"],
      ["agent_error.provider_capacity_or_rate_limit", "provider_capacity_or_rate_limit"],
      ["agent_error.provider_server_error", "provider_server_error"],
      ["agent_error.process_failure", "process_failure"],
      ["agent_error.malformed_tool_json", "malformed_tool_json"],
      ["timeout", "timeout"],
      ["skill_bundle_unavailable", "skill_bundle_unavailable"],
      ["runtime_offline", "runtime_offline"],
    ] as const) {
      expect(resolveChatFailureMeta(reason)).toEqual({
        copyKey,
        category: "transient",
        recovery: "retry",
        allowSecondaryRetry: false,
      });
    }
  });

  it("degrades unknown agent_error subtypes to agent_error and unrecognized values to fallback", () => {
    expect(resolveChatFailureMeta("agent_error.unknown").copyKey).toBe("agent_error");
    expect(resolveChatFailureMeta("agent_error.future_bucket").copyKey).toBe("agent_error");
    expect(resolveChatFailureMeta("something_entirely_new").copyKey).toBe("fallback");
    expect(resolveChatFailureMeta(null).copyKey).toBe("fallback");
  });
});

describe("formatRawErrorForDisplay", () => {
  it("deduplicates repeated CLI stderr echo without losing error text", () => {
    const raw =
      'invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized as a known model or custom model in settings; agy stderr: error: invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized as a known model or custom model in settings';
    expect(formatRawErrorForDisplay(raw)).toBe(
      'invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized as a known model or custom model in settings',
    );
  });

  it("preserves full text when stderr adds distinct diagnostic details", () => {
    const raw = "claude exited with error: exit status 1; claude stderr: EACCES permission denied /tmp/work";
    expect(formatRawErrorForDisplay(raw)).toBe(raw);
  });

  it("returns empty string for whitespace-only input", () => {
    expect(formatRawErrorForDisplay("   \n\t  ")).toBe("");
  });
});
