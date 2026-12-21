"use client";

import { createContext, useCallback, useContext, useMemo } from "react";
import { useIssueOpeningStore, type IssueOpenMode } from "@multica/core/issues/stores/issue-opening-store";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import type { Issue } from "@multica/core/types";
import { useNavigation } from "../../navigation";

/**
 * Side peek: Shift+Click (or Space) on an issue — a board or swimlane card, a
 * list, table or gantt row — opens it in a floating panel over the view, so it
 * can be triaged without leaving the view. The surface owns one peek at a
 * time; see `IssuePeekHost`.
 *
 * State is split across three contexts so each consumer re-renders only for
 * what it reads: cards and rows read the peeked id (to paint their peeked
 * state), views publish their order through the stable actions, and only the
 * panel's navigation reads the derived position.
 */

/**
 * The element that stands for an issue in a view carries this attribute with
 * the issue id: the host finds it to keep the peeked issue in view, and reads
 * it to peek the issue under the pointer.
 */
export const PEEK_TARGET_ATTR = "data-peek-target";

/**
 * The peeked state of a row (list, gantt): a brand tint plus a leading bar.
 * The bar is a shadow, so it stays visible under the row's hover background.
 * The tint is opaque, for rows that sit over sticky or scrolling content.
 */
export const PEEKED_ROW_CLASS =
  "data-[peeked]:bg-[color-mix(in_oklab,var(--brand)_6%,var(--background))] data-[peeked]:shadow-[inset_2px_0_0_var(--brand)]";

/**
 * Ordered issue ids per visible column, left to right. Views without columns
 * (list, table, gantt) publish a single column in display order.
 */
export type IssuePeekColumns = readonly (readonly string[])[];

/** Where on screen a peek was asked for, in viewport pixels. */
export type IssuePeekOrigin = Pick<DOMRect, "left" | "top" | "width" | "height">;

export interface IssuePeekOpenOptions {
  /**
   * The element the peek grows out of (an issue mention's hover card, the
   * mention itself). Only an opening peek uses it; one already open swaps its
   * content in place.
   */
  origin?: IssuePeekOrigin;
}

export interface IssuePeekActions {
  /** Open the peek on `issueId`, replacing whatever is peeked. */
  open: (issueId: string, options?: IssuePeekOpenOptions) => void;
  /** Open on `issueId`, or close when it is already the peeked issue. */
  toggle: (issueId: string, options?: IssuePeekOpenOptions) => void;
  close: () => void;
  /**
   * The view's current order, used to step with J / K (within a column) and
   * H / L (across columns). `null` when the view has no order to offer.
   */
  publishColumns: (columns: IssuePeekColumns | null) => void;
}

export interface IssuePeekPosition {
  /** 1-based position inside the peeked issue's column. */
  index: number;
  total: number;
  prevId: string | null;
  nextId: string | null;
  /**
   * The nearest non-empty column on either side, at the same row (clamped to
   * that column's length) — the card a sideways step lands on.
   */
  leftId: string | null;
  rightId: string | null;
}

/**
 * Where `issueId` sits in the published columns, or `null` when it is in none
 * of them (a filtered-out issue, or a view that published no order).
 */
export function locateInColumns(
  columns: IssuePeekColumns | null,
  issueId: string | null,
): IssuePeekPosition | null {
  if (!columns || !issueId) return null;
  for (let c = 0; c < columns.length; c++) {
    const column = columns[c]!;
    const i = column.indexOf(issueId);
    if (i === -1) continue;
    const across = (step: 1 | -1) => {
      for (let n = c + step; n >= 0 && n < columns.length; n += step) {
        const neighbour = columns[n]!;
        if (neighbour.length > 0) return neighbour[Math.min(i, neighbour.length - 1)]!;
      }
      return null;
    };
    return {
      index: i + 1,
      total: column.length,
      prevId: i > 0 ? column[i - 1]! : null,
      nextId: i < column.length - 1 ? column[i + 1]! : null,
      leftId: across(-1),
      rightId: across(1),
    };
  }
  return null;
}

/** Whether `issueId` currently exists in any published column. */
export function hasIssueInColumns(
  columns: IssuePeekColumns | null,
  issueId: string | null,
): boolean {
  if (!columns || !issueId) return false;
  return columns.some((column) => column.includes(issueId));
}

