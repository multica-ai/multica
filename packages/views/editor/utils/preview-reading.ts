const PREFIX = "multica:attachment-preview:reading:v1:";
const TTL = 12 * 60 * 60 * 1000;
const MAX_ENTRIES = 50;
export const MAX_TABLES = 8;

export interface ReadingPosition {
  x: number;
  y: number;
  z: number;
  tw: number[];
}

export function readingKey(workspaceId: string | null, attachmentId: string) {
  return PREFIX + (workspaceId || "none") + ":" + attachmentId;
}

export function clampZoom(z: number) {
  return Math.min(3, Math.max(0.5, z));
}

function offset(value: unknown): value is number {
  return typeof value === "number" && Number.isFinite(value) && value >= 0;
}

function parse(raw: string | null, now: number) {
  if (!raw) return null;
  try {
    const data = JSON.parse(raw);
    if (
      data?.v !== 1 ||
      !offset(data.t) ||
      data.t > now ||
      now - data.t >= TTL ||
      !offset(data.x) ||
      !offset(data.y) ||
      !Number.isFinite(data.z) ||
      !Array.isArray(data.tw) ||
      data.tw.length > MAX_TABLES ||
      !data.tw.every(offset)
    )
      return null;
    return { t: data.t, x: data.x, y: data.y, z: clampZoom(data.z), tw: data.tw as number[] };
  } catch {
    return null;
  }
}

export function readPosition(key: string): ReadingPosition | null {
  try {
    return parse(window.sessionStorage.getItem(key), Date.now());
  } catch {
    return null;
  }
}

export function savePosition(key: string, { x, y, z, tw }: ReadingPosition) {
  try {
    const storage = window.sessionStorage;
    const t = Date.now();
    const entries: { key: string; t: number }[] = [];
    for (let i = storage.length - 1; i >= 0; i--) {
      const name = storage.key(i);
      if (!name?.startsWith(PREFIX) || name === key) continue;
      const entry = parse(storage.getItem(name), t);
      if (entry) entries.push({ key: name, t: entry.t });
      else storage.removeItem(name);
    }
    entries.sort((a, b) => b.t - a.t);
    for (const entry of entries.slice(MAX_ENTRIES - 1)) storage.removeItem(entry.key);
    storage.setItem(key, JSON.stringify({ v: 1, t, y, x, z, tw }));
  } catch {
    // Storage may be unavailable or full. Reading and zooming still work.
  }
}
