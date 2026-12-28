"use client";

import { create } from "zustand";

/**
 * Cards that slide into the bottom-right corner. The layout tour (`tour`)
 * holds it for its whole run, so no other card arrives in the middle of it.
 */
export type CornerCard =
  | "update"
  | "desktop-handoff"
  | "whats-new"
  | "star"
  | "trial"
  | "tour";

/**
 * Held in `activeDialogs` by the full-window setup of Multica 1.0. Desktop
 * keeps the app mounted behind it, where its prompts would float on top.
 */
export const SETUP_DIALOG = "setup";

const CORNER_PRIORITY: Record<CornerCard, number> = {
  update: 0,
  "desktop-handoff": 0,
  trial: 1,
  star: 2,
  "whats-new": 3,
  tour: 4,
};

function isStackableCornerCard(card: CornerCard): boolean {
  return card !== "whats-new" && card !== "tour";
}

function sortCornerStack(cards: readonly CornerCard[]): CornerCard[] {
  return [...cards].sort((a, b) => CORNER_PRIORITY[a] - CORNER_PRIORITY[b]);
}

function effectiveCornerStack(
  corner: CornerCard | null,
  cornerStack: readonly CornerCard[],
): CornerCard[] {
  if (corner === null || !isStackableCornerCard(corner)) return [];
  if (cornerStack.includes(corner)) return [...cornerStack];
  return sortCornerStack([...cornerStack, corner]);
}

interface SessionPromptStore {
  /**
   * A prompt that asks something of the user has been shown this app session.
   * Shared by the source survey and the GitHub star prompt; the What's new
   * deck only informs, so it neither spends nor respects this.
   */
  prompted: boolean;
  /** The What's new deck has been dealt this app session. */
  deckDealt: boolean;
  /** The source survey is open, or has yet to decide whether to open. */
  surveyPending: boolean;
  /**
   * Standalone dialogs that manage their own open state outside `useModalStore`
   * (e.g. `AutoArchivePromptDialog`). Proactive dialogs yield while any entry
   * is present so two dialogs never stack.
   */
  activeDialogs: readonly string[];
  /** True while a higher-priority desktop update card is waiting for or holding the corner. */
  updatePending: boolean;
  /** True while the desktop update card is playing its exit transition. */
  updateExiting: boolean;
  /** Front-most card holding the bottom-right corner (or null when empty). */
  corner: CornerCard | null;
  /**
   * Ordered stack of active text-based persistent corner notices (highest
   * priority first: `update` -> `trial` -> `star`). `whats-new` and `tour`
   * are exclusive: neither shares the corner with another card.
   */
  cornerStack: readonly CornerCard[];
  markPrompted: () => void;
  markDeckDealt: () => void;
  setSurveyPending: (pending: boolean) => void;
  setDialogOpen: (id: string, open: boolean) => void;
  setUpdatePending: (pending: boolean) => void;
  setUpdateExiting: (exiting: boolean) => void;
  /** Whether `card` is currently allowed to occupy or join the corner stack. */
  canClaimCorner: (card: CornerCard) => boolean;
  /** True when `card` now holds or joined the corner stack, false when blocked. */
  claimCorner: (card: CornerCard) => boolean;
  releaseCorner: (card: CornerCard) => void;
  /** Forgets what this session has shown, as a reload would; what is on screen keeps its hold. */
  reset: () => void;
}

/**
 * Keeps the app's own prompts coordinated within an app session: who has
 * interrupted already, whether the survey is about to, and which persistent
 * cards are stacked in the bottom-right corner.
 */
export const useSessionPromptStore = create<SessionPromptStore>((set, get) => ({
  prompted: false,
  deckDealt: false,
  surveyPending: false,
  activeDialogs: [],
  updatePending: false,
  updateExiting: false,
  corner: null,
  cornerStack: [],
  markPrompted: () => set({ prompted: true }),
  markDeckDealt: () => set({ deckDealt: true }),
  setSurveyPending: (pending) => set({ surveyPending: pending }),
  setDialogOpen: (id, open) =>
    set((state) => {
      const present = state.activeDialogs.includes(id);
      if (open === present) return state;
      return {
        activeDialogs: open
          ? [...state.activeDialogs, id]
          : state.activeDialogs.filter((entry) => entry !== id),
      };
    }),
  setUpdatePending: (pending) => {
    if (get().updatePending !== pending) set({ updatePending: pending });
  },
  setUpdateExiting: (exiting) => {
    if (get().updateExiting !== exiting) set({ updateExiting: exiting });
  },
  canClaimCorner: (card) => {
    const { corner, cornerStack, updatePending, updateExiting } = get();
    const activeStack = effectiveCornerStack(corner, cornerStack);
    if (!isStackableCornerCard(card)) {
      if (updatePending) return false;
      return (corner === null || corner === card) && activeStack.length === 0;
    }
    if (corner !== null && !isStackableCornerCard(corner)) return false;
    if (card !== "update") {
      // Block lower-priority cards while Desktop Update is settling before
      // first appearance or mid-exit; once visibly mounted, they may stack behind it.
      if (updatePending && updateExiting) return false;
      if (updatePending && !activeStack.includes("update")) return false;
    }
    return true;
  },
  claimCorner: (card) => {
    const state = get();
    if (!state.canClaimCorner(card)) return false;

    if (!isStackableCornerCard(card)) {
      if (state.corner !== card || state.cornerStack.length > 0) {
        set({ corner: card, cornerStack: [] });
      }
      return true;
    }

    const activeStack = effectiveCornerStack(state.corner, state.cornerStack);
    if (activeStack.includes(card)) {
      const front = activeStack[0] ?? null;
      if (
        state.corner !== front ||
        state.cornerStack.length !== activeStack.length
      ) {
        set({ corner: front, cornerStack: activeStack });
      }
      return true;
    }

    const nextStack = sortCornerStack([...activeStack, card]);
    set({ cornerStack: nextStack, corner: nextStack[0] ?? null });
    return true;
  },
  releaseCorner: (card) => {
    const { corner, cornerStack } = get();
    if (!isStackableCornerCard(card)) {
      if (corner === card) set({ corner: null, cornerStack: [] });
      return;
    }
    const activeStack = effectiveCornerStack(corner, cornerStack);
    if (!activeStack.includes(card)) {
      if (corner === card) set({ corner: null, cornerStack: [] });
      return;
    }
    const nextStack = activeStack.filter((entry) => entry !== card);
    const nextCorner = nextStack[0] ?? null;
    set({ cornerStack: nextStack, corner: nextCorner });
  },
  reset: () => set({ prompted: false, deckDealt: false }),
}));

/** A prompt the dev toolbar asked to show, bypassing its gates. */
export type DevPromptKind = "whats-new" | "whats-new-check" | "star" | "survey";

interface DevPromptRequest {
  kind: DevPromptKind;
  id: number;
}

interface DevPromptStore {
  request: DevPromptRequest | null;
  trigger: (kind: DevPromptKind) => void;
  /** Takes the pending request when it is of `kind`, so a remount does not replay it. */
  take: (kind: DevPromptKind) => boolean;
}

let nextRequestId = 0;

/** Dev toolbar → prompt components. Nothing triggers it outside development. */
export const useDevPromptStore = create<DevPromptStore>((set, get) => ({
  request: null,
  trigger: (kind) => set({ request: { kind, id: ++nextRequestId } }),
  take: (kind) => {
    if (get().request?.kind !== kind) return false;
    set({ request: null });
    return true;
  },
}));
