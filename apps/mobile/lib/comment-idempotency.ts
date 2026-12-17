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

/**
 * Keys a comment sent from the composer. A failed send puts its text back into
 * the composer, so sending it again unchanged is the same comment and keeps
 * the key. Any change needs a new one: the server ignores the body of a
 * request whose key it knows.
 */
export function withIdempotencyKey(
  request: CommentRequest,
  lastFailed: KeyedCommentRequest | null,
): KeyedCommentRequest {
  const unchanged =
    lastFailed !== null &&
    lastFailed.content === request.content &&
    lastFailed.parentId === request.parentId &&
    (lastFailed.attachmentIds ?? []).join() === (request.attachmentIds ?? []).join();
  return {
    ...request,
    idempotencyKey: unchanged ? lastFailed.idempotencyKey : createIdempotencyKey(),
  };
}
