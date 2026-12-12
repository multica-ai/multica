/**
 * Deep link to a run's transcript on its issue page: `/{ws}/issues/{ref}#transcript-<taskId>`.
 *
 * A fragment rather than a query parameter, matching `#comment-…`: the issue
 * route already carries the fragment through its canonical-URL rewrite, and
 * both platforms report it through the navigation adapter.
 */
const TRANSCRIPT_HASH_PREFIX = "#transcript-";
const TRANSCRIPT_HASH_RE = /^#transcript-([A-Za-z0-9_-]+)$/;

export function transcriptHash(taskId: string): string {
  return `${TRANSCRIPT_HASH_PREFIX}${taskId}`;
}

/** The task id a `#transcript-<taskId>` fragment names, if it names one. */
export function parseTranscriptHash(hash: string): string | undefined {
  return TRANSCRIPT_HASH_RE.exec(hash)?.[1];
}
