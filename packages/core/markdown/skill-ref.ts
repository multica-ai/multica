import { fromMarkdown } from "mdast-util-from-markdown";

/**
 * Detects active explicit skill links using the same CommonMark contexts as
 * the server's Goldmark check (`util.HasActiveSkillRef`). Quoted examples and
 * code must not force a chat message to queue instead of steering a run.
 */
const EXPLICIT_SKILL_LINK_RE = /^\[[/$](?:\\.|[^\]\\])+\]\(slash:\/\/skill\/[^)]+\)/;

export function hasActiveSkillRef(markdown: string): boolean {
  if (!markdown.includes("](slash://skill/")) return false;

  const tree = fromMarkdown(markdown);
  type Node = typeof tree | (typeof tree.children)[number];
  const pending: Node[] = [tree];
  while (pending.length) {
    const node = pending.pop()!;
    if (node.type === "blockquote" || node.type === "image" || node.type === "imageReference") {
      continue;
    }
    if (node.type === "link" && node.url.startsWith("slash://skill/")) {
      // Keep the explicit picker syntax required by the server. Reference
      // links and plain autolinks do not invoke skills, even with this URL.
      const start = node.position?.start.offset;
      const end = node.position?.end.offset;
      if (start !== undefined && end !== undefined &&
        EXPLICIT_SKILL_LINK_RE.test(markdown.slice(start, end))) return true;
    }
    if ("children" in node) {
      for (const child of node.children) pending.push(child);
    }
  }
  return false;
}
