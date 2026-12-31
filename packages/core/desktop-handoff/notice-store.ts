"use client";

import { create } from "zustand";
import type { DesktopDeepLinkKind } from "./deep-link";

export type DesktopHandoffNoticeMode = "opening" | "prompt";

export interface DesktopHandoffNotice {
  deepLinkUrl: string;
  kind: DesktopDeepLinkKind;
  /** The initial path that triggered the handoff (query + hash included). */
  sourcePath: string;
  /**
   * - `"opening"` (default): Desktop was already launched; shows retry + opt-out.
   * - `"prompt"`: Browser requires user confirmation before auto-opening; asks
   *   before launching and confirms only when the user clicks "Open in Desktop".
   */
  mode?: DesktopHandoffNoticeMode;
  /** Latest server-reported Desktop version for the current OS, recorded upon confirmation. */
  desktopVersion?: string;
}

interface DesktopHandoffNoticeStore {
  notice: DesktopHandoffNotice | null;
  show: (notice: DesktopHandoffNotice) => void;
  dismiss: () => void;
}

/**
 * Coordinates the bottom-right "Opening in Desktop" corner card across both
 * authenticated workspace layouts and the unauthenticated login redirect so
 * the card remains visible even when an unauthenticated visit bounces to /login.
 */
export const useDesktopHandoffNoticeStore = create<DesktopHandoffNoticeStore>(
  (set) => ({
    notice: null,
    show: (notice) => set({ notice }),
    dismiss: () => set({ notice: null }),
  }),
);

const MAX_CANONICAL_PATH_REWRITES = 32;
const canonicalPathRewrites = new Map<string, string>();

function normalizeIssuePathname(pathname: string): string | null {
  const parts = pathname.split("/");
  if (parts.length !== 4 || parts[0] !== "" || parts[2] !== "issues") {
    return null;
  }
  const slug = parts[1];
  const ref = parts[3];
  if (!slug || !ref) return null;
  return `/${slug}/issues/${ref.toLowerCase()}`;
}

function canonicalKey(pathname: string): string {
  return normalizeIssuePathname(pathname) ?? pathname;
}

/**
 * Record an in-place canonical pathname rewrite for the same entity (for
 * example an issue UUID or differently-cased identifier rewritten to `MUL-123`
 * once the issue loads) so in-flight auto-handoff and the bottom-right corner
 * card do not mistake the rewrite for leaving the page.
 */
export function recordCanonicalPathRewrite(
  fromPathname: string,
  toPathname: string,
): void {
  if (!fromPathname || !toPathname || fromPathname === toPathname) return;
  const key = canonicalKey(fromPathname);
  const target = canonicalKey(toPathname);
  if (key === target) return;
  if (canonicalPathRewrites.has(key)) {
    canonicalPathRewrites.delete(key);
  }
  canonicalPathRewrites.set(key, target);
  if (canonicalPathRewrites.size > MAX_CANONICAL_PATH_REWRITES) {
    const oldest = canonicalPathRewrites.keys().next().value;
    if (oldest !== undefined) canonicalPathRewrites.delete(oldest);
  }
}

/** Test helper: clears recorded canonical pathname aliases between tests. */
export function resetCanonicalPathRewritesForTests(): void {
  canonicalPathRewrites.clear();
}

/**
 * True when `currentPathname` still addresses the same entity as
 * `sourcePathname`: an exact match, a case-only issue-identifier normalization
 * (`mul-123` → `MUL-123`), or a canonical rewrite recorded via
 * `recordCanonicalPathRewrite` (issue UUID → `MUL-123`).
 */
export function isSameDesktopHandoffPathname(
  sourcePathname: string,
  currentPathname: string,
): boolean {
  if (sourcePathname === currentPathname) return true;
  const sourceKey = canonicalKey(sourcePathname);
  const currentKey = canonicalKey(currentPathname);
  if (sourceKey === currentKey) return true;

  let cursor: string | undefined = sourceKey;
  const visited = new Set<string>();
  while (cursor && !visited.has(cursor)) {
    visited.add(cursor);
    const next = canonicalPathRewrites.get(cursor);
    if (!next) break;
    if (next === currentKey) return true;
    cursor = next;
  }
  return false;
}
