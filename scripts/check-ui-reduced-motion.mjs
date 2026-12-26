#!/usr/bin/env node
/**
 * Ensures Tailwind looping animation utilities (`animate-spin`, `animate-pulse`,
 * `animate-ping`, `animate-bounce`) in product UI always carry
 * `motion-reduce:animate-none` on the same element.
 *
 * The Appearance "Reduce motion" switch zeroes CSS animations globally, while
 * the OS `prefers-reduced-motion: reduce` setting only reaches Tailwind
 * utilities via `motion-reduce:*` variants. Pairing every utility animation
 * with `motion-reduce:animate-none` prevents animation leakage when only the
 * OS preference is enabled.
 *
 * Run: node scripts/check-ui-reduced-motion.mjs
 */

import { readFileSync, realpathSync } from "node:fs";
import { fileURLToPath } from "node:url";

import { classGroups, repoPath, sourceFiles } from "./ui-class-groups.mjs";
import { isProductSource, productRoots } from "./check-ui-visual-tokens.mjs";

const animatedUtilityRe = /^animate-(?:spin|pulse|ping|bounce)$/;
const reducedMotionStopRe = /^motion-reduce:(?:!)?(?:animate-none|\[animation:none\])!?$/;

function utilityName(token) {
  const withoutVariant = token.slice(token.lastIndexOf(":") + 1);
  return withoutVariant.replace(/^!/, "").replace(/!$/, "");
}

export function classGroupViolations(strings) {
  const tokens = strings.flatMap((string) =>
    string.text
      .split(/\s+/)
      .filter(Boolean)
      .map((token) => ({ string, token })),
  );

  if (tokens.some(({ token }) => reducedMotionStopRe.test(token))) {
    return [];
  }

  return tokens.filter(({ token }) => animatedUtilityRe.test(utilityName(token)));
}

export function reducedMotionViolations(sourceText, filePath) {
  const file = repoPath(filePath);
  return classGroups(sourceText, filePath).flatMap((strings) =>
    classGroupViolations(strings).map(({ string, token }) => ({
      file,
      line: string.line,
      column: string.column,
      token,
    })),
  );
}

function main() {
  const files = sourceFiles(productRoots).filter((file) => isProductSource(repoPath(file)));
  const violations = files.flatMap((file) =>
    reducedMotionViolations(readFileSync(file, "utf8"), file),
  );

  if (violations.length > 0) {
    console.error(`TSX animations missing motion-reduce:animate-none (${violations.length})`);
    for (const violation of violations) {
      console.error(
        `  ${violation.file}:${violation.line}:${violation.column}  ${violation.token}`,
      );
    }
    console.error(
      "\nPair every animate-spin / animate-pulse / animate-ping / animate-bounce utility with `motion-reduce:animate-none` so OS reduced-motion stops it.",
    );
    process.exit(1);
  }

  console.log(`UI reduced-motion utilities clean (${files.length} source files checked).`);
}

if (
  process.argv[1] &&
  realpathSync(process.argv[1]) === realpathSync(fileURLToPath(import.meta.url))
) {
  main();
}
