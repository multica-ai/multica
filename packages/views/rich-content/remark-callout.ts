import { isCalloutTone, type CalloutTone } from "../editor/schema/callout";

interface MdastNode {
  type: string;
  value?: string;
  children?: MdastNode[];
  data?: {
    hName?: string;
    hProperties?: Record<string, unknown>;
  };
}

const ALERT_MARKER_RE = /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\](?:[ \t]*(?:\n|$))?/i;

function visit(node: MdastNode): void {
  if (!node.children) return;
  for (const child of node.children) {
    if (child.type === "blockquote") {
      transformAlertBlockquote(child);
    }
    visit(child);
  }
}

function transformAlertBlockquote(node: MdastNode): void {
  const firstParagraph = node.children?.[0];
  if (!firstParagraph || firstParagraph.type !== "paragraph") return;
  const firstInline = firstParagraph.children?.[0];
  if (!firstInline || firstInline.type !== "text" || typeof firstInline.value !== "string") {
    return;
  }

  const match = firstInline.value.match(ALERT_MARKER_RE);
  if (!match) return;

  const rawTone = match[1]!.toLowerCase();
  const tone: CalloutTone = isCalloutTone(rawTone) ? rawTone : "note";
  const remainder = firstInline.value.slice(match[0].length);

  if (remainder.length > 0) {
    firstInline.value = remainder;
  } else {
    firstParagraph.children!.shift();
    // If remarkBreaks ran before or there's a leading break after `[!NOTE]`,
    // strip it so the body starts cleanly on line 1.
    if (firstParagraph.children?.[0]?.type === "break") {
      firstParagraph.children.shift();
    }
    if (firstParagraph.children!.length === 0) {
      node.children!.shift();
    }
  }

  node.data = {
    ...node.data,
    hName: "div",
    hProperties: {
      ...(node.data?.hProperties ?? {}),
      "data-type": "callout",
      "data-tone": tone,
    },
  };
}

/**
 * Remark plugin that turns GFM Alert blockquotes (`> [!NOTE]`, `> [!TIP]`,
 * `> [!IMPORTANT]`, `> [!WARNING]`, `> [!CAUTION]`) into `<div data-type="callout" data-tone="...">`
 * so `RichContent` renders them identically to the Tiptap Callout NodeView.
 */
export function remarkCallout() {
  return (tree: MdastNode) => {
    visit(tree);
  };
}
