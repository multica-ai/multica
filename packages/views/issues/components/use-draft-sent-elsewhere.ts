"use client";

import { useEffect, useRef, type RefObject } from "react";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import type { ContentEditorRef } from "../../editor";

/**
 * Clears a mounted composer when its draft is sent from somewhere else — a
 * run's file panel posts the same reply draft and clears it on success. The
 * composer only reads the draft on mount, so without this it would keep
 * showing (and could send again) text that was already posted.
 *
 * Text typed since the draft was last saved is newer than what was sent and
 * stays.
 */
export function useDraftSentElsewhere(
  draftKey: CommentDraftKey | undefined,
  editorRef: RefObject<ContentEditorRef | null>,
  reset: () => void,
) {
  const entry = useCommentDraftStore((s) => (draftKey ? s.drafts[draftKey] : undefined));
  const previous = useRef(entry);
  const resetRef = useRef(reset);
  resetRef.current = reset;
  useEffect(() => {
    const before = previous.current;
    previous.current = entry;
    if (!before || entry) return;
    const shown = editorRef.current?.getMarkdown();
    if (shown !== undefined && shown.trim() !== before.content.trim()) return;
    resetRef.current();
  }, [entry, editorRef]);
}
