export interface CommentRequest {
  content: string;
  parentId?: string;
  attachmentIds?: string[];
}

export interface KeyedCommentRequest extends CommentRequest {
  /**
   * Sent as `Idempotency-Key`: the server answers a repeated key with the
   * comment it already saved instead of posting it again.
   */
  idempotencyKey: string;
}

/**
 * Random UUID v4. Uses Math.random because Hermes has no `crypto`; the server
 * scopes keys to one author for a week, so this only has to avoid collisions.
 */
export function createIdempotencyKey(): string {
  return "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx".replace(/[xy]/g, (char) => {
    const value = Math.floor(Math.random() * 16);
    return (char === "x" ? value : (value & 0x3) | 0x8).toString(16);
  });
}

/** Where a comment goes and who sends it. */
export interface CommentTarget {
  wsId: string;
  issueId: string;
  authorId: string;
}

/**
 * Finds the key to reuse for a comment sent from the composer. A failed send
 * puts its text back into the composer, so sending it again unchanged is the
 * same comment and keeps the key of that failed (or still in-flight) send.
 * Any change needs a new key: the server ignores the body of a request whose
 * key it knows. Once a send succeeds or is discarded it is no longer a
 * candidate, so the same text sent later is a new comment.
 */
export function findReusableKey(
  request: CommentRequest & CommentTarget,
  candidates: Iterable<KeyedCommentRequest & CommentTarget>,
): string | undefined {
  for (const sent of candidates) {
    if (
      sent.wsId === request.wsId &&
      sent.issueId === request.issueId &&
      sent.authorId === request.authorId &&
      sent.content === request.content &&
      sent.parentId === request.parentId &&
      (sent.attachmentIds ?? []).join() === (request.attachmentIds ?? []).join()
    ) {
      return sent.idempotencyKey;
    }
  }
  return undefined;
}
