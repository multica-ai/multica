/**
 * RNR template config (verbatim) + Multica custom token mappings appended.
 *
 * Colors map to CSS variables in apps/mobile/global.css. When changing a
 * variable name there, mirror the change here AND in apps/mobile/lib/theme.ts.
 *
 * See apps/mobile/AGENTS.md, "Theming model", for the sync rule.
 */
const { hairlineWidth } = require("nativewind/theme");
const radiusTokens = require("./lib/radius-tokens.json");

const borderRadius = Object.fromEntries(
  Object.entries(radiusTokens).map(([name, value]) => [name, `${value}px`]),
);

/** @type {import('tailwindcss').Config} */
module.exports = {
  darkMode: "class",
  content: ["./app/**/*.{ts,tsx}", "./components/**/*.{ts,tsx}"],
  presets: [require("nativewind/preset")],
  theme: {
    extend: {
      colors: {
        border: "hsl(var(--border))",
        input: "hsl(var(--input))",
        ring: "hsl(var(--ring))",
        background: "hsl(var(--background))",
        foreground: "hsl(var(--foreground))",
        primary: {
          DEFAULT: "hsl(var(--primary))",
          foreground: "hsl(var(--primary-foreground))",
        },
        secondary: {
          DEFAULT: "hsl(var(--secondary))",
          foreground: "hsl(var(--secondary-foreground))",
        },
        destructive: {
          DEFAULT: "hsl(var(--destructive))",
          foreground: "hsl(var(--destructive-foreground))",
        },
        muted: {
          DEFAULT: "hsl(var(--muted))",
          foreground: "hsl(var(--muted-foreground))",
        },
        accent: {
          DEFAULT: "hsl(var(--accent))",
          foreground: "hsl(var(--accent-foreground))",
        },
        popover: {
          DEFAULT: "hsl(var(--popover))",
          foreground: "hsl(var(--popover-foreground))",
        },
        card: {
          DEFAULT: "hsl(var(--card))",
          foreground: "hsl(var(--card-foreground))",
        },

        // Multica custom tokens
        brand: {
          DEFAULT: "hsl(var(--brand))",
          foreground: "hsl(var(--brand-foreground))",
        },
        "brand-soft": "hsl(var(--brand-soft))",
        "brand-text": "hsl(var(--brand-text))",
        success: "hsl(var(--success))",
        warning: "hsl(var(--warning))",
        info: "hsl(var(--info))",
        priority: "hsl(var(--priority))",
        "code-surface": "hsl(var(--code-surface))",
        // Text ladder below `foreground`. `muted-foreground` aliases
        // secondary so existing screens keep working while new screens pick
        // the role token directly.
        tertiary: "hsl(var(--text-tertiary))",
        placeholder: "hsl(var(--text-placeholder))",
        "border-strong": "hsl(var(--border-strong))",
        // Surface elevation scale — 5-tier ladder above page bg, sandwiching
        // shadcn's secondary/muted/accent slot. surface-1 sits subtly above
        // page (L 98%, comment bubble use case); surface-2 sits clearly
        // above page (L 90%, nested-inside-surface-1 use case like a code
        // block inside a comment). See global.css for the full scale.
        "surface-1": "hsl(var(--surface-1))",
        "surface-2": "hsl(var(--surface-2))",
        "surface-sunken": "hsl(var(--surface-sunken))",
      },
      // Role-named type scale. Existing `text-xs` / `text-sm` / `text-base`
      // keep their shadcn values; new mobile UI uses these pairs so size,
      // line height and weight stay consistent across screens.
      fontSize: {
        micro: ["11px", { lineHeight: "16px" }],
        caption: ["12px", { lineHeight: "18px" }],
        footnote: ["13px", { lineHeight: "18px" }],
        "body-sm": ["15px", { lineHeight: "20px" }],
        body: ["16px", { lineHeight: "22px" }],
        "body-lg": ["17px", { lineHeight: "26px" }],
        subtitle: ["18px", { lineHeight: "26px" }],
        title: ["20px", { lineHeight: "25px" }],
        headline: ["24px", { lineHeight: "30px" }],
        display: ["28px", { lineHeight: "34px" }],
        "display-lg": ["32px", { lineHeight: "38px" }],
      },
      // React Native cannot consume the web package's CSS custom properties.
      // Keep one mobile source for both NativeWind and inline RN styles; the
      // radius guard verifies these resolved values against the web ladder.
      borderRadius,
      borderWidth: {
        hairline: hairlineWidth(),
      },
      keyframes: {
        "accordion-down": {
          from: { height: "0" },
          to: { height: "var(--radix-accordion-content-height)" },
        },
        "accordion-up": {
          from: { height: "var(--radix-accordion-content-height)" },
          to: { height: "0" },
        },
      },
      animation: {
        "accordion-down": "accordion-down 0.2s ease-out",
        "accordion-up": "accordion-up 0.2s ease-out",
      },
    },
  },
  future: {
    hoverOnlyWhenSupported: true,
  },
  plugins: [require("tailwindcss-animate")],
};
