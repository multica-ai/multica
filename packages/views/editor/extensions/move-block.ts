import { Extension, type Editor } from "@tiptap/core";
import { Fragment } from "@tiptap/pm/model";
import { NodeSelection, TextSelection } from "@tiptap/pm/state";

const INNER_MOVABLE_PARENTS = new Set([
  "bulletList",
  "orderedList",
  "taskList",
  "callout",
  "toggleContent",
]);

interface MovableBlock {
  parentDepth: number;
  index: number;
  pos: number;
}

function findMovableBlock(editor: Editor, direction: -1 | 1): MovableBlock | null {
  const { selection } = editor.state;

  // NodeSelection on a top-level leaf block (e.g. image, horizontalRule, codeBlock)
  if (selection instanceof NodeSelection) {
    const $pos = selection.$from;
    const parentDepth = $pos.depth;
    const index = $pos.index(parentDepth);
    return { parentDepth, index, pos: selection.from };
  }

  const { $from } = selection;
  if ($from.depth === 0) return null;

  // Prefer moving an item inside its immediate list / callout / toggleContent
  // when a sibling exists in the requested direction; otherwise fall back to
  // moving the outer top-level block so the user is never stuck inside a
  // single-item container.
  for (let depth = $from.depth; depth >= 1; depth--) {
    const parentDepth = depth - 1;
    const parent = $from.node(parentDepth);
    const index = $from.index(parentDepth);
    const targetIndex = index + direction;

    if (parentDepth === 0) {
      return { parentDepth: 0, index, pos: $from.before(1) };
    }

    if (
      INNER_MOVABLE_PARENTS.has(parent.type.name) &&
      targetIndex >= 0 &&
      targetIndex < parent.childCount
    ) {
      return { parentDepth, index, pos: $from.before(depth) };
    }
  }

  return { parentDepth: 0, index: $from.index(0), pos: $from.before(1) };
}

/**
 * Swap the active block (or list item) with its adjacent sibling in `direction`
 * (`-1` up, `1` down), preserving the exact caret or text selection inside the
 * moved block. Returns `true` whenever a valid block is targeted so Alt+Arrow
 * does not fall through to native paragraph-jump behavior at document edges.
 */
export function moveBlock(editor: Editor, direction: -1 | 1): boolean {
  if (!editor.isEditable) return false;
  const { state, view } = editor;
  const movable = findMovableBlock(editor, direction);
  if (!movable) return false;

  const { selection, doc } = state;
  const parent = movable.parentDepth === 0 ? doc : selection.$from.node(movable.parentDepth);
  const targetIndex = movable.index + direction;

  // Already at top/bottom edge — consume shortcut cleanly without moving.
  if (targetIndex < 0 || targetIndex >= parent.childCount) {
    return true;
  }

  const currentNode = parent.child(movable.index);
  const siblingNode = parent.child(targetIndex);

  let rangeStart: number;
  let rangeEnd: number;
  let replacement: Fragment;
  let selectionDelta: number;

  if (direction === -1) {
    rangeStart = movable.pos - siblingNode.nodeSize;
    rangeEnd = movable.pos + currentNode.nodeSize;
    replacement = Fragment.fromArray([currentNode, siblingNode]);
    selectionDelta = -siblingNode.nodeSize;
  } else {
    rangeStart = movable.pos;
    rangeEnd = movable.pos + currentNode.nodeSize + siblingNode.nodeSize;
    replacement = Fragment.fromArray([siblingNode, currentNode]);
    selectionDelta = siblingNode.nodeSize;
  }

  const tr = state.tr.replaceWith(rangeStart, rangeEnd, replacement);

  if (selection instanceof NodeSelection) {
    tr.setSelection(NodeSelection.create(tr.doc, selection.from + selectionDelta));
  } else {
    const movedBlockStart = movable.pos + selectionDelta;
    const movedBlockEnd = movedBlockStart + currentNode.nodeSize;
    const spansOtherBlocks =
      selection.from < movable.pos || selection.to > movable.pos + currentNode.nodeSize;
    if (spansOtherBlocks) {
      // Collapse multi-block selections into the moved block so head never
      // lands inside an unrelated sibling block after the swap.
      const collapsed = Math.max(
        movedBlockStart + 1,
        Math.min(movedBlockEnd - 1, selection.anchor + selectionDelta),
      );
      tr.setSelection(TextSelection.near(tr.doc.resolve(collapsed)));
    } else {
      const nextAnchor = Math.max(
        1,
        Math.min(tr.doc.content.size, selection.anchor + selectionDelta),
      );
      const nextHead = Math.max(
        1,
        Math.min(tr.doc.content.size, selection.head + selectionDelta),
      );
      tr.setSelection(TextSelection.create(tr.doc, nextAnchor, nextHead));
    }
  }

  view.dispatch(tr.scrollIntoView());
  return true;
}

/**
 * Keyboard block reordering (`Option+ArrowUp` / `Option+ArrowDown` on macOS,
 * `Alt+ArrowUp` / `Alt+ArrowDown` on Windows & Linux). Verified conflict-free
 * against `packages/core/shortcuts/definitions.ts`.
 */
export const MoveBlockExtension = Extension.create({
  name: "moveBlock",

  addKeyboardShortcuts() {
    return {
      "Alt-ArrowUp": () => moveBlock(this.editor, -1),
      "Alt-ArrowDown": () => moveBlock(this.editor, 1),
    };
  },
});
