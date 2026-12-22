// @vitest-environment node
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it, vi } from "vitest";

vi.mock("expo-router", () => ({
  DefaultTheme: { dark: false, colors: {} },
  DarkTheme: { dark: true, colors: {} },
}));

const CSS = readFileSync(join(__dirname, "../global.css"), "utf8");

function cssBlock(selector: string): Record<string, string> {
  const start = CSS.indexOf(`${selector} {`);
  expect(start, `missing ${selector} block in global.css`).toBeGreaterThanOrEqual(0);
  const end = CSS.indexOf("}", start);
  const body = CSS.slice(start, end);
  const vars: Record<string, string> = {};
  for (const match of body.matchAll(/--([a-z0-9-]+):\s*([^;]+);/g)) {
    vars[match[1]!] = match[2]!.trim();
  }
  return vars;
}

const KEY_TO_CSS: Record<string, string> = {
  background: "background",
  foreground: "foreground",
  card: "card",
  cardForeground: "card-foreground",
  popover: "popover",
  popoverForeground: "popover-foreground",
  primary: "primary",
  primaryForeground: "primary-foreground",
  secondary: "secondary",
  secondaryForeground: "secondary-foreground",
  muted: "muted",
  mutedForeground: "muted-foreground",
  accent: "accent",
  accentForeground: "accent-foreground",
  destructive: "destructive",
  destructiveForeground: "destructive-foreground",
  border: "border",
  input: "input",
  ring: "ring",
  chart1: "chart-1",
  chart2: "chart-2",
  chart3: "chart-3",
  chart4: "chart-4",
  chart5: "chart-5",
  brand: "brand",
  brandForeground: "brand-foreground",
  success: "success",
  warning: "warning",
  info: "info",
  priority: "priority",
  codeSurface: "code-surface",
  surface1: "surface-1",
  surface2: "surface-2",
};

describe("mobile theme token parity", () => {
  it("keeps lib/theme.ts in lockstep with global.css in both light and dark modes", async () => {
    const { THEME } = await import("./theme");
    const lightCss = cssBlock(":root");
    const darkCss = cssBlock(".dark:root");

    for (const [key, cssVar] of Object.entries(KEY_TO_CSS)) {
      expect(THEME.light[key as keyof typeof THEME.light]).toBe(`hsl(${lightCss[cssVar]})`);
      expect(THEME.dark[key as keyof typeof THEME.dark]).toBe(`hsl(${darkCss[cssVar]})`);
    }
  });

  it("uses distinct dark-calibrated semantic hues and matches web base radius", async () => {
    const { THEME } = await import("./theme");
    expect(THEME.light.radius).toBe("0.5rem");
    expect(THEME.dark.radius).toBe("0.5rem");
    for (const key of ["brand", "success", "warning", "info", "priority", "ring"] as const) {
      expect(THEME.dark[key]).not.toBe(THEME.light[key]);
    }
  });
});
