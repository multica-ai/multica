/**
 * The read watermark is the newest server write time, in Unix milliseconds,
 * this client has seen: from the `X-Multica-Write-At` header on write responses
 * and the `ts` field on realtime events. Reads the client refetches after
 * writes carry it as the `read_after` query parameter, so the server serves
 * them from a database replica only once that replica holds every write the
 * client already knows about. A refetch triggered by a write then never
 * returns the state before that write.
 *
 * A query parameter, not a header: a custom header needs a CORS preflight that
 * an API from before or after this change, on another origin, would reject.
 * Servers that do not know the parameter ignore it.
 *
 * One value per JavaScript context (a web tab, or a desktop window's tabs). It
 * is not persisted: a fresh context has seen no writes, so 0 is correct.
 */

export const WRITE_AT_HEADER = "X-Multica-Write-At";
export const READ_AFTER_PARAM = "read_after";

let watermark = 0;

/** Raises the watermark to a server write time; other values are ignored. */
export function observeWriteTime(value: unknown): void {
  const ms = typeof value === "string" && value.trim() !== "" ? Number(value) : value;
  if (typeof ms === "number" && Number.isFinite(ms) && ms > watermark) {
    watermark = Math.floor(ms);
  }
}

export function readWatermark(): number {
  return watermark;
}

/** Appends the current watermark to an API path. */
export function withReadAfter(path: string): string {
  const separator = path.includes("?") ? "&" : "?";
  return `${path}${separator}${READ_AFTER_PARAM}=${watermark}`;
}

export function resetReadWatermarkForTests(): void {
  watermark = 0;
}
