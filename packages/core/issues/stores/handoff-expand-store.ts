import { create } from "zustand";

/**
 * Tracks which intermediate agent-handoff comments the reader has temporarily
 * expanded in the current session, keyed by issue ID.
 *
 * Keyed on individual comment IDs (rather than group leader IDs) so pinning,
 * editing, or deleting one comment inside an expanded group never accidentally
 * collapses its already-expanded siblings.
 *
 * Deliberately NOT persisted (matches `useResolvedExpandStore`): a reload
 * returns to the default folded state.
 */
interface HandoffExpandStore {
  expandedByIssue: Record<string, ReadonlySet<string>>;
  setExpanded: (issueId: string, commentIds: readonly string[], expand: boolean) => void;
  /** Expand every handoff comment ID in `commentIds` at once. */
  expandAll: (issueId: string, commentIds: readonly string[]) => void;
  /** Fold every expanded handoff comment on this issue back to its bar. */
  collapseAll: (issueId: string) => void;
}

const EMPTY_EXPANDED: ReadonlySet<string> = new Set();

function withoutIssue(
  expandedByIssue: Record<string, ReadonlySet<string>>,
  issueId: string,
) {
  const { [issueId]: _, ...rest } = expandedByIssue;
  return rest;
}

export const useHandoffExpandStore = create<HandoffExpandStore>()((set) => ({
  expandedByIssue: {},
  setExpanded: (issueId, commentIds, expand) =>
    set((s) => {
      if (commentIds.length === 0) return s;
      const current = s.expandedByIssue[issueId] ?? EMPTY_EXPANDED;
      const changed = commentIds.some((id) => current.has(id) !== expand);
      if (!changed) return s;
      const next = new Set(current);
      for (const id of commentIds) {
        if (expand) next.add(id);
        else next.delete(id);
      }
      if (next.size === 0) {
        return { expandedByIssue: withoutIssue(s.expandedByIssue, issueId) };
      }
      return { expandedByIssue: { ...s.expandedByIssue, [issueId]: next } };
    }),
  expandAll: (issueId, commentIds) =>
    set((s) => {
      if (commentIds.length === 0) return s;
      const current = s.expandedByIssue[issueId] ?? EMPTY_EXPANDED;
      if (commentIds.every((id) => current.has(id))) return s;
      const next = new Set(current);
      for (const id of commentIds) next.add(id);
      return { expandedByIssue: { ...s.expandedByIssue, [issueId]: next } };
    }),
  collapseAll: (issueId) =>
    set((s) => {
      if (!(issueId in s.expandedByIssue)) return s;
      return { expandedByIssue: withoutIssue(s.expandedByIssue, issueId) };
    }),
}));

/**
 * Stable-reference selector for one issue's expanded handoff comment IDs.
 */
export function selectExpandedHandoffs(issueId: string) {
  return (s: HandoffExpandStore): ReadonlySet<string> =>
    s.expandedByIssue[issueId] ?? EMPTY_EXPANDED;
}
