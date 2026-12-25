// @vitest-environment node
import { describe, expect, it } from "vitest";
import {
  computeClosedFences,
  computeFences,
  hasUnclosedRichFence,
  trimTrailingPendingFenceOpener,
} from "./streaming-fence";

const isClosed = (src: string, offset = 0): boolean =>
  computeClosedFences(src).has(offset);

describe("computeClosedFences", () => {
  it("treats a closed backtick fence as closed", () => {
    expect(isClosed("```mermaid\ngraph TD\n```\n")).toBe(true);
  });

  it("treats an unterminated fence as open", () => {
    expect(isClosed("```mermaid\ngraph TD\n")).toBe(false);
  });

  it("treats a bare opener with no content as open", () => {
    expect(isClosed("```mermaid\n")).toBe(false);
  });

  // The streaming case that matters: text keeps arriving after the opener but
  // the closer has not landed yet.
  it("stays open while content accumulates", () => {
    expect(isClosed("```mermaid\nflowchart LR\n  A --> B\n  B --> C\n")).toBe(false);
  });

  it("handles tilde fences", () => {
    expect(isClosed("~~~mermaid\ngraph TD\n~~~\n")).toBe(true);
    expect(isClosed("~~~mermaid\ngraph TD\n")).toBe(false);
  });

  // CommonMark: a closer must use the same character as the opener.
  it("does not accept a tilde closer for a backtick opener", () => {
    expect(isClosed("```mermaid\ngraph TD\n~~~\n")).toBe(false);
  });

  // CommonMark: a closer must be at least as long as the opener. This is the
  // case a naive "line of >=3 markers" check reports closed, which would hand
  // Mermaid a half-written diagram.
  it("does not accept a shorter closer than the opener", () => {
    expect(isClosed("````mermaid\ngraph TD\n```\n")).toBe(false);
  });

  it("rejects mixed-character closers like ``~ or ~~`", () => {
    expect(isClosed("```html\n<b>x</b>\n``~")).toBe(false);
    expect(isClosed("~~~html\n<b>x</b>\n~~`")).toBe(false);
  });

  it("handles closed and open fences inside blockquotes and nested lists", () => {
    const bqClosed = "> ```html\n> <b>x</b>\n> ```";
    expect(isClosed(bqClosed, bqClosed.indexOf("```"))).toBe(true);

    const bqOpen = "> ```html\n> <b>x</b>\n";
    expect(isClosed(bqOpen, bqOpen.indexOf("```"))).toBe(false);

    const nestedBqClosed = "> > ```html\n> > <b>x</b>\n> > ```";
    expect(isClosed(nestedBqClosed, nestedBqClosed.indexOf("```"))).toBe(true);

    const nestedListClosed = "- a\n  - b\n\n    ```html\n    <b>x</b>\n    ```";
    expect(isClosed(nestedListClosed, nestedListClosed.indexOf("```"))).toBe(true);

    const nestedListOpen = "- a\n  - b\n\n    ```html\n    <b>x</b>\n";
    expect(isClosed(nestedListOpen, nestedListOpen.indexOf("```"))).toBe(false);

    // Over-indented fence-like line inside a top-level fence is content, not a closer.
    const overIndented = "```html\n<b>x</b>\n    ```";
    expect(isClosed(overIndented, 0)).toBe(false);
  });

  it("accepts a longer closer than the opener", () => {
    expect(isClosed("```mermaid\ngraph TD\n`````\n")).toBe(true);
  });

  it("handles an indented fence", () => {
    expect(isClosed("  ```mermaid\n  graph TD\n  ```\n", 2)).toBe(true);
  });

  it("handles a fence inside a list item", () => {
    const src = "- item\n\n  ```mermaid\n  graph TD\n  ```\n";
    expect(computeClosedFences(src).size).toBe(1);
    expect(isClosed(src, src.indexOf("```"))).toBe(true);
  });

  // A ```` md block whose *content* contains a ``` mermaid fence is one code
  // node, not two — the inner fence must not register as its own block.
  it("does not report an inner fence of a nested block", () => {
    const src = "````md\n```mermaid\ngraph TD\n```\n````\n";
    const offsets = computeClosedFences(src);
    expect(offsets.size).toBe(1);
    expect(offsets.has(0)).toBe(true);
  });

  it("reports each block independently when several are present", () => {
    const src = "```mermaid\ngraph TD\n```\n\ntext\n\n```html\n<b>x</b>\n";
    const offsets = computeClosedFences(src);
    expect(offsets.has(0)).toBe(true);
    expect(offsets.has(src.lastIndexOf("```html"))).toBe(false);
  });

  // The realistic streaming progression: one source, growing one chunk at a
  // time. The block must flip to closed exactly once, at the closer.
  it("flips to closed exactly when the closing fence arrives", () => {
    const steps = [
      "```mermaid",
      "```mermaid\n",
      "```mermaid\nflowchart LR\n",
      "```mermaid\nflowchart LR\n  A --> B\n",
      "```mermaid\nflowchart LR\n  A --> B\n``",
      "```mermaid\nflowchart LR\n  A --> B\n```",
    ];
    const results = steps.map((s) => isClosed(s));
    expect(results).toEqual([false, false, false, false, false, true]);
  });

  it("ignores an indented (non-fenced) code block", () => {
    // Four-space indented code has no fence to dangle; it carries no info
    // string so it can never dispatch to a rich block.
    const src = "    const a = 1\n";
    expect(computeClosedFences(src).size).toBe(1);
  });

  it("returns an empty map for empty input", () => {
    expect(computeClosedFences("").size).toBe(0);
  });

  it("returns an empty map for prose with no code", () => {
    expect(computeClosedFences("just some **text**\n").size).toBe(0);
  });
});

