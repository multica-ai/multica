"use client";

import { useEffect, type ReactNode } from "react";
import { MotionConfig } from "motion/react";
import { useAppearanceStore, useReducedMotion } from "@multica/core/appearance";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import { installScrollbarActivityTracker } from "./scrollbar-activity";

/**
 * Root motion configuration for Web and Desktop apps.
 * Ensures all `motion/react` and `@multica/ui` primitives honor both OS
 * `prefers-reduced-motion` and the in-app Appearance "Reduce motion" toggle,
 * and coordinates quiet on-demand scrollbar visibility across all scrollers.
 */
export function MotionProvider({ children }: { children: ReactNode }) {
  const reduceMotion = useAppearanceStore((s) => s.reduceMotion);
  const effectiveReducedMotion = useReducedMotion();
  useEffect(() => installScrollbarActivityTracker(), []);
  return (
    <MotionConfig reducedMotion={reduceMotion ? "always" : "user"}>
      <ReducedMotionProvider value={effectiveReducedMotion}>
        {children}
      </ReducedMotionProvider>
    </MotionConfig>
  );
}
