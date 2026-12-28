import GithubSlugger from "github-slugger";
import type { ElementContent, Root } from "hast";
import { visit } from "unist-util-visit";

const HEADING_TAGS: Record<string, true> = { h1: true, h2: true, h3: true, h4: true, h5: true, h6: true };

function textContent(node: ElementContent): string {
  if (node.type === "text") return node.value;
  return "children" in node ? node.children.map(textContent).join("") : "";
}

/** Adds local, collision-free hooks without creating duplicate document ids. */
export function rehypeHeadingSlugs() {
  return (tree: Root) => {
    const slugger = new GithubSlugger();
    visit(tree, "element", (node) => {
      if (!HEADING_TAGS[node.tagName]) return;
      node.properties.dataHeadingSlug = slugger.slug(node.children.map(textContent).join(""));
    });
  };
}
