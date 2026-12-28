"use client";

import { useSyncExternalStore } from "react";

const STANDALONE_QUERY = "(display-mode: standalone)";

/**
 * True when the web app runs as an installed PWA (a home-screen icon launched
 * without browser chrome). There is no address bar or back button in that
 * window, so a page that is a dead end in-app needs its own way out.
 *
 * iOS Safari reports its standalone mode through the non-standard
 * `navigator.standalone` as well as the `display-mode` media query; either one
 * counts. The Electron shell is never standalone in this sense — it has its own
 * window frame and routes files through the main process.
 *
 * Read at call time so the answer is never stale and SSR-safe: false without a
 * `window`.
 */
export function isStandalonePwa(): boolean {
  if (typeof window === "undefined") return false;
  if ((window as unknown as { desktopAPI?: unknown }).desktopAPI) return false;
  if ((navigator as Navigator & { standalone?: boolean }).standalone === true) {
    return true;
  }
  return window.matchMedia?.(STANDALONE_QUERY).matches === true;
}

function subscribe(onChange: () => void): () => void {
  if (typeof window === "undefined" || !window.matchMedia) return () => {};
  const query = window.matchMedia(STANDALONE_QUERY);
  query.addEventListener("change", onChange);
  return () => query.removeEventListener("change", onChange);
}

/**
 * Render-time `isStandalonePwa()`. The server snapshot is `false`, so the first
 * client render matches the server HTML and the installed-app layout settles in
 * right after hydration.
 */
export function useIsStandalonePwa(): boolean {
  return useSyncExternalStore(subscribe, isStandalonePwa, () => false);
}

/**
 * True in a web app added to the home screen on iPhone or iPad. Only there does
 * opening a file strand the reader: iOS ignores `download` for PDFs and images
 * and replaces the app's only window with the file, and a second window it opens
 * has no way back. Installed apps elsewhere (desktop Chrome or Edge, Android)
 * download natively and can close extra windows, so they keep browser behavior.
 *
 * `navigator.standalone` is also true in a macOS Safari web app ("Add to Dock"),
 * which downloads natively too. Touch support tells iPhone and iPad (whose
 * Safari presents itself as a Mac) apart from a Mac, as in the landing page's
 * OS detection.
 */
export function isIosStandalonePwa(): boolean {
  if (typeof navigator === "undefined") return false;
  return (
    (navigator as Navigator & { standalone?: boolean }).standalone === true &&
    navigator.maxTouchPoints > 1
  );
}

// Both inputs are fixed for the lifetime of the page.
const noSubscribe = () => () => {};

/** Render-time `isIosStandalonePwa()`; `false` on the server, like `useIsStandalonePwa`. */
export function useIsIosStandalonePwa(): boolean {
  return useSyncExternalStore(noSubscribe, isIosStandalonePwa, () => false);
}
