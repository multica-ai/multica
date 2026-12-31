export const UI_EASE_OUT = [0.23, 1, 0.32, 1] as const;
export const UI_EASE_IN = [0.4, 0, 1, 1] as const;
export const UI_EASE_OUT_CSS = "cubic-bezier(0.23, 1, 0.32, 1)";
export const UI_EASE_IN_CSS = "cubic-bezier(0.4, 0, 1, 1)";
/** Subtle confirmation overshoot — reserved for micro badges/checks, never layouts. */
export const UI_EASE_SPRING_CSS = "cubic-bezier(0.34, 1.56, 0.64, 1)";

/** Selected-state indicators (SegmentedToggle, view switchers, active pills). */
export const UI_INDICATOR_SPRING = {
  type: "spring",
  stiffness: 500,
  damping: 38,
} as const;

/** Tactile micro-elements (reaction chips, badges, compact pops). */
export const UI_SPRING_SNAPPY = {
  type: "spring",
  stiffness: 520,
  damping: 36,
  mass: 0.8,
} as const;

/** Sliding drawers and detail sidebars. */
export const UI_SPRING_PANEL = {
  type: "spring",
  stiffness: 420,
  damping: 38,
  mass: 0.8,
} as const;

/** Gentle layout reflows (batch bars, chip rows). */
export const UI_SPRING_GENTLE = {
  type: "spring",
  stiffness: 340,
  damping: 32,
} as const;

/**
 * Shared 4-tier UI duration ladder (seconds):
 * - micro (100ms): exits, hover/press feedback
 * - fast (150ms): entries, row add/remove, icon swaps, compact collapses
 * - standard (200ms): expand/collapse, panels/drawers, shared indicators
 * - narrative (260ms): AI agent tool-call folds and approval settlement morphs
 */
export const UI_MOTION_DURATION = {
  micro: 0.1,
  fast: 0.15,
  standard: 0.2,
  narrative: 0.26,
} as const;

/**
 * Spread into the `animate` target of a container that sets
 * `overflow: "hidden"` in `initial` and `exit`: it clips while the size
 * changes and stops once settled.
 *
 * `overflow` has to be in the target as well as in `transitionEnd`. With only
 * `transitionEnd`, Motion has no motion value for it when the animation ends,
 * so it records `visible` without scheduling a render, and the element keeps
 * its inline `overflow: hidden` until something else makes it render.
 */
export const UI_CLIP_UNTIL_SETTLED = {
  overflow: "hidden",
  transitionEnd: { overflow: "visible" },
} as const;
