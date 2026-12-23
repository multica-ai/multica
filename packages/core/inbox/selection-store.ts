"use client";

import { create } from "zustand";
import type { IssueStatus } from "../types";
import type { HeldInboxRow } from "./open-row";

/**
 * The notification action that just emptied the Inbox, kept in memory so the
 * Inbox Zero surface can offer a persistent inline undo (and return to that
 * notification) after the transient toast has gone.
 */
export type LastInboxCleared =
  | {
      kind: "archived";
      itemId: string;
      key: string;
      label: string;
      href: string;
      /** False for closed agent questions whose archived reminder cannot be undone. */
      undoable?: boolean;
      clearedAt: number;
    }
  | {
      kind: "done_archived";
      actionId?: number;
      doneRevision?: number;
      itemId: string;
      issueId: string;
      prevStatus: IssueStatus;
      key: string;
      label: string;
      href: string;
      clearedAt: number;
    }
  | {
      kind: "snoozed";
      itemId: string;
      key: string;
      label: string;
      href: string;
      until: string;
      wasRead: boolean;
      clearedAt: number;
    }
  | {
      kind: "unsubscribed";
      itemId: string;
      issueId: string;
      key: string;
      label: string;
      href: string;
      undoable: boolean;
      clearedAt: number;
    }
  | {
      kind: "batch_archived";
      count: number;
      itemIds: string[];
      key: string | null;
      href?: string;
      clearedAt: number;
    };

export type InboxTransitionDirection = "next" | "prev";

/**
 * The Inbox's tabs, in the Work panel's Inbox section and on the Inbox page:
 * the live Inbox, the issues an agent will pick back up on its own (Multica
 * 1.0 only), the issues snoozed out of it, and the archive.
 */
export type InboxTab = "inbox" | "waiting" | "snoozed" | "archived";

/** The open row, and the section of the Multica 1.0 Inbox it was opened in. */
export interface OpenInboxRowSection {
  key: string;
  section: "needs_me" | "updates";
}

/**
 * Directional hint recorded right before the Inbox advances to the next item
 * (`"next"`) or undoes back to a cleared one (`"prev"`), so the arriving
 * detail can play a subtle 12px glide aligned with list order.
 */
export interface InboxTransition {
  targetKey: string;
  direction: InboxTransitionDirection;
  at: number;
}

const INBOX_TRANSITION_TTL_MS = 3_000;

