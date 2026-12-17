export interface CommentRequest {
  content: string;
  parentId?: string;
  attachmentIds?: string[];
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
 * Whether two sends are the same comment: same text, reply target, and
 * attachments. The server ignores the body of a request whose key it knows,
 * so only an unchanged comment may reuse a key.
 */
export function isSameComment(a: CommentRequest, b: CommentRequest): boolean {
  return (
    a.content === b.content &&
    a.parentId === b.parentId &&
    (a.attachmentIds ?? []).join() === (b.attachmentIds ?? []).join()
  );
}
