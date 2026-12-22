"use client";

import {
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { usePresence } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";

/**
 * Maximum number of plain-DOM rows rendered in the V1 `Needs me` pane before
 * switching to Virtuoso. Matches `LIST_VIRTUALIZE_THRESHOLD` in the issues
 * list so normal live inboxes get smooth row height enter/exit animations
 * while very large inboxes stay virtualized.
 */
export const V1_INBOX_PLAIN_MOTION_THRESHOLD = 40;

/**
 * Maximum distinct keys changing in a single live snapshot that still trigger
 * row motion. Bulk archives, initial loads, and mass refreshes above this
 * limit land in one frame.
 */
export const V1_INBOX_MOTION_BURST_LIMIT = 5;

/**
 * Time window (ms) to bridge a split cross-section transfer.
 *
 * With `auto_archive_on_agent_trigger` on by default, replying to an agent
 * archives the inbox notification (leaving `Needs me`) and creates/updates the
 * agent task (entering `Working`) via two separate events that can arrive
 * 50–400ms apart. Recording recent departures for a brief window bridges both
 * `Needs me → Working` and `Working → Needs me` reliably.
 */
export const V1_CROSS_EVENT_BRIDGE_MS = 1500;

export const V1_ARRIVAL_HIGHLIGHT_DURATION_MS = 750;
const ARRIVAL_FRESHNESS_WINDOW_MS = 450;
const COLLAPSED_PULSE_DURATION_MS = 650;

export interface V1RowArrivalMark {
  token: number;
  at: number;
  /** True when the issue crossed between `Needs me` and `Working`. */
  transferred: boolean;
}

export interface V1InboxMotionSnapshot {
  scopeKey: string;
  needsMeSet: Set<string>;
  workingSet: Set<string>;
  workingOpen: boolean;
  recentNeedsMeDepartures: Map<string, number>;
  recentWorkingDepartures: Map<string, number>;
  needsMeArrivals: Map<string, V1RowArrivalMark>;
  workingArrivals: Map<string, V1RowArrivalMark>;
  collapsedPulseToken: number;
  tokenSeq: number;
}

export interface V1InboxMotionState {
  allowExit: boolean;
  exitingToWorkingKeys: ReadonlySet<string>;
  enterNeedsMeKeys: ReadonlySet<string>;
  needsMeArrivals: ReadonlyMap<string, V1RowArrivalMark>;
  enterWorkingKeys: ReadonlySet<string>;
  workingArrivals: ReadonlyMap<string, V1RowArrivalMark>;
  collapsedPulseToken: number;
  workingShelfEntering: boolean;
}

const EMPTY_STRING_SET: ReadonlySet<string> = new Set();
const EMPTY_ARRIVAL_MAP: ReadonlyMap<string, V1RowArrivalMark> = new Map();

function pruneRecentDepartures(
  prev: ReadonlyMap<string, number>,
  now: number,
): Map<string, number> {
  const next = new Map<string, number>();
  for (const [key, departedAt] of prev) {
    if (now - departedAt <= V1_CROSS_EVENT_BRIDGE_MS) {
      next.set(key, departedAt);
    }
  }
  return next;
}

function pruneArrivalMarks(
  prev: ReadonlyMap<string, V1RowArrivalMark>,
  activeSet: ReadonlySet<string>,
  now: number,
): Map<string, V1RowArrivalMark> {
  const next = new Map<string, V1RowArrivalMark>();
  for (const [key, mark] of prev) {
    if (!activeSet.has(key)) continue;
    if (now - mark.at < V1_ARRIVAL_HIGHLIGHT_DURATION_MS + ARRIVAL_FRESHNESS_WINDOW_MS) {
      next.set(key, mark);
    }
  }
  return next;
}

/**
 * Pure diff engine for Multica 1.0 Inbox `Needs me` ↔ `Working` motion.
 *
 * Suppresses motion on initial mount, scope/filter changes, manual shelf
 * expand/collapse, bulk bursts (> 5 changed keys), and reduced-motion mode.
 * Bridges split events across `V1_CROSS_EVENT_BRIDGE_MS` so transfers under
 * `auto_archive_on_agent_trigger` animate seamlessly.
 */
export function computeV1InboxMotion(
  prev: V1InboxMotionSnapshot | null,
  input: {
    scopeKey: string;
    needsMeKeys: readonly string[];
    workingKeys: readonly string[];
    workingOpen: boolean;
    reducedMotion: boolean;
    now: number;
  },
): { state: V1InboxMotionState; nextSnapshot: V1InboxMotionSnapshot } {
  const { scopeKey, needsMeKeys, workingKeys, workingOpen, reducedMotion, now } = input;
  const currentNeedsMeSet = new Set(needsMeKeys);
  const currentWorkingSet = new Set(workingKeys);

  // Silent baseline on initial mount, scope/filter reset, or reduced motion.
  if (!prev || prev.scopeKey !== scopeKey || reducedMotion) {
    const nextSnapshot: V1InboxMotionSnapshot = {
      scopeKey,
      needsMeSet: currentNeedsMeSet,
      workingSet: currentWorkingSet,
      workingOpen,
      recentNeedsMeDepartures: new Map(),
      recentWorkingDepartures: new Map(),
      needsMeArrivals: new Map(),
      workingArrivals: new Map(),
      collapsedPulseToken: prev?.collapsedPulseToken ?? 0,
      tokenSeq: prev?.tokenSeq ?? 0,
    };
    return {
      state: {
        allowExit: false,
        exitingToWorkingKeys: EMPTY_STRING_SET,
        enterNeedsMeKeys: EMPTY_STRING_SET,
        needsMeArrivals: EMPTY_ARRIVAL_MAP,
        enterWorkingKeys: EMPTY_STRING_SET,
        workingArrivals: EMPTY_ARRIVAL_MAP,
        collapsedPulseToken: nextSnapshot.collapsedPulseToken,
        workingShelfEntering: false,
      },
      nextSnapshot,
    };
  }

  const addedNeedsMe: string[] = [];
  const removedNeedsMe: string[] = [];
  const addedWorking: string[] = [];
  const removedWorking: string[] = [];
  const changedKeys = new Set<string>();

  for (const key of currentNeedsMeSet) {
    if (!prev.needsMeSet.has(key)) {
      addedNeedsMe.push(key);
      changedKeys.add(key);
    }
  }
  for (const key of prev.needsMeSet) {
    if (!currentNeedsMeSet.has(key)) {
      removedNeedsMe.push(key);
      changedKeys.add(key);
    }
  }
  for (const key of currentWorkingSet) {
    if (!prev.workingSet.has(key)) {
      addedWorking.push(key);
      changedKeys.add(key);
    }
  }
  for (const key of prev.workingSet) {
    if (!currentWorkingSet.has(key)) {
      removedWorking.push(key);
      changedKeys.add(key);
    }
  }

  // Burst guard: mass refreshes / archive-all settle cleanly in one frame.
  if (changedKeys.size > V1_INBOX_MOTION_BURST_LIMIT) {
    const nextSnapshot: V1InboxMotionSnapshot = {
      scopeKey,
      needsMeSet: currentNeedsMeSet,
      workingSet: currentWorkingSet,
      workingOpen,
      recentNeedsMeDepartures: new Map(),
      recentWorkingDepartures: new Map(),
      needsMeArrivals: new Map(),
      workingArrivals: new Map(),
      collapsedPulseToken: prev.collapsedPulseToken,
      tokenSeq: prev.tokenSeq,
    };
    return {
      state: {
        allowExit: false,
        exitingToWorkingKeys: EMPTY_STRING_SET,
        enterNeedsMeKeys: EMPTY_STRING_SET,
        needsMeArrivals: EMPTY_ARRIVAL_MAP,
        enterWorkingKeys: EMPTY_STRING_SET,
        workingArrivals: EMPTY_ARRIVAL_MAP,
        collapsedPulseToken: prev.collapsedPulseToken,
        workingShelfEntering: false,
      },
      nextSnapshot,
    };
  }

  const recentNeedsMeDepartures = pruneRecentDepartures(prev.recentNeedsMeDepartures, now);
  const recentWorkingDepartures = pruneRecentDepartures(prev.recentWorkingDepartures, now);

  const addedWorkingSet = new Set(addedWorking);
  const addedNeedsMeSet = new Set(addedNeedsMe);
  const exitingToWorkingKeys = new Set<string>();

  for (const key of removedNeedsMe) {
    if (addedWorkingSet.has(key) || currentWorkingSet.has(key)) {
      exitingToWorkingKeys.add(key);
      recentNeedsMeDepartures.delete(key);
    } else {
      recentNeedsMeDepartures.set(key, now);
    }
  }
  for (const key of removedWorking) {
    if (addedNeedsMeSet.has(key) || currentNeedsMeSet.has(key)) {
      recentWorkingDepartures.delete(key);
    } else {
      recentWorkingDepartures.set(key, now);
    }
  }

  const nextNeedsMeArrivals = pruneArrivalMarks(prev.needsMeArrivals, currentNeedsMeSet, now);
  const nextWorkingArrivals = pruneArrivalMarks(prev.workingArrivals, currentWorkingSet, now);

  let tokenSeq = prev.tokenSeq;
  let collapsedPulseToken = prev.collapsedPulseToken;

  const workingShelfEntering = prev.workingSet.size === 0 && currentWorkingSet.size > 0;
  const workingJustExpanded = !prev.workingOpen && workingOpen;

  const enterNeedsMeKeys = new Set<string>();
  for (const key of addedNeedsMe) {
    const cameFromWorking =
      prev.workingSet.has(key) || recentWorkingDepartures.has(key);
    if (cameFromWorking) recentWorkingDepartures.delete(key);
    enterNeedsMeKeys.add(key);
    tokenSeq += 1;
    nextNeedsMeArrivals.set(key, {
      token: tokenSeq,
      at: now,
      transferred: cameFromWorking,
    });
  }

  const enterWorkingKeys = new Set<string>();
  let pulsedThisCommit = false;
  for (const key of addedWorking) {
    const cameFromNeedsMe =
      prev.needsMeSet.has(key) || recentNeedsMeDepartures.has(key);
    if (cameFromNeedsMe) recentNeedsMeDepartures.delete(key);

    if (workingOpen) {
      // Skip per-row height animation when the entire Working shelf is sliding
      // in from 0 → 1 or unfolding from collapsed, preventing double height
      // motion while keeping the landing wash on the new row.
      if (!workingShelfEntering && !workingJustExpanded) {
        enterWorkingKeys.add(key);
      }
      tokenSeq += 1;
      nextWorkingArrivals.set(key, {
        token: tokenSeq,
        at: now,
        transferred: cameFromNeedsMe,
      });
    } else if (!pulsedThisCommit) {
      collapsedPulseToken += 1;
      pulsedThisCommit = true;
    }
  }

  const nextSnapshot: V1InboxMotionSnapshot = {
    scopeKey,
    needsMeSet: currentNeedsMeSet,
    workingSet: currentWorkingSet,
    workingOpen,
    recentNeedsMeDepartures,
    recentWorkingDepartures,
    needsMeArrivals: nextNeedsMeArrivals,
    workingArrivals: nextWorkingArrivals,
    collapsedPulseToken,
    tokenSeq,
  };

  return {
    state: {
      allowExit: true,
      exitingToWorkingKeys:
        exitingToWorkingKeys.size > 0 ? exitingToWorkingKeys : EMPTY_STRING_SET,
      enterNeedsMeKeys: enterNeedsMeKeys.size > 0 ? enterNeedsMeKeys : EMPTY_STRING_SET,
      needsMeArrivals:
        nextNeedsMeArrivals.size > 0 ? nextNeedsMeArrivals : EMPTY_ARRIVAL_MAP,
      enterWorkingKeys: enterWorkingKeys.size > 0 ? enterWorkingKeys : EMPTY_STRING_SET,
      workingArrivals:
        nextWorkingArrivals.size > 0 ? nextWorkingArrivals : EMPTY_ARRIVAL_MAP,
      collapsedPulseToken,
      workingShelfEntering,
    },
    nextSnapshot,
  };
}

export function useV1InboxMotion(input: {
  scopeKey: string;
  needsMeKeys: readonly string[];
  workingKeys: readonly string[];
  workingOpen: boolean;
  reducedMotion: boolean;
}): V1InboxMotionState {
  const { scopeKey, needsMeKeys, workingKeys, workingOpen, reducedMotion } = input;
  const committedRef = useRef<V1InboxMotionSnapshot | null>(null);

  const computed = useMemo(() => {
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    return computeV1InboxMotion(committedRef.current, {
      scopeKey,
      needsMeKeys,
      workingKeys,
      workingOpen,
      reducedMotion,
      now,
    });
  }, [scopeKey, needsMeKeys, workingKeys, workingOpen, reducedMotion]);

  useEffect(() => {
    committedRef.current = computed.nextSnapshot;
  }, [computed.nextSnapshot]);

  return computed.state;
}

/**
 * Animated row wrapper for plain-DOM rows inside V1 Inbox `Needs me` and
 * `Working`. Uses synchronous pre-paint WAAPI height + opacity + subtle slide
 * (150ms, `UI_EASE_OUT_CSS`), clips ONLY during transition so focus rings
 * stay intact at rest, and sets `inert` immediately when leaving.
 */
export function V1AnimatedInboxRow({
  enterAnimated,
  allowExitRef,
  enterSlideY = -4,
  exitSlideY = 4,
  rowRef,
  children,
}: {
  enterAnimated: boolean;
  allowExitRef: RefObject<boolean>;
  enterSlideY?: number;
  exitSlideY?: number;
  rowRef?: (el: HTMLDivElement | null) => void;
  children: ReactNode;
}) {
  const [isPresent, safeToRemove] = usePresence();
  const safeToRemoveRef = useRef(safeToRemove);
  safeToRemoveRef.current = safeToRemove;
  const outerRef = useRef<HTMLDivElement>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  const enteredRef = useRef(!enterAnimated);
  const exitingStartedRef = useRef(false);

  const setCombinedRef = (el: HTMLDivElement | null) => {
    outerRef.current = el;
    rowRef?.(el);
  };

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
    const durationMs = UI_MOTION_DURATION.fast * 1000;
    const startTime = typeof document !== "undefined" ? document.timeline?.currentTime : null;
    const outerAnim = outer.animate(
      [
        { height: "0px", overflow: "hidden" },
        { height: `${endHeight}px`, overflow: "hidden" },
      ],
      { duration: durationMs, easing: UI_EASE_OUT_CSS },
    );
    if (typeof startTime === "number") outerAnim.startTime = startTime;

    const innerAnim =
      inner && typeof inner.animate === "function"
        ? inner.animate(
            enterSlideY !== 0
              ? [
                  { opacity: 0, transform: `translateY(${enterSlideY}px)` },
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
  }, [enterSlideY]);

  const [needsImmediateRemove, setNeedsImmediateRemove] = useState(false);

  useLayoutEffect(() => {
    if (isPresent) {
      exitingStartedRef.current = false;
      setNeedsImmediateRemove(false);
      if (outerRef.current) outerRef.current.style.display = "";
      return;
    }
    if (exitingStartedRef.current) return;
    const outer = outerRef.current;
    if (!allowExitRef.current || !outer || typeof outer.animate !== "function") {
      // Hide synchronously before paint so bursts and reduced-motion land in
      // one frame, then call `safeToRemove` in `useEffect` after parent
      // `AnimatePresence`'s layout effect has registered `exitComplete`.
      if (outer) outer.style.display = "none";
      setNeedsImmediateRemove(true);
      return;
    }
    const startHeight = outer.getBoundingClientRect().height;
    if (startHeight <= 0.5) {
      outer.style.display = "none";
      setNeedsImmediateRemove(true);
      return;
    }
    exitingStartedRef.current = true;
    const durationMs = UI_MOTION_DURATION.fast * 1000;
    const startTime = typeof document !== "undefined" ? document.timeline?.currentTime : null;
    const outerAnim = outer.animate(
      [
        { height: `${startHeight}px`, overflow: "hidden" },
        { height: "0px", overflow: "hidden" },
      ],
      { duration: durationMs, easing: UI_EASE_OUT_CSS, fill: "forwards" },
    );
    if (typeof startTime === "number") outerAnim.startTime = startTime;

    const inner = innerRef.current;
    const innerAnim =
      inner && typeof inner.animate === "function"
        ? inner.animate(
            exitSlideY !== 0
              ? [
                  { opacity: 1, transform: "translateY(0)" },
                  { opacity: 0, transform: `translateY(${exitSlideY}px)` },
                ]
              : [{ opacity: 1 }, { opacity: 0 }],
            { duration: durationMs, easing: UI_EASE_OUT_CSS, fill: "forwards" },
          )
        : null;
    if (innerAnim && typeof startTime === "number") innerAnim.startTime = startTime;

    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      safeToRemoveRef.current?.();
    };
    outerAnim.onfinish = finish;
    return () => {
      done = true;
      exitingStartedRef.current = false;
      outerAnim.cancel();
      innerAnim?.cancel();
    };
  }, [allowExitRef, exitSlideY, isPresent]);

  useEffect(() => {
    if (!isPresent && needsImmediateRemove) {
      safeToRemoveRef.current?.();
    }
  }, [isPresent, needsImmediateRemove]);

  return (
    <div
      ref={setCombinedRef}
      data-slot="v1-inbox-animated-row"
      data-exiting={!isPresent ? "true" : undefined}
      aria-hidden={!isPresent || undefined}
      inert={!isPresent ? true : undefined}
      className={cn(!isPresent && "pointer-events-none")}
    >
      <div ref={innerRef} className="relative">
        {children}
      </div>
    </div>
  );
}

