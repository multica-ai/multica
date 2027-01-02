/**
 * Builds a creation-route URL with the params that have to survive a hop
 * between screens.
 *
 * `squad` is the reason the flow was opened at all, so it rides along from the
 * chooser into whichever method the user picks.
 *
 * `from` / `returnTo` carry a modal-origin return contract (e.g. creating a
 * Lead Agent from the Create Project modal) so the flow returns straight to the
 * originating modal with the newly created agent pre-selected.
 *
 * `runtime` is a seed, not an identity: a conversation joins the sessions list
 * only once it holds a message or a saved configuration, so for the first turn
 * the runtime the user just picked cannot be read back from anywhere. It rides
 * in the URL rather than in component state so a refresh on that first turn
 * still knows where the conversation runs.
 */
export const CREATE_PROJECT_RETURN_ORIGIN = "create-project";

export function sanitizeReturnPath(raw: string | null | undefined): string | null {
  if (!raw) return null;
  const trimmed = raw.trim();
  if (!trimmed.startsWith("/") || trimmed.startsWith("//")) return null;
  return trimmed;
}

export function createPathWithParams(
  path: string,
  params: {
    squad?: string | null;
    runtime?: string | null;
    strategy?: string | null;
    from?: string | null;
    returnTo?: string | null;
  },
): string {
  const query = new URLSearchParams();
  if (params.squad) query.set("squad", params.squad);
  if (params.runtime) query.set("runtime", params.runtime);
  if (params.strategy) query.set("strategy", params.strategy);
  if (params.from) query.set("from", params.from);
  const safeReturn = sanitizeReturnPath(params.returnTo);
  if (safeReturn) query.set("return_to", safeReturn);
  const suffix = query.toString();
  return suffix ? `${path}?${suffix}` : path;
}

export function withSquadParam(path: string, squadId: string | null): string {
  return createPathWithParams(path, { squad: squadId });
}
