/**
 * The read watermark is the newest server write time, in Unix milliseconds,
 * this client has seen: from the `X-Multica-Write-At` header on write responses
 * and the `ts` field on realtime events. Every request carries it as
 * `X-Multica-Read-After`, so the server serves a read from a database replica
 * only once that replica holds every write the client already knows about. A
 * refetch triggered by a write then never returns the state before that write.
 *
 * One value per JavaScript context (a web tab, or a desktop window's tabs). It
 * is not persisted: a fresh context has seen no writes, so 0 is correct.
 */

export const WRITE_AT_HEADER = "X-Multica-Write-At";
export const READ_AFTER_HEADER = "X-Multica-Read-After";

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

export function resetReadWatermarkForTests(): void {
  watermark = 0;
}
