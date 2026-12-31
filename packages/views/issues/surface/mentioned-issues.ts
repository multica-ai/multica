import { isIssueIdentifier, preprocessIssueIdentifiers } from "@multica/ui/markdown/issue-identifiers";
import { findCodeRanges, isInsideCode } from "@multica/ui/markdown/linkify";
import { rendersAsPlainText } from "../../rich-content/markdown-limit";

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const MENTION_ISSUE_URI_RE = /mention:\/\/issue\//i;
const MENTION_ISSUE_RE = /mention:\/\/issue\/([^)\s]+)/gi;
const ANY_BARE_IDENTIFIER_RE = /[A-Z][A-Z0-9]*-\d/;

// Reuse extracted tokens per block across timeline updates without retaining
// oversized strings in module memory.
const BLOCK_CACHE_LIMIT = 256;
const BLOCK_CACHE_MAX_CHARS = 32_768;
const blockTokenCache = new Map<string, readonly MentionedIssueToken[]>();
const EMPTY_TOKENS: readonly MentionedIssueToken[] = [];

export type MentionedIssueToken =
  | { kind: "uuid"; id: string }
  | { kind: "identifier"; identifier: string };

export interface ExtractMentionedIssueRefsOptions {
  /**
   * Current workspace's `issue_prefix` (e.g. `"MUL"`). When provided, only bare
   * identifiers sharing this prefix are collected — matching `RichContent` /
   * `useResolveIssueIdentifier`. Explicit `mention://issue/<uuid>` links are
   * always kept regardless of prefix.
   */
  issuePrefix?: string | null;
}

function normalizeIssuePrefix(issuePrefix?: string | null): string | null {
  const trimmed = issuePrefix?.trim().toUpperCase();
  return trimmed ? trimmed : null;
}

function matchesIssuePrefix(identifier: string, normalizedPrefix: string | null): boolean {
  if (!normalizedPrefix) return true;
  return identifier.startsWith(`${normalizedPrefix}-`);
}

function hasCandidateBareIdentifier(raw: string, normalizedPrefix: string | null): boolean {
  if (!normalizedPrefix) return ANY_BARE_IDENTIFIER_RE.test(raw);
  const needle = `${normalizedPrefix}-`;
  let idx = raw.indexOf(needle);
  while (idx !== -1) {
    const digitCode = raw.charCodeAt(idx + needle.length);
    if (digitCode >= 48 && digitCode <= 57) return true;
    idx = raw.indexOf(needle, idx + needle.length);
  }
  return false;
}

function mayContainCodeOrMath(text: string): boolean {
  return (
    text.includes("`") ||
    text.includes("$") ||
    text.includes("~~~") ||
    text.includes("    ") ||
    text.includes("\t")
  );
}

function extractBlockMentionTokens(
  raw: string,
  normalizedPrefix: string | null,
): readonly MentionedIssueToken[] {
  // Bodies past the Markdown threshold render as raw plain text in RichContent
  // without mention chips or identifier autolinking, so skip scanning them.
  if (!raw || rendersAsPlainText(raw)) return EMPTY_TOKENS;

  const hasExplicit = MENTION_ISSUE_URI_RE.test(raw);
  const hasBare = hasCandidateBareIdentifier(raw, normalizedPrefix);
  if (!hasExplicit && !hasBare) return EMPTY_TOKENS;

  const cacheable = raw.length <= BLOCK_CACHE_MAX_CHARS;
  const cacheKey = cacheable ? `${normalizedPrefix ?? ""}\u0000${raw}` : "";
  if (cacheable) {
    const hit = blockTokenCache.get(cacheKey);
    if (hit) {
      blockTokenCache.delete(cacheKey);
      blockTokenCache.set(cacheKey, hit);
      return hit;
    }
  }

  const processed = hasBare ? preprocessIssueIdentifiers(raw) : raw;
  const codeRanges =
    hasExplicit && mayContainCodeOrMath(processed)
      ? findCodeRanges(processed)
      : null;

  const tokens: MentionedIssueToken[] = [];
  const seen = new Set<string>();

  MENTION_ISSUE_RE.lastIndex = 0;
  let match: RegExpExecArray | null;
  while ((match = MENTION_ISSUE_RE.exec(processed)) !== null) {
    if (codeRanges && isInsideCode(match.index, codeRanges)) continue;
    const target = match[1];
    if (!target) continue;
    if (UUID_RE.test(target)) {
      const key = `uuid:${target.toLowerCase()}`;
      if (seen.has(key)) continue;
      seen.add(key);
      tokens.push({ kind: "uuid", id: target });
    } else if (isIssueIdentifier(target) && matchesIssuePrefix(target, normalizedPrefix)) {
      const key = `id:${target}`;
      if (seen.has(key)) continue;
      seen.add(key);
      tokens.push({ kind: "identifier", identifier: target });
    }
  }

  const result = tokens.length > 0 ? tokens : EMPTY_TOKENS;
  if (cacheable) {
    blockTokenCache.set(cacheKey, result);
    if (blockTokenCache.size > BLOCK_CACHE_LIMIT) {
      blockTokenCache.delete(blockTokenCache.keys().next().value!);
    }
  }
  return result;
}

/**
 * Collects issue mentions from markdown blocks in first-appearance order.
 * Supports both canonical `mention://issue/<uuid>` links and bare workspace
 * identifiers (`MUL-123`) rewritten by `preprocessIssueIdentifiers`, while
 * skipping plain-text dumps (> `MAX_MARKDOWN_CHARS`), code blocks, and bare
 * identifiers outside the active workspace prefix.
 */
export function extractMentionedIssueRefs(
  texts: readonly (string | null | undefined)[],
  options?: ExtractMentionedIssueRefsOptions,
): { tokens: MentionedIssueToken[]; bareIdentifiers: string[] } {
  const normalizedPrefix = normalizeIssuePrefix(options?.issuePrefix);
  const tokens: MentionedIssueToken[] = [];
  const seen = new Set<string>();
  const bareIdentifiers: string[] = [];

  for (const raw of texts) {
    if (!raw) continue;
    for (const token of extractBlockMentionTokens(raw, normalizedPrefix)) {
      if (token.kind === "uuid") {
        const key = `uuid:${token.id.toLowerCase()}`;
        if (seen.has(key)) continue;
        seen.add(key);
        tokens.push(token);
      } else {
        const key = `id:${token.identifier}`;
        if (seen.has(key)) continue;
        seen.add(key);
        bareIdentifiers.push(token.identifier);
        tokens.push(token);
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
