"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import type { TimelineEntry } from "@multica/core/types";

type RegisterOpenQuestionCard = (commentId: string, node: HTMLElement | null) => void;
type OpenQuestionCardListener = (
  commentId: string,
  node: HTMLElement | null,
  prev: HTMLElement | null,
) => void;

export interface TimelineVisibleRange {
  startIndex: number;
  endIndex: number;
}

export interface TimelineRangeSubscription {
  getRange: () => TimelineVisibleRange | null;
  subscribe: (listener: () => void) => () => void;
}

export interface OpenQuestionCardRegistry {
  registerCard: RegisterOpenQuestionCard;
  getNodes: () => ReadonlyMap<string, HTMLElement>;
  subscribe: (listener: OpenQuestionCardListener) => () => void;
}

const OpenQuestionVisibilityContext = createContext<RegisterOpenQuestionCard | null>(null);

export const OpenQuestionVisibilityProvider = OpenQuestionVisibilityContext.Provider;

/**
 * Ref-backed Virtuoso range channel for `IssueDetail`. Keeps the latest
 * visible row range out of React state on the detail component, resets
 * synchronously when `resetKey` changes (issue switch or filter switch), and
 * notifies only active subscribers (e.g. the offscreen open-question pill when
 * open questions exist).
 */
export function useTimelineRangeChannel(resetKey: string): {
  subscription: TimelineRangeSubscription;
  reportRange: (range: TimelineVisibleRange) => void;
} {
  const resetKeyRef = useRef(resetKey);
  const rangeRef = useRef<{ key: string; range: TimelineVisibleRange } | null>(null);
  const listenersRef = useRef<Set<() => void>>(new Set());

  if (resetKeyRef.current !== resetKey) {
    resetKeyRef.current = resetKey;
    rangeRef.current = null;
  }

  useEffect(() => {
    for (const listener of listenersRef.current) {
      listener();
    }
  }, [resetKey]);

  const reportRange = useCallback(
    (range: TimelineVisibleRange) => {
      const prev = rangeRef.current;
      if (
        prev &&
        prev.key === resetKey &&
        prev.range.startIndex === range.startIndex &&
        prev.range.endIndex === range.endIndex
      ) {
        return;
      }
      rangeRef.current = {
        key: resetKey,
        range: { startIndex: range.startIndex, endIndex: range.endIndex },
      };
      for (const listener of listenersRef.current) {
        listener();
      }
    },
    [resetKey],
  );

  const subscription = useMemo<TimelineRangeSubscription>(
    () => ({
      getRange: () =>
        rangeRef.current && rangeRef.current.key === resetKeyRef.current
          ? rangeRef.current.range
          : null,
      subscribe: (listener) => {
        listenersRef.current.add(listener);
        return () => {
          listenersRef.current.delete(listener);
        };
      },
    }),
    [],
  );

  return { subscription, reportRange };
}

/**
 * Ref-backed registry of mounted open `AgentQuestionCard` DOM nodes. Keeps
 * `OpenQuestionVisibilityProvider`'s callback referentially constant and lets
 * an isolated dock pill subscribe to card mounts without lifting visibility
 * state into `IssueDetail`.
 */
export function useOpenQuestionCardRegistry(): OpenQuestionCardRegistry {
  const nodesRef = useRef<Map<string, HTMLElement>>(new Map());
  const listenersRef = useRef<Set<OpenQuestionCardListener>>(new Set());

  return useMemo<OpenQuestionCardRegistry>(
    () => ({
      registerCard: (commentId, node) => {
        const prev = nodesRef.current.get(commentId) ?? null;
        if (prev === node) return;
        if (node) {
          nodesRef.current.set(commentId, node);
        } else {
          nodesRef.current.delete(commentId);
        }
        for (const listener of listenersRef.current) {
          listener(commentId, node, prev);
        }
      },
      getNodes: () => nodesRef.current,
      subscribe: (listener) => {
        listenersRef.current.add(listener);
        return () => {
          listenersRef.current.delete(listener);
        };
      },
    }),
    [],
  );
}

