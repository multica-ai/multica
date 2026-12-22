#!/usr/bin/env node
/**
 * Keeps product UI transitions on Multica's shared motion ladder and easing
 * tokens instead of ad-hoc durations or raw CSS easing keywords.
 *
 * Allowed durations (`packages/ui/styles/tokens.css`, `packages/ui/docs/motion.md`):
 *   - `duration-0`                              instant / reduced motion
 *   - `duration-100` / `duration-ui-micro`      exits, hover & press feedback
 *   - `duration-150` / `duration-ui-fast`       entries, row add/remove, icon swaps
 *   - `duration-200` / `duration-ui-standard`   expand/collapse, panels, indicators
 *   - `duration-260` / `duration-ui-narrative`  AI agent narrative & settlement morphs
 *
 * Allowed easings:
 *   - `ease-ui-out`, `ease-ui-in`, `ease-ui-spring`, `ease-linear`
 *
 * Marketing pages (`apps/web/app/(landing)`, `apps/web/features/landing`) and
 * tests are excluded. Intentional non-UI timing (audio level meters, 1Hz text
 * caret blink, scroll-to-anchor flash decay, native tab-bar hover grace) is
 * allowlisted by exact `file:utility` so exceptions cannot spread silently.
 *
 * Run: node scripts/check-ui-motion-tokens.mjs
 */

import { readFileSync, realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { classGroups, repoPath, sourceFiles } from "./ui-class-groups.mjs";
import { isProductSource, productRoots } from "./check-ui-visual-tokens.mjs";

const ALLOWED_DURATIONS = new Set([
  "duration-0",
  "duration-100",
  "duration-150",
  "duration-200",
  "duration-260",
  "duration-ui-micro",
  "duration-ui-fast",
  "duration-ui-standard",
  "duration-ui-narrative",
]);

const RAW_EASINGS = new Set(["ease-out", "ease-in", "ease-in-out"]);

const durationUtilityRe = /^duration-(?:\d+|\[[^\]]+\]|ui-[a-z-]+)$/;
const arbitraryTransitionTimingRe = /^\[transition-(?:duration|timing-function):[^\]]+\]$/;

/**
 * Exact `relativePath:utility` allowlist for intentional non-transition-ladder
 * timings (caret blink, live audio meters, scroll-to-anchor flash decay).
 */
const motionAllowlist = new Set([
  // 1Hz standard text caret blink inside OTP field.
  "packages/ui/components/ui/input-otp.tsx:duration-1000",
  // Real-time microphone audio level meters (~13Hz smoothing).
  "packages/views/voice/voice-ui.tsx:duration-75",
  "packages/views/settings/components/voice-input-tab.tsx:duration-75",
  // One-shot scroll-to-target attention flash decay (500-700ms fade out).
  "packages/views/issues/components/comment-highlight.ts:duration-500",
  "packages/views/agents/components/agent-detail-inspector.tsx:duration-500",
  "packages/views/settings/components/channels-tab.tsx:duration-700",
  "packages/views/settings/components/settings-layout.tsx:duration-700",
  // Native macOS Desktop tab-bar close-button hover grace.
  "apps/desktop/src/renderer/src/components/tab-bar.tsx:duration-75",
  "apps/desktop/src/renderer/src/components/tab-bar.tsx:duration-[60ms]",
]);

function utilityName(token) {
  let depth = 0;
  let lastColon = -1;
  for (let i = 0; i < token.length; i += 1) {
    const ch = token[i];
    if (ch === "[") depth += 1;
    else if (ch === "]" && depth > 0) depth -= 1;
    else if (ch === ":" && depth === 0) lastColon = i;
  }
  const withoutVariant = lastColon >= 0 ? token.slice(lastColon + 1) : token;
  return withoutVariant.replace(/^!/, "").replace(/!$/, "");
}

function classify(token, relativePath) {
  const utility = utilityName(token);
  if (motionAllowlist.has(`${relativePath}:${utility}`)) {
    return null;
  }
  if (durationUtilityRe.test(utility) && !ALLOWED_DURATIONS.has(utility)) {
    return "off-ladder-duration";
  }
  if (RAW_EASINGS.has(utility)) {
    return "raw-easing";
  }
  if (arbitraryTransitionTimingRe.test(utility)) {
    return "arbitrary-transition-timing";
  }
  return null;
}

export function motionTokenViolations(sourceText, filePath) {
  const file = repoPath(filePath);
  const violations = [];
  for (const strings of classGroups(sourceText, filePath)) {
    for (const string of strings) {
      for (const token of string.text.split(/\s+/)) {
        if (!token) continue;
        const kind = classify(token, file);
        if (!kind) continue;
        violations.push({
          file,
          line: string.line,
          column: string.column,
          token,
          kind,
        });
      }
    }
  }
  return violations;
}

function main() {
  const files = sourceFiles(productRoots).filter((file) => isProductSource(repoPath(file)));
  const violations = files.flatMap((file) =>
    motionTokenViolations(readFileSync(file, "utf8"), file),
  );

  if (violations.length > 0) {
    console.error(`Off-ladder UI motion tokens (${violations.length})`);
    for (const violation of violations) {
      console.error(
        `  ${violation.file}:${violation.line}:${violation.column}  [${violation.kind}] ${violation.token}`,
      );
    }
    console.error(
      "\nUse Multica's shared motion ladder (`duration-100` / `duration-150` / `duration-200` / `duration-260` or `duration-ui-*`) and curves (`ease-ui-out` / `ease-ui-in` / `ease-ui-spring`). See packages/ui/docs/motion.md.",
    );
    process.exit(1);
  }

  console.log(`UI motion tokens clean (${files.length} source files checked).`);
}

if (
  process.argv[1] &&
  realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))
) {
  main();
}
