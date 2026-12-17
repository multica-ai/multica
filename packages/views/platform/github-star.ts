"use client";

import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import {
  useGithubStarLocalStore,
  type GithubStarStatus,
} from "@multica/core/star-prompt";

export { useGithubStarLocalStore, type GithubStarStatus };

interface DesktopGithubStarAPI {
  checkGithubStar?: () => Promise<{ status: GithubStarStatus }>;
  starGithubRepo?: () => Promise<{ ok: boolean }>;
}

const WEB_UNAVAILABLE_COOLDOWN_MS = 60_000;

let webInFlightCheck: Promise<GithubStarStatus> | null = null;
let webLastUnavailable: { userId: string; at: number } | null = null;

function readDesktopGithubStarAPI(): DesktopGithubStarAPI | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { desktopAPI?: DesktopGithubStarAPI }).desktopAPI;
}

function currentSignedInUserId(): string | null {
  if (typeof useAuthStore.getState !== "function") return null;
  return useAuthStore.getState().user?.id ?? null;
}

/** True when Electron's local `gh` IPC bridge is available directly in this shell. */
export function hasDesktopGithubStarBridge(): boolean {
  const desktop = readDesktopGithubStarAPI();
  return (
    typeof desktop?.checkGithubStar === "function" &&
    typeof desktop?.starGithubRepo === "function"
  );
}

function hasWebDaemonGithubStarRelay(): boolean {
  return (
    currentSignedInUserId() !== null &&
    typeof api?.checkGithubStarViaDaemon === "function" &&
    typeof api?.starGithubRepoViaDaemon === "function"
  );
}

/**
 * True when this runtime can attempt a 1-click GitHub star — either via
 * Desktop's local `gh` IPC bridge or via Web's personal online local daemon relay.
 */
export function hasDirectGithubStarBridge(): boolean {
  return hasDesktopGithubStarBridge() || hasWebDaemonGithubStarRelay();
}

function normalizeStatus(raw: unknown): GithubStarStatus {
  if (raw === "starred" || raw === "not_starred") {
    return raw;
  }
  return "unavailable";
}

/**
 * Probes whether the user's local GitHub CLI is authenticated and has already
 * starred Multica. Prefers Desktop IPC directly; on Web, relays through the
 * signed-in user's own online local daemon (returning `"unavailable"` cleanly
 * when no personal local daemon is online).
 */
export async function checkDirectGithubStar(options?: {
  force?: boolean;
}): Promise<GithubStarStatus> {
  const desktop = readDesktopGithubStarAPI();
  if (desktop?.checkGithubStar) {
    try {
      const result = await desktop.checkGithubStar();
      const status = normalizeStatus(result?.status);
      useGithubStarLocalStore.getState().setStatus(status);
      return status;
    } catch {
      useGithubStarLocalStore.getState().setStatus("unavailable");
      return "unavailable";
    }
  }

  const userId = currentSignedInUserId();
  if (!userId || !hasWebDaemonGithubStarRelay()) {
    return "unavailable";
  }

  // Reset cooldown when the store was reset (e.g. logout/account switch) or user changed.
  const storeStatus = useGithubStarLocalStore.getState().status;
  if (storeStatus === null || webLastUnavailable?.userId !== userId) {
    webLastUnavailable = null;
  }
  if (
    !options?.force &&
    storeStatus === "unavailable" &&
    webLastUnavailable &&
    Date.now() - webLastUnavailable.at < WEB_UNAVAILABLE_COOLDOWN_MS
  ) {
    return "unavailable";
  }
  if (webInFlightCheck) {
    return webInFlightCheck;
  }

  webInFlightCheck = (async () => {
    try {
      const result = await api.checkGithubStarViaDaemon();
      const status = normalizeStatus(result?.status);
      // Ignore stale probe results if the signed-in user changed mid-flight.
      if (currentSignedInUserId() !== userId) {
        return "unavailable" as const;
      }
      if (status === "unavailable") {
        webLastUnavailable = { userId, at: Date.now() };
      } else {
        webLastUnavailable = null;
      }
      // Never downgrade a confirmed starred status from a stale probe.
      if (useGithubStarLocalStore.getState().status === "starred") {
        return "starred" as const;
      }
      useGithubStarLocalStore.getState().setStatus(status);
      return status;
    } catch {
      if (currentSignedInUserId() === userId) {
        webLastUnavailable = { userId, at: Date.now() };
        if (useGithubStarLocalStore.getState().status !== "starred") {
          useGithubStarLocalStore.getState().setStatus("unavailable");
        }
      }
      return "unavailable" as const;
    } finally {
      webInFlightCheck = null;
    }
  })();

  return webInFlightCheck;
}

/**
 * Attempts a 1-click local GitHub star via Desktop IPC or Web's personal
 * online local daemon relay. Returns true only on confirmed success.
 */
export async function starDirectGithubRepo(): Promise<boolean> {
  const desktop = readDesktopGithubStarAPI();
  if (desktop?.starGithubRepo) {
    try {
      const result = await desktop.starGithubRepo();
      if (result?.ok) {
        useGithubStarLocalStore.getState().setStatus("starred");
        return true;
      }
      return false;
    } catch {
      return false;
    }
  }

  const userId = currentSignedInUserId();
  if (!userId || !hasWebDaemonGithubStarRelay()) {
    return false;
  }
  try {
    const result = await api.starGithubRepoViaDaemon();
    if (result?.ok) {
      if (currentSignedInUserId() === userId) {
        webLastUnavailable = null;
        useGithubStarLocalStore.getState().setStatus("starred");
      }
      return true;
    }
    return false;
  } catch {
    return false;
  }
}
