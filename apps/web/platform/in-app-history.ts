/**
 * Determine whether web navigation has a safe in-app back destination.
 * Use Navigation API entries for committed same-origin history. history.length
 * includes external entries, and counting router.push requests includes navigations
 * that may be replaced or abandoned. Return false when the browser cannot prove
 * a destination so callers use their fallback instead of leaving the app.
 */

/** Minimal shape of the Navigation API — not in TypeScript's DOM lib yet. */
type NavigationApi = { canGoBack: boolean };

/**
 * Whether a step back stays inside the app. `false` whenever the browser has
 * no Navigation API: the caller then navigates to its fallback, which is the
 * behaviour those browsers had before any of this existed.
 */
export function canGoBackInApp(): boolean {
  if (typeof window === "undefined") return false;
  const navigation = (window as { navigation?: unknown }).navigation as
    | NavigationApi
    | undefined;
  return navigation?.canGoBack === true;
}

export function pushWithReturnPath(path: string): void {
  const from = window.location.pathname;
  const to = new URL(path, window.location.href).href;
  // Next's native history integration updates useSearchParams for this
  // same-page navigation. The marker survives reload and history traversal.
  window.history.pushState({ multicaReturnPath: { from, to } }, "", to);
}

let returnPathBackPending = false;

export function backToReturnPath(path: string): boolean {
  const entry = window.history.state?.multicaReturnPath;
  if (entry?.from !== path || entry.to !== window.location.href) return false;
  // Consume repeated Back requests until this history traversal commits.
  if (returnPathBackPending) return true;
  returnPathBackPending = true;
  const finishTraversal = () => {
    returnPathBackPending = false;
    window.removeEventListener("popstate", finishTraversal);
    window.removeEventListener("pagehide", finishTraversal);
  };
  window.addEventListener("popstate", finishTraversal);
  // A cached document can be hidden before receiving a popstate.
  window.addEventListener("pagehide", finishTraversal);
  window.history.back();
  return true;
}
