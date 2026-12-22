// Turn a console line from the preview guest into a grab report.
//
// The guest script cannot hand the renderer an object — the two worlds share
// nothing — so it logs one line prefixed with GRAB_REPORT_PREFIX. Everything
// else the page logs is ignored, and a malformed line is dropped rather than
// thrown: the page is untrusted and can log whatever it likes.

import { GRAB_REPORT_PREFIX } from "./grab-script";

export type GrabReport =
  | { type: "selected"; payload: unknown }
  | { type: "badge"; id: string; x: number; y: number }
  | { type: "exited" }
  | { type: "error"; reason: string };

export function parseGrabReport(message: string): GrabReport | null {
  if (!message.startsWith(GRAB_REPORT_PREFIX)) return null;
  try {
    const parsed: unknown = JSON.parse(message.slice(GRAB_REPORT_PREFIX.length));
    if (!parsed || typeof parsed !== "object") return null;
    const type = (parsed as { type?: unknown }).type;
    if (type === "selected") return { type: "selected", payload: (parsed as { payload?: unknown }).payload };
    if (type === "exited") return { type: "exited" };
    if (type === "badge") {
      const { id, x, y } = parsed as { id?: unknown; x?: unknown; y?: unknown };
      if (typeof id !== "string" || id.length > 100 || typeof x !== "number" || typeof y !== "number" || !Number.isFinite(x) || !Number.isFinite(y)) return null;
      return { type: "badge", id, x: Math.max(0, Math.min(x, 20000)), y: Math.max(0, Math.min(y, 20000)) };
    }
    if (type === "error") {
      const reason = (parsed as { reason?: unknown }).reason;
      return { type: "error", reason: typeof reason === "string" ? reason : "unknown" };
    }
    return null;
  } catch {
    return null;
  }
}
