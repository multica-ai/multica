export const UI_EASE_OUT = [0.23, 1, 0.32, 1] as const;
export const UI_EASE_IN = [0.4, 0, 1, 1] as const;
export const UI_EASE_OUT_CSS = "cubic-bezier(0.23, 1, 0.32, 1)";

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

export const UI_MOTION_DURATION = {
  micro: 0.1,
  fast: 0.15,
  standard: 0.2,
} as const;
