// Self-service account deletion (MUL-10578): GET /api/me/deletion/preflight,
// POST /api/me/deletion/code, POST /api/me/deletion.

export interface AccountDeletionWorkspace {
  id: string;
  name: string;
  slug: string;
  role: string;
  member_count: number;
}

/**
 * Why the account cannot be deleted yet.
 * - `sole_owner`: the only owner of a workspace that has other members;
 *   transfer ownership or delete the workspace first.
 * - `billing_payer`: pays for a workspace subscription that still renews;
 *   cancel it first. One already set to cancel does not block.
 * - `subscription_active`: a workspace that would be deleted with the account
 *   has a subscription that renews; cancel it first.
 * - `billing_check_failed`: a billing check could not run; try again later.
 * Unknown kinds from a newer server still block.
 */
export type AccountDeletionBlockerKind =
  | "sole_owner"
  | "billing_payer"
  | "subscription_active"
  | "billing_check_failed";

export interface AccountDeletionBlocker {
  kind: AccountDeletionBlockerKind | (string & {});
  workspace: AccountDeletionWorkspace | null;
}

export interface AccountDeletionPreflight {
  email: string;
  can_delete: boolean;
  blockers: AccountDeletionBlocker[];
  /** Workspaces nobody else belongs to; deleted with the account. */
  workspaces_to_delete: AccountDeletionWorkspace[];
  /** Workspaces the account leaves; what it wrote there stays. */
  workspaces_to_leave: AccountDeletionWorkspace[];
}

/** Machine-readable `code` values of the deletion endpoints' errors. */
export type AccountDeletionErrorCode =
  | "email_mismatch"
  | "invalid_code"
  | "account_deletion_blocked"
  | "account_deletion_changed"
  | "account_deleted";
