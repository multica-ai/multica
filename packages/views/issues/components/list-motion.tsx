"use client";

import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from "react";
import { usePresence } from "motion/react";
import type { IssueStatus } from "@multica/core/types";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { IssueStatusPagination } from "../surface/use-issue-status-branches";
import { statusGroupId } from "../utils/drag-utils";

/**
 * Per-group row threshold below which a status section renders plain rows
 * instead of mounting a Virtuoso instance. Matches BoardColumn's hybrid
 * boundary (`BOARD_VIRTUALIZE_THRESHOLD`) and stays comfortably under a single
 * 50-row `/table/rows` page so paginated sections always stay virtualized.
 */
export const LIST_VIRTUALIZE_THRESHOLD = 40;

/**
 * Global budget on plain-DOM rows across all expanded status sections in one
 * ListView. Allocated smallest-groups-first so active workflow groups (e.g.
 * In Progress, In Review, Awaiting Decision) keep full enter/exit height
 * motion even on workspaces with hundreds of Backlog/Done issues.
 */
export const LIST_PLAIN_ROW_BUDGET = 120;

/**
 * Maximum number of distinct issues that may change in a single live snapshot
 * and still trigger row/group motion. Bulk refreshes and batch edits above
 * this limit land instantly so the screen never turns into flying rows.
 */
export const LIST_MOTION_BURST_LIMIT = 5;

export const LIST_GROUP_MOTION_DURATION = UI_MOTION_DURATION.standard;
export const LIST_ARRIVAL_HIGHLIGHT_DURATION_MS = 900;
const ARRIVAL_FRESHNESS_WINDOW_MS = 450;

export interface ListRowArrivalMark {
  token: number;
  at: number;
}

const EMPTY_STRING_SET: ReadonlySet<string> = new Set();
const EMPTY_STATUS_SET: ReadonlySet<IssueStatus> = new Set();
const EMPTY_ARRIVAL_MAP: ReadonlyMap<string, ListRowArrivalMark> = new Map();

export function listRowMotionKey(status: IssueStatus, issueId: string): string {
  return `${status}:${issueId}`;
}

/**
 * Picks which expanded status groups render plain animated DOM rows rather than
 * Virtuoso. Any paginated group (`hasMore`) or group exceeding
 * `LIST_VIRTUALIZE_THRESHOLD` stays virtualized; remaining groups consume
 * `LIST_PLAIN_ROW_BUDGET` smallest-first.
 */
export function selectPlainAnimatedStatuses(
  renderedStatuses: readonly IssueStatus[],
  expandedStatuses: readonly IssueStatus[],
  columns: Record<string, string[]>,
  statusPagination: IssueStatusPagination,
): ReadonlySet<IssueStatus> {
  const expandedSet = new Set(expandedStatuses);
  const candidates: Array<{ status: IssueStatus; count: number }> = [];

  for (const status of renderedStatuses) {
    if (!expandedSet.has(status)) continue;
    const page = statusPagination[status];
    if (page?.hasMore) continue;
    const count = columns[statusGroupId(status)]?.length ?? 0;
    if (count > LIST_VIRTUALIZE_THRESHOLD) continue;
    candidates.push({ status, count });
  }

  candidates.sort((a, b) => a.count - b.count);
  const selected = new Set<IssueStatus>();
  let used = 0;
  for (const candidate of candidates) {
    if (used + candidate.count > LIST_PLAIN_ROW_BUDGET) continue;
    selected.add(candidate.status);
    used += candidate.count;
  }
  return selected;
}

interface LiveMotionSnapshot {
  querySignature: string;
  hydrated: boolean;
  dragSuppressed: boolean;
  renderedStatuses: Set<IssueStatus>;
  expandedStatuses: Set<IssueStatus>;
  /** Statuses just manually expanded whose rows have not finished hydrating yet. */
  hydratingExpanded: Set<IssueStatus>;
  hasMoreByStatus: Map<IssueStatus, boolean>;
  rowKeysByStatus: Map<IssueStatus, Set<string>>;
  arrivalMarks: Map<string, ListRowArrivalMark>;
  tokenSeq: number;
}

