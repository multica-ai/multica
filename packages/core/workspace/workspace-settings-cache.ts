// Merging a workspace write's result into the cached
// workspace list.
import type { Workspace } from "../types";

/**
 * Applies a workspace:updated event to the cached copy. Writes carry only a
 * second-precision updated_at, so an event cannot be ordered against another
 * event or against a save's own response: an older one may arrive last. The
 * event's settings are therefore not applied; when they differ from the
 * cached ones the caller refetches the list for the stored settings
 * (workspaceSettingsDiffer). Its other fields are taken, and fields only the
 * list endpoint returns (pinned_at) are kept.
 */
export function mergeWorkspaceUpdate(cached: Workspace, next: Workspace): Workspace {
  return { ...cached, ...next, settings: cached.settings };
}

/** Whether two settings objects differ, ignoring key order. */
export function workspaceSettingsDiffer(a: unknown, b: unknown): boolean {
  return stableJSON(a ?? {}) !== stableJSON(b ?? {});
}

function stableJSON(v: unknown): string {
  if (Array.isArray(v)) return `[${v.map(stableJSON).join(",")}]`;
  if (v && typeof v === "object") {
    const entries = Object.keys(v as Record<string, unknown>)
      .sort()
      .map((k) => `${JSON.stringify(k)}:${stableJSON((v as Record<string, unknown>)[k])}`);
    return `{${entries.join(",")}}`;
  }
  return JSON.stringify(v) ?? "null";
}

/** Sets one settings key of the cached workspace, leaving everything else. */
export function withWorkspaceSetting(ws: Workspace, key: string, value: unknown): Workspace {
  const settings = { ...(ws.settings ?? {}) };
  if (value === undefined || value === null) delete settings[key];
  else settings[key] = value;
  return { ...ws, settings };
}