/**
 * One-shot subtle arrival wash confirming where a live or transferred row
 * landed (`info` tone in `Working`, `brand` tone in `Needs me`). Skipped under
 * reduced motion.
 */
export function V1RowArrivalHighlight({
  arrival,
  tone = "info",
}: {
  arrival: V1RowArrivalMark | undefined;
  tone?: "info" | "brand";
}) {
  const reducedMotion = useReducedMotion();
  const overlayRef = useRef<HTMLDivElement>(null);
  const [seenToken, setSeenToken] = useState<number | null>(() => {
    if (!arrival || reducedMotion) return null;
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    return now - arrival.at < ARRIVAL_FRESHNESS_WINDOW_MS ? arrival.token : null;
  });
  const [activeToken, setActiveToken] = useState<number | null>(seenToken);

  if (arrival && !reducedMotion && arrival.token !== seenToken) {
    setSeenToken(arrival.token);
    const now = typeof performance !== "undefined" ? performance.now() : Date.now();
    if (now - arrival.at < ARRIVAL_FRESHNESS_WINDOW_MS) {
      setActiveToken(arrival.token);
    }
  }

  useLayoutEffect(() => {
    if (reducedMotion || activeToken === null) return;
    const el = overlayRef.current;
    if (!el || typeof el.animate !== "function") {
      setActiveToken(null);
      return;
    }

    const anim = el.animate(
      [
        { opacity: 1, offset: 0 },
        { opacity: 1, offset: 0.16 },
        { opacity: 0, offset: 1 },
      ],
      {
        duration: V1_ARRIVAL_HIGHLIGHT_DURATION_MS,
        easing: UI_EASE_OUT_CSS,
        fill: "forwards",
      },
    );
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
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
      data-slot="v1-inbox-arrival-highlight"
      data-tone={tone}
      aria-hidden="true"
      className={cn(
        "pointer-events-none absolute inset-0 rounded-md",
        tone === "info"
          ? "bg-info/[0.09] ring-1 ring-inset ring-info/20 dark:bg-info/[0.15]"
          : "bg-brand/[0.085] dark:bg-brand/[0.14]",
      )}
    />
  );
}

/**
 * Presence wrapper for the bottom-docked `Working` shelf (`0 ↔ 1` transitions).
 * Glides the shelf smoothly up from the bottom edge (200ms) on first appearance
 * and back down (150ms) when the last working task finishes, without unmounting
 * or shifting the `Needs me` list above.
 */
export function V1WorkingShelfPresence({
  enterAnimated,
  allowExitRef,
  className,
  children,
}: {
  enterAnimated: boolean;
  allowExitRef: RefObject<boolean>;
  className?: string;
  children: ReactNode;
}) {
  const [isPresent, safeToRemove] = usePresence();
  const safeToRemoveRef = useRef(safeToRemove);
  safeToRemoveRef.current = safeToRemove;
  const elRef = useRef<HTMLDivElement>(null);
  const enteredRef = useRef(!enterAnimated);
  const exitingStartedRef = useRef(false);

  useLayoutEffect(() => {
    if (enteredRef.current) return;
    const el = elRef.current;
    if (!el || typeof el.animate !== "function") {
      enteredRef.current = true;
      return;
    }
    const endHeight = el.getBoundingClientRect().height;
    if (endHeight <= 0.5) {
      enteredRef.current = true;
      return;
    }
    const anim = el.animate(
      [
        { height: "0px", opacity: 0, overflow: "hidden" },
        { height: `${endHeight}px`, opacity: 1, overflow: "hidden" },
      ],
      {
        duration: UI_MOTION_DURATION.standard * 1000,
        easing: UI_EASE_OUT_CSS,
      },
    );
    anim.onfinish = () => {
      enteredRef.current = true;
    };
    return () => anim.cancel();
  }, []);

  const [needsImmediateRemove, setNeedsImmediateRemove] = useState(false);

  useLayoutEffect(() => {
    if (isPresent) {
      exitingStartedRef.current = false;
      setNeedsImmediateRemove(false);
      if (elRef.current) elRef.current.style.display = "";
      return;
    }
    if (exitingStartedRef.current) return;
    const el = elRef.current;
    if (!allowExitRef.current || !el || typeof el.animate !== "function") {
      if (el) el.style.display = "none";
      setNeedsImmediateRemove(true);
      return;
    }
    const startHeight = el.getBoundingClientRect().height;
    if (startHeight <= 0.5) {
      el.style.display = "none";
      setNeedsImmediateRemove(true);
      return;
    }
    exitingStartedRef.current = true;
    const anim = el.animate(
      [
        { height: `${startHeight}px`, opacity: 1, overflow: "hidden" },
        { height: "0px", opacity: 0, overflow: "hidden" },
      ],
      {
        duration: UI_MOTION_DURATION.fast * 1000,
        easing: UI_EASE_OUT_CSS,
        fill: "forwards",
      },
    );
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      safeToRemoveRef.current?.();
    };
    anim.onfinish = finish;
    return () => {
      done = true;
      exitingStartedRef.current = false;
      anim.cancel();
    };
  }, [allowExitRef, isPresent]);

  useEffect(() => {
    if (!isPresent && needsImmediateRemove) {
      safeToRemoveRef.current?.();
    }
  }, [isPresent, needsImmediateRemove]);

  return (
    <div
      ref={elRef}
      data-slot="v1-inbox-working-presence"
      data-exiting={!isPresent ? "true" : undefined}
      aria-hidden={!isPresent || undefined}
      inert={!isPresent ? true : undefined}
      className={cn(!isPresent && "pointer-events-none", className)}
    >
      {children}
    </div>
  );
}

