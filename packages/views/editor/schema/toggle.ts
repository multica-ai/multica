/**
 * Toggle (collapsible disclosure) node schemas and `<details>/<summary>`
 * Markdown codec, without the React NodeView, so the collaboration server can
 * parse and serialize documents in Node.
 *
 * Canonical Markdown syntax (standard HTML5 `<details>`, natively supported by
 * GitHub, CommonMark, and rehype-sanitize):
 *
 *   <details>
 *   <summary>Title</summary>
 *
 *   Body markdown...
 *
 *   </details>
 *
 * Expand/collapse while reading or editing is kept as local UI state in the
 * NodeView so clicking a toggle never dirties the document or produces Yjs
 * diffs. `defaultOpen` preserves an explicit `<details open>` attribute across
 * round-trips.
 */
import { Node, mergeAttributes } from "@tiptap/core";

const DETAILS_START_FIND_RE = /^[ \t]{0,3}<details(?:\s+[^>]*)?>/im;
const DETAILS_OPEN_RE = /^[ \t]{0,3}<details(\s[^>]*)?>[ \t]*\n?/i;
const SUMMARY_RE = /^[ \t]*<summary[^>]*>([\s\S]*?)<\/summary>[ \t]*\n?/i;

/**
 * Scan from `startOffset` for the matching `</details>` tag, respecting nested
 * `<details>` blocks and skipping fenced code blocks so literal `</details>`
 * examples inside code fences do not prematurely terminate the toggle.
 */
