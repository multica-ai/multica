/**
 * Callout node schema and GFM Alert Markdown codec, without the React NodeView,
 * so the collaboration server can parse and serialize documents in Node.
 *
 * Canonical Markdown syntax (GitHub Flavored Alerts):
 *
 *   > [!NOTE]
 *   > Body content...
 *
 * Supports all five standard GFM tones (`note`, `important`, `tip`, `warning`,
 * `caution`) so documents stay 100% interoperable with GitHub, Obsidian, and
 * CLI readers.
 */
import { Node, mergeAttributes } from "@tiptap/core";

export const CALLOUT_TONES = [
  "note",
  "important",
  "tip",
  "warning",
  "caution",
] as const;

export type CalloutTone = (typeof CALLOUT_TONES)[number];

export function isCalloutTone(value: unknown): value is CalloutTone {
  return typeof value === "string" && (CALLOUT_TONES as readonly string[]).includes(value);
}

const CALLOUT_START_RE = /^[ \t]{0,3}>[ \t]*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*(?:\n|$)/i;
const CALLOUT_FIND_RE = /^[ \t]{0,3}>[ \t]*\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\]/im;
const BLOCKQUOTE_LINE_RE = /^[ \t]{0,3}> ?(.*)(?:\n|$)/;

export const CalloutSchema = Node.create({
  name: "callout",
  group: "block",
  content: "block+",
  defining: true,

  addAttributes() {
    return {
      tone: {
        default: "note" as CalloutTone,
        parseHTML: (el: HTMLElement) => {
          const raw = el.getAttribute("data-tone")?.toLowerCase();
          return isCalloutTone(raw) ? raw : "note";
        },
        renderHTML: (attrs: Record<string, unknown>) => ({
          "data-tone": isCalloutTone(attrs.tone) ? attrs.tone : "note",
        }),
      },
    };
  },

  parseHTML() {
    return [
      {
        tag: 'div[data-type="callout"]',
      },
    ];
  },

  renderHTML({ HTMLAttributes }) {
    return [
      "div",
      mergeAttributes(HTMLAttributes, { "data-type": "callout" }),
      0,
    ];
  },

  markdownTokenizer: {
    name: "callout",
    level: "block" as const,
    start(src: string) {
      return src.search(CALLOUT_FIND_RE);
    },
    tokenize(src: string, _tokens: any[], lexer: any) {
      const headerMatch = src.match(CALLOUT_START_RE);
      if (!headerMatch) return undefined;

      const tone = headerMatch[1]!.toLowerCase() as CalloutTone;
      let offset = headerMatch[0].length;
      const bodyLines: string[] = [];

      while (offset < src.length) {
        const lineMatch = src.slice(offset).match(BLOCKQUOTE_LINE_RE);
        if (!lineMatch) break;
        bodyLines.push(lineMatch[1] ?? "");
        offset += lineMatch[0].length;
      }

      const raw = src.slice(0, offset);
      const inner = bodyLines.join("\n").trimEnd();
      const childTokens = inner ? lexer.blockTokens(inner) : [];

      return {
        type: "callout",
        raw,
        tone,
        tokens: childTokens,
      };
    },
  },

  parseMarkdown: (token: any, helpers: any) => {
    const parseBlockChildren = helpers.parseBlockChildren ?? helpers.parseChildren;
    const tone: CalloutTone = isCalloutTone(token.tone) ? token.tone : "note";
    const children = token.tokens?.length ? parseBlockChildren(token.tokens) : [];
    return helpers.createNode(
      "callout",
      { tone },
      children.length > 0 ? children : [{ type: "paragraph" }],
    );
  },

  renderMarkdown: (node: any, h: any) => {
    const tone: CalloutTone = isCalloutTone(node.attrs?.tone) ? node.attrs.tone : "note";
    const header = `> [!${tone.toUpperCase()}]`;
    const children = node.content ?? [];
    if (children.length === 0) return header;

    const renderedBlocks: string[] = [];
    children.forEach((child: any, index: number) => {
      const rendered = (
        h.renderChild ? h.renderChild(child, index) : h.renderChildren([child])
      ) as string;
      const prefixed = rendered
        .split("\n")
        .map((line: string) => (line.trim() === "" ? ">" : `> ${line}`))
        .join("\n");
      renderedBlocks.push(prefixed);
    });

    const body = renderedBlocks.join("\n>\n");
    // A single empty paragraph renders as `>`; omit the empty body line so an
    // empty callout serializes cleanly and round-trips identically.
    if (body === ">") return header;
    return `${header}\n${body}`;
  },
});
