// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  boostRecentlyVisitedIssues,
  RECENT_VISIT_BONUS,
  withRecentVisitBonus,
} from "./recent-boost";

describe("withRecentVisitBonus", () => {
  it("adds the visit bonus without crossing above a stronger match tier", () => {
    expect(withRecentVisitBonus(40, true)).toBe(40 + RECENT_VISIT_BONUS);
    expect(withRecentVisitBonus(30, true)).toBe(30 + RECENT_VISIT_BONUS);
    expect(withRecentVisitBonus(20, true)).toBe(24.9);
    expect(withRecentVisitBonus(40, false)).toBe(40);
    expect(withRecentVisitBonus(0, true)).toBe(0);
  });
});

describe("boostRecentlyVisitedIssues", () => {
  it("promotes a recently visited issue within the same match tier", () => {
    const items = [
      { id: "i-1", identifier: "MUL-1", title: "Fix search bar", status: "todo", match_source: "title" as const },
      { id: "i-2", identifier: "MUL-2", title: "Improve search speed", status: "todo", match_source: "title" as const },
    ];
    const out = boostRecentlyVisitedIssues(items, new Set(["i-2"]), "search");
    expect(out.map((i) => i.id)).toEqual(["i-2", "i-1"]);
  });

  it("never displaces direct hits or stronger title match tiers", () => {
    const items = [
      { id: "i-direct", identifier: "MUL-42", title: "Unrelated", status: "todo", match_source: "title" as const },
      { id: "i-prefix", identifier: "MUL-2", title: "Search architecture", status: "todo", match_source: "title" as const },
      { id: "i-sub", identifier: "MUL-3", title: "Improve search ranking", status: "todo", match_source: "title" as const },
    ];
    const out = boostRecentlyVisitedIssues(items, new Set(["i-sub"]), "search");
    expect(out.map((i) => i.id)).toEqual(["i-direct", "i-prefix", "i-sub"]);

    const directOut = boostRecentlyVisitedIssues(
      [
        { id: "i-direct", identifier: "MUL-42", title: "Unrelated", status: "todo", match_source: "title" as const },
        { id: "i-visited", identifier: "MUL-43", title: "Mention MUL-42", status: "todo", match_source: "title" as const },
      ],
      new Set(["i-visited"]),
      "MUL-42",
    );
    expect(directOut.map((i) => i.id)).toEqual(["i-direct", "i-visited"]);
  });

  it("never promotes a description or comment match above a title match", () => {
    const items = [
      { id: "i-title", identifier: "MUL-1", title: "Fix search bug", status: "todo", match_source: "title" as const },
      { id: "i-desc", identifier: "MUL-2", title: "Other", status: "todo", match_source: "description" as const },
      { id: "i-comment", identifier: "MUL-3", title: "Other 2", status: "todo", match_source: "comment" as const },
    ];
    const out = boostRecentlyVisitedIssues(items, new Set(["i-desc", "i-comment"]), "search");
    expect(out.map((i) => i.id)).toEqual(["i-title", "i-desc", "i-comment"]);
  });

  it("never promotes cancelled or closed-category issues", () => {
    const items = [
      { id: "i-live", identifier: "MUL-1", title: "Fix search", status: "todo", match_source: "title" as const },
      { id: "i-closed", identifier: "MUL-2", title: "Fix search old", status: "wontfix", status_category: "closed", match_source: "title" as const },
    ];
    const out = boostRecentlyVisitedIssues(items, new Set(["i-closed"]), "search");
    expect(out.map((i) => i.id)).toEqual(["i-live", "i-closed"]);
  });
});
