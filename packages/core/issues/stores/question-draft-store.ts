import { create } from "zustand";
import { registerDraftCleanup } from "../../drafts/cleanup-registry";
import { getCurrentSlug, getCurrentWsId } from "../../platform/workspace-storage";
import type { AgentQuestionItem } from "../../types";

/** Stands for the written "Other" answer among a question's selected option ids. */
export const QUESTION_OTHER_OPTION = "__other__";

const MAX_QUESTION_DRAFTS = 100;

export interface QuestionItemDraft {
  selected: string[];
  other: string;
}

/** The unsent answer on one agent question card. */
export interface QuestionCardDraft {
  step: number;
  drafts: Record<string, QuestionItemDraft>;
  /** Optional card-level supplemental note persisted across steps and remounts. */
  note?: string;
}

interface QuestionDraftStore {
  /** Least recently edited first, so the oldest entry is the one evicted. */
  cards: Record<string, QuestionCardDraft>;
  setCard: (key: string, card: QuestionCardDraft) => void;
  clearCard: (key: string) => void;
}

function hasMeaningfulDraft(card: QuestionCardDraft): boolean {
  if (card.step > 0) return true;
  if ((card.note ?? "").trim().length > 0) return true;
  return Object.values(card.drafts).some((d) => d.selected.length > 0 || d.other.trim().length > 0);
}

/**
 * Unsent answers on agent question cards. Session memory on purpose: they
 * survive the card unmounting (scrolled away, another issue or tab), not a
 * reload.
 */
export const useQuestionDraftStore = create<QuestionDraftStore>((set) => ({
  cards: {},
  setCard: (key, card) =>
    set((s) => {
      const { [key]: _previous, ...cards } = s.cards;
      if (hasMeaningfulDraft(card)) cards[key] = card;
      const keys = Object.keys(cards);
      for (const oldest of keys.slice(0, Math.max(0, keys.length - MAX_QUESTION_DRAFTS))) delete cards[oldest];
      return { cards };
    }),
  clearCard: (key) =>
    set((s) => {
      if (!(key in s.cards)) return s;
      const { [key]: _cleared, ...cards } = s.cards;
      return { cards };
    }),
}));

registerDraftCleanup({
  storageKey: "multica_question_card_drafts",
  workspaceScoped: false,
  resetInMemory: () => useQuestionDraftStore.setState({ cards: {} }),
});

export function questionDraftKey(issueId: string, commentId: string): string {
  return `${getCurrentWsId() ?? getCurrentSlug() ?? ""}:${issueId}:${commentId}`;
}

/** Fits a stored draft to the questions as they are now. */
export function sanitizeQuestionDraft(
  stored: QuestionCardDraft | undefined,
  questions: AgentQuestionItem[],
): QuestionCardDraft {
  if (!stored || questions.length === 0) return { step: 0, drafts: {} };
  const step = Math.min(Math.max(0, Math.floor(stored.step)), questions.length - 1);
  const drafts: Record<string, QuestionItemDraft> = {};
  for (const q of questions) {
    const raw = stored.drafts[q.id];
    if (!raw) continue;
    const valid = new Set(q.options.map((o) => o.id));
    if (q.allow_other) valid.add(QUESTION_OTHER_OPTION);
    const known = [...new Set(raw.selected)].filter((id) => valid.has(id));
    const selected = q.type === "single" ? known.slice(0, 1) : known;
    const other = q.allow_other ? raw.other : "";
    if (selected.length > 0 || other.trim().length > 0) drafts[q.id] = { selected, other };
  }
  const note = typeof stored.note === "string" && stored.note.length > 0 ? stored.note : undefined;
  return { step, drafts, ...(note !== undefined ? { note } : {}) };
}
