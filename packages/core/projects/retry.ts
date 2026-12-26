/**
 * Whether the server answered that this viewer has no such project: it was
 * deleted, or they lost access to it. Read off the error's shape, like the
 * other retry policies, so differently built clients count.
 */
export function isProjectRefused(error: unknown): boolean {
  const status = (error as { status?: unknown } | null)?.status;
  return status === 403 || status === 404;
}
