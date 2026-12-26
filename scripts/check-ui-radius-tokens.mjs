#!/usr/bin/env node
/**
 * Keeps product radii on the shared taxonomy.
 *
 * Bare Tailwind radius utilities are hidden constants in Tailwind v4,
 * bypassing our `--radius-*` scale. Fixed arbitrary lengths create the same
 * drift. The few 2–3px data-visualization marks below are intentional
 * micro-geometry, not product surfaces, and are allowlisted by exact file so
 * the exception cannot spread silently. The landing page's phone mockup is
 * the one other exception: its status-bar glyphs and its hardware frame copy
 * a device's geometry, which no product radius describes.
 *
 * Run: node scripts/check-ui-radius-tokens.mjs
 */

import { readdirSync, readFileSync, realpathSync } from "node:fs";
import { extname, join, relative, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";
import ts from "typescript";

const repoRoot = resolve(import.meta.dirname, "..");
const roots = ["apps/web", "apps/desktop", "apps/mobile", "packages/ui", "packages/views", "packages/ee"];
const extensions = new Set([".ts", ".tsx", ".js", ".jsx", ".mjs", ".mdx"]);
const skippedDirectories = new Set(["node_modules", ".next", ".turbo", "dist", "build", "out"]);
const radiusNames = ["xs", "sm", "md", "lg", "xl", "2xl", "3xl", "4xl"];
const directionalRadius = "(?:t|r|b|l|s|e|x|y|tl|tr|br|bl|ss|se|es|ee)";
const fixedCssLength = /^(?:\d+(?:\.\d+)?|\.\d+)(?:px|rem|em|%|cm|mm|in|pt|pc|q|vh|vw|vmin|vmax|ch|ex|lh|rlh|cap|ic)$/;

const microGeometryAllowlist = new Set([
  "apps/web/features/landing/components/features-section.tsx:rounded-[2px]",
  "apps/web/features/landing/site/demo/hero-blocks.tsx:rounded-[2px]",
  "apps/web/features/landing/site/demo/hero-blocks.tsx:rounded-t-[2px]",
  "apps/web/features/landing/site/demo/mobile-visuals.tsx:rounded-[1px]",
  "apps/web/features/landing/site/demo/mobile-visuals.tsx:rounded-[1.5px]",
  "apps/web/features/landing/site/demo/mobile-visuals.tsx:rounded-[39px]",
  "apps/web/features/landing/site/demo/mobile-visuals.tsx:rounded-[46px]",
  "packages/ui/components/ui/chart.tsx:rounded-[2px]",
  "packages/views/common/task-transcript/run-timeline.tsx:rounded-[3px]",
  "packages/views/dashboard/components/errors-tab.tsx:rounded-[2px]",
  "packages/views/issues/components/gantt-view.tsx:rounded-[2px]",
  "packages/views/runtimes/components/charts/activity-heatmap.tsx:rounded-[2px]",
]);

// Product UI files held to the 4px container spacing grid (see
// packages/ui/docs/geometry.md). Compact inline-control horizontal padding
// (`px-2.5` = 10px, matching `--button-padding-default`) and tight inline
// micro-steps (`p-0.5`, `p-1.5`, `py-1.5`, `gap-1.5`) are intentionally
// allowed; container-level half-grid steps (`p-2.5`, `py-2.5`, `pt-2.5`,
// `pb-2.5`, `mt-2.5`, `mb-2.5`, `gap-2.5`, `gap-3.5`, `p-3.5`, `*-3.5`,
// `p-[3px]`) are blocked across all Web + Desktop product source files
// (`packages/ui`, `packages/views`, `packages/ee`, `apps/desktop`, `apps/web`,
// excluding marketing landing pages and tests).
const containerHalfGridSpacingRe =
  /^(?:p-2\.5|py-2\.5|pt-2\.5|pb-2\.5|mt-2\.5|mb-2\.5|gap-2\.5|gap-x-2\.5|gap-y-2\.5|gap-3\.5|gap-x-3\.5|gap-y-3\.5|p-3\.5|px-3\.5|py-3\.5|pt-3\.5|pb-3\.5|pl-3\.5|pr-3\.5|m-3\.5|mt-3\.5|mb-3\.5|p-\[3px\])$/;
const orphanRadiusCalcRe =
  /^rounded(?:-t|-r|-b|-l|-s|-e|-x|-y|-tl|-tr|-br|-bl|-ss|-se|-es|-ee)?-\[calc\(var\(--radius\)-3px\)\]$/;

function isSpacingGuarded(relativePath) {
  if (
    relativePath.startsWith("apps/mobile/") ||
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

function walk(directory, files = []) {
  for (const entry of readdirSync(directory, { withFileTypes: true })) {
    if (entry.name.startsWith(".") || skippedDirectories.has(entry.name)) continue;
    const path = join(directory, entry.name);
    if (entry.isDirectory()) walk(path, files);
    else if (extensions.has(extname(entry.name))) files.push(path);
  }
  return files;
}

function isStringSegment(node) {
  return (
    ts.isStringLiteral(node) ||
    ts.isNoSubstitutionTemplateLiteral(node) ||
    node.kind === ts.SyntaxKind.TemplateHead ||
    node.kind === ts.SyntaxKind.TemplateMiddle ||
    node.kind === ts.SyntaxKind.TemplateTail
  );
}

function utilityName(token) {
  const withoutVariant = token.slice(token.lastIndexOf(":") + 1);
  return withoutVariant.replace(/^!/, "").replace(/!$/, "");
}

export function radiusViolations(sourceText, filePath) {
  const source = ts.createSourceFile(filePath, sourceText, ts.ScriptTarget.Latest, true);
  const relativePath = relative(repoRoot, filePath).split(sep).join("/");
  const violations = [];

  const visit = (node) => {
    if (isStringSegment(node)) {
      for (const token of node.text.split(/\s+/)) {
        const utility = utilityName(token);
        const bare = new RegExp(`^rounded(?:-${directionalRadius})?$`).test(utility);
        const arbitrary = utility.match(
          new RegExp(`^rounded(?:-${directionalRadius})?-\\[([^\\]]+)\\]$`),
        );
        const fixedArbitrary = arbitrary && fixedCssLength.test(arbitrary[1]);
        const orphanCalc = orphanRadiusCalcRe.test(utility);
        const allowKey = `${relativePath}:${utility}`;
        if (bare || orphanCalc || (fixedArbitrary && !microGeometryAllowlist.has(allowKey))) {
          const { line, character } = source.getLineAndCharacterOfPosition(node.getStart(source));
          violations.push({
            file: relativePath,
            line: line + 1,
            column: character + 1,
            token,
          });
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return violations;
}

/** Reject container-level half-grid spacing steps in guarded UI primitives and nested surfaces. */
export function spacingGridViolations(sourceText, filePath) {
  const relativePath = relative(repoRoot, filePath).split(sep).join("/");
  if (!isSpacingGuarded(relativePath)) return [];

  const source = ts.createSourceFile(filePath, sourceText, ts.ScriptTarget.Latest, true);
  const violations = [];

  const visit = (node) => {
    if (isStringSegment(node)) {
      for (const token of node.text.split(/\s+/)) {
        const utility = utilityName(token);
        if (containerHalfGridSpacingRe.test(utility)) {
          const { line, character } = source.getLineAndCharacterOfPosition(node.getStart(source));
          violations.push({
            file: relativePath,
            line: line + 1,
            column: character + 1,
            token,
          });
        }
      }
    }
    ts.forEachChild(node, visit);
  };
  visit(source);
  return violations;
}

/** Reject orphan non-ladder radius multipliers (e.g. `calc(var(--radius) * 1.25)`) in base.css. */
export function cssOrphanRadiusViolations(cssSource) {
  const violations = [];
  const matches = cssSource.matchAll(/calc\(var\(--radius\)\s*\*\s*1\.25\)/g);
  for (const match of matches) {
    const line = cssSource.slice(0, match.index).split("\n").length;
    violations.push(`packages/ui/styles/base.css:${line}  ${match[0]}`);
  }
  return violations;
}

/** Ensure NativeWind resolves every named radius to the web token value. */
export function radiusScaleViolations(webTokensSource, mobileRadiusTokens) {
  const baseMatch = webTokensSource.match(/--radius:\s*(\d+(?:\.\d+)?)rem\s*;/);
  if (!baseMatch) return ["web base radius is missing"];

  const basePx = Number(baseMatch[1]) * 16;
  const violations = [];
  for (const name of radiusNames) {
    const declaration = webTokensSource.match(
      new RegExp(`--radius-${name}:\\s*([^;]+);`),
    )?.[1].trim();
    if (!declaration) {
      violations.push(`${name}: web token is missing`);
      continue;
    }

    const multiplier = declaration === "var(--radius)"
      ? 1
      : Number(declaration.match(
        /^calc\(var\(--radius\) \* (\d+(?:\.\d+)?)\)$/,
      )?.[1]);
    if (!Number.isFinite(multiplier)) {
      violations.push(`${name}: unsupported web declaration ${declaration}`);
      continue;
    }

    const webValue = basePx * multiplier;
    const mobileValue = mobileRadiusTokens[name];
    if (mobileValue !== webValue) {
      violations.push(`${name}: web=${webValue}px mobile=${String(mobileValue)}px`);
    }
  }
  return violations;
}

function main() {
  const files = roots.flatMap((root) => walk(join(repoRoot, root)));
  const violations = files.flatMap((file) =>
    radiusViolations(readFileSync(file, "utf8"), file),
  );
  const spacingViolations = files.flatMap((file) =>
    spacingGridViolations(readFileSync(file, "utf8"), file),
  );
  const cssViolations = cssOrphanRadiusViolations(
    readFileSync(join(repoRoot, "packages/ui/styles/base.css"), "utf8"),
  );

  const scaleViolations = radiusScaleViolations(
    readFileSync(join(repoRoot, "packages/ui/styles/tokens.css"), "utf8"),
    JSON.parse(readFileSync(join(repoRoot, "apps/mobile/lib/radius-tokens.json"), "utf8")),
  );

  if (scaleViolations.length > 0) {
    console.error(`Web/mobile radius scale drift (${scaleViolations.length})`);
    for (const violation of scaleViolations) console.error(`  ${violation}`);
  }

  if (cssViolations.length > 0) {
    console.error(`Orphan CSS radius calculations (${cssViolations.length})`);
    for (const violation of cssViolations) console.error(`  ${violation}`);
  }

  if (violations.length > 0) {
    console.error(`Un-tokenized product radius utilities (${violations.length})`);
    for (const violation of violations) {
      console.error(
        `  ${violation.file}:${violation.line}:${violation.column}  ${violation.token}`,
      );
    }
    console.error(
      "\nUse a named `rounded-*` token. Add a narrowly scoped allowlist only for genuine data-visualization micro-geometry.",
    );
  }

  if (spacingViolations.length > 0) {
    console.error(`Off-4px-grid container spacing utilities (${spacingViolations.length})`);
    for (const violation of spacingViolations) {
      console.error(
        `  ${violation.file}:${violation.line}:${violation.column}  ${violation.token}`,
      );
    }
    console.error(
      "\nUse 4px-grid container spacing (`p-1`/`p-2`/`p-3`/`p-4`, `px-4`, `py-3`, `mt-3`, `mb-2`). See packages/ui/docs/geometry.md.",
    );
  }

  if (
    scaleViolations.length > 0 ||
    cssViolations.length > 0 ||
    violations.length > 0 ||
    spacingViolations.length > 0
  ) {
    process.exit(1);
  }

  console.log(`UI radius & geometry tokens clean (${files.length} source files checked).`);
}

if (process.argv[1] && realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))) main();
