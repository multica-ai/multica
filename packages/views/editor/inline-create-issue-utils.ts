import type { Editor } from "@tiptap/core";
import type { Node as PMNode } from "@tiptap/pm/model";
import type { Issue } from "@multica/core/types";
import { mentionText } from "./schema/mention";
import { escapeMarkdownLabel } from "./utils/escape-markdown-label";

export const MAX_INLINE_ISSUE_TITLE_LENGTH = 200;
export const LONG_SELECTION_CHAR_THRESHOLD = 120;
export const FRESH_ISSUE_HIGHLIGHT_MS = 2500;

export interface TaskItemTarget {
  /** Document position of the `taskItem` node itself. */
  pos: number;
  node: PMNode;
  /** Document position of the task item's first paragraph node. */
  paragraphPos: number;
  paragraphNode: PMNode;
}

export interface LeadingIssueMentionInfo {
  /** Document position of the leading `mention` node. */
  pos: number;
  node: PMNode;
  /** True when non-whitespace content follows the leading chip in the same paragraph. */
  hasTrailingContent: boolean;
}

export interface SelectionIssueContext {
  from: number;
  to: number;
  rawText: string;
  title: string;
  isLong: boolean;
}

/**
 * Normalize raw text into a single-line issue title: collapse whitespace and
 * cap at `MAX_INLINE_ISSUE_TITLE_LENGTH`.
 */
export function normalizeInlineIssueTitle(raw: string): string {
  return raw.replace(/\s+/g, " ").trim().slice(0, MAX_INLINE_ISSUE_TITLE_LENGTH);
}

/**
 * Extract plain text from a single inline container (e.g. a taskItem's first
 * paragraph), turning mention nodes into their readable text and ignoring
 * nested lists.
 */
function extractParagraphText(paragraph: PMNode): string {
  let out = "";
  paragraph.forEach((child) => {
    if (child.isText) {
      out += child.text ?? "";
    } else if (child.type.name === "mention") {
      out += mentionText(child.attrs);
    } else if (child.type.name === "hardBreak") {
      out += " ";
    } else if (child.isInline && child.textContent) {
      out += child.textContent;
    }
  });
  return out;
}

/**
 * Plain title text for a `taskItem`'s own first paragraph (excluding nested
 * child task lists / bullet lists).
 */
export function extractTaskItemPlainText(taskItemNode: PMNode): string {
  const firstChild = taskItemNode.firstChild;
  if (!firstChild || !firstChild.isTextblock) return "";
  return normalizeInlineIssueTitle(extractParagraphText(firstChild));
}

/**
 * Inspect whether a `taskItem`'s first paragraph begins (ignoring leading
 * whitespace) with an `issue` mention node, and whether non-whitespace content
 * follows it on that same paragraph.
 */
export function findLeadingIssueMention(
  taskItemNode: PMNode,
  taskItemPos: number,
): LeadingIssueMentionInfo | null {
  if (taskItemNode.type.name !== "taskItem") return null;
  const firstChild = taskItemNode.firstChild;
  if (!firstChild || !firstChild.isTextblock) return null;

  const paragraphContentStart = taskItemPos + 2; // taskItem open (+1) + paragraph open (+1)
  let leadingPos: number | null = null;
  let leadingNode: PMNode | null = null;
  let hasTrailingContent = false;
  let aborted = false;

  firstChild.forEach((child, offset) => {
    if (aborted) return;
    if (leadingNode === null) {
      if (child.isText && !(child.text ?? "").trim()) {
        return;
      }
      if (child.type.name === "mention" && child.attrs.type === "issue") {
        leadingPos = paragraphContentStart + offset;
        leadingNode = child;
        return;
      }
      aborted = true;
      return;
    }

    if (child.isText) {
      if ((child.text ?? "").trim().length > 0) {
        hasTrailingContent = true;
      }
    } else {
      hasTrailingContent = true;
    }
  });

  if (leadingNode === null || leadingPos === null) return null;
  return { pos: leadingPos, node: leadingNode, hasTrailingContent };
}

/**
 * Whether a `taskItem` should show the right-hand "+ Create issue" overlay:
 * unchecked, non-empty, and not already prefixed with an issue mention.
 */
export function isEligibleTaskItem(taskItemNode: PMNode): boolean {
  if (taskItemNode.type.name !== "taskItem") return false;
  if (taskItemNode.attrs.checked === true) return false;
  if (findLeadingIssueMention(taskItemNode, 0) !== null) return false;
  return extractTaskItemPlainText(taskItemNode).length > 0;
}

/**
 * Resolve the innermost `taskItem` containing `pos`. Using the innermost item
 * ensures nested checklist items act independently without affecting parents.
 */
export function resolveTaskItemTarget(doc: PMNode, pos: number): TaskItemTarget | null {
  const clamped = Math.max(0, Math.min(pos, doc.content.size));
  // When `posAtCoords` lands on the start boundary of a nested `taskItem`
  // (e.g. hovering its checkbox), resolve that child directly instead of
  // walking up to its parent `taskItem`.
  const directNode = doc.nodeAt(clamped);
  if (directNode && directNode.type.name === "taskItem") {
    const firstChild = directNode.firstChild;
    if (firstChild && firstChild.isTextblock) {
      return {
        pos: clamped,
        node: directNode,
        paragraphPos: clamped + 1,
        paragraphNode: firstChild,
      };
    }
  }
  const $pos = doc.resolve(clamped);
  for (let depth = $pos.depth; depth >= 1; depth--) {
    const node = $pos.node(depth);
    if (node.type.name === "taskItem") {
      const taskPos = $pos.before(depth);
      const firstChild = node.firstChild;
      if (!firstChild || !firstChild.isTextblock) return null;
      return {
        pos: taskPos,
        node,
        paragraphPos: taskPos + 1,
        paragraphNode: firstChild,
      };
    }
  }
  return null;
}

