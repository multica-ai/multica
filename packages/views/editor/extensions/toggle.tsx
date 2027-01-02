"use client";

import { useEffect, useRef, useState } from "react";
import { NodeViewContent, NodeViewWrapper, ReactNodeViewRenderer } from "@tiptap/react";
import type { NodeViewProps } from "@tiptap/react";
import { Fragment } from "@tiptap/pm/model";
import { TextSelection } from "@tiptap/pm/state";
import { ChevronRight } from "@multica/ui/icons";
import { useT } from "../../i18n";
import {
  ToggleContentSchema,
  ToggleSchema,
  ToggleSummarySchema,
} from "../schema/toggle";

const TOGGLE_OPEN_META = "multica:toggleOpenPos";

declare module "@tiptap/core" {
  interface Commands<ReturnType> {
    toggle: {
      insertToggle: () => ReturnType;
      setToggleFromSelection: () => ReturnType;
    };
  }
}

function ToggleView({ node, editor, getPos }: NodeViewProps) {
  const { t } = useT("editor");
  // Expand/collapse is purely local UI state so reading or clicking a toggle
  // never mutates the document or emits Yjs diffs. Newly inserted empty toggles
  // open automatically so the author can type title → Enter → body seamlessly.
  const [open, setOpen] = useState<boolean>(
    () => Boolean(node.attrs.defaultOpen) || node.firstChild?.textContent.trim() === "",
  );

  useEffect(() => {
    const onTransaction = ({
      transaction,
    }: {
      transaction: { getMeta: (key: string) => unknown };
    }) => {
      const pos = getPos();
      if (typeof pos === "number" && transaction.getMeta(TOGGLE_OPEN_META) === pos) {
        setOpen(true);
      }
    };

    // If the selection ever lands inside toggleContent (e.g. find, undo, or
    // Enter from the summary), reveal the body so the caret is never hidden.
    const onSelectionUpdate = () => {
      const pos = getPos();
      if (typeof pos !== "number") return;
      const currentNode = editor.state.doc.nodeAt(pos);
      if (!currentNode || currentNode.type.name !== "toggle") return;
      const summarySize = currentNode.firstChild?.nodeSize ?? 0;
      const contentStart = pos + 1 + summarySize;
      const contentEnd = pos + currentNode.nodeSize;
      const { from, to } = editor.state.selection;
      if (from >= contentStart && to <= contentEnd) {
        setOpen(true);
      }
    };

    editor.on("transaction", onTransaction);
    editor.on("selectionUpdate", onSelectionUpdate);
    return () => {
      editor.off("transaction", onTransaction);
      editor.off("selectionUpdate", onSelectionUpdate);
    };
  }, [editor, getPos]);

  // In-page find announces a match hidden in the body.
  const wrapperRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const wrapper = wrapperRef.current;
    if (!wrapper) return;
    const onBeforeMatch = (event: Event) => {
      event.preventDefault();
      setOpen(true);
    };
    wrapper.addEventListener("beforematch", onBeforeMatch);
    return () => wrapper.removeEventListener("beforematch", onBeforeMatch);
  }, []);

  return (
    <NodeViewWrapper
      ref={wrapperRef}
      className="toggle-node"
      data-type="toggle"
      data-open={open ? "true" : "false"}
    >
      <button
        type="button"
        contentEditable={false}
        className="toggle-trigger"
        aria-expanded={open}
        aria-label={open ? t(($) => $.toggle.collapse) : t(($) => $.toggle.expand)}
        onMouseDown={(event) => event.preventDefault()}
        onClick={() => setOpen((prev) => !prev)}
      >
        <ChevronRight className="toggle-chevron size-3.5" />
      </button>
      <NodeViewContent className="toggle-inner" />
    </NodeViewWrapper>
  );
}

