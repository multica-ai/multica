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

interface InFlightWebCheck {
  userId: string;
  epoch: number;
  promise: Promise<GithubStarStatus>;
}

let sessionEpoch = 0;
let lastObservedUserId: string | null = null;
let webInFlightCheck: InFlightWebCheck | null = null;
let webLastUnavailable: { userId: string; epoch: number; at: number } | null = null;
let webProbeGrant: { userId: string; epoch: number; token: string } | null = null;

// Invalidate in-memory relay caches/grants whenever the local store is reset
// or the signed-in user changes (including A -> null -> A while a check is still
// in flight with status === null) so a new session never reuses an old one.
useGithubStarLocalStore.subscribe((state, prev) => {
  if (state.status === null && prev.status !== null) {
    bumpSessionEpoch(currentSignedInUserId());
  }
});
if (typeof useAuthStore.subscribe === "function") {
  useAuthStore.subscribe((state, prev) => {
    const nextUserId = state.user?.id ?? null;
    const prevUserId = prev.user?.id ?? null;
    if (nextUserId !== prevUserId) {
      bumpSessionEpoch(nextUserId);
    }
  });
}

function readDesktopGithubStarAPI(): DesktopGithubStarAPI | undefined {
  if (typeof window === "undefined") return undefined;
  return (window as unknown as { desktopAPI?: DesktopGithubStarAPI }).desktopAPI;
}

function currentSignedInUserId(): string | null {
  if (typeof useAuthStore.getState !== "function") return null;
  return useAuthStore.getState().user?.id ?? null;
}

function bumpSessionEpoch(userId: string | null): number {
  sessionEpoch += 1;
  lastObservedUserId = userId;
  webInFlightCheck = null;
  webLastUnavailable = null;
  webProbeGrant = null;
  return sessionEpoch;
}

function syncSessionScope(): { userId: string | null; epoch: number } {
  const userId = currentSignedInUserId();
  if (userId !== lastObservedUserId) {
    bumpSessionEpoch(userId);
  }
  return { userId, epoch: sessionEpoch };
}

function isCurrentSession(userId: string | null, epoch: number): boolean {
  return currentSignedInUserId() === userId && sessionEpoch === epoch;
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
  const { userId, epoch } = syncSessionScope();
  const desktop = readDesktopGithubStarAPI();
  if (desktop?.checkGithubStar) {
    try {
      const result = await desktop.checkGithubStar();
      if (!isCurrentSession(userId, epoch)) {
        return "unavailable";
      }
      const status = normalizeStatus(result?.status);
      if (useGithubStarLocalStore.getState().status === "starred") {
        return "starred";
      }
      useGithubStarLocalStore.getState().setStatus(status);
      return status;
    } catch {
      if (
        isCurrentSession(userId, epoch) &&
        useGithubStarLocalStore.getState().status !== "starred"
      ) {
        useGithubStarLocalStore.getState().setStatus("unavailable");
      }
      return "unavailable";
    }
  }

  if (!userId || !hasWebDaemonGithubStarRelay()) {
    return "unavailable";
  }

  const storeStatus = useGithubStarLocalStore.getState().status;
  if (
    !options?.force &&
    storeStatus === "unavailable" &&
    webLastUnavailable &&
    webLastUnavailable.userId === userId &&
    webLastUnavailable.epoch === epoch &&
    Date.now() - webLastUnavailable.at < WEB_UNAVAILABLE_COOLDOWN_MS
  ) {
    return "unavailable";
  }
  if (
    webInFlightCheck &&
    webInFlightCheck.userId === userId &&
    webInFlightCheck.epoch === epoch
  ) {
    return webInFlightCheck.promise;
  }

  const entry: InFlightWebCheck = {
    userId,
    epoch,
    promise: Promise.resolve("unavailable"),
  };
  entry.promise = (async () => {
    try {
      const result = await api.checkGithubStarViaDaemon();
      if (!isCurrentSession(userId, epoch)) {
        return "unavailable" as const;
      }
      let status = normalizeStatus(result?.status);
      const probeToken =
        typeof result?.probe_token === "string" && result.probe_token.trim().length > 0
          ? result.probe_token.trim()
          : null;
      // On Web relay, "not_starred" must carry a server-issued probe_token
      // bound to the probed machine; without one, degrade to "unavailable".
      if (status === "not_starred" && !probeToken) {
        status = "unavailable";
      }

      if (status === "not_starred" && probeToken) {
        webProbeGrant = { userId, epoch, token: probeToken };
        webLastUnavailable = null;
      } else if (status === "unavailable") {
        webProbeGrant = null;
        webLastUnavailable = { userId, epoch, at: Date.now() };
      } else {
        webProbeGrant = null;
        webLastUnavailable = null;
      }

      // Never downgrade a confirmed starred status from a stale probe.
      if (useGithubStarLocalStore.getState().status === "starred") {
        return "starred" as const;
      }
      useGithubStarLocalStore.getState().setStatus(status);
      return status;
    } catch {
      if (isCurrentSession(userId, epoch)) {
        webProbeGrant = null;
        webLastUnavailable = { userId, epoch, at: Date.now() };
        if (useGithubStarLocalStore.getState().status !== "starred") {
          useGithubStarLocalStore.getState().setStatus("unavailable");
        }
      }
      return "unavailable" as const;
    } finally {
      if (webInFlightCheck === entry) {
        webInFlightCheck = null;
      }
    }
  })();

  webInFlightCheck = entry;
  return entry.promise;
}

/**
 * Attempts a 1-click local GitHub star via Desktop IPC or Web's personal
 * online local daemon relay. Returns true only on confirmed boolean success
 * within the same signed-in session.
 */
export async function starDirectGithubRepo(): Promise<boolean> {
  const { userId, epoch } = syncSessionScope();
  const desktop = readDesktopGithubStarAPI();
  if (desktop?.starGithubRepo) {
    try {
      const result = await desktop.starGithubRepo();
      if (!isCurrentSession(userId, epoch)) {
        return false;
      }
      if (result?.ok === true) {
        useGithubStarLocalStore.getState().setStatus("starred");
        return true;
      }
      return false;
    } catch {
      return false;
    }
  }

  if (!userId || !hasWebDaemonGithubStarRelay()) {
    return false;
  }
  const grant = webProbeGrant;
  if (!grant || grant.userId !== userId || grant.epoch !== epoch || !grant.token) {
    return false;
  }

  try {
    const result = await api.starGithubRepoViaDaemon(grant.token);
    if (!isCurrentSession(userId, epoch)) {
      return false;
    }
    if (result?.ok === true) {
      webProbeGrant = null;
      webLastUnavailable = null;
      useGithubStarLocalStore.getState().setStatus("starred");
      return true;
    }
    return false;
  } catch {
    return false;
  }
}
