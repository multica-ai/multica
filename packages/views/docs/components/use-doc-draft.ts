"use client";
import { useCallback, useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { getCurrentWsId } from "@multica/core/platform";
import {
  docContentTooLong,
  docKeys,
  isDocNotFound,
  isDocRevisionConflict,
  setDocDraft,
  removeDocDraft,
  useDocDraftStore,
  type DocDraft,
} from "@multica/core/docs";
import type { Doc } from "@multica/core/types";
import { isUnanswered } from "../../common/use-save-on-leave";
const fromDoc = (doc: Doc): DocDraft => ({
  title: doc.title,
  content: doc.content,
  baseTitle: doc.title,
  baseContent: doc.content,
  baseRevision: doc.revision,
});
/**
 * The doc as edited through the API: a local draft, saved after a pause and
 * when the page goes away. `enabled` is false while the doc is (or may be)
 * edited live, when the shared document saves the body: nothing is sent then.
 */
export function useDocDraft(doc: Doc, enabled = true) {
  const wsId = useWorkspaceId();
  const key = `${wsId}:${doc.id}`;
  const draft = useDocDraftStore((s) => s.draft.entries[key]);
  const qc = useQueryClient();
  const [status, setStatus] = useState<
    "saved" | "saving" | "error" | "conflict" | "too_long"
  >("saved");
  /** The limit and length the server gave for a save refused as too long. */
  const [tooLong, setTooLong] = useState<{ max: number; actual?: number } | null>(null);
  const saving = useRef(false);
  /** The last save sent. Unless `status` is "saved", it is still unconfirmed. */
  const sentRef = useRef<DocDraft["sent"]>(undefined);
  const alive = useRef(true);
  const ownerId = useRef(useAuthStore.getState().user?.id).current;
  const statusRef = useRef(status);
  const saveRef = useRef<() => Promise<void>>(async () => {});
  // The response of our last save. Clearing the draft re-renders this hook
  // before the parent passes the refreshed `doc`, so falling back to the prop
  // would briefly hand the editor the pre-save content and reset its caret.
  const savedDoc = useRef<Doc | null>(null);
  const enabledRef = useRef(enabled);
  enabledRef.current = enabled;
  // The server trims titles. Keep what was typed in the field, so a pause
  // after a space does not join the next word to the previous one.
  const typedTitle = useRef<{ typed: string; saved: string } | null>(null);
  const latestDoc =
    savedDoc.current && savedDoc.current.revision > doc.revision
      ? savedDoc.current
      : doc;
  const inScope = () =>
    getCurrentWsId() === wsId && useAuthStore.getState().user?.id === ownerId;
  const updateStatus = (next: typeof status) => {
    statusRef.current = next;
    if (alive.current) setStatus(next);
  };
  const leaveRef = useRef(() => {});
  const saveOnLeave = useCallback(() => leaveRef.current(), []);
  useEffect(() => {
    alive.current = true;
    return () => {
      alive.current = false;
      // Child editor cleanup can still publish its final pending update.
      // StrictMode's effect replay remounts before this microtask runs.
      queueMicrotask(() => {
        if (!alive.current) saveOnLeave();
      });
    };
  }, [saveOnLeave]);
  /** Brings the draft in line with what the server has now. */
  const settle = (doc: Doc) => {
    const current = useDocDraftStore.getState().draft.entries[key];
    if (!current || saving.current) return;
    // A save sent as the page closed reached the server, but its answer never
    // reached the page: the draft is still here, against the old revision.
    const onServer = (text: DocDraft["sent"]) =>
      !!text &&
      current.baseRevision < doc.revision &&
      text.title.trim() === doc.title &&
      text.content === doc.content;
    const landed = onServer(current);
    // Same, with an edit typed after that save, which now goes on top of it.
    const behind = !landed && onServer(current.sent);
    const unchanged =
      current.title === current.baseTitle && current.content === current.baseContent;
    // No telling yet whether the server got that save: an undo has to outlive it.
    const unconfirmed = !!current.sent && !landed && !behind;
    if (unchanged && unconfirmed && current.baseRevision < doc.revision) {
      // Someone else saved since, perhaps on top of it. No save would find out,
      // as nothing looks changed.
      updateStatus("conflict");
      return;
    }
    // After a failure, an edit undone by hand leaves nothing to save either.
    if (
      statusRef.current === "error"
        ? landed || behind || unchanged
        : (landed || behind) && statusRef.current === "conflict"
    )
      updateStatus("saved");
    if (behind) {
      const { title, content, backup } = current;
      setDocDraft(key, { ...fromDoc(doc), title, content, backup });
    } else if (landed || (unchanged && !unconfirmed)) {
      if (!current.backup) removeDocDraft(key);
      else if (current.baseRevision !== doc.revision)
        setDocDraft(key, { ...fromDoc(doc), backup: current.backup });
    }
  };
  const settleRef = useRef(settle);
  settleRef.current = settle;
  useEffect(() => settleRef.current(doc), [doc, key]);
  /** Asks the server whether it has the save that got no answer. */
  const catchUp = async () => {
    const latest = await api.getDoc(doc.id).catch(() => null);
    if (!latest || !inScope() || saving.current) return;
    // A save or a refresh may have brought a newer doc first.
    const detail = docKeys.detail(wsId, doc.id);
    if ((qc.getQueryData<Doc>(detail)?.revision ?? 0) > latest.revision) return;
    savedDoc.current = latest;
    qc.setQueryData(detail, latest);
    settle(latest);
  };
  const stored = draft ?? fromDoc(latestDoc);
  const dirty =
    stored.title !== stored.baseTitle || stored.content !== stored.baseContent;
  const value =
    typedTitle.current?.saved === stored.title
      ? { ...stored, title: typedTitle.current.typed }
      : stored;
  const save = async () => {
    const sent = useDocDraftStore.getState().draft.entries[key];
    if (
      !sent ||
      !inScope() ||
      saving.current ||
      (sent.title === sent.baseTitle && sent.content === sent.baseContent)
    )
      return;
    saving.current = true;
    sentRef.current = { title: sent.title, content: sent.content };
    updateStatus("saving");
    let saved = false;
    let unanswered = false;
    try {
      const updated = await api.updateDoc(doc.id, {
        baseRevision: sent.baseRevision,
        title: sent.title,
        content: sent.content,
      });
      const current = useDocDraftStore.getState().draft.entries[key];
      // Session cleanup must stay final even if an older request completes.
      if (!inScope() || !current) {
        updateStatus("saved");
        return;
      }
      qc.setQueryData(docKeys.detail(wsId, doc.id), updated);
      savedDoc.current = updated;
      if (current.title === sent.title && updated.title !== sent.title)
        typedTitle.current = { typed: sent.title, saved: updated.title };
      const next = {
        ...current,
        title: current.title === sent.title ? updated.title : current.title,
        baseRevision: updated.revision,
        baseTitle: updated.title,
        baseContent: updated.content,
        sent: undefined,
      };
      if (
        next.title === next.baseTitle &&
        next.content === next.baseContent &&
        !next.backup
      )
        removeDocDraft(key);
      else setDocDraft(key, next);
      void qc.invalidateQueries({ queryKey: docKeys.all(wsId) });
      saved = true;
      updateStatus("saved");
    } catch (error) {
      if (!inScope()) {
        updateStatus("saved");
        return;
      }
      const refused = docContentTooLong(error);
      // Changed while the save was in flight, perhaps shortened: the refusal
      // is about text that is gone, so what is there now is saved next.
      const outdated =
        refused !== null &&
        useDocDraftStore.getState().draft.entries[key]?.content !== sent.content;
      if (refused && !outdated && alive.current) setTooLong(refused);
      updateStatus(
        isDocRevisionConflict(error)
          ? "conflict"
          : outdated
            ? "saved"
            : refused
              ? "too_long"
              : "error",
      );
      const latest = useDocDraftStore.getState().draft.entries[key];
      if (isUnanswered(error) && latest) {
        setDocDraft(key, { ...latest, sent: sentRef.current });
        unanswered = true;
      }
      // A doc deleted elsewhere answers 404: refetch so the page says so.
      if (isDocRevisionConflict(error) || isDocNotFound(error))
        void qc.invalidateQueries({ queryKey: docKeys.detail(wsId, doc.id) });
    } finally {
      saving.current = false;
      // Edits made during the request still need saving after navigation.
      if (saved && !alive.current && enabledRef.current) void save();
      if (unanswered && alive.current) void catchUp();
    }
  };
  saveRef.current = save;
  leaveRef.current = () => {
    if (!enabledRef.current) return;
    if (statusRef.current === "saved") {
      void save();
      return;
    }
    // An edit behind an unconfirmed save needs the revision that save returns, and
    // a closing page never gets it. Keep what was sent with the draft, so the
    // next open can tell it from a change by someone else.
    const current = useDocDraftStore.getState().draft.entries[key];
    if (sentRef.current && current && inScope())
      setDocDraft(key, { ...current, sent: sentRef.current });
  };
  useEffect(() => {
    if (!enabled || !draft || !dirty || status !== "saved") return;
    const timer = setTimeout(() => {
      void saveRef.current();
    }, 1500);
    return () => clearTimeout(timer);
  }, [enabled, draft, dirty, status]);
  const change = (patch: Partial<Pick<DocDraft, "title" | "content">>, base = latestDoc) => {
    if (!inScope()) return;
    const current =
      useDocDraftStore.getState().draft.entries[key] ?? fromDoc(base);
    if (patch.title !== undefined) typedTitle.current = null;
    setDocDraft(key, { ...current, ...patch });
    // Saving resumes with the next edit, which may have shortened the doc.
    if (statusRef.current === "too_long") updateStatus("saved");
  };
  const retry = async () => {
    await catchUp();
    await save();
  };
  const reload = async () => {
    try {
      const latest = await api.getDoc(doc.id);
      if (!inScope()) return;
      const current = useDocDraftStore.getState().draft.entries[key];
      setDocDraft(key, {
        ...fromDoc(latest),
        backup: current
          ? { title: current.title, content: current.content }
          : undefined,
      });
      qc.setQueryData(docKeys.detail(wsId, doc.id), latest);
      updateStatus("saved");
    } catch {
      if (inScope()) updateStatus("error");
    }
  };
  /** Keeps unsaved edits as a read-only backup instead of saving them: they
   *  were made against an older copy, and the live document has moved on. */
  const setAside = () => {
    const current = useDocDraftStore.getState().draft.entries[key];
    if (!current || !inScope()) return;
    if (current.title === current.baseTitle && current.content === current.baseContent) return;
    setDocDraft(key, {
      ...fromDoc(latestDoc),
      backup: { title: current.title, content: current.content },
    });
  };
  return { draft: value, status, tooLong, dirty, change, retry, saveOnLeave, reload, setAside };
}
