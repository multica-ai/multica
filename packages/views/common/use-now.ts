import { useSyncExternalStore } from "react";

const MINUTE_MS = 60_000;

// One shared clock for every relative timestamp on screen: a table shows
// dozens of "5m ago" cells, and each running its own interval would wake the
// page once per cell. The interval runs only while something subscribes.
let now = Date.now();
let timer: ReturnType<typeof setInterval> | null = null;
const listeners = new Set<() => void>();

function subscribe(listener: () => void) {
  listeners.add(listener);
  if (timer === null) {
    // The first subscriber after an idle stretch reads the clock fresh: the
    // last snapshot may be up to a minute old, and the next tick is a full
    // minute away. React re-reads the snapshot after subscribing.
    now = Date.now();
    timer = setInterval(() => {
      now = Date.now();
      listeners.forEach((notify) => notify());
    }, MINUTE_MS);
  }
  return () => {
    listeners.delete(listener);
    if (listeners.size === 0 && timer !== null) {
      clearInterval(timer);
      timer = null;
    }
  };
}

// Stable between ticks, as useSyncExternalStore requires, but never more than
// a minute old: the first reader after an idle stretch (nothing subscribed, or
// a background tab whose interval was throttled, a clock set back) gets the
// current time.
function getSnapshot() {
  if (Math.abs(Date.now() - now) >= MINUTE_MS) now = Date.now();
  return now;
}

/** Wall clock in ms, re-read once a minute so "just now" ages on its own. */
export function useMinuteNow(): number {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot);
}