interface InboxSelectionState {
  lastResolvedKeyByWorkspace: Record<string, string>;
  rememberResolvedKey: (wsId: string, key: string) => void;
  /**
   * The tab the Work panel's Inbox section last showed, per workspace.
   */
  sectionTabByWorkspace: Record<string, InboxTab>;
  /**
   * The `/inbox` route key (`${view}:${issue}`) the section tab last followed,
   * so switching sidebar tabs while an item stays open is preserved across
   * remounts and hover peeks while any new `/inbox` navigation syncs again.
   */
  sectionTabSyncedUrlByWorkspace: Record<string, string>;
  setSectionTab: (wsId: string, tab: InboxTab, syncedUrl?: string) => void;
  clearSectionTabSync: (wsId: string) => void;
  /**
   * Pending directional transition into the next (or undone) Inbox item.
   * Consumed once when that destination mounts; stale entries expire.
   */
  transitionByWorkspace: Record<string, InboxTransition>;
  recordTransition: (wsId: string, targetKey: string, direction: InboxTransitionDirection) => void;
  consumeTransition: (wsId: string, key: string) => InboxTransitionDirection | null;
  /**
   * The issue a notification row was last clicked for, with a counter that
   * moves on every click. The Inbox page replays its landing (the comment or
   * app request the notification is about) when the counter moves, which a
   * click on the row already open needs: the detail neither remounts nor sees
   * a new link.
   *
   * Until the page reports it `landed`, the click outranks the page's record
   * that it already landed on that comment. The record belongs to the Inbox
   * page's route, which a click on another page cannot reach before it
   * navigates.
   */
  landing: { issueId: string; token: number; landed: boolean } | null;
  requestLanding: (issueId: string) => void;
  /** The Inbox page landed the click with this token. */
  completeLanding: (token: number) => void;
  /**
   * The open notification's row as each list last showed it, by
   * `${wsId}:${list}`, so the list can keep it in place (`keepOpenInboxRow`).
   */
  heldRows: Record<string, HeldInboxRow>;
  holdRow: (wsId: string, list: string, row: HeldInboxRow) => void;
  /**
   * The open notification an Inbox action left, by workspace. It leaves its
   * lists for good, even while it stays open because nothing was left to
   * move on to.
   */
  leftRowKeyByWorkspace: Record<string, string>;
  leaveRow: (wsId: string, key: string) => void;
  /** Undoes `leaveRow` for an action that was undone or failed, so the row can be kept again. */
  returnRow: (wsId: string, key: string) => void;
  /** Forgets every row held or left for these notifications, whose issues are gone. */
  forgetRows: (wsId: string, keys: readonly string[]) => void;
  /** Forgets the rows held or left for notifications that are no longer open. */
  releaseRows: (wsId: string, openKeys: readonly string[]) => void;
  /** Forgets the row one list holds, for a list that is going away. */
  dropRow: (wsId: string, list: string) => void;
  /**
   * The open Archived row whose restore the server has not answered yet. It
   * lasts only while that row is what the Archived tab shows: the shell ends it
   * on any move away, to another workspace or the issue's own page included, so
   * a late answer never navigates a user who has gone elsewhere.
   */
  restoringRow: { wsId: string; key: string } | null;
  beginRestoringRow: (wsId: string, key: string) => void;
  endRestoringRow: (wsId: string, key: string) => void;
  /** Ends the pending restore unless its row is the open Archived one. */
  releaseRestoringRow: (wsId: string, openArchivedKey: string | null) => void;
  /**
   * The non-notification issue currently open from the Multica 1.0 Inbox
   * `Working` shelf, per workspace. Keeps the detail pane open after its agent
   * task finishes and leaves the live `Working` list, until the user moves
   * away or the issue is deleted (`forgetRows`).
   */
  keptWorkingIssueKeyByWorkspace: Record<string, string>;
  holdWorkingIssue: (wsId: string, issueId: string) => void;
  clearWorkingIssue: (wsId: string, matchKey?: string) => void;
  /**
   * The Multica 1.0 Inbox section the open row was opened in, per workspace.
   * Opening a result reads it, and answering a request can archive it; the row
   * stays where it is while the user is still on it.
   */
  openRowSectionByWorkspace: Record<string, OpenInboxRowSection>;
  setOpenRowSection: (wsId: string, row: OpenInboxRowSection | null) => void;
  /** The action that just emptied the Inbox, per workspace, for the Inbox Zero screen. */
  lastClearedByWorkspace: Record<string, LastInboxCleared>;
  recordLastCleared: (wsId: string, entry: LastInboxCleared) => void;
  clearLastCleared: (wsId: string, matchKey?: string) => void;
  /**
   * The notification the viewer explicitly marked unread while it stayed open.
   * Kept in the store rather than a page ref so marking unread from the Work
   * panel sidebar, the Inbox bar, a shortcut, or the command bar all suppress
   * InboxPage's auto-read effect until the selection moves away.
   */
  manualUnreadIdByWorkspace: Record<string, string>;
  markManualUnread: (wsId: string, itemId: string) => void;
  clearManualUnread: (wsId: string, itemId?: string) => void;
}

const heldRowId = (wsId: string, list: string) => `${wsId}:${list}`;

