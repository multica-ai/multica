import { isIssueIdentifier, preprocessIssueIdentifiers } from "@multica/ui/markdown/issue-identifiers";

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const MENTION_ISSUE_RE = /mention:\/\/issue\/([^)\s]+)/gi;

export type MentionedIssueToken =
  | { kind: "uuid"; id: string }
  | { kind: "identifier"; identifier: string };

/**
 * Collects issue mentions from markdown blocks in first-appearance order.
 * Supports both canonical `mention://issue/<uuid>` links and bare workspace
 * identifiers (`MUL-123`) rewritten by `preprocessIssueIdentifiers`.
 */
export function extractMentionedIssueRefs(
  texts: readonly (string | null | undefined)[],
): { tokens: MentionedIssueToken[]; bareIdentifiers: string[] } {
  const tokens: MentionedIssueToken[] = [];
  const seen = new Set<string>();
  const bareIdentifiers: string[] = [];

  for (const raw of texts) {
    if (!raw) continue;
    const processed = preprocessIssueIdentifiers(raw);
    MENTION_ISSUE_RE.lastIndex = 0;
    let match: RegExpExecArray | null;
    while ((match = MENTION_ISSUE_RE.exec(processed)) !== null) {
      const target = match[1];
      if (!target) continue;
      if (UUID_RE.test(target)) {
        const key = `uuid:${target.toLowerCase()}`;
        if (seen.has(key)) continue;
        seen.add(key);
        tokens.push({ kind: "uuid", id: target });
      } else if (isIssueIdentifier(target)) {
        const key = `id:${target}`;
        if (seen.has(key)) continue;
        seen.add(key);
        bareIdentifiers.push(target);
        tokens.push({ kind: "identifier", identifier: target });
      }
    }
  }

  return { tokens, bareIdentifiers };
}

/**
 * Resolves extracted mention tokens into a deduplicated list of issue UUIDs,
 * preserving first-appearance order and excluding `excludeId` (e.g. self-links).
 */
export function resolveMentionedIssueIds(
  tokens: readonly MentionedIssueToken[],
  options?: {
    excludeId?: string;
    resolveIdentifier?: (identifier: string) => string | null | undefined;
  },
): string[] {
  const exclude = options?.excludeId;
  const resolveIdentifier = options?.resolveIdentifier;
  const ids: string[] = [];
  const seen = new Set<string>();

  for (const token of tokens) {
    const id =
      token.kind === "uuid"
        ? token.id
        : resolveIdentifier?.(token.identifier) ?? null;
    if (!id || id === exclude || seen.has(id)) continue;
    seen.add(id);
    ids.push(id);
  }

  return ids;
}
