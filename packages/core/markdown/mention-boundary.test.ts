import { describe, expect, it } from "vitest";
import {
  isDollarSkillQueryValid,
  isMentionBoundaryAfter,
  isSlashTriggerBoundaryAfter,
} from "./mention-boundary";

// The character-level matrix for the shared mention boundary rule. The wiring —
// that the editor and the mobile composer actually consult it — is covered
// where each of them lives (mention-boundary.test.ts under packages/views and
// mention-serialize.test.ts under apps/mobile).

/** The `@` is placed directly after this text, so its last code point decides. */
const OPENS: Array<[string, string]> = [
  ["nothing at all", ""],
  ["a half-width space", "hello "],
  // A Chinese IME inserts U+3000 for the space key.
  ["a full-width space", "你好　"],
  ["a tab", "hello\t"],
  ["a newline", "hello\n"],
  ["punctuation", "hello("],
  ["a CJK word with no separator", "你好"],
  ["a hiragana word", "こんにちは"],
  ["a katakana word", "テレビ"],
  // U+30FC carries Katakana only as a Script_Extensions value, so it needs the
  // explicit listing in SPACELESS_SCRIPT to count as part of the word.
  ["a katakana word ending in the prolonged sound mark", "コーヒー"],
  ["half-width katakana", "ｺｰﾋｰ"],
  ["a hangul word", "안녕하세요"],
  ["a thai word", "สวัสดี"],
  ["a lao word", "ສະບາຍດີ"],
  ["a khmer word", "ជំរាបសួរ"],
  ["a myanmar word", "မင်္ဂလာပါ"],
  ["a tibetan word", "བཀྲ་ཤིས"],
  ["an emoji", "🎉"],
];

const SHUT: Array<[string, string]> = [
  ["an ASCII word", "hello"],
  ["an ASCII capital", "Hello"],
  ["a digit", "2024"],
  ["an underscore", "snake_case"],
  ["an accented latin word", "café"],
  ["a spanish word", "josé"],
  ["a cyrillic word", "почта"],
  ["a greek word", "αλφα"],
  ["a vietnamese word", "chà"],
  ["a dotted domain", "user@example.com"],
  ["a full ASCII address", "first.last@example.co.uk"],
];

describe("isMentionBoundaryAfter", () => {
  it.each(OPENS)("opens after %s", (_name, before) => {
    expect(isMentionBoundaryAfter(before)).toBe(true);
  });

  it.each(SHUT)("stays shut after %s", (_name, before) => {
    expect(isMentionBoundaryAfter(before)).toBe(false);
  });

  it("reads only the last code point", () => {
    // The caller may hand over a two-unit tail; earlier characters are noise.
    expect(isMentionBoundaryAfter("café")).toBe(false);
    expect(isMentionBoundaryAfter("é")).toBe(false);
  });

  it("reads a code point outside the BMP whole", () => {
    // Deseret is a letter and not a spaceless script, so it stays shut — but
    // only if the two units arrive together. Read one unit at a time the
    // implementation would see a lone surrogate, fail both tests, and open.
    const astral = "𐐀";
    expect(astral.length).toBe(2);
    expect(isMentionBoundaryAfter(astral)).toBe(false);
  });
});

describe("isSlashTriggerBoundaryAfter", () => {
  it.each([
    ["start of block", ""],
    ["a space", "hello "],
    ["a full-width space", "你好　"],
    ["a newline", "line1\n"],
    ["an opening parenthesis", "see ("],
    ["CJK without space", "请用"],
    ["Japanese hiragana", "テストの"],
  ])("opens after %s", (_name, before) => {
    expect(isSlashTriggerBoundaryAfter(before)).toBe(true);
  });

  it.each([
    ["an ASCII word (path)", "src"],
    ["a digit (date)", "2026"],
    ["a colon (URL scheme)", "https:"],
    ["a slash (double slash)", "https:/"],
    ["a dot (relative path)", "."],
    ["a tilde (home path)", "~"],
    ["a hyphen", "foo-bar"],
  ])("stays shut after %s", (_name, before) => {
    expect(isSlashTriggerBoundaryAfter(before)).toBe(false);
  });
});

describe("isDollarSkillQueryValid", () => {
  it("allows empty query and skill names", () => {
    expect(isDollarSkillQueryValid("")).toBe(true);
    expect(isDollarSkillQueryValid("pr-review")).toBe(true);
    expect(isDollarSkillQueryValid("审查")).toBe(true);
  });

  it("blocks currency amounts and leading whitespace", () => {
    expect(isDollarSkillQueryValid("100")).toBe(false);
    expect(isDollarSkillQueryValid("50k")).toBe(false);
    expect(isDollarSkillQueryValid("0.99")).toBe(false);
    expect(isDollarSkillQueryValid(" 10")).toBe(false);
  });
});
