import { z } from "zod";
import type { SecurityAuditPage } from "../types/security-audit";

// Lenient on purpose: an installed Desktop client may read a newer server, so
// unknown enums stay strings and missing optional fields take defaults.
const nullableString = z.string().nullable().catch(null).default(null);

export const SecurityAuditEventSchema = z
  .object({
    id: z.string(),
    occurred_at: z.string().catch("").default(""),
    workspace_id: nullableString,
    actor_type: z.string().catch("anonymous").default("anonymous"),
    actor_id: nullableString,
    actor_email: nullableString,
    credential_type: nullableString,
    credential_ref: nullableString,
    action: z.string().catch("").default(""),
    target_type: nullableString,
    target_id: nullableString,
    target_label: nullableString,
    outcome: z.string().catch("success").default("success"),
    severity: z.string().catch("info").default("info"),
    client_ip: nullableString,
    user_agent: nullableString,
    client_platform: nullableString,
    client_version: nullableString,
    request_id: nullableString,
    details: z.record(z.string(), z.unknown()).nullable().catch({}).default({})
      .transform((value) => value ?? {}),
  })
  .loose();

export const SecurityAuditPageSchema = z
  .object({
    events: z.array(SecurityAuditEventSchema).default([]),
    next_cursor: z.string().nullable().optional().catch(null)
      .transform((value) => value || null),
  })
  .loose();

export const EMPTY_SECURITY_AUDIT_PAGE: SecurityAuditPage = {
  events: [],
  next_cursor: null,
};
