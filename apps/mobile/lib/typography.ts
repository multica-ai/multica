import type { TextStyle } from "react-native";

/**
 * Tabular figures for dynamic counts, identifiers, and elapsed timers.
 *
 * Do NOT use NativeWind's `className="tabular-nums"`: Tailwind compiles that
 * utility to `font-variant-numeric`, which react-native-css-interop drops on
 * React Native. Passing `TABULAR_NUMS` via `style` applies the working native
 * `fontVariant` property without allocating a fresh style object per render.
 */
export const TABULAR_NUMS: TextStyle = { fontVariant: ["tabular-nums"] };