/**
 * What a click on an issue card or row opens: a plain click opens the preferred
 * target (Settings → Preferences), Shift+Click the other one, so either is one
 * click away in both modes. `null` for clicks that keep their native link
 * meaning: Cmd/Ctrl (+Shift) open tabs, Alt and non-primary buttons are the
 * browser's.
 */
export function resolveIssueClick(
  event: Pick<MouseEvent, "button" | "shiftKey" | "metaKey" | "ctrlKey" | "altKey">,
  openMode: IssueOpenMode = "page",
): IssueOpenMode | null {
  if (event.button !== 0 || event.metaKey || event.ctrlKey || event.altKey) return null;
  if (!event.shiftKey) return openMode;
  return openMode === "peek" ? "page" : "peek";
}

export const IssuePeekActionsContext = createContext<IssuePeekActions | null>(null);
export const IssuePeekIdContext = createContext<string | null>(null);
export const IssuePeekPositionContext = createContext<IssuePeekPosition | null>(null);
export const IssuePeekColumnsContext = createContext<IssuePeekColumns | null>(null);
/**
 * When true inside a split-pane host (e.g. ProjectWorkbench), plain-clicking
 * an issue mention or row opens it in-place in the right pane while Cmd/Ctrl
 * still opens a new tab.
 */
export const IssuePeekPreferPlainClickContext = createContext<boolean>(false);

/** `null` outside a surface that hosts a peek (e.g. a board inside a dialog). */
export function useIssuePeekActions() {
  return useContext(IssuePeekActionsContext);
}

export function useIssuePeekPreferPlainClick() {
  return useContext(IssuePeekPreferPlainClickContext);
}

/** The peeked issue id, for views that mark rows without a per-row hook. */
export function useIssuePeekId() {
  return useContext(IssuePeekIdContext);
}

export function useIsIssuePeeked(issueId: string) {
  return useContext(IssuePeekIdContext) === issueId;
}

export function useIssuePeekPosition() {
  return useContext(IssuePeekPositionContext);
}

/** The current view's published order (see `publishColumns`). */
export function useIssuePeekColumns() {
  return useContext(IssuePeekColumnsContext);
}

type PeekIssue = Pick<Issue, "id" | "identifier">;

/**
 * Shared by card/row links and the table's non-link click targets. Returns
 * whether it handled the click; when it did not, the caller's own navigation
 * (a plain full-page open, or a tab) proceeds.
 */
export function useIssuePeekClick() {
  const peek = useIssuePeekActions();
  const preferPlainClick = useIssuePeekPreferPlainClick();
  const openMode = useIssueOpeningStore((s) => s.openMode);
  const { push } = useNavigation();
  const paths = useWorkspacePaths();
  return useCallback((issue: PeekIssue, event?: React.MouseEvent) => {
    if (!peek || event?.defaultPrevented) return false;
    const effectiveMode = preferPlainClick ? "peek" : openMode;
    const target = event ? resolveIssueClick(event, effectiveMode) : effectiveMode;
    if (target === "peek") {
      event?.preventDefault();
      // A plain click opens (or keeps open) the issue. Shift+Click is the
      // explicit preview gesture and toggles it closed again, like Space.
      if (event?.shiftKey) peek.toggle(issue.id);
      else peek.open(issue.id);
      return true;
    }
    if (target === "page" && event?.shiftKey) {
      // Shift+Click in preview mode opens the full page in place. Left alone,
      // a link would hand Shift to the browser — a new window on web.
      event.preventDefault();
      push(paths.issueDetail(issueRouteRef(issue)));
      return true;
    }
    return false;
  }, [peek, preferPlainClick, openMode, push, paths]);
}

/** Empty outside a peek host, so other issue links retain normal navigation. */
export function useIssuePeekLinkProps(issue: PeekIssue) {
  const peek = useIssuePeekActions();
  const handlePeekClick = useIssuePeekClick();
  const { id, identifier } = issue;
  return useMemo(
    () =>
      peek
        ? {
            // Keep the shift-click from extending the text selection.
            onMouseDown: (event: React.MouseEvent) => {
              if (event.shiftKey) event.preventDefault();
            },
            onClick: (event: React.MouseEvent) => {
              handlePeekClick({ id, identifier }, event);
            },
          }
        : {},
    [peek, handlePeekClick, id, identifier],
  );
}
