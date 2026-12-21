/**
 * TypeScript mirror of the CSS variables defined in apps/mobile/global.css.
 *
 * - `THEME` is the raw token object for inline styles, animations, and
 *   anywhere a Tailwind class can't reach.
 * - `NAV_THEME` is the React Navigation theme — passed into <ThemeProvider />
 *   in app/_layout.tsx so headers, modals, and the back button match.
 *
 * If you change a variable in global.css, update the matching key here.
 * See apps/mobile/AGENTS.md, "Theming model", for the sync rule.
 */
import { DarkTheme, DefaultTheme, type Theme } from "expo-router";

export const THEME = {
  light: {
    background: "hsl(0 0% 98.9%)",
    foreground: "hsl(240 3.6% 15%)",
    card: "hsl(0 0% 100%)",
    cardForeground: "hsl(240 3.6% 15%)",
    popover: "hsl(0 0% 100%)",
    popoverForeground: "hsl(240 3.6% 15%)",
    primary: "hsl(240 6% 10%)",
    primaryForeground: "hsl(0 0% 98.5%)",
    secondary: "hsl(240 3.2% 95.4%)",
    secondaryForeground: "hsl(240 3.6% 15%)",
    muted: "hsl(240 3.2% 95.4%)",
    mutedForeground: "hsl(240 3.8% 39.5%)",
    accent: "hsl(240 3.2% 95.4%)",
    accentForeground: "hsl(240 3.6% 15%)",
    destructive: "hsl(357 100% 45.3%)",
    destructiveForeground: "hsl(0 0% 98.5%)",
    border: "hsl(240 4% 89%)",
    input: "hsl(240 4% 87%)",
    ring: "hsl(213 75% 45.6%)",
    radius: "0.5rem",
    chart1: "hsl(212 72.5% 46.4%)",
    chart2: "hsl(213 68.7% 61.2%)",
    chart3: "hsl(214 77.9% 73.2%)",
    chart4: "hsl(214 76.8% 83.3%)",
    chart5: "hsl(214 73.1% 91.1%)",

    // Multica semantic tokens (aligned with Web/Desktop)
    brand: "hsl(210 100% 44.5%)",
    brandForeground: "hsl(0 0% 98.5%)",
    success: "hsl(129 65.8% 32.2%)",
    warning: "hsl(33 100% 29.6%)",
    info: "hsl(208 100% 41.7%)",
    priority: "hsl(28 100% 46.3%)",
    codeSurface: "hsl(240 4% 92%)",
    surface1: "hsl(240 3% 97.5%)",
    surface2: "hsl(240 3.5% 91%)",
  },
  dark: {
    background: "hsl(240 7.6% 6.2%)",
    foreground: "hsl(240 8.8% 93.3%)",
    card: "hsl(240 6.3% 9.5%)",
    cardForeground: "hsl(240 8.8% 93.3%)",
    popover: "hsl(240 5.4% 13.6%)",
    popoverForeground: "hsl(240 8.8% 93.3%)",
    primary: "hsl(240 5.9% 90%)",
    primaryForeground: "hsl(240 6% 10%)",
    secondary: "hsl(240 3.8% 17.1%)",
    secondaryForeground: "hsl(240 8.8% 93.3%)",
    muted: "hsl(240 3.8% 17.1%)",
    mutedForeground: "hsl(240 5.7% 64.3%)",
    accent: "hsl(240 3.8% 17.1%)",
    accentForeground: "hsl(240 8.8% 93.3%)",
    destructive: "hsl(359 100% 69.6%)",
    destructiveForeground: "hsl(0 0% 98.5%)",
    border: "hsl(240 4.5% 19.5%)",
    input: "hsl(240 4.5% 22%)",
    ring: "hsl(214 89.7% 64.3%)",
    radius: "0.5rem",
    chart1: "hsl(212 100% 67.5%)",
    chart2: "hsl(213 60.3% 56.2%)",
    chart3: "hsl(213 43.9% 44%)",
    chart4: "hsl(214 33.7% 32.1%)",
    chart5: "hsl(214 24% 20.9%)",

    // Multica semantic tokens (dark mode, tuned for dark elevation surfaces)
    brand: "hsl(213 83.3% 59.7%)",
    brandForeground: "hsl(0 0% 98.5%)",
    success: "hsl(125 38.2% 47.2%)",
    warning: "hsl(39 80.8% 56.5%)",
    info: "hsl(206 93.5% 51.4%)",
    priority: "hsl(24 91.8% 57.5%)",
    codeSurface: "hsl(240 5% 15.5%)",
    surface1: "hsl(240 6.3% 9.5%)",
    surface2: "hsl(240 5% 21%)",
  },
};

export const NAV_THEME: Record<"light" | "dark", Theme> = {
  light: {
    ...DefaultTheme,
    colors: {
      background: THEME.light.background,
      border: THEME.light.border,
      card: THEME.light.card,
      notification: THEME.light.destructive,
      primary: THEME.light.primary,
      text: THEME.light.foreground,
    },
  },
  dark: {
    ...DarkTheme,
    colors: {
      background: THEME.dark.background,
      border: THEME.dark.border,
      card: THEME.dark.card,
      notification: THEME.dark.destructive,
      primary: THEME.dark.primary,
      text: THEME.dark.foreground,
    },
  },
};
