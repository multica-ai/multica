"use client";

import {
  useGithubStarLocalStore,
  type GithubStarStatus,
} from "@multica/core/star-prompt";

export { useGithubStarLocalStore, type GithubStarStatus };

interface DesktopGithubStarAPI {
  checkGithubStar?: () => Promise<{ status: GithubStarStatus }>;
  starGithubRepo?: () => Promise<{ ok: boolean }>;
}

function readDesktopGithubStarAPI(): DesktopGithubStarAPI | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { desktopAPI?: DesktopGithubStarAPI }).desktopAPI;
}

/** True when a direct 1-click GitHub star bridge is exposed in this runtime. */
export function hasDirectGithubStarBridge(): boolean {
  const api = readDesktopGithubStarAPI();
  return (
    typeof api?.checkGithubStar === "function" &&
    typeof api?.starGithubRepo === "function"
  );
}

/**
 * Probes whether the user's local GitHub CLI is authenticated and has already
 * starred Multica. Returns `"unavailable"` on web or when `gh` cannot determine
 * star state safely.
 */
export async function checkDirectGithubStar(): Promise<GithubStarStatus> {
  const api = readDesktopGithubStarAPI();
  if (!api?.checkGithubStar) {
    return "unavailable";
  }
  try {
    const result = await api.checkGithubStar();
    const status: GithubStarStatus =
      result?.status === "starred" || result?.status === "not_starred"
        ? result.status
        : "unavailable";
    useGithubStarLocalStore.getState().setStatus(status);
    return status;
  } catch {
    useGithubStarLocalStore.getState().setStatus("unavailable");
    return "unavailable";
  }
}

/**
 * Attempts a 1-click local GitHub star via the platform bridge.
 * Returns true only on confirmed success.
 */
export async function starDirectGithubRepo(): Promise<boolean> {
  const api = readDesktopGithubStarAPI();
  if (!api?.starGithubRepo) {
    return false;
  }
  try {
    const result = await api.starGithubRepo();
    if (result?.ok) {
      useGithubStarLocalStore.getState().setStatus("starred");
      return true;
    }
    return false;
  } catch {
    return false;
  }
}