export interface ListLiveMotionState {
  allowExit: boolean;
  enterGroupKeys: ReadonlySet<IssueStatus>;
  enterRowKeys: ReadonlySet<string>;
  /** Expanded non-compact groups transitioning live from non-empty to empty. */
  enterEmptyStatuses: ReadonlySet<IssueStatus>;
  arrivalMarks: ReadonlyMap<string, ListRowArrivalMark>;
  /** Statuses whose rows must exit instantly (e.g. manual collapse or query reset). */
  suppressedRowExitStatuses: ReadonlySet<IssueStatus>;
}

/**
 * Computes incremental live-diff motion directives for the shared grouped
 * Issues list while strictly suppressing motion on initial mount, route/tab
 * mount, filter/search/sort changes, manual group expand/collapse, drag-and-drop,
 * bulk bursts (> 5 distinct issues), and reduced-motion mode.
 */
export function useListLiveMotion({
  querySignature,
  isRefreshing,
  renderedStatuses,
  expandedStatuses,
  columns,
  statusPagination,
  dragSuppress,
  reducedMotion,
}: {
  querySignature: string;
  isRefreshing: boolean;
  renderedStatuses: readonly IssueStatus[];
  expandedStatuses: readonly IssueStatus[];
  columns: Record<string, string[]>;
  statusPagination: IssueStatusPagination;
  dragSuppress: boolean;
  reducedMotion: boolean;
}): ListLiveMotionState {
  const committedRef = useRef<LiveMotionSnapshot | null>(null);

  const computed = useMemo(() => {
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    const currentRenderedSet = new Set<IssueStatus>(renderedStatuses);
    const currentExpandedSet = new Set<IssueStatus>(expandedStatuses);
    const currentHasMoreByStatus = new Map<IssueStatus, boolean>();
    const currentRowKeysByStatus = new Map<IssueStatus, Set<string>>();

    for (const status of expandedStatuses) {
      currentHasMoreByStatus.set(status, Boolean(statusPagination[status]?.hasMore));
      const ids = columns[statusGroupId(status)] ?? [];
      const set = new Set<string>();
      for (const id of ids) set.add(listRowMotionKey(status, id));
      currentRowKeysByStatus.set(status, set);
    }

    const prev = committedRef.current;

    // Initial mount or query identity change (filter/search/sort/scope):
    // establish a silent baseline. If the new query is still refreshing on
    // placeholder rows, stay unhydrated until its settled response lands.
    if (!prev || prev.querySignature !== querySignature) {
      const nextSnapshot: LiveMotionSnapshot = {
        querySignature,
        hydrated: !isRefreshing,
        dragSuppressed: dragSuppress,
        renderedStatuses: currentRenderedSet,
        expandedStatuses: currentExpandedSet,
        hydratingExpanded: new Set(),
        hasMoreByStatus: currentHasMoreByStatus,
        rowKeysByStatus: currentRowKeysByStatus,
        arrivalMarks: new Map(),
        tokenSeq: prev?.tokenSeq ?? 0,
      };
      return {
        state: {
          allowExit: false,
          enterGroupKeys: EMPTY_STATUS_SET,
          enterRowKeys: EMPTY_STRING_SET,
          enterEmptyStatuses: EMPTY_STATUS_SET,
          arrivalMarks: EMPTY_ARRIVAL_MAP,
          suppressedRowExitStatuses: currentRenderedSet,
        },
        nextSnapshot,
      };
    }

    // Still waiting for a query-change refetch to settle, or settling on the
    // first non-refreshing render right after a query change: stay silent.
    if (!prev.hydrated) {
      const nextSnapshot: LiveMotionSnapshot = {
        querySignature,
        hydrated: !isRefreshing,
        dragSuppressed: dragSuppress,
        renderedStatuses: currentRenderedSet,
        expandedStatuses: currentExpandedSet,
        hydratingExpanded: new Set(),
        hasMoreByStatus: currentHasMoreByStatus,
        rowKeysByStatus: currentRowKeysByStatus,
        arrivalMarks: new Map(),
        tokenSeq: prev.tokenSeq,
      };
      return {
        state: {
          allowExit: false,
          enterGroupKeys: EMPTY_STATUS_SET,
          enterRowKeys: EMPTY_STRING_SET,
          enterEmptyStatuses: EMPTY_STATUS_SET,
          arrivalMarks: EMPTY_ARRIVAL_MAP,
          suppressedRowExitStatuses: currentRenderedSet,
        },
        nextSnapshot,
      };
    }

    // Reduced motion, active drag/drop settle, or the handoff commit right as
    // drag/settle finishes (when display columns switch back from the local
    // drag mirror to derived cache columns): advance baseline silently.
    if (reducedMotion || dragSuppress || prev.dragSuppressed) {
      const nextSnapshot: LiveMotionSnapshot = {
        querySignature,
        hydrated: true,
        dragSuppressed: dragSuppress,
        renderedStatuses: currentRenderedSet,
        expandedStatuses: currentExpandedSet,
        hydratingExpanded: new Set(),
        hasMoreByStatus: currentHasMoreByStatus,
        rowKeysByStatus: currentRowKeysByStatus,
        arrivalMarks: new Map(),
        tokenSeq: prev.tokenSeq,
      };
      return {
        state: {
          allowExit: false,
          enterGroupKeys: EMPTY_STATUS_SET,
          enterRowKeys: EMPTY_STRING_SET,
          enterEmptyStatuses: EMPTY_STATUS_SET,
          arrivalMarks: EMPTY_ARRIVAL_MAP,
          suppressedRowExitStatuses: currentRenderedSet,
        },
        nextSnapshot,
      };
    }

    // Track manual group expand/collapse so unfolding a collapsed group never
    // animates its existing rows as live new arrivals.
    const nextHydratingExpanded = new Set<IssueStatus>();
    const skippedArrivalStatuses = new Set<IssueStatus>();
    const suppressedRowExitStatuses = new Set<IssueStatus>();

    for (const status of currentExpandedSet) {
      // Only a previously rendered collapsed group flipping to expanded is a
      // manual expand; a brand-new 0→1 compact group is a live arrival.
      const justExpanded =
        prev.renderedStatuses.has(status) && !prev.expandedStatuses.has(status);
      const wasHydrating = prev.hydratingExpanded.has(status);
      if (justExpanded || wasHydrating) {
        skippedArrivalStatuses.add(status);
        const page = statusPagination[status];
        const loadedCount = currentRowKeysByStatus.get(status)?.size ?? 0;
        const stillWaitingForRows =
          (page?.isLoading || page?.isFetching) && loadedCount === 0;
        if (stillWaitingForRows) {
          nextHydratingExpanded.add(status);
        }
      }
    }

    for (const status of prev.expandedStatuses) {
      if (!currentExpandedSet.has(status)) {
        suppressedRowExitStatuses.add(status);
      }
    }

    const addedRowKeys = new Set<string>();
    const removedRowKeys = new Set<string>();
    const changedIssueIds = new Set<string>();

    for (const status of currentExpandedSet) {
      if (skippedArrivalStatuses.has(status)) continue;
      const prevSet = prev.rowKeysByStatus.get(status) ?? EMPTY_STRING_SET;
      const curIds = columns[statusGroupId(status)] ?? [];
      const hadMore = prev.hasMoreByStatus.get(status) ?? false;
      const addedIndices: Array<{ key: string; index: number; id: string }> = [];
      for (let index = 0; index < curIds.length; index += 1) {
        const id = curIds[index]!;
        const key = listRowMotionKey(status, id);
        if (!prevSet.has(key)) {
          addedIndices.push({ key, index, id });
        }
      }
      // Load-more pagination appends rows strictly past the previously loaded
      // tail of a paginated group (`hasMore === true`). Keep those silent so
      // scrolling into history never flashes arrival highlights.
      const isPaginationTailAppend =
        hadMore &&
        prevSet.size > 0 &&
        addedIndices.length > 0 &&
        addedIndices.every((entry) => entry.index >= prevSet.size);
      if (isPaginationTailAppend) continue;

      for (const entry of addedIndices) {
        addedRowKeys.add(entry.key);
        changedIssueIds.add(entry.id);
      }
    }

    for (const status of prev.expandedStatuses) {
      if (!currentExpandedSet.has(status)) continue;
      const prevSet = prev.rowKeysByStatus.get(status) ?? EMPTY_STRING_SET;
      const curSet = currentRowKeysByStatus.get(status) ?? EMPTY_STRING_SET;
      for (const key of prevSet) {
        if (!curSet.has(key)) {
          removedRowKeys.add(key);
          changedIssueIds.add(key.slice(status.length + 1));
        }
      }
    }

    const addedGroups = new Set<IssueStatus>();
    const removedGroups = new Set<IssueStatus>();
    const enterEmptyStatuses = new Set<IssueStatus>();
    for (const status of currentRenderedSet) {
      if (!prev.renderedStatuses.has(status)) addedGroups.add(status);
    }
    for (const status of prev.renderedStatuses) {
      if (!currentRenderedSet.has(status)) removedGroups.add(status);
    }
    for (const status of currentExpandedSet) {
      if (!prev.expandedStatuses.has(status) || skippedArrivalStatuses.has(status)) continue;
      const prevCount = prev.rowKeysByStatus.get(status)?.size ?? 0;
      const curCount = currentRowKeysByStatus.get(status)?.size ?? 0;
      if (prevCount > 0 && curCount === 0) {
        enterEmptyStatuses.add(status);
      }
    }

    // Burst guard: bulk updates / large imports settle cleanly in one frame.
    const isBurst = changedIssueIds.size > LIST_MOTION_BURST_LIMIT;
    if (isBurst) {
      const nextSnapshot: LiveMotionSnapshot = {
        querySignature,
        hydrated: true,
        dragSuppressed: false,
        renderedStatuses: currentRenderedSet,
        expandedStatuses: currentExpandedSet,
        hydratingExpanded: nextHydratingExpanded,
        hasMoreByStatus: currentHasMoreByStatus,
        rowKeysByStatus: currentRowKeysByStatus,
        arrivalMarks: new Map(),
        tokenSeq: prev.tokenSeq,
      };
      return {
        state: {
          allowExit: false,
          enterGroupKeys: EMPTY_STATUS_SET,
          enterRowKeys: EMPTY_STRING_SET,
          enterEmptyStatuses: EMPTY_STATUS_SET,
          arrivalMarks: EMPTY_ARRIVAL_MAP,
          suppressedRowExitStatuses: currentRenderedSet,
        },
        nextSnapshot,
      };
    }

    // Prune stale arrival marks while preserving active ones so untouched rows
    // keep referential stability and Virtuoso scroll-remounts never replay them.
    const nextArrivalMarks = new Map<string, ListRowArrivalMark>();
    for (const [key, mark] of prev.arrivalMarks) {
      if (now - mark.at < LIST_ARRIVAL_HIGHLIGHT_DURATION_MS + ARRIVAL_FRESHNESS_WINDOW_MS) {
        nextArrivalMarks.set(key, mark);
      }
    }

    let tokenSeq = prev.tokenSeq;
    const enterRowKeys = new Set<string>();
    for (const key of addedRowKeys) {
      const sep = key.indexOf(":");
      const status = key.slice(0, sep) as IssueStatus;
      tokenSeq += 1;
      nextArrivalMarks.set(key, { token: tokenSeq, at: now });
      // When a brand-new 0→1 status group expands as one unit, skip per-row
      // height animation inside it so it doesn't double-animate height, while
      // still applying the landing highlight mark.
      if (!addedGroups.has(status)) {
        enterRowKeys.add(key);
      }
    }

    const nextSnapshot: LiveMotionSnapshot = {
      querySignature,
      hydrated: true,
      dragSuppressed: false,
      renderedStatuses: currentRenderedSet,
      expandedStatuses: currentExpandedSet,
      hydratingExpanded: nextHydratingExpanded,
      hasMoreByStatus: currentHasMoreByStatus,
      rowKeysByStatus: currentRowKeysByStatus,
      arrivalMarks: nextArrivalMarks,
      tokenSeq,
    };

    return {
      state: {
        allowExit: true,
        enterGroupKeys: addedGroups.size > 0 ? addedGroups : EMPTY_STATUS_SET,
        enterRowKeys: enterRowKeys.size > 0 ? enterRowKeys : EMPTY_STRING_SET,
        enterEmptyStatuses:
          enterEmptyStatuses.size > 0 ? enterEmptyStatuses : EMPTY_STATUS_SET,
        arrivalMarks: nextArrivalMarks.size > 0 ? nextArrivalMarks : EMPTY_ARRIVAL_MAP,
        suppressedRowExitStatuses:
          suppressedRowExitStatuses.size > 0
            ? suppressedRowExitStatuses
            : EMPTY_STATUS_SET,
      },
      nextSnapshot,
    };
  }, [
    columns,
    dragSuppress,
    expandedStatuses,
    isRefreshing,
    querySignature,
    reducedMotion,
    renderedStatuses,
    statusPagination,
  ]);

  useEffect(() => {
    committedRef.current = computed.nextSnapshot;
  }, [computed.nextSnapshot]);

  return computed.state;
}

