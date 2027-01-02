// @vitest-environment node
import { describe, expect, it } from "vitest";
import { diffDocBlocks, diffWords } from "./doc-diff";

describe("diffDocBlocks", () => {
  it("keeps unchanged blocks and pairs an edited one", () => {
    expect(diffDocBlocks("# Plan\n\nShip Friday\n\nDone", "# Plan\n\nShip Monday\n\nDone")).toEqual([
      { kind: "same", blocks: ["# Plan"] },
      { kind: "change", before: ["Ship Friday"], after: ["Ship Monday"] },
      { kind: "same", blocks: ["Done"] },
    ]);
  });

  it("pairs neighboring edits one by one", () => {
    expect(diffDocBlocks("a1\n\nb1", "a2\n\nb2")).toEqual([
      { kind: "change", before: ["a1"], after: ["a2"] },
      { kind: "change", before: ["b1"], after: ["b2"] },
    ]);
  });

  it("reports additions, removals and an empty side", () => {
    expect(diffDocBlocks("a", "a\n\nb")).toEqual([
      { kind: "same", blocks: ["a"] },
      { kind: "change", before: [], after: ["b"] },
    ]);
    expect(diffDocBlocks("a", "")).toEqual([{ kind: "change", before: ["a"], after: [] }]);
    expect(diffDocBlocks("", "")).toEqual([]);
  });

  it("does not split a code block at its blank lines", () => {
    const code = "```sh\none\n\ntwo\n```";
    expect(diffDocBlocks(code, `${code}\n\nafter`)).toEqual([
      { kind: "same", blocks: [code] },
      { kind: "change", before: [], after: ["after"] },
    ]);
  });
});

describe("diffWords", () => {
  const words = (before: string, after: string) => {
    const { removed, added } = diffWords(before, after);
    return {
      removed: removed.map((s) => before.slice(s.start, s.end)),
      added: added.map((s) => after.slice(s.start, s.end)),
    };
  };

  it("marks only the changed words", () => {
    expect(words("Ship it on Friday morning", "Ship it on Monday morning")).toEqual({
      removed: ["Friday"],
      added: ["Monday"],
    });
  });

  it("compares text without spaces by character", () => {
    expect(words("周五发布新版本", "周一发布新版本")).toEqual({ removed: ["五"], added: ["一"] });
  });

  it("marks nothing in a rewrite or a very long text", () => {
    expect(words("one two three", "completely different words")).toEqual({ removed: [], added: [] });
    const long = "word ".repeat(2000);
    expect(words(long, `${long}more`)).toEqual({ removed: [], added: [] });
  });
});
