/**
 * Tracks optimistic-but-failed comment submissions so the timeline can
 * surface an inline "Failed · Retry · Discard" affordance on the row that
 * never made it to the server.
 *
 * The matching optimistic <TimelineEntry> stays in the query cache (the
 * mutation's onError deliberately skips the rollback that would normally
 * snatch it away) — this store carries the metadata needed to re-fire the
 * same submission on Retry, plus an error string for the user.
 *
 * Keyed by the optimistic entry's id (`optimistic-{timestamp}`), which is
 * generated in the mutation's onMutate and threaded back via context. The
 * entry itself plus this store are the two halves of the failed-comment
 * representation — losing either leaves a half-rendered ghost.
 *
 * Session-only — a refresh / pull-to-refresh clears both the optimistic
 * entry (server refetch doesn't include it) and this store entry (timeline
 * remount). Persisting across refresh would require AsyncStorage and
 * server-side draft endpoints, neither in scope for v1.
 */
import { create } from "zustand";

/** One send of a comment: where it goes, what it says, and its key. */
export interface SentCommentPayload {
  /** Workspace, issue, and author the send was made from. The composer only
   *  reuses a key for the same target and author. */
  wsId: string;
  issueId: string;
  authorId: string;
  /** Markdown body the user typed. Re-used as the content of the retry. */
  content: string;
  /** Thread parent id for reply-mode submissions. */
  parentId?: string;
  /** Attachment ids the user uploaded and referenced in `content`. */
  attachmentIds?: string[];
  /** Key of the attempt. Retry must send it again, so a comment the server
   *  did save is not posted twice. */
  idempotencyKey: string;
}

export interface FailedCommentPayload extends SentCommentPayload {
  /** Human-readable error message from the failed mutation — surfaced
   *  inline so the user knows why the send didn't go through. */
  error: string;
}

interface FailedCommentsState {
  /** optimisticId → payload */
  failed: Record<string, FailedCommentPayload>;
  markFailed: (optimisticId: string, payload: FailedCommentPayload) => void;
  /** Remove an entry from the store. Caller is responsible for separately
   *  clearing the matching optimistic <TimelineEntry> from the query cache
   *  (or letting a successful retry's invalidate do it). */
  clear: (optimisticId: string) => void;
  /** optimisticId → payload of a send whose request has not settled yet.
   *  Lets the composer reuse the key of a send (or retry) still in flight. */
  sending: Record<string, SentCommentPayload>;
  markSending: (optimisticId: string, payload: SentCommentPayload) => void;
  clearSending: (optimisticId: string) => void;
}

export const useFailedCommentsStore = create<FailedCommentsState>(
  (set, get) => ({
    failed: {},
    markFailed: (optimisticId, payload) => {
      set({ failed: { ...get().failed, [optimisticId]: payload } });
    },
    clear: (optimisticId) => {
      const current = get().failed;
      if (!(optimisticId in current)) return;
      const next = { ...current };
      delete next[optimisticId];
      set({ failed: next });
    },
    sending: {},
    markSending: (optimisticId, payload) => {
      set({ sending: { ...get().sending, [optimisticId]: payload } });
    },
    clearSending: (optimisticId) => {
      const current = get().sending;
      if (!(optimisticId in current)) return;
      const next = { ...current };
      delete next[optimisticId];
      set({ sending: next });
    },
  }),
);