function useHeightPresenceMotion({
  enterAnimated,
  durationMs,
  slideY = 0,
  allowExitRef,
}: {
  enterAnimated: boolean;
  durationMs: number;
  slideY?: number;
  allowExitRef: RefObject<boolean>;
}) {
  const [isPresent, safeToRemove] = usePresence();
  const safeToRemoveRef = useRef(safeToRemove);
  safeToRemoveRef.current = safeToRemove;
  const outerRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const enteredRef = useRef(!enterAnimated);
  const enterStartTimeRef = useRef<number | null>(null);
  const exitingAnimStartedRef = useRef(false);

  // Synchronous pre-paint WAAPI height tween: enter and exit animations created
  // in the same commit share the exact browser `document.timeline.currentTime`,
  // keeping rows below a cross-group move rock-steady with zero phase lag.
  useLayoutEffect(() => {
    if (enteredRef.current) return;
    const outer = outerRef.current;
    const inner = innerRef.current;
    if (!outer || typeof outer.animate !== "function") {
      enteredRef.current = true;
      return;
    }
    const endHeight = outer.getBoundingClientRect().height;
    if (endHeight <= 0.5) {
      enteredRef.current = true;
      return;
    }
    const computed = getComputedStyle(outer);
    const endMarginTop = Number.parseFloat(computed.marginTop) || 0;
    const endMarginBottom = Number.parseFloat(computed.marginBottom) || 0;

    const now = typeof document !== "undefined" ? document.timeline?.currentTime : null;
    // Preserve the initial commit's timeline origin across React StrictMode
    // mount-effect replay so re-invoked enter animations stay phase-locked
    // with sibling exit animations that started on the same commit.
    if (enterStartTimeRef.current === null && typeof now === "number") {
      enterStartTimeRef.current = now;
    }
    const startTime = enterStartTimeRef.current;
    // Keep `outerAnim` strictly on layout height/margin (never mixing `opacity`
    // into the same WAAPI effect): Blink can rebase `startTime` on a freshly
    // mounted layer once its compositor-accelerated `opacity` track commits,
    // which would phase-shift enter height behind exit height by 1–4 frames.
    const outerAnim = outer.animate(
      [
        {
          height: "0px",
          marginTop: "0px",
          marginBottom: "0px",
          overflow: "hidden",
        },
        {
          height: `${endHeight}px`,
          marginTop: `${endMarginTop}px`,
          marginBottom: `${endMarginBottom}px`,
          overflow: "hidden",
        },
      ],
      { duration: durationMs, easing: UI_EASE_OUT_CSS },
    );
    if (typeof startTime === "number") outerAnim.startTime = startTime;
    const innerAnim =
      inner && typeof inner.animate === "function"
        ? inner.animate(
            slideY !== 0
              ? [
                  { opacity: 0, transform: `translateY(${slideY}px)` },
                  { opacity: 1, transform: "translateY(0)" },
                ]
              : [{ opacity: 0 }, { opacity: 1 }],
            { duration: durationMs, easing: UI_EASE_OUT_CSS },
          )
        : null;
    if (innerAnim && typeof startTime === "number") innerAnim.startTime = startTime;

    outerAnim.onfinish = () => {
      enteredRef.current = true;
    };
    return () => {
      outerAnim.cancel();
      innerAnim?.cancel();
    };
  }, [durationMs, slideY]);

  useLayoutEffect(() => {
    const outer = outerRef.current;
    if (isPresent) {
      exitingAnimStartedRef.current = false;
      if (outer) outer.style.display = "";
      return;
    }
    if (exitingAnimStartedRef.current || !outer) return;
    const startHeight =
      allowExitRef.current && typeof outer.animate === "function"
        ? outer.getBoundingClientRect().height
        : 0;
    if (startHeight <= 0.5) {
      // No tween: hide before paint, and let the effect below remove it.
      outer.style.display = "none";
      return;
    }
    exitingAnimStartedRef.current = true;
    const computed = getComputedStyle(outer);
    const startMarginTop = Number.parseFloat(computed.marginTop) || 0;
    const startMarginBottom = Number.parseFloat(computed.marginBottom) || 0;

    const startTime = typeof document !== "undefined" ? document.timeline?.currentTime : null;
    const anim = outer.animate(
      [
        {
          height: `${startHeight}px`,
          marginTop: `${startMarginTop}px`,
          marginBottom: `${startMarginBottom}px`,
          overflow: "hidden",
        },
        {
          height: "0px",
          marginTop: "0px",
          marginBottom: "0px",
          overflow: "hidden",
        },
      ],
      { duration: durationMs, easing: UI_EASE_OUT_CSS, fill: "forwards" },
    );
    if (typeof startTime === "number") anim.startTime = startTime;
    const inner = innerRef.current;
    const fadeAnim =
      inner && typeof inner.animate === "function"
        ? inner.animate([{ opacity: 1 }, { opacity: 0 }], {
            duration: durationMs,
            easing: UI_EASE_OUT_CSS,
            fill: "forwards",
          })
        : null;
    if (fadeAnim && typeof startTime === "number") fadeAnim.startTime = startTime;
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      safeToRemoveRef.current?.();
    };
    anim.onfinish = finish;
    return () => {
      done = true;
      exitingAnimStartedRef.current = false;
      anim.cancel();
      fadeAnim?.cancel();
    };
  }, [allowExitRef, durationMs, isPresent]);

  // AnimatePresence registers an exiting child in its own layout effect, which
  // runs after this component's, and ignores `safeToRemove` until then. Called
  // from the layout effect above, it would leave the row mounted and inert.
  useEffect(() => {
    if (!isPresent && !exitingAnimStartedRef.current) safeToRemoveRef.current?.();
  }, [isPresent]);

  return { isPresent, outerRef, innerRef };
}

