"use client";

import { useEffect, useLayoutEffect, type RefObject } from "react";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { getCurrentSlug } from "@multica/core/platform";
import type { ContentEditorRef } from "../../editor";

// The incoming workspace takes over storage during render, before the old
// page's layout cleanup. Desktop can drain the outgoing editors before that.
const mountedDrafts = new Set<() => void>();

export function flushWorkspaceCommentDrafts() {
  for (const flush of mountedDrafts) flush();
}

/** A desktop tab swap unmounts the page without hiding the document. */
export function useCommentDraftFlush(
  draftKey: CommentDraftKey | undefined,
  editorRef: RefObject<ContentEditorRef | null>,
) {
  // Layout cleanup still has the outgoing editor handle. Only take bytes
  // inside its debounce window. Reading the whole editor unconditionally
  // here could recreate a draft already consumed by a successful send.
  useLayoutEffect(() => {
    if (!draftKey) return;
    const owner = getCurrentSlug();
    const flush = () => {
      if (getCurrentSlug() !== owner) return;
      const pending = editorRef.current?.flushPendingUpdate?.();
      if (pending != null) useCommentDraftStore.getState().setDraft(draftKey, pending);
    };
    mountedDrafts.add(flush);
    return () => {
      mountedDrafts.delete(flush);
      flush();
    };
  }, [draftKey, editorRef]);

  useEffect(() => {
    if (!draftKey) return;
    const owner = getCurrentSlug();
    const flush = () => {
      if (getCurrentSlug() !== owner) return;
      const md = editorRef.current?.getMarkdown();
      if (md?.trim()) useCommentDraftStore.getState().setDraft(draftKey, md);
    };
    const onVis = () => { if (document.visibilityState === "hidden") flush(); };
    document.addEventListener("visibilitychange", onVis);
    window.addEventListener("pagehide", flush);
    return () => {
      document.removeEventListener("visibilitychange", onVis);
      window.removeEventListener("pagehide", flush);
    };
  }, [draftKey, editorRef]);
}
