const ISSUE_MENTION = /mention:\/\/issue\/([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})/gi;

/**
 * The issues a conversation mentions by id, in the order they first appear,
 * oldest message first. Mentions written as an identifier (`MUL-123`) resolve
 * only when rendered, so they are not in the order.
 */
export function mentionedIssueIds(messages: readonly { content: string }[]): string[] {
  const seen = new Set<string>();
  for (const message of messages) {
    for (const match of message.content.matchAll(ISSUE_MENTION)) seen.add(match[1]!);
  }
  return [...seen];
}