/**
 * Animated wrapper for a status group (`AccordionItem`). Uses synchronous
 * pre-paint WAAPI height tweens so enter/exit transitions stay in phase, clips
 * ONLY while transitioning so `position: sticky` headers and focus rings stay
 * intact at rest, and makes leaving groups `inert` immediately.
 */
export function AnimatedStatusGroup({
  enterAnimated,
  allowExitRef,
  children,
}: {
  enterAnimated: boolean;
  allowExitRef: RefObject<boolean>;
  children: ReactNode;
}) {
  const { isPresent, outerRef, innerRef } = useHeightPresenceMotion({
    enterAnimated,
    durationMs: LIST_GROUP_MOTION_DURATION * 1000,
    allowExitRef,
  });

  return (
    <div
      ref={outerRef}
      data-slot="animated-status-group"
      data-exiting={!isPresent ? "true" : undefined}
      aria-hidden={!isPresent || undefined}
      inert={!isPresent ? true : undefined}
      className={cn(!isPresent && "pointer-events-none")}
    >
      <div ref={innerRef}>{children}</div>
    </div>
  );
}

/**
 * Animated wrapper for an individual row in plain-DOM status groups. Clips ONLY
 * during entry/exit height transitions so focus rings and drag styling stay
 * whole at rest, and disables pointer/keyboard focus immediately on exit.
 */
