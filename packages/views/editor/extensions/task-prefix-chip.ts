import { Extension } from "@tiptap/core";
import type { Node as PMNode } from "@tiptap/pm/model";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import { findLeadingIssueMention } from "../inline-create-issue-utils";

export const TASK_PREFIX_CHIP_KEY = new PluginKey<DecorationSet>("taskPrefixChip");

function buildTaskPrefixDecorations(doc: PMNode): DecorationSet {
  const decorations: Decoration[] = [];
  doc.descendants((node, pos) => {
    if (node.type.name !== "taskItem") return true;
    const leading = findLeadingIssueMention(node, pos);
    if (leading && leading.hasTrailingContent) {
      decorations.push(
        Decoration.node(leading.pos, leading.pos + leading.node.nodeSize, {
          "data-task-prefix-chip": "true",
        }),
      );
    }
    return true;
  });
  return DecorationSet.create(doc, decorations);
}

/**
 * Marks the leading issue mention of a `taskItem` with `data-task-prefix-chip`
 * whenever non-whitespace text follows it on the same paragraph. CSS uses this
 * marker to collapse the chip to key-only (`MUL-101`) so the task's own text
 * isn't duplicated inside the chip, while keeping the full title when the chip
 * is the only content of the task item.
 */
export const TaskPrefixChipExtension = Extension.create({
  name: "taskPrefixChip",

  addProseMirrorPlugins() {
    return [
      new Plugin<DecorationSet>({
        key: TASK_PREFIX_CHIP_KEY,
        state: {
          init(_, { doc }) {
            return buildTaskPrefixDecorations(doc);
          },
          apply(tr, prev) {
            if (!tr.docChanged) return prev;
            return buildTaskPrefixDecorations(tr.doc);
          },
        },
        props: {
          decorations(state) {
            return TASK_PREFIX_CHIP_KEY.getState(state);
          },
        },
      }),
    ];
  },
});
