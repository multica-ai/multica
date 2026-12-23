import type { Workspace } from "../types";

/**
 * Pure derivation from a workspace's settings JSONB. Defaults to true when
 * absent so workspaces created before MUL-11949 keep Docs enabled; newly
 * created workspaces persist `docs_enabled: false` until an admin turns it on.
 */
export function deriveDocsEnabled(
  workspace: Pick<Workspace, "settings"> | null | undefined,
): boolean {
  const s = (workspace?.settings ?? {}) as Record<string, unknown>;
  return s.docs_enabled !== false;
}