export function AnimatedListRow({
  enterAnimated,
  allowExitRef,
  slideY = -4,
  children,
}: {
  enterAnimated: boolean;
  allowExitRef: RefObject<boolean>;
  slideY?: number;
  children: ReactNode;
}) {
  const { isPresent, outerRef, innerRef } = useHeightPresenceMotion({
    enterAnimated,
    durationMs: UI_MOTION_DURATION.fast * 1000,
    slideY,
    allowExitRef,
  });

  return (
    <div
      ref={outerRef}
      data-slot="animated-list-row"
      data-exiting={!isPresent ? "true" : undefined}
      aria-hidden={!isPresent || undefined}
      inert={!isPresent ? true : undefined}
      className={cn(!isPresent && "pointer-events-none")}
    >
      <div ref={innerRef}>{children}</div>
    </div>
  );
}

/**
 * One-shot subtle brand wash for a newly inserted or cross-group moved row.
 * Uses WAAPI so it runs cleanly inside both plain-DOM groups (including fresh
 * 0→1 groups under `AnimatePresence initial={false}`) and virtualized Virtuoso
 * rows without replaying on scroll-remounts. Skipped under reduced motion.
 */
export function ListRowArrivalHighlight({
  arrival,
}: {
  arrival: ListRowArrivalMark | undefined;
}) {
  const reducedMotion = useReducedMotion();
  const overlayRef = useRef<HTMLDivElement>(null);
  const lastPlayedTokenRef = useRef<number | null>(null);
  const [activeToken, setActiveToken] = useState<number | null>(() => {
    if (!arrival || reducedMotion) return null;
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    return now - arrival.at < ARRIVAL_FRESHNESS_WINDOW_MS ? arrival.token : null;
  });

  if (
    arrival &&
    !reducedMotion &&
    arrival.token !== lastPlayedTokenRef.current &&
    arrival.token !== activeToken
  ) {
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    if (now - arrival.at < ARRIVAL_FRESHNESS_WINDOW_MS) {
      setActiveToken(arrival.token);
    }
  }

  useLayoutEffect(() => {
    if (reducedMotion || activeToken === null) return;
    if (lastPlayedTokenRef.current === activeToken) return;

    const el = overlayRef.current;
    if (!el || typeof el.animate !== "function") {
      lastPlayedTokenRef.current = activeToken;
      setActiveToken(null);
      return;
    }

    const anim = el.animate(
      [
        { opacity: 1, offset: 0 },
        { opacity: 1, offset: 0.14 },
        { opacity: 0, offset: 1 },
      ],
      {
        duration: LIST_ARRIVAL_HIGHLIGHT_DURATION_MS,
        easing: UI_EASE_OUT_CSS,
        fill: "forwards",
      },
    );
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
      lastPlayedTokenRef.current = activeToken;
      setActiveToken((current) => (current === activeToken ? null : current));
    };
    anim.onfinish = done;
    return () => {
      settled = true;
      anim.cancel();
    };
  }, [activeToken, reducedMotion]);

  if (reducedMotion || activeToken === null) return null;

  return (
    <div
      ref={overlayRef}
      data-slot="issue-row-arrival-highlight"
      aria-hidden="true"
      className="pointer-events-none absolute inset-0 bg-brand/[0.085] dark:bg-brand/[0.14]"
    />
  );
}

