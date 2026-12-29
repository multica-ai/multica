"use client";

import { useCallback, useContext, useState } from "react";
import { PresenceContext, useIsPresent } from "motion/react";

/**
 * Drives `overflow-hidden` from React presence and settled state on a `motion`
 * height/width container inside `AnimatePresence`.
 *
 * Avoids Motion's `transitionEnd: { overflow: "visible" }`: when a WAAPI track
 * (such as `opacity`) settles after a JS-driven track (`height: "auto"` or
 * `width: "auto"`), `motion-dom` writes `overflow: "visible"` to `latestValues`
 * without scheduling a DOM render, leaving inline `overflow: hidden` stuck
 * after the animation completes.
 */
export function usePresenceClip(reduceMotion = false) {
  const presence = useContext(PresenceContext);
  const isPresent = useIsPresent();
  // On the first commit of `<AnimatePresence initial={false}>`, or under
  // reduced motion, Motion skips the enter transition and never fires
  // `onAnimationComplete` — start settled so clipping does not stay stuck on.
  const [settled, setSettled] = useState(
    () => reduceMotion || presence?.initial === false,
  );

  if (settled && !isPresent) {
    setSettled(false);
  } else if (!settled && reduceMotion && isPresent) {
    setSettled(true);
  }

  const markSettled = useCallback(() => {
    if (isPresent) setSettled(true);
  }, [isPresent]);

  return {
    isPresent,
    settled,
    clipping: !isPresent || !settled,
    markSettled,
  };
}
