"use client";
import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { docKeys } from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import type { Doc } from "@multica/core/types";
import { isClosing, isUnanswered, useSaveOnLeave } from "../../common/use-save-on-leave";

const SAVE_DELAY_MS = 800;

/**
 * The title of a doc being edited live. The body syncs through the shared
 * document; the title is saved on its own, last write wins, so a rename never
 * touches what people are typing. Until `enabled`, typing is only held, so a
 * title typed while the page is still connecting is not lost.
 */
export function useLiveDocTitle(doc: Doc, enabled: boolean) {
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  // What was typed, kept until the field loses focus so a pause after a space
  // does not lose the space to the server's trim.
  const [typed, setTyped] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const saved = useRef<string | null>(null);
  // The title of the save in flight: undoing it has to be saved too.
  const sending = useRef<string | null>(null);
  // The title before the first save that is not confirmed yet, then those sent.
  // Whatever else the doc is called now, someone else chose.
  const unconfirmed = useRef<string[]>([]);
  const unanswered = useRef(false);
  /** The save in flight was sent as the page was closing, so it outlives it. */
  const sentClosing = useRef(false);
  // Read when sending, not watched: live body edits bump the revision every
  // few seconds and must not keep restarting the title's debounce.
  const latest = useRef({ doc, enabled, typed });
  latest.current = { doc, enabled, typed };
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const sequence = useRef(0);

  const pending = () => {
    const { doc: current, typed: title } = latest.current;
    return title !== null && title.trim() !== (sending.current ?? saved.current ?? current.title)
      ? title
      : null;
  };
  /** The title still to be saved, also once the field has let go of it. */
  const unsaved = () => {
    const { doc: current, typed: title } = latest.current;
    const ours = unconfirmed.current.includes(current.title);
    return title ?? (ours ? unconfirmed.current[unconfirmed.current.length - 1]! : null);
  };
  const send = (title = pending()) => {
    if (timer.current) clearTimeout(timer.current);
    timer.current = null;
    if (!latest.current.enabled || title === null) return;
    const { doc: current } = latest.current;
    const attempt = ++sequence.current;
    sending.current = title.trim();
    if (unconfirmed.current.length === 0) unconfirmed.current.push(current.title);
    unconfirmed.current.push(title.trim());
    unanswered.current = true;
    sentClosing.current = false;
    api
      .updateDoc(current.id, { baseRevision: current.revision, title })
      .then((updated) => {
        if (attempt !== sequence.current) return;
        sending.current = null;
        unanswered.current = false;
        unconfirmed.current = [];
        saved.current = updated.title;
        setFailed(false);
        qc.setQueryData(docKeys.detail(wsId, current.id), updated);
      })
      .catch((error) => {
        if (attempt !== sequence.current) return;
        sending.current = null;
        unanswered.current = isUnanswered(error);
        sentClosing.current = false;
        setFailed(true);
      });
  };

  useEffect(() => {
    if (!enabled || pending() === null) return;
    timer.current = setTimeout(() => send(), SAVE_DELAY_MS);
    return () => {
      if (timer.current) clearTimeout(timer.current);
      timer.current = null;
    };
    // `send` reads everything else through `latest`.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [enabled, typed, doc.title]);

  // Leaving the page within the debounce still saves the title. A reload
  // neither unmounts nor takes the focus away.
  useEffect(() => () => send(), []); // eslint-disable-line react-hooks/exhaustive-deps
  useSaveOnLeave((event) => {
    // The server may have the unanswered title, so undoing it is sent too. One
    // still in flight is lost only if the page itself closes.
    const closing = isClosing(event);
    const again =
      unanswered.current && (sending.current === null || (closing && !sentClosing.current));
    if (!timer.current && !again) return;
    send(again ? unsaved() : undefined);
    sentClosing.current = closing;
  });

  return {
    value: typed ?? doc.title,
    failed: failed && unsaved() !== null,
    change: (title: string) => {
      // A new edit: the title saved before it may have been changed since.
      if (typed === null) saved.current = null;
      setTyped(title);
    },
    blur: () => {
      // As on leaving the page: the server may have the unanswered title.
      send(unanswered.current && sending.current === null ? typed : undefined);
      if (typed !== null && typed.trim() === (saved.current ?? doc.title)) {
        setTyped(null);
        saved.current = null;
      }
    },
    // Even if it looks saved: the server may have the title of a save that got
    // no answer.
    retry: () => send(unsaved()),
    /** Hands over a title typed before live editing turned out to be off. */
    take: (): string | null => {
      const title = typed;
      setTyped(null);
      saved.current = null;
      return title;
    },
  };
}