/**
 * Lightweight one-shot WAAPI fade + 4px slide for a live row arriving inside a
 * virtualized Virtuoso group (where height/spacer transitions are skipped to
 * avoid fighting Virtuoso's ResizeObserver).
 */
export function useVirtualizedRowReveal(
  elementRef: React.RefObject<HTMLElement | null>,
  arrival: ListRowArrivalMark | undefined,
  enabled: boolean,
) {
  const reducedMotion = useReducedMotion();
  const lastRevealedTokenRef = useRef<number | null>(null);

  useLayoutEffect(() => {
    if (!enabled || reducedMotion || !arrival) return;
    if (lastRevealedTokenRef.current === arrival.token) return;
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    if (now - arrival.at >= ARRIVAL_FRESHNESS_WINDOW_MS) return;

    const el = elementRef.current;
    if (!el || typeof el.animate !== "function") {
      lastRevealedTokenRef.current = arrival.token;
      return;
    }
    const anim = el.animate(
      [
        { opacity: 0, transform: "translateY(-4px)" },
        { opacity: 1, transform: "translateY(0)" },
      ],
      { duration: UI_MOTION_DURATION.fast * 1000, easing: UI_EASE_OUT_CSS },
    );
    anim.onfinish = () => {
      lastRevealedTokenRef.current = arrival.token;
    };
    return () => anim.cancel();
  }, [arrival, elementRef, enabled, reducedMotion]);
}
