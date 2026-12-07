import { create } from "zustand";

/**
 * Session-scoped (in-memory, never persisted to localStorage) UI state for
 * long comment body folding and the comment reader modal.
 *
 * Kept separate from `useCommentCollapseStore`, which persists whole-thread
 * collapse across sessions. Single-comment body folding is viewport protection:
 * expanding a long comment for reading, in-page find, or an annotation jump
 * lives only for the current session.
 */
interface CommentBodyFoldStore {
  /** Comments explicitly expanded (by click, in-page find, annotation jump, or freshly posted). */
  expandedIds: ReadonlySet<string>;
  /** Comments explicitly folded back by the user (overrides draft-annotation exemption). */
  manuallyCollapsedIds: ReadonlySet<string>;
  /** Currently open comment reader modal id, if any (pauses page-level Cmd/Ctrl+F). */
  activeReaderCommentId: string | null;
  expand: (commentId: string) => void;
  collapse: (commentId: string) => void;
  setActiveReader: (commentId: string | null) => void;
  reset: () => void;
}

const EMPTY_SET: ReadonlySet<string> = new Set();

export const useCommentBodyFoldStore = create<CommentBodyFoldStore>((set) => ({
  expandedIds: EMPTY_SET,
  manuallyCollapsedIds: EMPTY_SET,
  activeReaderCommentId: null,
  expand: (commentId) =>
    set((s) => {
      if (s.expandedIds.has(commentId) && !s.manuallyCollapsedIds.has(commentId)) {
        return s;
      }
      const nextExpanded = new Set(s.expandedIds);
      nextExpanded.add(commentId);
      let nextManual: ReadonlySet<string> = s.manuallyCollapsedIds;
      if (nextManual.has(commentId)) {
        const copy = new Set(nextManual);
        copy.delete(commentId);
        nextManual = copy;
      }
      return { expandedIds: nextExpanded, manuallyCollapsedIds: nextManual };
    }),
  collapse: (commentId) =>
    set((s) => {
      if (!s.expandedIds.has(commentId) && s.manuallyCollapsedIds.has(commentId)) {
        return s;
      }
      let nextExpanded: ReadonlySet<string> = s.expandedIds;
      if (nextExpanded.has(commentId)) {
        const copy = new Set(nextExpanded);
        copy.delete(commentId);
        nextExpanded = copy;
      }
      const nextManual = new Set(s.manuallyCollapsedIds);
      nextManual.add(commentId);
      return { expandedIds: nextExpanded, manuallyCollapsedIds: nextManual };
    }),
  setActiveReader: (commentId) =>
    set((s) => (s.activeReaderCommentId === commentId ? s : { activeReaderCommentId: commentId })),
  reset: () =>
    set({
      expandedIds: EMPTY_SET,
      manuallyCollapsedIds: EMPTY_SET,
      activeReaderCommentId: null,
    }),
}));
