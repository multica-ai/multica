// @vitest-environment node
import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { classifyAccountDeletionError } from "./errors";

const workspace = { id: "ws-1", name: "Solo", slug: "solo", role: "owner", member_count: 1 };

function apiError(status: number, body: unknown, retryAfterMs?: number) {
  const message =
    body && typeof body === "object" && typeof (body as { error?: unknown }).error === "string"
      ? (body as { error: string }).error
      : "request failed";
  return new ApiError(message, status, "", body, retryAfterMs);
}

describe("classifyAccountDeletionError", () => {
  it("reads the new preflight from account_deletion_changed", () => {
    const failure = classifyAccountDeletionError(
      apiError(409, {
        code: "account_deletion_changed",
        preflight: { email: "a@example.com", can_delete: true, blockers: [], workspaces_to_delete: [workspace] },
      }),
    );
    expect(failure).toEqual({
      kind: "changed",
      preflight: {
        email: "a@example.com",
        can_delete: true,
        blockers: [],
        workspaces_to_delete: [workspace],
        workspaces_to_leave: [],
      },
    });
  });

  it("asks for a fresh preflight when account_deletion_changed carries none", () => {
    expect(
      classifyAccountDeletionError(apiError(409, { code: "account_deletion_changed", error: "try again" })),
    ).toEqual({ kind: "changed", preflight: null });
  });

  it("reads the blockers, keeping kinds this client does not know", () => {
    expect(
      classifyAccountDeletionError(
        apiError(409, {
          code: "account_deletion_blocked",
          blockers: [{ kind: "sole_owner", workspace }, { kind: "future_kind", workspace: null }],
        }),
      ),
    ).toEqual({
      kind: "blocked",
      blockers: [{ kind: "sole_owner", workspace }, { kind: "future_kind", workspace: null }],
    });
  });

  it("maps the 400 codes", () => {
    expect(classifyAccountDeletionError(apiError(400, { code: "email_mismatch" }))).toEqual({ kind: "email_mismatch" });
    expect(classifyAccountDeletionError(apiError(400, { code: "invalid_code" }))).toEqual({ kind: "invalid_code" });
  });

  it("carries Retry-After on a 429, and null without it", () => {
    expect(classifyAccountDeletionError(apiError(429, { error: "too many" }, 90_000))).toEqual({
      kind: "rate_limited",
      retryAfterMs: 90_000,
    });
    expect(classifyAccountDeletionError(apiError(429, { error: "wait" }))).toEqual({
      kind: "rate_limited",
      retryAfterMs: null,
    });
  });

  it("keeps a 4xx message and hides a 5xx one", () => {
    expect(classifyAccountDeletionError(apiError(400, { error: "code is required" }))).toEqual({
      kind: "other",
      message: "code is required",
    });
    expect(classifyAccountDeletionError(apiError(500, { error: "pq: deadlock detected" }))).toEqual({
      kind: "other",
      message: null,
    });
    expect(classifyAccountDeletionError(apiError(409, { code: "something_else" }))).toEqual({
      kind: "other",
      message: "request failed",
    });
    expect(classifyAccountDeletionError(new Error("offline"))).toEqual({ kind: "other", message: null });
  });
});
