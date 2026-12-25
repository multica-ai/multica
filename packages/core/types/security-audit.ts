/** Severity the server assigns to an audit row. Newer servers may add more. */
export type SecurityAuditSeverity = "info" | "medium" | "high" | (string & {});

/** One row of the security audit trail (MUL-10297). */
export interface SecurityAuditEvent {
  id: string;
  occurred_at: string;
  workspace_id: string | null;
  /** member | agent | system | anonymous; unknown values render as-is. */
  actor_type: string;
  actor_id: string | null;
  actor_email: string | null;
  credential_type: string | null;
  /** Identifies the credential without being usable as one (prefix or id). */
  credential_ref: string | null;
  /** Dotted action name; the segment before the first dot is its category. */
  action: string;
  target_type: string | null;
  target_id: string | null;
  target_label: string | null;
  /** success | failure | denied */
  outcome: string;
  severity: SecurityAuditSeverity;
  client_ip: string | null;
  user_agent: string | null;
  client_platform: string | null;
  client_version: string | null;
  request_id: string | null;
  /** Non-secret metadata: key names, counts, ids. */
  details: Record<string, unknown>;
}

export interface SecurityAuditPage {
  events: SecurityAuditEvent[];
  next_cursor: string | null;
}
