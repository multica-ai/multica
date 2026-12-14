"use client";

import { createContext, useContext, useSyncExternalStore, type ReactNode } from "react";

const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";

function subscribeSystemReducedMotion(onStoreChange: () => void): () => void {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return () => {};
  }
  const mq = window.matchMedia(REDUCED_MOTION_QUERY);
  mq.addEventListener("change", onStoreChange);
  return () => mq.removeEventListener("change", onStoreChange);
}

function getSystemReducedMotionSnapshot(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia(REDUCED_MOTION_QUERY).matches;
}

function getServerReducedMotionSnapshot(): boolean {
  return false;
}

const ReducedMotionContext = createContext<boolean | null>(null);

/**
 * Bridges app-level reduced-motion preferences (OS setting + in-app Appearance
 * toggle) into `@multica/ui` primitives without importing `@multica/core`.
 */
export function ReducedMotionProvider({
  value,
  children,
}: {
  value: boolean;
  children: ReactNode;
}) {
  return (
    <ReducedMotionContext.Provider value={value}>
      {children}
    </ReducedMotionContext.Provider>
  );
}

/**
 * Returns true when reduced motion is enabled either by the enclosing
 * `ReducedMotionProvider` (mounted by `MotionProvider`) or by the OS setting.
 */
export function useUIReducedMotion(): boolean {
  const override = useContext(ReducedMotionContext);
  const systemReduced = useSyncExternalStore(
    subscribeSystemReducedMotion,
    getSystemReducedMotionSnapshot,
    getServerReducedMotionSnapshot,
  );
  return override ?? systemReduced;
}
