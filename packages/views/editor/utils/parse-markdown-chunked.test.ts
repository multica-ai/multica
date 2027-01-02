// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { parseMarkdownChunked } from "./parse-markdown-chunked";

describe("parseMarkdownChunked", () => {
  it("keeps ordinary paragraph chunks small enough to avoid quadratic scans", () => {
    const markdown = Array.from(
      { length: 240 },
      (_, index) => `${index}: ${"x".repeat(92)}`,
    ).join("\n\n");
    const parsedLengths: number[] = [];
    const manager = {
      parse: vi.fn((chunk: string) => {
        parsedLengths.push(chunk.length);
        return {
          type: "doc",
          content: [{ type: "paragraph", attrs: { sourceLength: chunk.length } }],
        };
      }),
    };

    const result = parseMarkdownChunked(manager, markdown);

    expect(markdown.length).toBeGreaterThan(22_000);
    expect(manager.parse).toHaveBeenCalled();
    expect(parsedLengths.length).toBeGreaterThan(1);
    expect(Math.max(...parsedLengths)).toBeLessThan(6_000);
    expect(result.content).toHaveLength(parsedLengths.length);
  });

  const chunksOf = (markdown: string) => {
    const chunks: string[] = [];
    parseMarkdownChunked(
      {
        parse: (chunk) => {
          chunks.push(chunk);
          return { type: "doc", content: [] };
        },
      },
      markdown,
      1,
    );
    return chunks;
  };

  it("cuts between list items but not inside one", () => {
    expect(chunksOf("- a\n\n  more\n\n\n  - nested\n\n- b\n\nafter")).toEqual([
      "- a\n\n  more\n\n\n  - nested\n",
      "- b\n",
      "after",
    ]);
  });

  it("still cuts before indented text that is not in a list", () => {
    expect(chunksOf("- a\n\nafter\n\n  indented\n\n  again")).toEqual([
      "- a\n",
      "after\n",
      "  indented\n",
      "  again",
    ]);
  });

  it("keeps the rest of an item that opens with a code block", () => {
    const item = "- ```js\n  one\n  ```\n\n  ```js\n  two\n  ```\n";
    expect(chunksOf(`${item}\nafter`)).toEqual([item, "after"]);
  });

  it.each(["a.", "iv.", "2)", "10."])("does not cut inside a %s item", (marker) => {
    const item = `${marker} item\n\n   more\n`;
    expect(chunksOf(`${item}\nafter`)).toEqual([item, "after"]);
  });

  it("cuts between sibling items that are all indented", () => {
    expect(chunksOf(" - a\n\n   more\n\n - b\n\n - c")).toEqual([" - a\n\n   more\n", " - b\n", " - c"]);
  });
});
