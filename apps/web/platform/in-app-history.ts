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

type ReturnPathMarker = { from: string; to: string };

function currentMarker(): ReturnPathMarker | null {
  const entry = window.history.state?.multicaReturnPath as ReturnPathMarker | undefined;
  return entry && entry.to === window.location.href ? entry : null;
}

export function pushWithReturnPath(path: string): void {
  const from = window.location.pathname;
  const to = new URL(path, window.location.href).href;
  // Next's native history integration updates useSearchParams for this
  // same-page navigation. The marker survives reload and history traversal.
  window.history.pushState({ multicaReturnPath: { from, to } }, "", to);
}

/**
 * The path and query of the current entry when it was pushed from `from`
 * (see `pushWithReturnPath`), otherwise null. Lets a page tell two entries
 * with the same URL apart, such as a list and a new draft opened over it.
 */
export function returnEntryPath(from: string): string | null {
  const entry = currentMarker();
  if (entry?.from !== from) return null;
  const url = new URL(entry.to);
  return url.pathname + url.search;
}

/**
 * Replace the current entry's URL and keep its return path. Returns false,
 * changing nothing, when the current entry has none.
 */
export function replaceReturnEntry(path: string): boolean {
  const entry = currentMarker();
  if (!entry) return false;
  const to = new URL(path, window.location.href).href;
  window.history.replaceState({ multicaReturnPath: { from: entry.from, to } }, "", to);
  return true;
}

// The entry the last history traversal landed on, so a page does not rewrite
// history the user is stepping through. Keyed by Navigation API entry when the
// browser has it, else by URL.
let traversedTo: string | null = null;
function entryKey(): string {
  const navigation = (window as { navigation?: { currentEntry?: { key?: string } } }).navigation;
  return navigation?.currentEntry?.key ?? window.location.href;
}
if (typeof window !== "undefined") {
  window.addEventListener("popstate", () => {
    traversedTo = entryKey();
    dropPendingSeed();
  });
}

// Browsers flag an entry that `pushState` adds without the person's
// activation, and their own Back and back swipe skip flagged entries: Safari
// walks back past them to the first unflagged entry and one further, so the
// list pushed under a conversation by a page load is skipped along with it.
// The seed is therefore written with an activation: at once when the page has
// one, else inside the person's first tap, click or key on that same entry.

/** Minimal shape of `navigator.userActivation`, which older DOM libs lack. */
type UserActivation = { isActive: boolean };

function userActivation(): UserActivation | undefined {
  return (navigator as { userActivation?: UserActivation }).userActivation;
}

// Activation-triggering input: a key (not Escape), a mouse press, and a touch
// or pen lifting off; the click that follows a tap as well, for an engine
// that grants a touch its activation there.
const ACTIVATION_EVENTS = ["keydown", "pointerdown", "pointerup", "touchend", "click"] as const;

function triggersActivation(event: Event): boolean {
  if (!event.isTrusted) return false;
  switch (event.type) {
    case "keydown":
      return (event as KeyboardEvent).key !== "Escape";
    case "pointerdown":
      return (event as PointerEvent).pointerType === "mouse";
    case "pointerup":
      return (event as PointerEvent).pointerType !== "mouse";
    default:
      return true;
  }
}

type PendingSeed = { from: string; key: string; href: string; length: number };
let pendingSeed: PendingSeed | null = null;

function writeSeed(from: string): void {
  const to = window.location.href;
  // Both writes land in one task, so the router commits only the final URL.
  window.history.replaceState(null, "", from);
  window.history.pushState({ multicaReturnPath: { from, to } }, "", to);
}

function onActivation(event: Event): void {
  const seed = pendingSeed;
  if (!seed || !triggersActivation(event)) return;
  // Activation is granted before the event is dispatched. Input the browser
  // does not count (the touch that ends a scroll) leaves the seed waiting.
  if (userActivation()?.isActive === false) return;
  dropPendingSeed();
  const sameEntry =
    entryKey() === seed.key &&
    window.location.href === seed.href &&
    window.history.length === seed.length;
  if (!sameEntry || currentMarker() || traversedTo === entryKey()) return;
  writeSeed(seed.from);
}

function dropPendingSeed(): void {
  if (!pendingSeed) return;
  pendingSeed = null;
  for (const type of ACTIVATION_EVENTS) {
    window.removeEventListener(type, onActivation, { capture: true });
  }
}

/**
 * Put `from` in history under the current entry, which then counts as pushed
 * from it: a page opened straight onto a detail (a link, a notification, a
 * new tab) gets its list as the step back. No-op when the current entry
 * already has a return path or was reached by Back or Forward.
 *
 * Without the person's activation the write waits for their first tap, click
 * or key, and happens only if the page is still on the same entry; a detail
 * left untouched steps back as it would without a seed. Returns a function
 * that drops a seed still waiting.
 */
export function seedReturnPath(from: string): () => void {
  dropPendingSeed();
  if (currentMarker() || traversedTo === entryKey()) return () => {};
  if (userActivation()?.isActive) {
    writeSeed(from);
    return () => {};
  }
  const seed: PendingSeed = {
    from,
    key: entryKey(),
    href: window.location.href,
    length: window.history.length,
  };
  pendingSeed = seed;
  for (const type of ACTIVATION_EVENTS) {
    window.addEventListener(type, onActivation, { capture: true, passive: true });
  }
  return () => {
    if (pendingSeed === seed) dropPendingSeed();
  };
}

/**
 * Record that the current entry was opened from `from`, when the page knows
 * the entry under it is `from` but something other than `pushWithReturnPath`
 * pushed it (a link followed from the list itself).
 */
export function markReturnPath(from: string): void {
  if (currentMarker() || traversedTo === entryKey()) return;
  window.history.replaceState(
    { multicaReturnPath: { from, to: window.location.href } },
    "",
    window.location.href,
  );
}

let returnPathBackPending = false;

export function backToReturnPath(path: string): boolean {
  const entry = currentMarker();
  if (entry?.from !== path) return false;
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