/**
 * Registers an open AgentQuestionCard's DOM node with the enclosing issue
 * detail scroller so the offscreen dock pill hides while any open question
 * card is visible in the viewport. Safe no-op outside the provider.
 */
export function useRegisterOpenQuestionCard(commentId: string) {
  const register = useContext(OpenQuestionVisibilityContext);
  const nodeRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!register) return;
    if (nodeRef.current) register(commentId, nodeRef.current);
    return () => {
      register(commentId, null);
    };
  }, [register, commentId]);

  return useCallback(
    (node: HTMLElement | null) => {
      nodeRef.current = node;
      register?.(commentId, node);
    },
    [register, commentId],
  );
}

export type OpenQuestionDirection = "above" | "below";

export interface OpenQuestionDockState {
  registerCard: RegisterOpenQuestionCard;
  visible: boolean;
  target: TimelineEntry | null;
  count: number;
  direction: OpenQuestionDirection;
  animateEnter: boolean;
}

interface RangeSnapshot {
  settled: boolean;
  direction: OpenQuestionDirection | null;
}

function deriveRangeDirection(
  targetRowIndex: number,
  range: TimelineVisibleRange | null,
): OpenQuestionDirection | null {
  if (targetRowIndex < 0 || !range) return null;
  if (targetRowIndex < range.startIndex) return "above";
  if (targetRowIndex > range.endIndex) return "below";
  return null;
}

function readRangeSnapshot(
  range: TimelineVisibleRange | null,
  targetRowIndex: number,
  timelineItemCount: number,
): RangeSnapshot {
  return {
    settled: range !== null || timelineItemCount === 0,
    direction: deriveRangeDirection(targetRowIndex, range),
  };
}

function readBottomInset(container: HTMLElement | null, occludingEl: HTMLElement | null): number {
  if (!container || !occludingEl) return 0;
  const cr = container.getBoundingClientRect();
  const or = occludingEl.getBoundingClientRect();
  if (cr.height === 0 || or.height === 0) return 0;
  const visibleOverlay = Math.min(cr.bottom, or.bottom) - Math.max(cr.top, or.top);
  if (visibleOverlay <= 0) return 0;
  // Clamp so an unexpectedly tall overlay cannot invert the observed root box.
  const inset = Math.ceil(cr.bottom - Math.max(cr.top, or.top));
  return Math.max(0, Math.min(inset, Math.max(0, Math.floor(cr.height - 1))));
}

function isCardOverlapVisible(overlapHeight: number, cardHeight: number): boolean {
  if (cardHeight <= 0) return overlapHeight > 0;
  return overlapHeight >= Math.min(cardHeight * 0.15, 48);
}

function directionFromBounds(
  cardTop: number,
  cardBottom: number,
  viewTop: number,
  viewBottom: number,
): OpenQuestionDirection {
  if (cardBottom <= viewTop + 1) return "above";
  if (cardTop >= viewBottom - 1) return "below";
  return (cardTop + cardBottom) / 2 < (viewTop + viewBottom) / 2 ? "above" : "below";
}

function measureNodeInContainer(
  node: HTMLElement,
  container: HTMLElement,
  bottomInset = 0,
): { visible: boolean; direction: OpenQuestionDirection } | null {
  const nr = node.getBoundingClientRect();
  const cr = container.getBoundingClientRect();
  if (nr.height === 0 || cr.height === 0) return null;
  const visibleBottom = Math.max(cr.top, cr.bottom - bottomInset);
  const overlap = Math.min(nr.bottom, visibleBottom) - Math.max(nr.top, cr.top);
  const visible = isCardOverlapVisible(overlap, nr.height);
  const direction = directionFromBounds(nr.top, nr.bottom, cr.top, visibleBottom);
  return { visible, direction };
}

/**
 * Tracks whether any open agent question card on the issue is currently visible
 * inside the timeline scroll container (MUL-11773). When at least one open
 * question exists and none is visible in the viewport, exposes the oldest open
 * question and its scroll direction for the floating composer dock pill.
 */
