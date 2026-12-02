import { z } from "zod";

export type IssueCollabTicket =
  | { enabled: true; token: string; document: string; expiresAt: string; state?: string }
  | { enabled: false };

export const IssueCollabTicketSchema = z
  .object({
    enabled: z.boolean(),
    token: z.string().optional(),
    document: z.string().optional(),
    expires_at: z.string().optional(),
    state: z.string().optional(),
  })
  .transform((t) =>
    t.enabled && t.token && t.document
      ? {
          enabled: true as const,
          token: t.token,
          document: t.document,
          expiresAt: t.expires_at ?? "",
          ...(t.state ? { state: t.state } : {}),
        }
      : { enabled: false as const },
  );