function findMatchingDetailsClose(src: string, startOffset: number): {
  contentEnd: number;
  rawEnd: number;
} | null {
  let depth = 1;
  let pos = startOffset;
  let fenceChar: string | null = null;
  let fenceLen = 0;

  while (pos < src.length) {
    const nlIndex = src.indexOf("\n", pos);
    const lineEnd = nlIndex === -1 ? src.length : nlIndex;
    const line = src.slice(pos, lineEnd);
    const nextPos = nlIndex === -1 ? src.length : nlIndex + 1;

    // Track fenced code blocks (backtick or tilde, ≥ 3 chars)
    const trimmed = line.replace(/^[ \t]{0,3}/, "");
    if (fenceChar === null) {
      const fenceOpen = trimmed.match(/^(`{3,}|~{3,})/);
      if (fenceOpen) {
        fenceChar = fenceOpen[1]![0]!;
        fenceLen = fenceOpen[1]!.length;
        pos = nextPos;
        continue;
      }
    } else {
      const fenceClose = trimmed.match(new RegExp(`^${fenceChar}{${fenceLen},}[ \\t]*$`));
      if (fenceClose) {
        fenceChar = null;
        fenceLen = 0;
      }
      pos = nextPos;
      continue;
    }

    // Outside code fences, scan opening/closing `<details>` tags on this line.
    const tagRe = /<(\/?)details(?:\s[^>]*)?>/gi;
    let match: RegExpExecArray | null;
    while ((match = tagRe.exec(line)) !== null) {
      if (match[1] === "/") {
        depth -= 1;
        if (depth === 0) {
          const contentEnd = pos + match.index;
          const afterClose = pos + match.index + match[0].length;
          // Consume trailing horizontal whitespace and the line's newline
          const rest = src.slice(afterClose);
          const trail = rest.match(/^[ \t]*(?:\n|$)/);
          const rawEnd = afterClose + (trail ? trail[0].length : 0);
          return { contentEnd, rawEnd };
        }
      } else {
        depth += 1;
      }
    }

    pos = nextPos;
  }

  return null;
}

export const ToggleSummarySchema = Node.create({
  name: "toggleSummary",
  content: "inline*",
  defining: true,
  isolating: true,
  selectable: false,

  parseHTML() {
    return [{ tag: "summary" }];
  },

  renderHTML({ HTMLAttributes }) {
    return ["summary", mergeAttributes(HTMLAttributes), 0];
  },

  renderMarkdown: (node: any, h: any) => {
    return node.content ? h.renderChildren(node.content) : "";
  },
});

export const ToggleContentSchema = Node.create({
  name: "toggleContent",
  content: "block+",
  defining: true,
  selectable: false,

  parseHTML() {
    return [{ tag: 'div[data-type="toggle-content"]' }];
  },

  renderHTML({ HTMLAttributes }) {
    return [
      "div",
      mergeAttributes(HTMLAttributes, { "data-type": "toggle-content" }),
      0,
    ];
  },

  renderMarkdown: (node: any, h: any) => {
    const children = node.content ?? [];
    if (children.length === 0) return "";
    return children
      .map((child: any, index: number) =>
        (h.renderChild ? h.renderChild(child, index) : h.renderChildren([child])) as string,
      )
      .join("\n\n");
  },
});

export const ToggleSchema = Node.create({
  name: "toggle",
  group: "block",
  content: "toggleSummary toggleContent",
  defining: true,
  isolating: true,

  addAttributes() {
    return {
      defaultOpen: {
        default: false,
        parseHTML: (el: HTMLElement) => el.hasAttribute("open"),
        renderHTML: (attrs: Record<string, unknown>) =>
          attrs.defaultOpen ? { open: "" } : {},
      },
    };
  },

  parseHTML() {
    return [{ tag: "details" }];
  },

  renderHTML({ HTMLAttributes }) {
    return [
      "details",
      mergeAttributes(HTMLAttributes, { "data-type": "toggle" }),
      0,
    ];
  },

  markdownTokenizer: {
    name: "toggle",
    level: "block" as const,
    start(src: string) {
      return src.search(DETAILS_START_FIND_RE);
    },
    tokenize(src: string, _tokens: any[], lexer: any) {
      const openMatch = src.match(DETAILS_OPEN_RE);
      if (!openMatch) return undefined;

      const attrs = openMatch[1] ?? "";
      const defaultOpen = /\bopen\b/i.test(attrs);
      const innerStart = openMatch[0].length;
      const close = findMatchingDetailsClose(src, innerStart);
      if (!close) return undefined;

      const innerRaw = src.slice(innerStart, close.contentEnd);
      const summaryMatch = innerRaw.match(SUMMARY_RE);
      const summaryText = summaryMatch ? (summaryMatch[1] ?? "").trim() : "";
      const bodyRaw = summaryMatch
        ? innerRaw.slice(summaryMatch[0].length).trim()
        : innerRaw.trim();

      const summaryTokens = summaryText ? lexer.inlineTokens(summaryText) : [];
      const bodyTokens = bodyRaw ? lexer.blockTokens(bodyRaw) : [];

      return {
        type: "toggle",
        raw: src.slice(0, close.rawEnd),
        defaultOpen,
        summaryTokens,
        bodyTokens,
      };
    },
  },

  parseMarkdown: (token: any, helpers: any) => {
    const parseBlockChildren = helpers.parseBlockChildren ?? helpers.parseChildren;
    const summaryContent = token.summaryTokens?.length
      ? helpers.parseInline(token.summaryTokens)
      : [];
    const bodyContent = token.bodyTokens?.length
      ? parseBlockChildren(token.bodyTokens)
      : [];

    return helpers.createNode(
      "toggle",
      { defaultOpen: Boolean(token.defaultOpen) },
      [
        helpers.createNode("toggleSummary", undefined, summaryContent),
        helpers.createNode(
          "toggleContent",
          undefined,
          bodyContent.length > 0 ? bodyContent : [{ type: "paragraph" }],
        ),
      ],
    );
  },

  renderMarkdown: (node: any, h: any) => {
    const children = node.content ?? [];
    const summaryNode = children.find((c: any) => c.type === "toggleSummary");
    const contentNode = children.find((c: any) => c.type === "toggleContent");

    const summaryText = summaryNode?.content?.length
      ? String(h.renderChildren(summaryNode.content)).trim()
      : "";

    const bodyBlocks: string[] = [];
    for (const [index, child] of (contentNode?.content ?? []).entries()) {
      const rendered = (
        h.renderChild ? h.renderChild(child, index) : h.renderChildren([child])
      ) as string;
      bodyBlocks.push(rendered);
    }
    const bodyMd = bodyBlocks.join("\n\n").trim();

    const openTag = node.attrs?.defaultOpen ? "<details open>" : "<details>";
    if (!bodyMd) {
      return `${openTag}\n<summary>${summaryText}</summary>\n\n</details>`;
    }
    return `${openTag}\n<summary>${summaryText}</summary>\n\n${bodyMd}\n\n</details>`;
  },
});
