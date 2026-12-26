#!/usr/bin/env node
/**
 * Keeps product UI on semantic visual tokens instead of raw Tailwind palette
 * colors, raw elevation shadows, arbitrary var-shadows, hand-written
 * `ease-[cubic-bezier(...)]` curves, or arbitrary `z-[...]` layers.
 *
 * Semantic tokens live in `packages/ui/styles/tokens.css` and
 * `packages/ui/styles/theme-variables.css`:
 *   - colors:  `--success`, `--warning`, `--destructive`, `--info`, `--brand`,
 *              `--surface*`, `--muted*`, `--pr-*`, etc.
 *   - shadows: `shadow-surface`, `shadow-menu`, `shadow-floating`,
 *              `shadow-tooltip`, `shadow-page`, `shadow-board-card`
 *   - easing:  `ease-ui-out`, `ease-ui-in`
 *   - layers:  `z-sticky`, `z-chrome`, `z-overlay`, `z-popover`, `z-devtools`
 *
 * Marketing pages (`apps/web/app/(landing)`, `apps/web/features/landing`) and
 * test fixtures are excluded.
 *
 * Run: node scripts/check-ui-visual-tokens.mjs
 */

import { readFileSync, realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { classGroups, repoPath, sourceFiles } from "./ui-class-groups.mjs";

export const productRoots = [
  "packages/ui",
  "packages/views",
  "apps/desktop/src",
  "apps/web",
];

export function isProductSource(relativePath) {
  if (
    relativePath.startsWith("apps/web/features/landing/") ||
    relativePath.startsWith("apps/web/app/(landing)/")
  ) {
    return false;
  }
  if (
    /\.test\.[^/]+$/.test(relativePath) ||
    /\.spec\.[^/]+$/.test(relativePath) ||
    relativePath.includes("/test/") ||
    relativePath.includes("/__tests__/")
  ) {
    return false;
  }
  return true;
}

const colorFamilies =
  "red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|zinc|neutral|stone";
const rawColorRe = new RegExp(
  `^(?:bg|text|border|ring|fill|stroke|from|via|to|outline|decoration|accent|divide|placeholder|shadow)-(?:${colorFamilies})-(?:50|100|200|300|400|500|600|700|800|900|950)(?:/\\d+|/\\[[^\\]]+\\])?$`,
);
const rawShadowRe = /^shadow-(?:2xs|xs|sm|md|lg|xl|2xl)$/;
const tokenizedVarShadowRe =
  /^shadow-\[var\(--(?:surface-shadow|menu-shadow|floating-shadow|tooltip-shadow|page-shadow|board-card-shadow)(?:,[^\]]+)?\)\]$/;
const cubicBezierRe = /^ease-\[cubic-bezier\([^\]]+\)\]$/;
const arbitraryZRe = /^z-\[[^\]]+\]$/;
// Role-named typography scale (`--text-micro`, `--text-caption`, `--text-label`,
// `--text-body`, `--text-title-*`, `--text-display*`) replaces Tailwind's default
// UI size ramp (`text-xs`, `text-sm`, `text-lg`, `text-xl`, `text-3xl`).
// `text-base` (16px mobile input zoom floor), `text-2xl` (emoji containers), and
// `text-4xl+` (editorial hero display headlines) are intentionally left outside.
const rawTextSizeRe = /^text-(?:xs|sm|lg|xl|3xl)(?:\/[^\s]+)?$/;
const definedTypeScale = new Set([
  "text-micro",
  "text-caption",
  "text-label",
  "text-body",
  "text-body-lg",
  "text-title-sm",
  "text-title",
  "text-title-lg",
  "text-display-sm",
  "text-display",
]);
const semanticTypeScalePrefixRe =
  /^text-(?:micro|caption|label|body|title|display)-[a-z0-9-]+(?:\/[^\s]+)?$/;

function utilityName(token) {
  const withoutVariant = token.slice(token.lastIndexOf(":") + 1);
  return withoutVariant.replace(/^!/, "").replace(/!$/, "");
}

function classify(token) {
  const utility = utilityName(token);
  if (rawColorRe.test(utility)) {
    return "raw-color";
  }
  if (rawShadowRe.test(utility)) {
    return "raw-shadow";
  }
  if (tokenizedVarShadowRe.test(utility)) {
    return "var-shadow";
  }
  if (cubicBezierRe.test(utility)) {
    return "cubic-bezier";
  }
  if (arbitraryZRe.test(utility)) {
    return "arbitrary-z";
  }
  if (rawTextSizeRe.test(utility)) {
    return "raw-text-size";
  }
  const baseUtility = utility.split("/")[0];
  if (
    semanticTypeScalePrefixRe.test(utility) &&
    !definedTypeScale.has(baseUtility) &&
    !baseUtility.startsWith("text-display-chip")
  ) {
    return "unknown-text-scale";
  }
  return null;
}

const HINTS = {
  "raw-color": "use a semantic color token (e.g. text-warning, bg-success/10, border-destructive/30)",
  "raw-shadow": "use a semantic elevation token (shadow-surface, shadow-menu, shadow-floating, shadow-tooltip)",
  "var-shadow": "use the @theme shadow alias (shadow-surface, shadow-menu, shadow-floating, shadow-page, shadow-board-card)",
  "cubic-bezier": "use ease-ui-out or ease-ui-in from packages/ui/styles/tokens.css",
  "arbitrary-z": "use a z-layer token (z-sticky, z-chrome, z-overlay, z-popover, z-devtools) or numeric z-*",
  "raw-text-size": "use the role-named typography scale in packages/ui/styles/tokens.css (text-micro, text-caption, text-label, text-body, text-title-sm, text-title, text-title-lg, text-display-sm, text-display)",
  "unknown-text-scale": "unknown type scale step — use a defined step from packages/ui/styles/tokens.css (text-micro, text-caption, text-label, text-body, text-body-lg, text-title-sm, text-title, text-title-lg, text-display-sm, text-display)",
};

export function visualTokenViolations(sourceText, filePath) {
  const file = repoPath(filePath);
  const violations = [];
  for (const strings of classGroups(sourceText, filePath)) {
    for (const string of strings) {
      for (const token of string.text.split(/\s+/)) {
        if (!token) continue;
        const kind = classify(token);
        if (!kind) continue;
        violations.push({
          file,
          line: string.line,
          column: string.column,
          token,
          kind,
          hint: HINTS[kind],
        });
      }
    }
  }
  return violations;
}

function main() {
  const files = sourceFiles(productRoots).filter((file) => isProductSource(repoPath(file)));
  const violations = files.flatMap((file) =>
    visualTokenViolations(readFileSync(file, "utf8"), file),
  );

  if (violations.length > 0) {
    console.error(`Un-tokenized visual utilities (${violations.length})`);
    for (const violation of violations) {
      console.error(
        `  ${violation.file}:${violation.line}:${violation.column}  ${violation.token} — ${violation.hint}`,
      );
    }
    process.exit(1);
  }

  console.log(`UI visual tokens clean (${files.length} source files checked).`);
}

if (
  process.argv[1] &&
  realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))
) {
  main();
}
