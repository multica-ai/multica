import { useCallback, useEffect, useMemo, useReducer, useRef } from "react";
import { onlineManager, useMutationState, useQueryClient } from "@tanstack/react-query";
import { errorCode } from "../api";
import { UnansweredError } from "../api/errors";
import { useAuthStore } from "../auth";
import { registerDraftCleanup } from "../drafts/cleanup-registry";
import { useWorkspaceId } from "../hooks";
import { useRequiredWorkspaceSlug } from "../paths";
import type { Issue } from "../types";
import { issueWriteMutationKey, useUpdateIssue, type UpdateIssueMutationInput } from "./mutations";
import { issueKeys } from "./queries";
import {
  getUnsavedIssueText,
  issueTextKey,
  setUnsavedIssueText,
  useUnsavedIssueText,
  type IssueTextField,
  type UnsavedIssueText,
} from "./stores/unsaved-issue-text-store";

/** The save on its way, and the latest edit made meanwhile. */
interface SaveQueue {
  sending: UnsavedIssueText;
  next: UnsavedIssueText | null;
}

// Outside React, so an edit queued behind a running save is still sent, or
// kept, after its issue leaves the screen.
const queues = new Map<string, SaveQueue>();

// The last description this page saved. An editor goes on from it while typing,
// but still names the text it opened with.
const confirmed = new Map<string, string>();

/** What to keep for later, with what may have reached the server before it. */
const waiting = (queue: SaveQueue): UnsavedIssueText =>
  queue.next ? { ...queue.next, unconfirmed: queue.sending.text } : queue.sending;

// Signing out clears the write a queue waits for, which then never settles.
registerDraftCleanup({
  storageKey: "multica_issue_text_queue",
  workspaceScoped: false,
  resetInMemory: () => { queues.clear(); confirmed.clear(); },
});

// A closing page may not live to see its saves settle, so it keeps them all.
let pageClosing = false;
if (typeof window !== "undefined") {
  const keepAll = () => {
    pageClosing = true;
    for (const [key, queue] of queues) {
      setUnsavedIssueText(key, waiting(queue));
    }
  };
  // All that Safari fires when it closes one of several tabs. The page may also
  // stay, as it does for a link to a download, and only then does the timer run.
  window.addEventListener("beforeunload", () => {
    keepAll();
    setTimeout(() => { pageClosing = false; }, 0);
  }, { capture: true });
  window.addEventListener("pagehide", keepAll, { capture: true });
  window.addEventListener("pageshow", () => { pageClosing = false; }, { capture: true });
}

const CONFLICT_CODES = new Set(["revision_conflict", "issue_description_merge_conflict"]);

/** Editors drop the blank space around a document; the server keeps it. */
const sameText = (a: string | null | undefined, b: string | null | undefined) =>
  (a ?? "").trim() === (b ?? "").trim();

export interface IssueTextSave {
  /** Text the server does not have, to show instead of the issue's own. */
  unsaved: UnsavedIssueText | undefined;
  /** Where `unsaved` stands. A save that has not failed is not reported. */
  status: "saved" | "offline" | "failed" | "conflict";
  /** A write of this field is on its way. */
  saving: boolean;
  /**
   * The latest edit while a save is on its way. The issue shows neither a
   * new description nor an edit waiting behind another before it lands, so an
   * issue reopened meanwhile would otherwise offer older text to type over.
   */
  sending: string | undefined;
  /** Saves an edit, one at a time, always ending with the latest. */
  save: (edit: { text: string; base: string; attachmentIds?: string[] }) => void;
  /** Keeps text that something else is responsible for sending. */
  keep: (edit: { text: string; base: string; attachmentIds?: string[] }) => void;
  retry: () => void;
  /** Drops the unsaved text. */
  discard: () => void;
  /** Settles a conflict by replacing the server's text with the unsaved one. */
  overwrite: () => void;
}

/**
 * Saves an issue's title or description without losing text. A failed save
 * keeps the text on this device until it is retried or discarded.
 *
 * The first save of an edit is last-write-wins, as autosave has always been
 * (MUL-6971). One that may arrive late (offline, after a failure, or from a
 * closing page) names the description revision it started from, so the server
 * merges it with what others wrote meanwhile, or refuses it, and never
 * overwrites them.
 *
 * `merges` says that the server may merge a late description instead of
 * refusing it, as it does with live editing on.
 */
