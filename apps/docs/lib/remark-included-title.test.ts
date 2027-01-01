// @vitest-environment node
import type { Root } from "mdast";
import remarkParse from "remark-parse";
import { unified } from "unified";
import { describe, expect, it } from "vitest";
import { remarkDropIncludedTitle } from "./remark-included-title";

// remark-include embeds ordinary Markdown as a nested root, including HTML anchors.
function included(source: string): Root {
  return { type: "root", children: [unified().use(remarkParse).parse(source)] } as unknown as Root;
}

describe("included Markdown", () => {
  it("retains canonical anchors as MDX elements while dropping the included H1", () => {
    const tree = included('<a id="prerequisites"></a>\n\n# Требования\n\n## Установка\n\nText.');
    remarkDropIncludedTitle()(tree, {} as never);
    const root = tree.children[0] as unknown as Root;
    expect(root.children).toEqual([
      expect.objectContaining({
        type: "mdxJsxFlowElement",
        name: "a",
        attributes: [{ type: "mdxJsxAttribute", name: "id", value: "prerequisites" }],
        children: [],
      }),
      expect.objectContaining({ type: "heading", depth: 2 }),
      expect.objectContaining({ type: "paragraph" }),
    ]);
  });

  it("does not change the page title outside an include", () => {
    const tree = unified().use(remarkParse).parse("# Page title");
    remarkDropIncludedTitle()(tree, {} as never);
    expect(tree.children[0]).toMatchObject({ type: "heading", depth: 1 });
  });
});
