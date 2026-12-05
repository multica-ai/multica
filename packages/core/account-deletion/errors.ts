import { ApiError } from "../api/client";
import { parseAccountDeletionBlockers, parseAccountDeletionChanged } from "../api/schemas";
import type { AccountDeletionBlocker, AccountDeletionPreflight } from "../types";

/**
 * Why sending a deletion code or deleting the account failed, in the terms
 * the confirmation flow acts on.
 *
 * - `changed`: more workspaces would now be deleted than the person
 *   confirmed. `preflight` is the current answer when the server sent one;
 *   otherwise the preflight has to be read again.
 * - `blocked`: something now blocks the deletion.
 * - `email_mismatch` / `invalid_code`: the typed email or code is wrong.
 * - `rate_limited`: a code was requested within the last minute, or too many
 *   wrong codes were entered. `retryAfterMs` comes from `Retry-After`.
 * - `other`: anything else; `message` is the server's text for a 4xx only.
 */
export type AccountDeletionFailure =
  | { kind: "changed"; preflight: AccountDeletionPreflight | null }
  | { kind: "blocked"; blockers: AccountDeletionBlocker[] }
  | { kind: "email_mismatch" }
  | { kind: "invalid_code" }
  | { kind: "rate_limited"; retryAfterMs: number | null }
  | { kind: "other"; message: string | null };

export function classifyAccountDeletionError(err: unknown): AccountDeletionFailure {
  if (!(err instanceof ApiError)) return { kind: "other", message: null };
  const body = err.body;
  const code =
    body && typeof body === "object" && typeof (body as { code?: unknown }).code === "string"
      ? (body as { code: string }).code
      : undefined;

  if (err.status === 409 && code === "account_deletion_changed") {
    return { kind: "changed", preflight: parseAccountDeletionChanged(body) };
  }
  if (err.status === 409) {
    const blockers = parseAccountDeletionBlockers(body);
    if (blockers) return { kind: "blocked", blockers };
  }
  if (err.status === 400 && code === "email_mismatch") return { kind: "email_mismatch" };
  if (err.status === 400 && code === "invalid_code") return { kind: "invalid_code" };
  if (err.status === 429) return { kind: "rate_limited", retryAfterMs: err.retryAfterMs ?? null };
  return {
    kind: "other",
    message: err.status >= 400 && err.status < 500 && err.message ? err.message : null,
  };
}
