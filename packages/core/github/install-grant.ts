import { z } from "zod";

/** Query parameter that carries a grant from GitHub's callback to Settings. */
export const GITHUB_GRANT_PARAM = "github_grant";

const GitHubInstallGrantSchema = z.object({
  workspace_id: z.string(),
  connection_id: z.string(),
  installations: z
    .array(z.object({ id: z.number(), login: z.string() }))
    .min(1),
});

export type GitHubInstallGrant = z.infer<typeof GitHubInstallGrantSchema>;

/**
 * Reads what a grant offers so Settings can show it. The signature is not
 * checked here: the server verifies the whole token when an admin confirms it.
 */
export function readGitHubInstallGrant(token: string): GitHubInstallGrant | null {
  try {
    const payload = token.split(".")[0] ?? "";
    const json = atob(payload.replace(/-/g, "+").replace(/_/g, "/"));
    return GitHubInstallGrantSchema.safeParse(JSON.parse(json)).data ?? null;
  } catch {
    return null;
  }
}
