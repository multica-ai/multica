import { api } from "../api";
import { useAuthStore } from "../auth";
import { defaultStorage } from "../platform/storage";
import { getCurrentSlug, getCurrentWsId } from "../platform/workspace-storage";

// Only the workspace Issues entry has a default. A project, My issues, or
// a late callback from a workspace we have left must never change it.
export function lastViewKey(containerKey: string): string | null {
  const wsId = getCurrentWsId();
  const slug = getCurrentSlug();
  if (!slug || !wsId || containerKey !== `${wsId}:workspace`) return null;
  const auth = useAuthStore.getState?.();
  if (auth?.status !== "authenticated" || !auth.user?.id) return null;
  const identity = JSON.stringify([api.getBaseUrl(), auth.user.id, wsId]);
  return `multica_last_issue_view:${slug}:${identity}`;
}

export function readLastView(key: string): string | null {
  try {
    return defaultStorage.getItem(key);
  } catch {
    return null;
  }
}

export function rememberView(key: string, id: string | null) {
  try {
    if (id) defaultStorage.setItem(key, id);
    else defaultStorage.removeItem(key);
  } catch {
    // Private browsing and quota errors must not break view selection.
  }
}
