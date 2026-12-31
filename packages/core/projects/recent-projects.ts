import { defaultStorage } from "../platform/storage";
import type { Project } from "../types";
import { projectLastActivityAt } from "./activity";

const MAX_RECENT = 100;
const key = (userId: string, wsId: string) => `multica_recent_projects:${userId}:${wsId}`;

// Read on menu open and before writing so other tabs' picks count too. The
// older chat and command histories mix object types and aren't account scoped.
export function recentProjectIds(userId: string | undefined, wsId: string): string[] {
  if (!userId || !wsId) return [];
  try {
    const ids: unknown = JSON.parse(defaultStorage.getItem(key(userId, wsId)) ?? "[]");
    return Array.isArray(ids) ? ids.filter((id) => typeof id === "string") : [];
  } catch {
    return [];
  }
}

export function recordProjectUse(userId: string | undefined, wsId: string, id: string | null | undefined) {
  if (!userId || !wsId || !id) return;
  const ids = recentProjectIds(userId, wsId);
  if (ids[0] === id) return;
  const next = [id, ...ids.filter((prev) => prev !== id)].slice(0, MAX_RECENT);
  try {
    defaultStorage.setItem(key(userId, wsId), JSON.stringify(next));
  } catch {
    // Storage may be unavailable. Never interrupt a selection or a submit.
  }
}

/** Capture the order once per menu, without retaining the project objects. */
export function projectChoiceOrder(
  projects: readonly Pick<Project, "id" | "last_activity_at" | "updated_at">[],
  recent: readonly string[],
) {
  const rank = new Map(recent.map((id, index) => [id, index]));
  const activity = new Map(projects.map((p) => [p.id, Date.parse(projectLastActivityAt(p)) || 0]));
  return (a: Pick<Project, "id">, b: Pick<Project, "id">) =>
    (rank.get(a.id) ?? recent.length) - (rank.get(b.id) ?? recent.length) ||
    (activity.get(b.id) ?? 0) - (activity.get(a.id) ?? 0);
}
