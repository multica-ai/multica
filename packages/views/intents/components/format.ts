/** Whole minutes, hours or days since `iso`, the largest unit that is at least 1. */
export function elapsedParts(iso: string, now: number = Date.now()): { unit: "minutes" | "hours" | "days"; n: number } | null {
  const then = Date.parse(iso);
  if (!Number.isFinite(then)) return null;
  const minutes = Math.max(0, Math.floor((now - then) / 60_000));
  if (minutes < 60) return { unit: "minutes", n: minutes };
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return { unit: "hours", n: hours };
  return { unit: "days", n: Math.floor(hours / 24) };
}

/** A token count as a short figure: 950, 12.4K, 3.1M. */
export function compactNumber(value: number, locale?: string): string {
  return new Intl.NumberFormat(locale, { notation: "compact", maximumFractionDigits: 1 }).format(value);
}
