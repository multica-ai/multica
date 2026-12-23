import { useCallback, useEffect, useMemo, useReducer, useRef } from "react";
import { onlineManager, useMutationState, useQueryClient } from "@tanstack/react-query";
import { errorCode } from "../api";
import { useAuthStore } from "../auth";
import { registerDraftCleanup } from "../drafts/cleanup-registry";
import { useWorkspaceId } from "../hooks";
import type { Issue } from "../types";
import { issueWriteMutationKey, useUpdateIssue, type UpdateIssueMutationInput } from "./mutations";
import { issueKeys } from "./queries";
import {
  getUnsavedIssueText,
  setUnsavedIssueText,
  useUnsavedIssueText,
  type IssueTextField,
  type UnsavedIssueText,
} from "./stores/unsaved-issue-text-store";

/** The save on its way, and the latest edit made meanwhile. */
interface SaveQueue {
  issueId: string;
  field: IssueTextField;
  sending: UnsavedIssueText;
  next: UnsavedIssueText | null;
}

// Outside React, so an edit queued behind a running save is still sent, or
// kept, after its issue leaves the screen.
const queues = new Map<string, SaveQueue>();
const queueKey = (issueId: string, field: IssueTextField) => `${field}:${issueId}`;

// Signing out clears the write a queue waits for, which then never settles.
registerDraftCleanup({
  storageKey: "multica_issue_text_queue",
  workspaceScoped: false,
  resetInMemory: () => queues.clear(),
});

