"use client";

import { useMemo, useState } from "react";
import { useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import { mentionedMembers } from "../utils/mentioned-members";

const noSuppressedIds: string[] = [];

export function useMemberNotifications(content: string, draftKey?: CommentDraftKey) {
  const members = useMemo(() => mentionedMembers(content), [content]);
  const [localIds, setLocalIds] = useState(noSuppressedIds);
  const storedIds = useCommentDraftStore((s) => draftKey ? s.drafts[draftKey]?.suppressedMemberIds : undefined);
  const suppressed = draftKey ? storedIds ?? noSuppressedIds : localIds;

  function setNotify(id: string, notify: boolean) {
    const store = useCommentDraftStore.getState();
    const current = draftKey ? store.drafts[draftKey]?.suppressedMemberIds ?? noSuppressedIds : suppressed;
    const next = notify ? current.filter((value) => value !== id) : [...new Set([...current, id])];
    if (draftKey) store.setSuppressedMemberIds(draftKey, next);
    else setLocalIds(next);
  }

  function suppressedForSubmit(body: string): string[] | undefined {
    if (!suppressed.length) return undefined;
    const actualMembers = mentionedMembers(body);
    const ids = suppressed.filter((id) => actualMembers.has(id));
    return ids.length ? ids : undefined;
  }

  return { members, suppressed, setNotify, suppressedForSubmit, reset: () => setLocalIds(noSuppressedIds) };
}
