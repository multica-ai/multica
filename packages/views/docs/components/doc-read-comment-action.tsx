"use client";

import { useEffect, useState, type RefObject } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { MessageSquare } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { CommentSelectionBubble } from "../../issues/components/comment-selection-bubble";
import { captureDocRange, type DocAnchor } from "./doc-comment-anchors";

/** A reader selects with the browser, including when the editor has no focus. */
export function DocReadCommentAction({
  bodyRef,
  onComment,
}: {
  bodyRef: RefObject<HTMLElement | null>;
  onComment: (anchor: DocAnchor) => void;
}) {
  const { t } = useT("docs");
  const [selection, setSelection] = useState<{ root: HTMLElement; range: Range } | null>(null);
  useEffect(() => {
    const update = () => {
      const root = bodyRef.current?.querySelector<HTMLElement>(".ProseMirror");
      const current = window.getSelection();
      const range = current?.rangeCount === 1 ? current.getRangeAt(0) : null;
      setSelection(
        root &&
          range &&
          !range.collapsed &&
          root.contains(range.startContainer) &&
          root.contains(range.endContainer)
          ? { root, range: range.cloneRange() }
          : null,
      );
    };
    document.addEventListener("selectionchange", update);
    return () => document.removeEventListener("selectionchange", update);
  }, [bodyRef]);

  if (!selection) return null;
  return (
    <CommentSelectionBubble
      range={selection.range}
      source={selection.root}
      owner="doc-read-comment"
    >
      <Button
        size="sm"
        variant="outline"
        onMouseDown={(event) => event.preventDefault()}
        onClick={() => {
          const anchor = captureDocRange(selection.root, selection.range);
          if (anchor) onComment(anchor);
          setSelection(null);
        }}
      >
        <MessageSquare />
        {t(($) => $.comments.add)}
      </Button>
    </CommentSelectionBubble>
  );
}