// A closing page may not live to see its saves settle, so it keeps them all.
let pageClosing = false;
if (typeof window !== "undefined") {
  window.addEventListener(
    "pagehide",
    () => {
      pageClosing = true;
      for (const queue of queues.values()) {
        setUnsavedIssueText(queue.issueId, queue.field, queue.next ?? queue.sending);
      }
    },
    { capture: true },
  );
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
 * (MUL-6971). One that may arrive late (offline, or after a failure) names the
 * description revision it started from, so the server merges it with what
 * others wrote meanwhile, or refuses it, and never overwrites them.
 */
export function useIssueTextSave(issueId: string, field: IssueTextField, issue: Issue | null | undefined): IssueTextSave {
  const wsId = useWorkspaceId();
  const { mutateAsync } = useUpdateIssue();
  const stored = useUnsavedIssueText(issueId, field);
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
  const key = queueKey(issueId, field);
  const [, showQueued] = useReducer((n: number) => n + 1, 0);
  // From the cache, not the prop: an editor flushes its last edit while the
  // page is already showing another issue.
  const qc = useQueryClient();
  const serverIssue = useCallback(() => qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId)), [qc, wsId, issueId]);

  // The save landed after all, as one sent by a page that then closed does.
  const landed = !!stored && !pending && !!issue && sameText(stored.text, issue[field]);
  useEffect(() => {
    // A title shows up in `issue` before it is saved, and is still there for a
    // moment after the save failed. The cache has been rolled back by then.
    if (landed && sameText(stored.text, serverIssue()?.[field])) setUnsavedIssueText(issueId, field, null);
  }, [landed, stored, issueId, field, serverIssue]);
  const unsaved = landed ? undefined : stored;

  // Calls itself for what is left once a save settles, which keeps that on this
  // issue however many others the page has shown since.
  const start = useCallback(
    function start(edit: UnsavedIssueText, { asked = false }: { asked?: boolean } = {}) {
      const late = asked || !!getUnsavedIssueText(issueId, field) || !onlineManager.isOnline();
      if (late || pageClosing) setUnsavedIssueText(issueId, field, { ...edit, failed: asked || edit.failed });

      let revision: number | undefined;
      if (late && field === "description") {
        const current = serverIssue();
        const untouched = sameText(current?.description, edit.base);
        revision = edit.baseRevision ?? (untouched ? current?.description_revision : undefined);
        if (revision === undefined && !untouched) {
          // Someone else changed it and nothing tells the server from where.
          if (asked) setUnsavedIssueText(issueId, field, { ...edit, conflict: true });
          return;
        }
      }

      const queue: SaveQueue = { issueId, field, sending: edit, next: null };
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
          ? { id: issueId, title: edit.text, title_base: edit.base }
          : {
              id: issueId,
              description: edit.text,
              description_base: edit.base,
              description_base_revision: revision,
              attachment_ids: edit.attachmentIds?.length ? edit.attachmentIds : undefined,
            },
      ).then(
        (saved) => {
          if (!settle()) return;
          if (!queue.next) {
            setUnsavedIssueText(issueId, field, null);
            return;
          }
          // The base is what we submitted, not what came back: if the server
          // appended late channel media, it can then recognize that the only
          // delta is media the editor never saw and preserve it again.
          start({
            ...queue.next,
            base: edit.text,
            baseRevision: sameText(saved.description, edit.text) ? saved.description_revision : undefined,
          });
        },
        (error: unknown) => {
          if (!settle()) return;
          const online = onlineManager.isOnline();
          const kept: UnsavedIssueText = {
            ...(queue.next ?? edit),
            base: edit.base,
            baseRevision: edit.baseRevision,
            failed: online,
            // An autosave never opens the comparison by itself (MUL-6971).
            conflict: edit.conflict || ((asked || field === "title") && CONFLICT_CODES.has(errorCode(error) ?? "")),
          };
          setUnsavedIssueText(issueId, field, kept);
          // The connection dropped while sending: wait for it, then send.
          if (!online && !kept.conflict) start(kept);
        },
      );
    },
    [issueId, field, key, mutateAsync, serverIssue],
  );

  const withBase = useCallback(
    (edit: { text: string; base: string; attachmentIds?: string[] }): UnsavedIssueText => {
      const queue = queues.get(key);
      const earlier = getUnsavedIssueText(issueId, field) ?? queue?.next ?? queue?.sending;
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
      const current = serverIssue();
      return {
        ...edit,
        baseRevision: sameText(current?.[field], edit.base) ? current?.description_revision : undefined,
      };
    },
    [issueId, field, key, serverIssue],
  );

  const save = useCallback<IssueTextSave["save"]>(
    (edit) => {
      const next = withBase(edit);
      const queue = queues.get(key);
      const current = serverIssue();
      if (!queue && current && getUnsavedIssueText(issueId, field) && sameText(edit.text, current[field])) {
        // Undone by hand after a failure: there is nothing left to save.
        setUnsavedIssueText(issueId, field, null);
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
      if (pageClosing || getUnsavedIssueText(issueId, field)) setUnsavedIssueText(issueId, field, next);
    },
    [issueId, field, key, start, withBase, serverIssue],
  );

  const keep = useCallback<IssueTextSave["keep"]>(
    (edit) => setUnsavedIssueText(issueId, field, withBase(edit)),
    [issueId, field, withBase],
  );

  const retry = useCallback(() => {
    const edit = getUnsavedIssueText(issueId, field);
    if (edit && !queues.has(key)) start(edit, { asked: true });
  }, [issueId, field, key, start]);

  const discard = useCallback(() => {
    const queue = queues.get(key);
    if (queue) queue.next = null;
    setUnsavedIssueText(issueId, field, null);
  }, [issueId, field, key]);

  const overwrite = useCallback(() => {
    const edit = getUnsavedIssueText(issueId, field);
    // What the reader compared with. Anything newer is refused by the server.
    const current = issueRef.current;
    if (!edit || !current || queues.has(key)) return;
    start(
      { ...edit, base: current[field] ?? "", baseRevision: current.description_revision },
      { asked: true },
    );
  }, [issueId, field, key, start]);

  const queue = pending ? queues.get(key) : undefined;
  const sending = (queue?.next ?? queue?.sending)?.text;
  const firstTry = pending && !unsaved?.failed;
  const status = !unsaved ? "saved" : paused ? "offline" : unsaved.conflict ? "conflict" : firstTry ? "saved" : "failed";
  return useMemo(
    () => ({ unsaved, status, saving: pending && !paused, sending, save, keep, retry, discard, overwrite }),
    [unsaved, status, pending, paused, sending, save, keep, retry, discard, overwrite],
  );
}