export const ToggleSummaryExtension = ToggleSummarySchema.extend({
  addKeyboardShortcuts() {
    return {
      Enter: () => {
        const { state, view } = this.editor;
        const { selection } = state;
        const { $from } = selection;
        if ($from.parent.type.name !== "toggleSummary") return false;
        const toggleDepth = $from.depth - 1;
        if (toggleDepth < 1 || $from.node(toggleDepth).type.name !== "toggle") {
          return false;
        }
        const togglePos = $from.before(toggleDepth);
        const summaryEnd = $from.after();
        // toggleContent starts at summaryEnd; its first child's start is +2.
        const targetPos = Math.min(summaryEnd + 2, state.doc.content.size);
        const tr = state.tr
          .setSelection(TextSelection.near(state.doc.resolve(targetPos)))
          .setMeta(TOGGLE_OPEN_META, togglePos);
        view.dispatch(tr.scrollIntoView());
        return true;
      },
      Backspace: () => {
        const { state, view } = this.editor;
        const { selection } = state;
        if (!selection.empty) return false;
        const { $from } = selection;
        if ($from.parent.type.name !== "toggleSummary" || $from.parentOffset !== 0) {
          return false;
        }
        const toggleDepth = $from.depth - 1;
        if (toggleDepth < 1 || $from.node(toggleDepth).type.name !== "toggle") {
          return false;
        }
        const togglePos = $from.before(toggleDepth);
        const toggleNode = $from.node(toggleDepth);
        const summaryNode = toggleNode.firstChild;
        const contentNode = toggleNode.lastChild;
        const paragraphType = state.schema.nodes.paragraph;
        if (!paragraphType || !summaryNode || !contentNode) return false;

        const replacementBlocks = [];
        const summaryParagraph = paragraphType.create(null, summaryNode.content);
        replacementBlocks.push(summaryParagraph);

        const contentIsSingleEmptyParagraph =
          contentNode.childCount === 1 &&
          contentNode.firstChild?.type === paragraphType &&
          contentNode.firstChild.content.size === 0;
        if (!contentIsSingleEmptyParagraph) {
          contentNode.forEach((child) => {
            replacementBlocks.push(child);
          });
        }

        const tr = state.tr.replaceWith(
          togglePos,
          togglePos + toggleNode.nodeSize,
          Fragment.fromArray(replacementBlocks),
        );
        tr.setSelection(TextSelection.create(tr.doc, togglePos + 1));
        view.dispatch(tr.scrollIntoView());
        return true;
      },
    };
  },
});

export const ToggleContentExtension = ToggleContentSchema;

export const ToggleExtension = ToggleSchema.extend({
  addCommands() {
    return {
      insertToggle:
        () =>
        ({ state, dispatch }) => {
          const { toggle, toggleSummary, toggleContent, paragraph } = state.schema.nodes;
          if (!toggle || !toggleSummary || !toggleContent || !paragraph) return false;
          const node = toggle.create({ defaultOpen: false }, [
            toggleSummary.create(),
            toggleContent.create(null, [paragraph.create()]),
          ]);
          if (!dispatch) return true;
          const { $from } = state.selection;
          const parentDepth = $from.depth - 1;
          // If the current block is an empty paragraph whose parent accepts a
          // toggle (top-level doc, callout, or nested toggleContent), replace
          // it in place so inserting via `/` leaves no stray blank line.
          const replaceEmptyParagraph =
            $from.depth >= 1 &&
            $from.parent.type === paragraph &&
            $from.parent.content.size === 0 &&
            $from
              .node(parentDepth)
              .canReplaceWith($from.index(parentDepth), $from.index(parentDepth) + 1, toggle);

          let tr;
          let togglePos: number;
          if (replaceEmptyParagraph) {
            togglePos = $from.before();
            tr = state.tr.replaceWith(togglePos, $from.after(), node);
          } else {
            const origFrom = state.selection.from;
            tr = state.tr.replaceSelectionWith(node);
            // Locate the actual inserted toggle node in the resulting doc:
            // splitting a non-empty paragraph places it after the closed block.
            let foundPos: number | null = null;
            const searchFrom = Math.max(0, origFrom - 1);
            const searchTo = Math.min(tr.doc.content.size, origFrom + node.nodeSize + 2);
            tr.doc.nodesBetween(searchFrom, searchTo, (child, pos) => {
              if (foundPos !== null) return false;
              if (child.type === toggle && pos >= origFrom - 1) {
                foundPos = pos;
                return false;
              }
              return true;
            });
            togglePos = foundPos ?? origFrom;
          }

          // Place caret inside toggleSummary (`togglePos + 2`).
          tr.setSelection(TextSelection.near(tr.doc.resolve(togglePos + 2)));
          tr.setMeta(TOGGLE_OPEN_META, togglePos);
          dispatch(tr.scrollIntoView());
          return true;
        },
      setToggleFromSelection:
        () =>
        ({ state, dispatch }) => {
          const { toggle, toggleSummary, toggleContent, paragraph } = state.schema.nodes;
          if (!toggle || !toggleSummary || !toggleContent || !paragraph) return false;
          const { $from } = state.selection;
          // Lift the current top-level textblock's inline content into summary.
          const summaryContent = $from.parent.isTextblock ? $from.parent.content : Fragment.empty;
          const node = toggle.create({ defaultOpen: false }, [
            toggleSummary.create(null, summaryContent),
            toggleContent.create(null, [paragraph.create()]),
          ]);
          if (!dispatch) return true;
          const blockStart = $from.before();
          const blockEnd = $from.after();
          const tr = state.tr.replaceWith(blockStart, blockEnd, node);
          tr.setSelection(TextSelection.create(tr.doc, blockStart + 2 + summaryContent.size));
          tr.setMeta(TOGGLE_OPEN_META, blockStart);
          dispatch(tr.scrollIntoView());
          return true;
        },
    };
  },

  addNodeView() {
    return ReactNodeViewRenderer(ToggleView);
  },
});
