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
 * - The row each sent message was first drawn in (`bindSentRow`).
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
const MAX_TRACKED_SENT_ROWS = 800;

const sessionMemory = new Map<string, SessionMemoryEntry>();
const steeredMessageIds = new Set<string>();
/** Server message / task ID -> the optimistic ID its row was first drawn with. */
const sentRowIds = new Map<string, string>();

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

/** The optimistic ID was a guess; the server may have started or queued a run instead. */
export function unmarkSteeredMessageId(messageId: string): void {
  steeredMessageIds.delete(messageId);
}

/**
 * Keep a sent message in the row it was first drawn in once the server names
 * it. A new row key would remount the row, which is then placed by its
 * estimated height, replays enter / exit motion and reloads its images.
 *
 * Replaces what `optimisticId` was bound to: a realtime match is made by text,
 * and the send response that follows is the authority.
 */
export function bindSentRow(optimisticId: string, serverIds: readonly (string | null | undefined)[]): void {
  const ids = serverIds.filter((id): id is string => Boolean(id));
  for (const [id, row] of sentRowIds) {
    if (row === optimisticId && !ids.includes(id)) sentRowIds.delete(id);
  }
  for (const id of ids) sentRowIds.set(id, optimisticId);
  while (sentRowIds.size > MAX_TRACKED_SENT_ROWS) {
    sentRowIds.delete(sentRowIds.keys().next().value!);
  }
}

/** Stable row identity for a message or task ID. */
export function sentRowId(id: string): string {
  return sentRowIds.get(id) ?? id;
}

/** Whether a server ID already continues the row of another send. */
export function isBoundToOtherSend(serverId: string, optimisticId: string): boolean {
  const row = sentRowIds.get(serverId);
  return row !== undefined && row !== optimisticId;
}

/** Test-only reset for module-level memory. */
export function resetChatViewMemory(): void {
  sessionMemory.clear();
  steeredMessageIds.clear();
  sentRowIds.clear();
}