export function useIssueTextSave(
  issueId: string,
  field: IssueTextField,
  issue: Issue | null | undefined,
  merges: () => boolean = () => false,
): IssueTextSave {
  const wsId = useWorkspaceId();
  // Taken here and kept by the callbacks below, so that a save settling after
  // the reader moved to another workspace is still filed under its own.
  const key = issueTextKey(useRequiredWorkspaceSlug(), issueId, field);
  const { mutateAsync } = useUpdateIssue();
  const stored = useUnsavedIssueText(key);
  // Selects every pending issue write and narrows below: the result is only
  // recomputed when a mutation changes, not when `issueId` does.
  const writes = useMutationState({
    filters: { mutationKey: issueWriteMutationKey(wsId), status: "pending" },
    select: (mutation) => {
      const input = mutation.state.variables as Partial<UpdateIssueMutationInput> | undefined;
      return {
        id: input?.id,
        title: input?.title !== undefined,
        description: input?.description !== undefined,
        paused: mutation.state.isPaused,
      };
    },
  }).filter((write) => write.id === issueId && write[field]);
  const pending = writes.length > 0;
  const paused = writes.some((write) => write.paused);

  const issueRef = useRef(issue);
  issueRef.current = issue;
  const [, showQueued] = useReducer((n: number) => n + 1, 0);
  // From the cache, not the prop: an editor flushes its last edit while the
  // page is already showing another issue.
  const qc = useQueryClient();
  const serverIssue = useCallback(() => qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId)), [qc, wsId, issueId]);

  const mergesRef = useRef(merges);
  mergesRef.current = merges;
  /** The revision `base` stands for, unless someone else changed it since. */
  const revisionOf = useCallback((base: string) => {
    const current = serverIssue();
    const own = confirmed.get(key);
    const untouched = sameText(current?.[field], base) || (own !== undefined && sameText(current?.[field], own));
    return { untouched, revision: untouched ? current?.description_revision : undefined };
  }, [field, key, serverIssue]);

  // The save landed after all, as one sent by a page that then closed does.
  const landed = !!stored && !pending && !!issue && sameText(stored.text, issue[field]);
  useEffect(() => {
    // A title shows up in `issue` before it is saved, and is still there for a
    // moment after the save failed. The cache has been rolled back by then.
    if (landed && sameText(stored.text, serverIssue()?.[field])) setUnsavedIssueText(key, null);
  }, [landed, stored, key, field, serverIssue]);
  const unsaved = landed ? undefined : stored;

  // Calls itself for what is left once a save settles, which keeps that on this
  // issue however many others the page has shown since.
  const start = useCallback(
    function start(edit: UnsavedIssueText, { asked = false }: { asked?: boolean } = {}) {
      const late = asked || !!getUnsavedIssueText(key) || !onlineManager.isOnline();
      if (late || pageClosing) setUnsavedIssueText(key, { ...edit, failed: asked || edit.failed });

      let revision: number | undefined;
      if ((late || pageClosing) && field === "description") {
        const known = revisionOf(edit.base);
        revision = edit.baseRevision ?? known.revision;
        if (revision === undefined && !known.untouched) {
          // Someone else changed it and nothing tells the server from where.
          if (asked) setUnsavedIssueText(key, { ...edit, conflict: true });
          return;
        }
      }

      const queue: SaveQueue = { sending: edit, next: null };
      queues.set(key, queue);
      const author = useAuthStore.getState().user?.id;
      const settle = () => {
        if (queues.get(key) === queue) queues.delete(key);
        // Never keep or send one person's edit in another person's session.
        return useAuthStore.getState().user?.id === author;
      };
      // On the promise, not per-call callbacks: those are dropped when the
      // caller unmounts, as closing the side peek does.
      mutateAsync(
        field === "title"
          ? { id: issueId, title: edit.text, title_base: edit.base, unconfirmed_text: edit.unconfirmed }
          : {
              id: issueId,
              description: edit.text,
              description_base: edit.base,
              description_base_revision: revision,
              // A copy that comes late must not be merged into newer text.
              expected_revision: pageClosing && mergesRef.current() ? serverIssue()?.revision : undefined,
              unconfirmed_text: edit.unconfirmed,
              attachment_ids: edit.attachmentIds?.length ? edit.attachmentIds : undefined,
            },
      ).then(
        (saved) => {
          if (!settle()) return;
          if (field === "description" && sameText(saved.description, edit.text)) confirmed.set(key, edit.text);
          if (!queue.next) {
            setUnsavedIssueText(key, null);
            return;
          }
          // The base is what we submitted, not what came back: if the server
          // appended late channel media, it can then recognize that the only
          // delta is media the editor never saw and preserve it again.
          start({
            ...queue.next,
            base: edit.text,
            baseRevision: sameText(saved.description, edit.text) ? saved.description_revision : undefined,
            unconfirmed: undefined,
          });
        },
        (error: unknown) => {
          if (!settle()) return;
          const online = onlineManager.isOnline();
          const kept: UnsavedIssueText = {
            ...(queue.next ?? edit),
            base: edit.base,
            baseRevision: edit.baseRevision,
            unconfirmed: error instanceof UnansweredError ? edit.text : edit.unconfirmed,
            failed: online,
            // An autosave never opens the comparison by itself (MUL-6971).
            conflict: edit.conflict || ((asked || field === "title") && CONFLICT_CODES.has(errorCode(error) ?? "")),
          };
          setUnsavedIssueText(key, kept);
          // The connection dropped while sending: wait for it, then send.
          if (!online && !kept.conflict) start(kept);
        },
      );
    },
    [issueId, field, key, mutateAsync, serverIssue, revisionOf],
  );

  const withBase = useCallback(
    (edit: { text: string; base: string; attachmentIds?: string[] }): UnsavedIssueText => {
      const queue = queues.get(key);
      const earlier = getUnsavedIssueText(key) ?? queue?.next ?? queue?.sending;
      if (earlier) {
        // The page only knows the files uploaded since it opened. Every stored
        // file is named after its id, whichever address a text uses for it.
        const files = earlier.attachmentIds?.filter((id) => edit.text.includes(id)) ?? [];
        return {
          ...earlier,
          ...edit,
          base: earlier.base,
          attachmentIds: [...new Set([...files, ...(edit.attachmentIds ?? [])])],
        };
      }
      return { ...edit, baseRevision: revisionOf(edit.base).revision };
    },
    [key, revisionOf],
  );

  const save = useCallback<IssueTextSave["save"]>(
    (edit) => {
      const next = withBase(edit);
      const queue = queues.get(key);
      const current = serverIssue();
      if (!queue && current && getUnsavedIssueText(key) && sameText(edit.text, current[field])) {
        // Undone by hand after a failure: there is nothing left to save.
        setUnsavedIssueText(key, null);
        return;
      }
      if (!queue && !next.conflict) {
        start(next);
        return;
      }
      if (queue) {
        queue.next = next;
        showQueued();
      }
      if (pageClosing || getUnsavedIssueText(key)) setUnsavedIssueText(key, queue ? waiting(queue) : next);
    },
    [field, key, start, withBase, serverIssue],
  );

  const keep = useCallback<IssueTextSave["keep"]>(
    (edit) => setUnsavedIssueText(key, withBase(edit)),
    [key, withBase],
  );

  const retry = useCallback(() => {
    const edit = getUnsavedIssueText(key);
    if (edit && !queues.has(key)) start(edit, { asked: true });
  }, [key, start]);

  const discard = useCallback(() => {
    const queue = queues.get(key);
    if (queue) queue.next = null;
    setUnsavedIssueText(key, null);
  }, [key]);

  const overwrite = useCallback(() => {
    const edit = getUnsavedIssueText(key);
    // What the reader compared with. Anything newer is refused by the server.
    const current = issueRef.current;
    if (!edit || !current || queues.has(key)) return;
    start(
      { ...edit, base: current[field] ?? "", baseRevision: current.description_revision },
      { asked: true },
    );
  }, [field, key, start]);

  const queue = pending ? queues.get(key) : undefined;
  const sending = (queue?.next ?? queue?.sending)?.text;
  const firstTry = pending && !unsaved?.failed;
  const status = !unsaved ? "saved" : paused ? "offline" : unsaved.conflict ? "conflict" : firstTry ? "saved" : "failed";
  return useMemo(
    () => ({ unsaved, status, saving: pending && !paused, sending, save, keep, retry, discard, overwrite }),
    [unsaved, status, pending, paused, sending, save, keep, retry, discard, overwrite],
  );
}
