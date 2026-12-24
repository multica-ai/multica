import type { VirtualItem } from "@tanstack/react-virtual";

/**
 * Bounded per-session UI memory for Chat conversations.
 *
 * Keeps reading state intact across session switches and floating-window
 * close/reopen cycles (where the list remounts):
 * - Saved scroll position (`atEnd` / `scrollTop`) so returning to an older
 *   scroll offset lands where the user left off.
 * - Explicitly user-toggled WorkLog fold keys (`taskId` or `messageId`) so
 *   settling a live turn or switching back never collapses a fold the reader
 *   deliberately opened.
 * - Client-observed steered user message IDs so steered turns show their
 *   subtle `↪ Steer` intent marker.
 */

export interface ChatSessionScrollState {
  atEnd: boolean;
  scrollTop: number;
  /** The reading line and its rendered window, bounded by viewport and overscan. */
  anchor?: { key: string; offset: number; rows: VirtualItem[] };
}

interface SessionMemoryEntry {
  scroll?: ChatSessionScrollState;
  expandedFolds: Map<string, boolean>;
}

const MAX_TRACKED_SESSIONS = 200;
const MAX_TRACKED_STEERS = 400;

const sessionMemory = new Map<string, SessionMemoryEntry>();
const steeredMessageIds = new Set<string>();

function touchSession(sessionId: string): SessionMemoryEntry {
  const existing = sessionMemory.get(sessionId);
  if (existing) {
    sessionMemory.delete(sessionId);
    sessionMemory.set(sessionId, existing);
    return existing;
  }
  const created: SessionMemoryEntry = { expandedFolds: new Map() };
  sessionMemory.set(sessionId, created);
  if (sessionMemory.size > MAX_TRACKED_SESSIONS) {
    const oldest = sessionMemory.keys().next();
    if (!oldest.done) sessionMemory.delete(oldest.value);
  }
  return created;
}

export function getSavedChatScroll(sessionId: string | null | undefined): ChatSessionScrollState | null {
  if (!sessionId) return null;
  return sessionMemory.get(sessionId)?.scroll ?? null;
}

export function saveChatScroll(
  sessionId: string | null | undefined,
  state: ChatSessionScrollState,
): void {
  if (!sessionId) return;
  touchSession(sessionId).scroll = state;
}

export function getSavedWorkLogOpen(
  sessionId: string | null | undefined,
  foldKey: string,
): boolean | undefined {
  if (!sessionId) return undefined;
  return sessionMemory.get(sessionId)?.expandedFolds.get(foldKey);
}

export function saveWorkLogOpen(
  sessionId: string | null | undefined,
  foldKey: string,
  open: boolean,
): void {
  if (!sessionId) return;
  touchSession(sessionId).expandedFolds.set(foldKey, open);
}

export function markSteeredMessageId(messageId: string): void {
  if (!messageId) return;
  steeredMessageIds.delete(messageId);
  steeredMessageIds.add(messageId);
  if (steeredMessageIds.size > MAX_TRACKED_STEERS) {
    const oldest = steeredMessageIds.values().next();
    if (!oldest.done) steeredMessageIds.delete(oldest.value);
  }
}

export function isSteeredMessageId(messageId: string | null | undefined): boolean {
  if (!messageId) return false;
  return steeredMessageIds.has(messageId);
}

/** Test-only reset for module-level memory. */
export function resetChatViewMemory(): void {
  sessionMemory.clear();
  steeredMessageIds.clear();
}