/**
 * Quiet one-shot background pulse on the collapsed bottom `Working` header bar
 * when an issue transfers into `Working` without forcing the shelf open.
 */
export function V1CollapsedWorkingPulse({
  pulseToken,
}: {
  pulseToken: number;
}) {
  const reducedMotion = useReducedMotion();
  const overlayRef = useRef<HTMLSpanElement>(null);
  const [seenToken, setSeenToken] = useState(pulseToken);
  const [activeToken, setActiveToken] = useState<number | null>(null);

  if (pulseToken > seenToken) {
    setSeenToken(pulseToken);
    if (!reducedMotion) {
      setActiveToken(pulseToken);
    }
  }

  useLayoutEffect(() => {
    if (reducedMotion || activeToken === null) return;
    const el = overlayRef.current;
    if (!el || typeof el.animate !== "function") {
      setActiveToken(null);
      return;
    }
    const anim = el.animate(
      [
        { opacity: 0, offset: 0 },
        { opacity: 1, offset: 0.22 },
        { opacity: 0, offset: 1 },
      ],
      {
        duration: COLLAPSED_PULSE_DURATION_MS,
        easing: UI_EASE_OUT_CSS,
        fill: "forwards",
      },
    );
    let settled = false;
    const done = () => {
      if (settled) return;
      settled = true;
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
    <span
      ref={overlayRef}
      data-slot="v1-inbox-working-pulse"
      aria-hidden="true"
      className="pointer-events-none absolute inset-0 bg-info/[0.12] dark:bg-info/[0.2]"
    />
  );
}
