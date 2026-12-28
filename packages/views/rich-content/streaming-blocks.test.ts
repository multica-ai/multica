// @vitest-environment node
import { describe, expect, it } from "vitest";
import { splitMarkdownBlocks } from "./streaming-blocks";

describe("splitMarkdownBlocks", () => {
  it("splits independent paragraphs at blank lines", () => {
    const md = "First paragraph.\n\nSecond paragraph.\n\nThird paragraph.";
    expect(splitMarkdownBlocks(md)).toEqual([
      "First paragraph.",
      "Second paragraph.",
      "Third paragraph.",
    ]);
  });

  it("never splits blank lines inside fenced code blocks", () => {
    const md = [
      "Intro.",
      "",
      "```ts",
      "const a = 1;",
      "",
      "const b = 2;",
      "```",
      "",
      "Outro.",
    ].join("\n");
    expect(splitMarkdownBlocks(md)).toEqual([
      "Intro.",
      "```ts\nconst a = 1;\n\nconst b = 2;\n```",
      "Outro.",
    ]);
  });

  it("keeps an unclosed streaming fence intact in the tail block", () => {
    const md = "Done paragraph.\n\n```ts\nfunction foo() {\n\n  return 1;";
    expect(splitMarkdownBlocks(md)).toEqual([
      "Done paragraph.",
      "```ts\nfunction foo() {\n\n  return 1;",
    ]);
  });

  it("keeps loose ordered lists together so numbering never resets", () => {
    const md = "1. First item\n\n2. Second item\n\n   continuation\n\nAfter list.";
    expect(splitMarkdownBlocks(md)).toEqual([
      "1. First item\n\n2. Second item\n\n   continuation",
      "After list.",
    ]);
  });

  it("keeps <details> containers intact across internal blank lines", () => {
    const md = "Header\n\n<details>\n<summary>More</summary>\n\nHidden body\n</details>\n\nFooter";
    expect(splitMarkdownBlocks(md)).toEqual([
      "Header",
      "<details>\n<summary>More</summary>\n\nHidden body\n</details>",
      "Footer",
    ]);
  });

  it("falls back to single block when reference link definitions exist", () => {
    const md = "See [docs][ref].\n\n[ref]: https://example.com";
    expect(splitMarkdownBlocks(md)).toEqual([md]);
  });
});
