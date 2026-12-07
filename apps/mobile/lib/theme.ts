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
    background: "hsl(40 22% 97.5%)",
    foreground: "hsl(30 6% 7%)",
    card: "hsl(45 40% 99.5%)",
    cardForeground: "hsl(30 6% 7%)",
    popover: "hsl(45 40% 99.5%)",
    popoverForeground: "hsl(30 6% 7%)",
    primary: "hsl(30 6% 7%)",
    primaryForeground: "hsl(0 0% 100%)",
    secondary: "hsl(40 10% 93%)",
    secondaryForeground: "hsl(30 6% 10%)",
    muted: "hsl(40 10% 93%)",
    mutedForeground: "hsl(40 4% 35%)",
    accent: "hsl(40 10% 93%)",
    accentForeground: "hsl(30 6% 10%)",
    destructive: "hsl(0 62% 47%)",
    destructiveForeground: "hsl(0 0% 100%)",
    border: "hsl(40 8% 87.5%)",
    input: "hsl(40 8% 87.5%)",
    ring: "hsl(225 71% 58%)",
    radius: "0.625rem",
    chart1: "hsl(12 76% 61%)",
    chart2: "hsl(173 58% 39%)",
    chart3: "hsl(197 37% 24%)",
    chart4: "hsl(43 74% 66%)",
    chart5: "hsl(27 87% 67%)",

    // Multica custom
    brand: "hsl(225 71% 58%)",
    brandForeground: "hsl(0 0% 100%)",
    brandSoft: "hsl(225 70% 96%)",
    brandText: "hsl(225 71% 50%)",
    success: "hsl(145 55% 36%)",
    warning: "hsl(38 92% 45%)",
    info: "hsl(217 80% 52%)",
    priority: "hsl(25 90% 52%)",
    codeSurface: "hsl(40 12% 92%)",
    textSecondary: "hsl(40 4% 35%)",
    textTertiary: "hsl(40 4% 41%)",
    textPlaceholder: "hsl(40 3% 55%)",
    borderStrong: "hsl(40 4% 55%)",
    // Surface elevation tiers — see global.css for the full scale.
    surface1: "hsl(45 40% 99.5%)",
    surface2: "hsl(40 12% 92%)",
    surfaceSunken: "hsl(40 14% 94.5%)",
  },
  dark: {
    background: "hsl(30 5% 7%)",
    foreground: "hsl(40 8% 94%)",
    card: "hsl(30 5% 11%)",
    cardForeground: "hsl(40 8% 94%)",
    popover: "hsl(30 5% 11%)",
    popoverForeground: "hsl(40 8% 94%)",
    primary: "hsl(40 8% 94%)",
    primaryForeground: "hsl(30 5% 8%)",
    secondary: "hsl(30 4% 16%)",
    secondaryForeground: "hsl(40 8% 94%)",
    muted: "hsl(30 4% 16%)",
    mutedForeground: "hsl(40 5% 68%)",
    accent: "hsl(30 4% 16%)",
    accentForeground: "hsl(40 8% 94%)",
    destructive: "hsl(0 58% 55%)",
    destructiveForeground: "hsl(0 0% 100%)",
    border: "hsl(30 4% 22%)",
    input: "hsl(30 4% 22%)",
    ring: "hsl(225 71% 66%)",
    radius: "0.625rem",
    chart1: "hsl(220 70% 50%)",
    chart2: "hsl(160 60% 45%)",
    chart3: "hsl(30 80% 55%)",
    chart4: "hsl(280 65% 60%)",
    chart5: "hsl(340 75% 55%)",

    // Multica custom — dark mirrors light until demand
    brand: "hsl(225 71% 58%)",
    brandForeground: "hsl(0 0% 100%)",
    brandSoft: "hsl(225 45% 18%)",
    brandText: "hsl(225 80% 70%)",
    success: "hsl(145 55% 45%)",
    warning: "hsl(38 86% 55%)",
    info: "hsl(217 85% 65%)",
    priority: "hsl(25 90% 60%)",
    // code-surface is the ONE exception that needs a real dark value —
    // see global.css for rationale. Keep this in sync with .dark:root.
    codeSurface: "hsl(30 4% 14%)",
    textSecondary: "hsl(40 5% 68%)",
    textTertiary: "hsl(40 4% 57%)",
    textPlaceholder: "hsl(40 3% 42%)",
    borderStrong: "hsl(40 4% 45%)",
    // Dark elevation tiers — lightness INCREASES with elevation. See global.css.
    surface1: "hsl(30 5% 11%)",
    surface2: "hsl(30 4% 16%)",
    surfaceSunken: "hsl(30 5% 6%)",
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