// Keep only the last resolved pointer per workspace, for this client run.
// Notification data and its cache lifetime remain owned by TanStack Query.
export const useInboxSelectionStore = create<InboxSelectionState>()((set, get) => ({
  lastResolvedKeyByWorkspace: {},
  rememberResolvedKey: (wsId, key) =>
    set((state) => state.lastResolvedKeyByWorkspace[wsId] === key ? state : {
      lastResolvedKeyByWorkspace: { ...state.lastResolvedKeyByWorkspace, [wsId]: key },
    }),
  sectionTabByWorkspace: {},
  sectionTabSyncedUrlByWorkspace: {},
  setSectionTab: (wsId, tab, syncedUrl) =>
    set((state) => {
      const tabSame = (state.sectionTabByWorkspace[wsId] ?? "inbox") === tab;
      const syncSame = syncedUrl === undefined || state.sectionTabSyncedUrlByWorkspace[wsId] === syncedUrl;
      if (tabSame && syncSame) return state;
      return {
        sectionTabByWorkspace: tabSame
          ? state.sectionTabByWorkspace
          : { ...state.sectionTabByWorkspace, [wsId]: tab },
        sectionTabSyncedUrlByWorkspace: syncSame
          ? state.sectionTabSyncedUrlByWorkspace
          : { ...state.sectionTabSyncedUrlByWorkspace, [wsId]: syncedUrl! },
      };
    }),
  clearSectionTabSync: (wsId) =>
    set((state) => {
      if (!(wsId in state.sectionTabSyncedUrlByWorkspace)) return state;
      const { [wsId]: _cleared, ...sectionTabSyncedUrlByWorkspace } = state.sectionTabSyncedUrlByWorkspace;
      return { sectionTabSyncedUrlByWorkspace };
    }),
  transitionByWorkspace: {},
  recordTransition: (wsId, targetKey, direction) =>
    set((state) => ({
      transitionByWorkspace: {
        ...state.transitionByWorkspace,
        [wsId]: { targetKey, direction, at: Date.now() },
      },
    })),
  consumeTransition: (wsId, key) => {
    const entry = get().transitionByWorkspace[wsId];
    if (!entry || entry.targetKey !== key) return null;
    const fresh = Date.now() - entry.at <= INBOX_TRANSITION_TTL_MS;
    set((state) => {
      if (state.transitionByWorkspace[wsId] !== entry) return state;
      const { [wsId]: _consumed, ...transitionByWorkspace } = state.transitionByWorkspace;
      return { transitionByWorkspace };
    });
    return fresh ? entry.direction : null;
  },
  landing: null,
  requestLanding: (issueId) =>
    set((state) => ({ landing: { issueId, token: (state.landing?.token ?? 0) + 1, landed: false } })),
  completeLanding: (token) =>
    set((state) => state.landing?.token === token && !state.landing.landed
      ? { landing: { ...state.landing, landed: true } }
      : state),
  heldRows: {},
  holdRow: (wsId, list, row) =>
    set((state) => {
      if (state.leftRowKeyByWorkspace[wsId] === row.key) return state;
      const id = heldRowId(wsId, list);
      const current = state.heldRows[id];
      if (
        current?.key === row.key &&
        current.item === row.item &&
        current.index === row.index &&
        current.filters === row.filters
      ) {
        return state;
      }
      return { heldRows: { ...state.heldRows, [id]: row } };
    }),
  leftRowKeyByWorkspace: {},
  leaveRow: (wsId, key) =>
    set((state) => {
      const keptWorkingGoes = state.keptWorkingIssueKeyByWorkspace[wsId] === key;
      const { [wsId]: _keptWorking, ...otherKeptWorking } = state.keptWorkingIssueKeyByWorkspace;
      return {
        leftRowKeyByWorkspace: { ...state.leftRowKeyByWorkspace, [wsId]: key },
        heldRows: Object.fromEntries(
          Object.entries(state.heldRows).filter(([id, row]) => !(id.startsWith(`${wsId}:`) && row.key === key)),
        ),
        ...(keptWorkingGoes ? { keptWorkingIssueKeyByWorkspace: otherKeptWorking } : {}),
      };
    }),
  returnRow: (wsId, key) =>
    set((state) => {
      if (state.leftRowKeyByWorkspace[wsId] !== key) return state;
      const { [wsId]: _returned, ...leftRowKeyByWorkspace } = state.leftRowKeyByWorkspace;
      return { leftRowKeyByWorkspace };
    }),
  forgetRows: (wsId, keys) =>
    set((state) => {
      const held = Object.entries(state.heldRows).filter(
        ([id, row]) => !(id.startsWith(`${wsId}:`) && keys.includes(row.key)),
      );
      const left = state.leftRowKeyByWorkspace[wsId];
      const leftGoes = left !== undefined && keys.includes(left);
      const cleared = state.lastClearedByWorkspace[wsId];
      const clearedGoes = !!cleared?.key && keys.includes(cleared.key);
      const keptWorking = state.keptWorkingIssueKeyByWorkspace[wsId];
      const keptWorkingGoes = keptWorking !== undefined && keys.includes(keptWorking);
      if (!leftGoes && !clearedGoes && !keptWorkingGoes && held.length === Object.keys(state.heldRows).length) return state;
      const { [wsId]: _forgotten, ...otherLeft } = state.leftRowKeyByWorkspace;
      const { [wsId]: _cleared, ...otherCleared } = state.lastClearedByWorkspace;
      const { [wsId]: _keptWorking, ...otherKeptWorking } = state.keptWorkingIssueKeyByWorkspace;
      return {
        heldRows: Object.fromEntries(held),
        leftRowKeyByWorkspace: leftGoes ? otherLeft : state.leftRowKeyByWorkspace,
        lastClearedByWorkspace: clearedGoes ? otherCleared : state.lastClearedByWorkspace,
        keptWorkingIssueKeyByWorkspace: keptWorkingGoes ? otherKeptWorking : state.keptWorkingIssueKeyByWorkspace,
      };
    }),
  releaseRows: (wsId, openKeys) =>
    set((state) => {
      const left = state.leftRowKeyByWorkspace[wsId];
      const leftStays = left === undefined || openKeys.includes(left);
      const keptWorking = state.keptWorkingIssueKeyByWorkspace[wsId];
      const keptWorkingStays = keptWorking === undefined || openKeys.includes(keptWorking);
      const held = Object.entries(state.heldRows).filter(
        ([id, row]) => !id.startsWith(`${wsId}:`) || openKeys.includes(row.key),
      );
      if (leftStays && keptWorkingStays && held.length === Object.keys(state.heldRows).length) return state;
      const { [wsId]: _released, ...otherLeft } = state.leftRowKeyByWorkspace;
      const { [wsId]: _keptWorking, ...otherKeptWorking } = state.keptWorkingIssueKeyByWorkspace;
      return {
        heldRows: Object.fromEntries(held),
        leftRowKeyByWorkspace: leftStays ? state.leftRowKeyByWorkspace : otherLeft,
        keptWorkingIssueKeyByWorkspace: keptWorkingStays ? state.keptWorkingIssueKeyByWorkspace : otherKeptWorking,
      };
    }),
  dropRow: (wsId, list) =>
    set((state) => {
      const id = heldRowId(wsId, list);
      if (!(id in state.heldRows)) return state;
      const { [id]: _dropped, ...heldRows } = state.heldRows;
      return { heldRows };
    }),
  restoringRow: null,
  beginRestoringRow: (wsId, key) => set({ restoringRow: { wsId, key } }),
  endRestoringRow: (wsId, key) =>
    set((state) =>
      state.restoringRow?.wsId === wsId && state.restoringRow.key === key ? { restoringRow: null } : state),
  releaseRestoringRow: (wsId, openArchivedKey) =>
    set((state) =>
      !state.restoringRow || (state.restoringRow.wsId === wsId && state.restoringRow.key === openArchivedKey)
        ? state
        : { restoringRow: null }),
  keptWorkingIssueKeyByWorkspace: {},
  holdWorkingIssue: (wsId, issueId) =>
    set((state) =>
      state.keptWorkingIssueKeyByWorkspace[wsId] === issueId
        ? state
        : {
            keptWorkingIssueKeyByWorkspace: {
              ...state.keptWorkingIssueKeyByWorkspace,
              [wsId]: issueId,
            },
          },
    ),
  clearWorkingIssue: (wsId, matchKey) =>
    set((state) => {
      const current = state.keptWorkingIssueKeyByWorkspace[wsId];
      if (!current) return state;
      if (matchKey !== undefined && current !== matchKey) return state;
      const { [wsId]: _cleared, ...keptWorkingIssueKeyByWorkspace } = state.keptWorkingIssueKeyByWorkspace;
      return { keptWorkingIssueKeyByWorkspace };
    }),
  openRowSectionByWorkspace: {},
  setOpenRowSection: (wsId, row) =>
    set((state) => {
      const current = state.openRowSectionByWorkspace[wsId];
      if (row ? current?.key === row.key && current.section === row.section : !current) return state;
      const { [wsId]: _closed, ...others } = state.openRowSectionByWorkspace;
      return { openRowSectionByWorkspace: row ? { ...others, [wsId]: row } : others };
    }),
  lastClearedByWorkspace: {},
  recordLastCleared: (wsId, entry) =>
    set((state) => ({
      lastClearedByWorkspace: { ...state.lastClearedByWorkspace, [wsId]: entry },
    })),
  clearLastCleared: (wsId, matchKey) =>
    set((state) => {
      const current = state.lastClearedByWorkspace[wsId];
      if (!current) return state;
      if (matchKey !== undefined && current.key !== matchKey) return state;
      const { [wsId]: _cleared, ...lastClearedByWorkspace } = state.lastClearedByWorkspace;
      return { lastClearedByWorkspace };
    }),
  manualUnreadIdByWorkspace: {},
  markManualUnread: (wsId, itemId) =>
    set((state) =>
      state.manualUnreadIdByWorkspace[wsId] === itemId
        ? state
        : { manualUnreadIdByWorkspace: { ...state.manualUnreadIdByWorkspace, [wsId]: itemId } },
    ),
  clearManualUnread: (wsId, itemId) =>
    set((state) => {
      const current = state.manualUnreadIdByWorkspace[wsId];
      if (!current) return state;
      if (itemId !== undefined && current !== itemId) return state;
      const { [wsId]: _cleared, ...manualUnreadIdByWorkspace } = state.manualUnreadIdByWorkspace;
      return { manualUnreadIdByWorkspace };
    }),
}));
