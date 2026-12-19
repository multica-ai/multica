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

export interface DirectGithubStarGrant {
  readonly kind: "desktop" | "web_relay";
  readonly userId: string | null;
  readonly epoch: number;
  readonly probeToken?: string;
}

export interface DirectGithubStarProbeResult {
  status: GithubStarStatus;
  /**
   * Present only when `status === "not_starred"`. Each surface retains its own
   * grant from the probe it triggered and passes it explicitly to
   * `starDirectGithubRepo(grant)` so another surface's later probe can never
   * overwrite the target machine.
   */
  grant: DirectGithubStarGrant | null;
}

interface InFlightWebCheck {
  userId: string;
  epoch: number;
  promise: Promise<DirectGithubStarProbeResult>;
}

let sessionEpoch = 0;
let lastObservedUserId: string | null = null;
let webInFlightCheck: InFlightWebCheck | null = null;
let webLastUnavailable: { userId: string; epoch: number; at: number } | null = null;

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
function hasDesktopGithubStarBridge(): boolean {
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
 *
 * Returns a probe-scoped `grant` alongside `"not_starred"` so each UI surface
 * binds its later star click to the exact probe/machine it inspected.
 */
export async function checkDirectGithubStar(options?: {
  force?: boolean;
}): Promise<DirectGithubStarProbeResult> {
  const { userId, epoch } = syncSessionScope();
  if (useGithubStarLocalStore.getState().status === "starred") {
    return { status: "starred", grant: null };
  }

  const desktop = readDesktopGithubStarAPI();
  if (desktop?.checkGithubStar) {
    try {
      const result = await desktop.checkGithubStar();
      if (!isCurrentSession(userId, epoch)) {
        return { status: "unavailable", grant: null };
      }
      const status = normalizeStatus(result?.status);
      if (useGithubStarLocalStore.getState().status === "starred") {
        return { status: "starred", grant: null };
      }
      useGithubStarLocalStore.getState().setStatus(status);
      return {
        status,
        grant: status === "not_starred" ? { kind: "desktop", userId, epoch } : null,
      };
    } catch {
      if (
        isCurrentSession(userId, epoch) &&
        useGithubStarLocalStore.getState().status !== "starred"
      ) {
        useGithubStarLocalStore.getState().setStatus("unavailable");
      }
      return { status: "unavailable", grant: null };
    }
  }

  if (!userId || !hasWebDaemonGithubStarRelay()) {
    return { status: "unavailable", grant: null };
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
    return { status: "unavailable", grant: null };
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
    promise: Promise.resolve({ status: "unavailable", grant: null }),
  };
  entry.promise = (async () => {
    try {
      const result = await api.checkGithubStarViaDaemon();
      if (!isCurrentSession(userId, epoch)) {
        return { status: "unavailable", grant: null } satisfies DirectGithubStarProbeResult;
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

      if (status === "unavailable") {
        webLastUnavailable = { userId, epoch, at: Date.now() };
      } else {
        webLastUnavailable = null;
      }

      // Never downgrade a confirmed starred status from a stale probe.
      if (useGithubStarLocalStore.getState().status === "starred") {
        return { status: "starred", grant: null } satisfies DirectGithubStarProbeResult;
      }
      useGithubStarLocalStore.getState().setStatus(status);
      return {
        status,
        grant:
          status === "not_starred" && probeToken
            ? { kind: "web_relay", userId, epoch, probeToken }
            : null,
      } satisfies DirectGithubStarProbeResult;
    } catch {
      if (isCurrentSession(userId, epoch)) {
        webLastUnavailable = { userId, epoch, at: Date.now() };
        if (useGithubStarLocalStore.getState().status !== "starred") {
          useGithubStarLocalStore.getState().setStatus("unavailable");
        }
      }
      return { status: "unavailable", grant: null } satisfies DirectGithubStarProbeResult;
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
 * Attempts a 1-click local GitHub star using the caller's own probe grant.
 * Returns true only on confirmed boolean success within the same signed-in
 * session; never falls back to another surface's grant or another machine.
 */
export async function starDirectGithubRepo(
  grant: DirectGithubStarGrant | null,
): Promise<boolean> {
  const { userId, epoch } = syncSessionScope();
  if (!grant || grant.userId !== userId || grant.epoch !== epoch) {
    return false;
  }

  if (grant.kind === "desktop") {
    const desktop = readDesktopGithubStarAPI();
    if (!desktop?.starGithubRepo) {
      return false;
    }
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

  if (!userId || !hasWebDaemonGithubStarRelay() || !grant.probeToken) {
    return false;
  }

  try {
    const result = await api.starGithubRepoViaDaemon(grant.probeToken);
    if (!isCurrentSession(userId, epoch)) {
      return false;
    }
    if (result?.ok === true) {
      webLastUnavailable = null;
      useGithubStarLocalStore.getState().setStatus("starred");
      return true;
    }
    return false;
  } catch {
    return false;
  }
}
