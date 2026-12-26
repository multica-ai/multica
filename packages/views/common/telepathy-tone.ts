import { Waves } from "@multica/ui/icons";

/**
 * Telepathy's one accent, shared by every surface that shows a Telepathy
 * message: the timeline card, a Telepathy step in a run's live steps or
 * transcript, a marker chip in the agent's text, and the inbox.
 *
 * The accent is the theme's violet (`--pr-merged`, with its dark-mode and
 * small-text shades). Agent replies, comments and tool steps never use it;
 * the transcript's waterfall shares the hue with the model's light fill, so a
 * Telepathy bar there is solid,
 * and it stays clear of the blue brand and info tokens (selection, focus,
 * "running") and of the warning tone an open ask still takes. Light mode uses
 * the darker text shade so 11–13px copy on the tint keeps AA contrast; dark
 * mode uses the lighter shade for icon and text alike.
 */
export const telepathyTone = {
  /** Icon colour. */
  icon: "text-pr-merged dark:text-pr-merged-dark",
  /** Accent text (labels, the step name). */
  text: "text-pr-merged-text dark:text-pr-merged-dark",
  /** Border of a Telepathy surface. */
  border: "border-pr-merged/30 dark:border-pr-merged-dark/40",
  /** Tinted background of a Telepathy surface. */
  surface: "bg-pr-merged/5 dark:bg-pr-merged-dark/10",
  /** A stronger tint for a header band or a selected row. */
  band: "bg-pr-merged/8 dark:bg-pr-merged-dark/15",
  /** A left edge on a step row (pair with `border-l-2`). */
  edge: "border-l-pr-merged dark:border-l-pr-merged-dark",
  /** The thin vertical rail beside a step. */
  rail: "bg-pr-merged dark:bg-pr-merged-dark",
  /** A kind badge (Question / FYI) on the accent. */
  badge: "bg-pr-merged/10 text-pr-merged-text dark:bg-pr-merged-dark/15 dark:text-pr-merged-dark",
} as const;

/** Telepathy's icon, the same on every surface. */
export const TelepathyIcon = Waves;