/**
 * Extract the current text selection's context for creating an issue from
 * BubbleMenu. Returns null if selection is empty or inside a code block.
 */
export function extractSelectionContext(editor: Editor): SelectionIssueContext | null {
  if (editor.isDestroyed || !editor.isEditable) return null;
  const { selection, doc } = editor.state;
  if (selection.empty) return null;
  const { from, to } = selection;
  const $from = doc.resolve(from);
  if ($from.parent.type.name === "codeBlock") return null;

  const rawText = doc.textBetween(from, to, "\n", " ").trim();
  const title = normalizeInlineIssueTitle(rawText);
  if (!title) return null;

  const isLong = rawText.length > LONG_SELECTION_CHAR_THRESHOLD || rawText.includes("\n");
  return { from, to, rawText, title, isLong };
}

/**
 * Build the new issue's markdown description linking back to its source doc,
 * optionally appending a blockquote of a long selection when escalating to the
 * full CreateIssueDialog.
 */
export function buildDocBacklinkMarkdown({
  docId,
  docTitle,
  backlinkTemplate,
  quoteText,
}: {
  docId: string;
  docTitle: string;
  /** Localized template containing `{{doc}}` placeholder, e.g. `Created from doc {{doc}}.` */
  backlinkTemplate: string;
  quoteText?: string;
}): string {
  const safeTitle = escapeMarkdownLabel(docTitle.trim() || docId);
  const mention = `[${safeTitle}](mention://doc/${docId})`;
  const line = backlinkTemplate.replace("{{doc}}", () => mention);
  const trimmedQuote = quoteText?.trim();
  if (!trimmedQuote) return line;
  const quoted = trimmedQuote
    .split(/\r?\n/)
    .map((l) => `> ${l}`)
    .join("\n");
  return `${line}\n\n${quoted}`;
}

/**
 * Insert `[ISSUE-KEY](mention://issue/<id>) - ` at the start of a taskItem's
 * first paragraph as a standard ProseMirror transaction (Yjs-safe & undoable).
 */
export function insertIssuePrefixInTaskItem(
  editor: Editor,
  taskItemPos: number,
  issue: Pick<Issue, "id" | "identifier">,
): boolean {
  if (editor.isDestroyed || !editor.isEditable) return false;
  const doc = editor.state.doc;
  if (taskItemPos < 0 || taskItemPos >= doc.content.size) return false;

  // Locate the taskItem at `taskItemPos` (or resolve inside if mapped slightly).
  let targetPos = taskItemPos;
  let taskNode = doc.nodeAt(targetPos);
  if (!taskNode || taskNode.type.name !== "taskItem") {
    const resolved = resolveTaskItemTarget(doc, targetPos);
    if (!resolved) return false;
    targetPos = resolved.pos;
    taskNode = resolved.node;
  }

  // Guard against double-inserting if a collaborator already linked this row.
  if (findLeadingIssueMention(taskNode, targetPos) !== null) return false;
  const firstChild = taskNode.firstChild;
  if (!firstChild || !firstChild.isTextblock) return false;

  const insertPos = targetPos + 2; // start of first paragraph content
  return editor
    .chain()
    .focus()
    .insertContentAt(insertPos, [
      {
        type: "mention",
        attrs: {
          id: issue.id,
          label: issue.identifier,
          type: "issue",
        },
      },
      { type: "text", text: " - " },
    ])
    .run();
}

/**
 * Replace a text selection range `{ from, to }` with an issue mention chip as
 * a standard ProseMirror transaction (Yjs-safe & undoable).
 */
export function replaceSelectionWithIssueMention(
  editor: Editor,
  from: number,
  to: number,
  issue: Pick<Issue, "id" | "identifier">,
): boolean {
  if (editor.isDestroyed || !editor.isEditable) return false;
  const size = editor.state.doc.content.size;
  const clampedFrom = Math.max(0, Math.min(from, size));
  const clampedTo = Math.max(clampedFrom, Math.min(to, size));
  if (clampedFrom === clampedTo) return false;

  return editor
    .chain()
    .focus()
    .insertContentAt({ from: clampedFrom, to: clampedTo }, [
      {
        type: "mention",
        attrs: {
          id: issue.id,
          label: issue.identifier,
          type: "issue",
        },
      },
    ])
    .run();
}

/**
 * Briefly tint a newly inserted issue chip inside `container` for 2.5s without
 * mutating the ProseMirror document or Yjs state.
 */
export function flashFreshIssueChip(
  container: HTMLElement | null,
  issueId: string,
  durationMs = FRESH_ISSUE_HIGHLIGHT_MS,
): () => void {
  if (!container || !issueId) return () => {};
  let timer: ReturnType<typeof setTimeout> | undefined;
  let markedEl: HTMLElement | null = null;
  const frame = requestAnimationFrame(() => {
    const escapedId =
      typeof CSS !== "undefined" && typeof CSS.escape === "function"
        ? CSS.escape(issueId)
        : issueId.replace(/"/g, '\\"');
    const target = container.querySelector<HTMLElement>(
      `[data-issue-id="${escapedId}"]`,
    );
    if (!target) return;
    markedEl = target;
    target.setAttribute("data-fresh-issue", "true");
    timer = setTimeout(() => {
      target.removeAttribute("data-fresh-issue");
      markedEl = null;
    }, durationMs);
  });

  return () => {
    cancelAnimationFrame(frame);
    if (timer !== undefined) clearTimeout(timer);
    markedEl?.removeAttribute("data-fresh-issue");
  };
}
