"use client";

/**
 * ImageView — Tiptap NodeView for the image node.
 *
 * Thin wrapper around the unified `<Attachment>` dispatcher. All rendering
 * (figure, hover toolbar, resize handles, inline caption, lightbox/preview)
 * lives there. The NodeView only forwards Tiptap's editor-context hints
 * (editable, selected, deleteNode, resize, caption updates).
 */

import { NodeViewWrapper } from "@tiptap/react";
import { useNodeViewEditable } from "../document-reading-mode";
import type { NodeViewProps } from "@tiptap/react";
import { TextSelection } from "@tiptap/pm/state";
import { Attachment } from "../attachment";

function ImageView({
  node,
  editor,
  getPos,
  selected,
  deleteNode,
  updateAttributes,
}: NodeViewProps) {
  const editable = useNodeViewEditable(editor);
  const src = (node.attrs.src as string) || "";
  const alt = (node.attrs.alt as string) || "";
  const title = (node.attrs.title as string | null) ?? "";
  const uploading = node.attrs.uploading as boolean;
  const width = (node.attrs.width as number | null) ?? undefined;
  const height = (node.attrs.height as number | null) ?? undefined;
  const displayWidth = (node.attrs.displayWidth as number | null) ?? undefined;

  const focusAfterImage = () => {
    const pos = getPos();
    if (typeof pos !== "number") return;
    const after = pos + node.nodeSize;
    const { state, view } = editor;
    if (after < state.doc.content.size) {
      view.dispatch(
        state.tr.setSelection(TextSelection.near(state.doc.resolve(after))).scrollIntoView(),
      );
      view.focus();
      return;
    }
    const paragraph = state.schema.nodes.paragraph?.create();
    if (!paragraph) return;
    const tr = state.tr.insert(after, paragraph);
    tr.setSelection(TextSelection.create(tr.doc, after + 1));
    view.dispatch(tr.scrollIntoView());
    view.focus();
  };

  // <Attachment> emits its own .image-node wrapper, so the NodeViewWrapper
  // stays unclassed — no double image-node.
  return (
    <NodeViewWrapper>
      <Attachment
        attachment={{
          kind: "url",
          url: src,
          filename: alt,
          uploading,
          // Intrinsic dimensions reserve the <img> box pre-decode (no shift).
          width,
          height,
          displayWidth,
          caption: title || undefined,
          // Tiptap image node is structurally an image regardless of alt.
          forceKind: "image",
        }}
        editable={editable}
        selected={selected}
        onDelete={() => deleteNode()}
        onResize={
          editor.isEditable
            ? (nextWidth) => updateAttributes({ displayWidth: nextWidth })
            : undefined
        }
        onCaptionChange={
          editor.isEditable
            ? (nextCaption) => updateAttributes({ title: nextCaption || null })
            : undefined
        }
        onCaptionEnter={editor.isEditable ? focusAfterImage : undefined}
      />
    </NodeViewWrapper>
  );
}

export { ImageView };
