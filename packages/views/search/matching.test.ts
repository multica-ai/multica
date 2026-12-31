// @vitest-environment node
import { describe, expect, it } from "vitest";
import { fuzzyMatchIndices, fuzzySubsequenceMatch, scoreRow, scoreText } from "./matching";

describe("fuzzy subsequence matching", () => {
  it("matches multi-word abbreviations such as 'chg st' and 'criss'", () => {
    const chgSt = fuzzySubsequenceMatch("Change status...", "chg st");
    expect(chgSt).not.toBeNull();
    expect(chgSt!.indices).toEqual([0, 1, 4, 7, 8]);
    expect(chgSt!.score).toBeGreaterThanOrEqual(12);
    expect(chgSt!.score).toBeLessThanOrEqual(24);

    const criss = fuzzySubsequenceMatch("Create issue", "criss");
    expect(criss).not.toBeNull();
    expect(criss!.indices).toEqual([0, 1, 7, 8, 9]);

    const asgn = fuzzySubsequenceMatch("Assign to...", "asgn");
    expect(asgn).not.toBeNull();
    expect(asgn!.indices).toEqual([0, 1, 4, 5]);
  });

  it("matches 2-character word-initial acronyms while rejecting arbitrary 2-char pairs", () => {
    expect(fuzzyMatchIndices("Change status...", "cs")).toEqual([0, 7]);
    expect(fuzzyMatchIndices("New issue", "ni")).toEqual([0, 4]);
    // 'e' is mid-word in Archive, so 'ae' must not create noisy matches.
    expect(fuzzyMatchIndices("Archive all read", "ae")).toBeNull();
  });

  it("rejects single-character fuzzy queries and overly sparse coincidences", () => {
    expect(fuzzySubsequenceMatch("Inbox", "s")).toBeNull();
    expect(
      fuzzySubsequenceMatch(
        "Alpha beta gamma delta epsilon zeta eta theta iota kappa lambda",
        "azl",
      ),
    ).toBeNull();
  });

  it("keeps strict ranking tiers: exact > prefix > word-prefix > substring > keyword > fuzzy", () => {
    const exact = scoreText("status", "status");
    const prefix = scoreText("status update", "stat");
    const wordPrefix = scoreText("Change status", "stat");
    const substring = scoreText("Unstated", "stat");
    const keywordPrefix = scoreRow("Theme", ["status"], "stat");
    const fuzzy = scoreText("Change status...", "chg st");

    expect(exact).toBeGreaterThan(prefix);
    expect(prefix).toBeGreaterThan(wordPrefix);
    expect(wordPrefix).toBeGreaterThan(substring);
    expect(substring).toBeGreaterThan(keywordPrefix);
    expect(keywordPrefix).toBeGreaterThan(fuzzy);
    expect(fuzzy).toBeGreaterThan(10);
  });

  it("supports abbreviation hits on multi-word keyword phrases without matching random single keywords", () => {
    expect(scoreRow("New issue", ["create issue", "new", "issue", "create"], "criss")).toBeGreaterThan(10);
    // Single-char 's' must never match hidden keyword 'notifications'.
    expect(scoreRow("Inbox", ["inbox", "notifications"], "s")).toBe(0);
  });
});
