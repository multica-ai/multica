"use client";

import { useCurrentWorkspace } from "../paths";
import { deriveDocsEnabled } from "./settings";

/**
 * Reads whether Workspace Docs is enabled from the active workspace's settings.
 * Consult this hook rather than indexing `workspace.settings` directly so the
 * absent-key default (`true`) stays consistent across every UI surface.
 */
export function useDocsEnabled(): boolean {
  const workspace = useCurrentWorkspace();
  return deriveDocsEnabled(workspace);
}