describe("fence titles", () => {
  it("reads the title attribute from a closed fence's info string", () => {
    const src = '```html title="Weekly p95"\n<b>x</b>\n```\n';
    expect(computeClosedFences(src).get(0)).toEqual({ title: "Weekly p95" });
  });

  it("has no title when the info string carries none", () => {
    expect(computeClosedFences("```html\n<b>x</b>\n```\n").get(0)).toEqual({ title: null });
  });

  it("extracts title and open state for still-streaming fences via computeFences", () => {
    const src = '```html title="Weekly p95"\n<div>loading';
    expect(computeFences(src).get(0)).toEqual({ closed: false, title: "Weekly p95" });
    expect(computeClosedFences(src).size).toBe(0);
  });
});

describe("trimTrailingPendingFenceOpener", () => {
  it("holds back 1, 2, or 3+ bare fence markers while streaming", () => {
    expect(trimTrailingPendingFenceOpener("Intro\n\n`")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("Intro\n\n``")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("Intro\n\n~")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("Intro\n\n~~")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("`")).toBe("");
    expect(trimTrailingPendingFenceOpener("``")).toBe("");
    expect(trimTrailingPendingFenceOpener("Intro\n\n```")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("Intro\n\n```   ")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("Intro\n\n~~~")).toBe("Intro");
    expect(trimTrailingPendingFenceOpener("```")).toBe("");
  });

  it("does not hold back inline backticks or partial markers inside an open code block", () => {
    expect(trimTrailingPendingFenceOpener("Use `inline")).toBe("Use `inline");
    const openCode = "```ts\nconst x = \n`";
    expect(trimTrailingPendingFenceOpener(openCode)).toBe(openCode);
    const openHtml = "```html\n<b>x</b>\n``";
    expect(trimTrailingPendingFenceOpener(openHtml)).toBe(openHtml);
  });

  it("holds back partial rich-fence language prefixes and unfinished titles", () => {
    for (const tail of [
      "```h",
      "```ht",
      "```htm",
      "```html",
      '```html title="Weekly p95',
      "```m",
      "```merm",
      "```mermaid",
      '```mermaid title="Arch',
    ]) {
      expect(trimTrailingPendingFenceOpener(`Intro\n\n${tail}`), tail).toBe("Intro");
    }
  });

  it("releases immediately once a newline ends the opening fence line", () => {
    const html = 'Intro\n\n```html title="Weekly p95"\n';
    expect(trimTrailingPendingFenceOpener(html)).toBe(html);
    const crlf = "Intro\n\n```mermaid\r\n";
    expect(trimTrailingPendingFenceOpener(crlf)).toBe(crlf);
  });

  it("does not hold back ordinary code languages or near-match identifiers", () => {
    for (const src of [
      "Intro\n\n```ts",
      "Intro\n\n```python",
      "Intro\n\n```htmlbars",
      "Intro\n\n```html-template",
      "Intro\n\n```mermaidx",
    ]) {
      expect(trimTrailingPendingFenceOpener(src), src).toBe(src);
    }
  });

  it("never trims a closing fence or a fence nested inside an outer code block", () => {
    const closing = "```ts\nconst x = 1;\n```";
    expect(trimTrailingPendingFenceOpener(closing)).toBe(closing);

    const nested = "````md\n```html";
    expect(trimTrailingPendingFenceOpener(nested)).toBe(nested);

    const closingRich = "```mermaid\ngraph TD\n  A --> B\n```";
    expect(trimTrailingPendingFenceOpener(closingRich)).toBe(closingRich);
  });

  it("holds back pending fence openers inside blockquotes and lists while preserving ordinary and nested code", () => {
    for (const src of [
      "> `",
      "> ``",
      "> ```",
      "> ```ht",
      '> ```html title="Weekly',
      "> > ```merm",
      "- `",
      "- ``",
      "- ```",
      "- ```ht",
      '- ```html title="Weekly',
      "  - ```ht",
      "1. ```merm",
      "> - ```ht",
    ]) {
      expect(trimTrailingPendingFenceOpener(src), src).toBe("");
    }

    expect(trimTrailingPendingFenceOpener("> Quote intro\n> ```ht")).toBe("> Quote intro");
    expect(trimTrailingPendingFenceOpener("- item 1\n- ```ht")).toBe("- item 1");
    expect(trimTrailingPendingFenceOpener("- item\n\n  ```htm")).toBe("- item");

    // Ordinary languages, inline backticks, and nested fences stay untouched.
    for (const src of [
      "> ```ts",
      "- ```ts",
      "> ```html-template",
      "- ```html-template",
      "> Use `inline",
      "- Use `inline",
      "> ````md\n> ```html",
      "- ````md\n  ```html",
      "> ```html\n> <b>x</b>\n> ``",
    ]) {
      expect(trimTrailingPendingFenceOpener(src), src).toBe(src);
    }

    // Released immediately once newline finishes the opening line.
    expect(trimTrailingPendingFenceOpener('> ```html title="Q3"\n')).toBe('> ```html title="Q3"\n');
    expect(trimTrailingPendingFenceOpener('- ```html title="Q3"\n')).toBe('- ```html title="Q3"\n');
  });
});

describe("hasUnclosedRichFence", () => {
  it("detects unclosed html and mermaid fences while ignoring closed, ordinary, or plain text", () => {
    expect(hasUnclosedRichFence('```html title="Chart"\n<div>partial')).toBe(true);
    expect(hasUnclosedRichFence("```mermaid\nflowchart LR\n  A --> B")).toBe(true);
    expect(hasUnclosedRichFence("> ```html\n> <div>quoted partial")).toBe(true);
    expect(hasUnclosedRichFence("```html\n<div>done</div>\n```")).toBe(false);
    expect(hasUnclosedRichFence("```ts\nconst x = 1;")).toBe(false);
    expect(hasUnclosedRichFence("```html-template\n<div>x</div>")).toBe(false);
    expect(hasUnclosedRichFence("````md\n```html\n<div>nested")).toBe(false);
    expect(hasUnclosedRichFence("Stopping the preview server.\n\nStopped.")).toBe(false);
  });
});