export function useOffscreenOpenQuestion({
  issueId,
  openQuestions,
  scrollContainerEl,
  occludingBottomEl = null,
  targetRowIndex,
  visibleRange = null,
  visibleRangeSubscription,
  cardRegistry,
  timelineItemCount,
  enabled,
}: {
  issueId: string;
  openQuestions: readonly TimelineEntry[];
  scrollContainerEl: HTMLElement | null;
  /** Sticky bottom overlay (e.g. pinned composer) that occludes the lower edge of the scroll viewport. */
  occludingBottomEl?: HTMLElement | null;
  /** Index of the oldest open question's thread row in the virtualized list, or -1 if hidden/filtered. */
  targetRowIndex: number;
  /** Current Virtuoso visible row range, or null before the timeline has rendered. */
  visibleRange?: TimelineVisibleRange | null;
  /** Ref-backed range channel so range churn only re-renders when settlement or direction changes. */
  visibleRangeSubscription?: TimelineRangeSubscription;
  /** Shared DOM node registry when card registration lives outside the hook caller. */
  cardRegistry?: OpenQuestionCardRegistry;
  /** Total items currently rendered by Virtuoso (0 allows immediate settlement under empty filters). */
  timelineItemCount: number;
  enabled: boolean;
}): OpenQuestionDockState {
  const active = enabled && openQuestions.length > 0;
  const target = openQuestions[0] ?? null;
  const targetId = target?.id ?? null;
  const openIdKey = openQuestions.map((q) => q.id).join(",");
  const openIds = useMemo(
    () => new Set(openIdKey ? openIdKey.split(",") : []),
    [openIdKey],
  );
  const openIdsRef = useRef(openIds);
  openIdsRef.current = openIds;

  const scrollElRef = useRef(scrollContainerEl);
  scrollElRef.current = scrollContainerEl;
  const occludingBottomElRef = useRef(occludingBottomEl);
  occludingBottomElRef.current = occludingBottomEl;
  const targetRowIndexRef = useRef(targetRowIndex);
  targetRowIndexRef.current = targetRowIndex;
  const timelineItemCountRef = useRef(timelineItemCount);
  timelineItemCountRef.current = timelineItemCount;

  const mountedNodesRef = useRef<Map<string, HTMLElement>>(new Map());
  const nodeToIdRef = useRef<Map<HTMLElement, string>>(new Map());
  const visibleIdsRef = useRef<Set<string>>(new Set());
  const observerRef = useRef<IntersectionObserver | null>(null);

  const [bottomInset, setBottomInset] = useState(0);
  const [hasVisibleCard, setHasVisibleCard] = useState(false);
  const [domDirection, setDomDirection] = useState<OpenQuestionDirection | null>(null);
  const [userInteracted, setUserInteracted] = useState(false);
  const [subscribedRange, setSubscribedRange] = useState<RangeSnapshot & { issueId: string }>({
    issueId,
    settled: false,
    direction: null,
  });
  const subscribedRangeRef = useRef(subscribedRange);
  subscribedRangeRef.current = subscribedRange;

  // Track the live height of any sticky bottom overlay (e.g. sticky composer)
  // so both initial synchronous checks and IntersectionObserver treat cards
  // hidden behind it as offscreen.
  useEffect(() => {
    if (!active) {
      setBottomInset(0);
      return;
    }
    const syncInset = () => {
      const next = readBottomInset(scrollContainerEl, occludingBottomEl);
      setBottomInset((prev) => (prev === next ? prev : next));
    };
    syncInset();
    if (!scrollContainerEl || !occludingBottomEl || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(syncInset);
    ro.observe(occludingBottomEl);
    ro.observe(scrollContainerEl);
    return () => ro.disconnect();
  }, [active, scrollContainerEl, occludingBottomEl]);

  const recomputeFromRefs = useCallback(() => {
    const activeOpen = openIdsRef.current;
    let anyVisible = false;
    for (const id of Array.from(visibleIdsRef.current)) {
      if (!activeOpen.has(id) || !mountedNodesRef.current.has(id)) {
        visibleIdsRef.current.delete(id);
      } else {
        anyVisible = true;
      }
    }
    setHasVisibleCard(anyVisible);

    const container = scrollElRef.current;
    const targetNode = targetId ? mountedNodesRef.current.get(targetId) : undefined;
    if (container && targetNode) {
      const inset = readBottomInset(container, occludingBottomElRef.current);
      const measured = measureNodeInContainer(targetNode, container, inset);
      setDomDirection(measured ? measured.direction : null);
    } else {
      setDomDirection(null);
    }
  }, [targetId]);

  // Initial mount on a long issue places the pill without an entrance bounce;
  // scrolling or later interaction animates subsequent appearances.
  useEffect(() => {
    setUserInteracted(false);
    if (!active || !scrollContainerEl) return;
    const markInteracted = () => {
      setUserInteracted(true);
    };
    const scrollerEvents = ["wheel", "touchstart", "pointerdown"] as const;
    for (const type of scrollerEvents) {
      scrollContainerEl.addEventListener(type, markInteracted, { passive: true, once: true });
    }
    const doc = scrollContainerEl.ownerDocument;
    doc.addEventListener("keydown", markInteracted, { passive: true, once: true });
    return () => {
      for (const type of scrollerEvents) {
        scrollContainerEl.removeEventListener(type, markInteracted);
      }
      doc.removeEventListener("keydown", markInteracted);
    };
  }, [active, issueId, scrollContainerEl]);

  // Reset tracked visibility when switching issues.
  useLayoutEffect(() => {
    visibleIdsRef.current.clear();
    setHasVisibleCard(false);
    setDomDirection(null);
  }, [issueId]);

  const syncMountedCard = useCallback<RegisterOpenQuestionCard>(
    (commentId, node) => {
      const prev = mountedNodesRef.current.get(commentId);
      if (prev === node) return;
      if (prev) {
        observerRef.current?.unobserve(prev);
        nodeToIdRef.current.delete(prev);
        mountedNodesRef.current.delete(commentId);
        visibleIdsRef.current.delete(commentId);
      }
      if (node) {
        mountedNodesRef.current.set(commentId, node);
        nodeToIdRef.current.set(node, commentId);
        if (scrollElRef.current && openIdsRef.current.has(commentId)) {
          const inset = readBottomInset(scrollElRef.current, occludingBottomElRef.current);
          const measured = measureNodeInContainer(node, scrollElRef.current, inset);
          if (measured?.visible) visibleIdsRef.current.add(commentId);
        }
        observerRef.current?.observe(node);
      }
      recomputeFromRefs();
    },
    [recomputeFromRefs],
  );

  // Set up one IntersectionObserver rooted at the scroll container and
  // observe every mounted open question card.
  useLayoutEffect(() => {
    if (!scrollContainerEl || !active) {
      observerRef.current?.disconnect();
      observerRef.current = null;
      return;
    }

    if (cardRegistry) {
      mountedNodesRef.current.clear();
      nodeToIdRef.current.clear();
      for (const [id, node] of cardRegistry.getNodes().entries()) {
        mountedNodesRef.current.set(id, node);
        nodeToIdRef.current.set(node, id);
      }
    }

    // Synchronous baseline measurement prevents a 1-frame flash when an open
    // card is already in view before IntersectionObserver delivers its first
    // async callback, while still deducting any sticky bottom overlay.
    const liveInset = readBottomInset(scrollContainerEl, occludingBottomEl);
    for (const [id, node] of mountedNodesRef.current.entries()) {
      if (!openIdsRef.current.has(id)) continue;
      const measured = measureNodeInContainer(node, scrollContainerEl, liveInset);
      if (measured?.visible) visibleIdsRef.current.add(id);
      else if (measured) visibleIdsRef.current.delete(id);
    }
    recomputeFromRefs();

    const unsubscribeCards = cardRegistry?.subscribe((commentId, node) => {
      syncMountedCard(commentId, node);
    });

    if (typeof IntersectionObserver === "undefined") {
      return () => {
        unsubscribeCards?.();
      };
    }

    const observer = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          const id = nodeToIdRef.current.get(entry.target as HTMLElement);
          if (!id || !openIdsRef.current.has(id)) continue;
          const cardHeight = entry.boundingClientRect.height;
          const visibleNow = entry.isIntersecting && (
            cardHeight <= 0
              ? true
              : isCardOverlapVisible(entry.intersectionRect.height, cardHeight)
          );
          if (visibleNow) {
            visibleIdsRef.current.add(id);
          } else {
            visibleIdsRef.current.delete(id);
          }
          if (id === targetId && entry.rootBounds) {
            const nr = entry.boundingClientRect;
            const cr = entry.rootBounds;
            setDomDirection(directionFromBounds(nr.top, nr.bottom, cr.top, cr.bottom));
          }
        }
        let anyVisible = false;
        for (const id of visibleIdsRef.current) {
          if (openIdsRef.current.has(id) && mountedNodesRef.current.has(id)) {
            anyVisible = true;
            break;
          }
        }
        setHasVisibleCard(anyVisible);
      },
      {
        root: scrollContainerEl,
        rootMargin: liveInset > 0 ? `0px 0px -${liveInset}px 0px` : "0px",
        threshold: [0, 0.05, 0.1, 0.15, 0.2],
      },
    );
    observerRef.current = observer;

    for (const [id, node] of mountedNodesRef.current.entries()) {
      if (openIdsRef.current.has(id)) observer.observe(node);
    }

    return () => {
      unsubscribeCards?.();
      observer.disconnect();
      if (observerRef.current === observer) observerRef.current = null;
    };
  }, [
    scrollContainerEl,
    occludingBottomEl,
    bottomInset,
    active,
    targetId,
    cardRegistry,
    syncMountedCard,
    recomputeFromRefs,
  ]);

  // Subscribe to Virtuoso's visible row range only when open questions exist,
  // committing state updates solely when initial settlement or coarse row
  // direction changes.
  useLayoutEffect(() => {
    if (!visibleRangeSubscription || !active) return;
    const sync = () => {
      const next = readRangeSnapshot(
        visibleRangeSubscription.getRange(),
        targetRowIndexRef.current,
        timelineItemCountRef.current,
      );
      const prev = subscribedRangeRef.current;
      if (
        prev.issueId === issueId &&
        prev.settled === next.settled &&
        prev.direction === next.direction
      ) {
        return;
      }
      const updated = { issueId, ...next };
      subscribedRangeRef.current = updated;
      setSubscribedRange(updated);
    };
    sync();
    return visibleRangeSubscription.subscribe(sync);
  }, [visibleRangeSubscription, active, issueId, targetRowIndex, timelineItemCount]);

  // Prune visibility whenever the set of open questions changes (e.g. a card
  // was answered or dismissed).
  useEffect(() => {
    recomputeFromRefs();
  }, [openIds, recomputeFromRefs]);

  const registerCard = cardRegistry ? cardRegistry.registerCard : syncMountedCard;

  const rangeSnapshot = visibleRangeSubscription
    ? subscribedRange.issueId === issueId
      ? subscribedRange
      : { settled: false, direction: null }
    : readRangeSnapshot(visibleRange, targetRowIndex, timelineItemCount);

  // Wait until Virtuoso has reported its first visible range (or has zero rows
  // under the current filter) so on-screen cards mount and register before the
  // pill decides whether to appear.
  const visible = active && rangeSnapshot.settled && !hasVisibleCard;

  const direction: OpenQuestionDirection = useMemo(() => {
    if (domDirection) return domDirection;
    if (rangeSnapshot.direction) return rangeSnapshot.direction;
    return scrollContainerEl && scrollContainerEl.scrollTop > 0 ? "above" : "below";
  }, [domDirection, rangeSnapshot.direction, scrollContainerEl]);

  return {
    registerCard,
    visible,
    target,
    count: openQuestions.length,
    direction,
    animateEnter: userInteracted,
  };
}
