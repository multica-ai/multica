import assert from "node:assert/strict";
import test from "node:test";
import { resolve } from "node:path";

import {
  classGroupViolations,
  reducedMotionViolations,
} from "./check-ui-reduced-motion.mjs";

const probe = resolve("packages/views/zz-reduced-motion-probe.tsx");
const tokens = (...texts) =>
  classGroupViolations(texts.map((text) => ({ text }))).map((finding) => finding.token);
const findings = (source) =>
  reducedMotionViolations(source, probe).map(({ line, token }) => `${line}:${token}`);

test("flags animate-spin/pulse/ping/bounce without motion-reduce:animate-none", () => {
  assert.deepEqual(tokens("size-4 animate-spin text-brand"), ["animate-spin"]);
  assert.deepEqual(tokens("size-2 rounded-full bg-warning animate-pulse"), ["animate-pulse"]);
  assert.deepEqual(tokens("animate-ping"), ["animate-ping"]);
  assert.deepEqual(tokens("hover:animate-bounce"), ["hover:animate-bounce"]);
});

test("accepts animations paired with motion-reduce:animate-none in the same string or cn() group", () => {
  assert.deepEqual(tokens("size-4 animate-spin motion-reduce:animate-none"), []);
  assert.deepEqual(tokens("size-4", "animate-spin", "motion-reduce:animate-none"), []);
  assert.deepEqual(tokens("animate-pulse motion-reduce:[animation:none]"), []);
  assert.deepEqual(tokens("animate-skeleton"), []);
});

test("groups cn() / clsx() arguments and catches unguarded branches", () => {
  assert.deepEqual(
    findings(`
      const good = cn("size-4", spinning && "animate-spin", "motion-reduce:animate-none");
      const alsoGood = cn("size-4", spinning && "animate-spin motion-reduce:animate-none");
      const bad = cn("size-4", loading && "animate-pulse");
      const raw = <Loader2 className="size-3.5 animate-spin" />;
    `),
    ["4:animate-pulse", "5:animate-spin"],
  );
});
