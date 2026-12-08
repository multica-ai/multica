/**
 * iOS build number (`CFBundleVersion`): MMDD plus a two-digit counter, so the
 * first build on Dec 8 is `120801` and the second `120802`. The counter starts
 * over each day and lives in `.build-number.json` beside app.config.ts — that
 * file records this checkout's build history rather than source, and Apple
 * only requires a numbered build to be new and higher than the last one.
 *
 * app.config.ts reads the value; nothing writes it during config evaluation,
 * because expo loads the config several times per command. plugins/with-build-number
 * advances the counter after the native project is written, so each derivation
 * consumes exactly one number.
 *
 *   node scripts/build-number.js          # print the current number
 *   node scripts/build-number.js --next   # advance, then print it
 *
 * CommonJS rather than TypeScript because app.config.ts imports it and Expo
 * compiles the config to CJS before requiring it, resolving only JS/JSON.
 */

const { existsSync, readFileSync, writeFileSync } = require("node:fs");
const { dirname, join, resolve } = require("node:path");

/**
 * @typedef {{ day: string, seq: number }} BuildNumberState
 */

const STATE_FILE = ".build-number.json";

/** The format is two digits, so a single day tops out at 99 builds. */
const MAX_SEQ = 99;

/** @param {number} value */
const pad2 = (value) => String(value).padStart(2, "0");

/**
 * `1208` for Dec 8, in the machine's local time.
 *
 * @param {Date} [date]
 * @returns {string}
 */
function dayStamp(date = new Date()) {
  return `${pad2(date.getMonth() + 1)}${pad2(date.getDate())}`;
}

/**
 * `{ day: "1208", seq: 1 }` → `"120801"`.
 *
 * @param {BuildNumberState} state
 * @returns {string}
 */
function formatBuildNumber(state) {
  return `${state.day}${pad2(state.seq)}`;
}

/**
 * The number to issue today: the stored one when it belongs to today.
 *
 * @param {unknown} stored
 * @param {string} day
 * @returns {BuildNumberState}
 */
function currentState(stored, day) {
  const usable =
    typeof stored === "object" &&
    stored !== null &&
    stored.day === day &&
    typeof stored.seq === "number" &&
    Number.isInteger(stored.seq) &&
    stored.seq >= 1 &&
    stored.seq <= MAX_SEQ;

  return usable ? { day, seq: stored.seq } : { day, seq: 1 };
}

/**
 * The state to store after handing out `state`, i.e. the next number.
 *
 * @param {BuildNumberState} state
 * @returns {BuildNumberState}
 */
function advancedState(state) {
  if (state.seq >= MAX_SEQ) {
    throw new Error(
      `build number ${formatBuildNumber(state)} used the last of today's 99 slots`,
    );
  }
  return { day: state.day, seq: state.seq + 1 };
}

/**
 * Nearest ancestor of `startDir` holding app.config.ts, i.e. apps/mobile.
 *
 * @param {string} [startDir]
 * @returns {string}
 */
function projectRoot(startDir = process.cwd()) {
  let dir = resolve(startDir);
  for (let depth = 0; depth < 8; depth += 1) {
    if (existsSync(join(dir, "app.config.ts"))) return dir;
    const parent = dirname(dir);
    if (parent === dir) break;
    dir = parent;
  }
  throw new Error(`app.config.ts not found at or above ${startDir}`);
}

/**
 * @param {string} root
 * @returns {unknown}
 */
function readStoredState(root) {
  const file = join(root, STATE_FILE);
  if (!existsSync(file)) return null;
  try {
    return JSON.parse(readFileSync(file, "utf8"));
  } catch {
    return null;
  }
}

/**
 * The number this build gets, without touching the stored counter.
 *
 * @param {string} [root]
 * @param {Date} [date]
 * @returns {string}
 */
function readBuildNumber(root = projectRoot(), date = new Date()) {
  return formatBuildNumber(currentState(readStoredState(root), dayStamp(date)));
}

/**
 * Hand out the current number and store the next one.
 *
 * @param {string} [root]
 * @param {Date} [date]
 * @returns {string}
 */
function advanceBuildNumber(root = projectRoot(), date = new Date()) {
  const issued = currentState(readStoredState(root), dayStamp(date));
  writeFileSync(
    join(root, STATE_FILE),
    `${JSON.stringify(advancedState(issued), null, 2)}\n`,
  );
  return formatBuildNumber(issued);
}

if (process.argv[1] && /build-number\.(js|mjs)$/.test(process.argv[1])) {
  // Anchor to this file rather than the caller's cwd, so the counter is the
  // same file whether the script runs from apps/mobile or a parent shell.
  const root = projectRoot(dirname(resolve(process.argv[1])));
  console.log(
    process.argv.includes("--next")
      ? advanceBuildNumber(root)
      : readBuildNumber(root),
  );
}

module.exports = {
  STATE_FILE,
  advanceBuildNumber,
  advancedState,
  currentState,
  dayStamp,
  formatBuildNumber,
  projectRoot,
  readBuildNumber,
};
