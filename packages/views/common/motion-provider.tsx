"use client";

import type { ReactNode } from "react";
import { MotionConfig } from "motion/react";
import { useAppearanceStore, useReducedMotion } from "@multica/core/appearance";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";

/**
 * Root motion configuration for Web and Desktop apps.
 * Ensures all `motion/react` and `@multica/ui` primitives honor both OS
 * `prefers-reduced-motion` and the in-app Appearance "Reduce motion" toggle.
 */
export function MotionProvider({ children }: { children: ReactNode }) {
  const reduceMotion = useAppearanceStore((s) => s.reduceMotion);
  const effectiveReducedMotion = useReducedMotion();
  return (
    <MotionConfig reducedMotion={reduceMotion ? "always" : "user"}>
      <ReducedMotionProvider value={effectiveReducedMotion}>
        {children}
      </ReducedMotionProvider>
    </MotionConfig>
  );
}
