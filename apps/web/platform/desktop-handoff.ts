"use client";

import { useEffect } from "react";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import {
  DESKTOP_CONFIRMATION_TTL_MS,
  buildDesktopDeepLinkUrl,
  canSilentlyAttemptUnconfirmedAutoOpen,
  confirmedDesktopSupportsKind,
  getConfirmedDesktop,
  getDesktopAutoOpenPreference,
  isDesktopOS,
  isSameDesktopHandoffPathname,
  launchDesktopDeepLink,
  parseDesktopHandoffTarget,
  stripOpenInWebParam,
  supportsDesktopDeepLinkKind,
  syncConfirmedDesktopVersion,
  useDesktopHandoffNoticeStore,
  type DesktopOS,
} from "@multica/core/desktop-handoff";
import { withBasePath, withoutBasePath } from "@/lib/base-path";
import { detectWebOS } from "./client-os";

type DesktopHandoffTarget = NonNullable<ReturnType<typeof parseDesktopHandoffTarget>>;

/** Desktop resolves the link against the app URL, so it must carry the base path. */
export function buildWebDesktopDeepLink(target: DesktopHandoffTarget): string | null {
  return buildDesktopDeepLinkUrl(
    { ...target, path: withBasePath(target.path) },
    window.location.origin,
  );
}

export const HANDLED_SESSION_STORAGE_KEY = "multica_desktop_handoff_handled";

interface InitialAppEntrySnapshot {
  alreadyHandled: boolean;
  hadStayInWebParam: boolean;
  navigationType: string;
  sameOriginReferrer: boolean;
  /** App paths, without the deployment base path. */
  initialPathname: string;
  cleanPath: string;
  /** Prevents duplicate triggers across StrictMode remounts or effect re-runs. */
  evaluationStarted: boolean;
}

let initialEntry: InitialAppEntrySnapshot | null = null;

/** Test helper: resets the per-document-load snapshot between test cases. */
export function resetInitialAppEntryForTests(): void {
  initialEntry = null;
}

function readNavigationType(): string {
  if (typeof performance === "undefined") return "navigate";
  try {
    const entries = performance.getEntriesByType?.("navigation");
    const first = entries?.[0] as PerformanceNavigationTiming | undefined;
    if (first && typeof first.type === "string" && first.type.length > 0) {
      return first.type;
    }
  } catch {
    // Fall through to legacy check.
  }
  const legacy = (
    performance as Performance & { navigation?: { type?: number } }
  ).navigation;
  if (legacy && typeof legacy.type === "number") {
    if (legacy.type === 0) return "navigate";
    if (legacy.type === 1) return "reload";
    if (legacy.type === 2) return "back_forward";
    return "other";
  }
  return "navigate";
}

function isSameOriginReferrer(referrer: string, origin: string): boolean {
  if (!referrer) return false;
  try {
    return new URL(referrer).origin === origin;
  } catch {
    return false;
  }
}

function isWithinLast30Days(isoTimestamp: string, now = Date.now()): boolean {
  const ts = Date.parse(isoTimestamp);
  if (!Number.isFinite(ts)) return false;
  const age = now - ts;
  return age >= -60_000 && age <= DESKTOP_CONFIRMATION_TTL_MS;
}

/**
 * Snapshot initial tab-entry signals once per JS document load and mark
 * `sessionStorage` handled immediately. Reloads, back/forward navigations,
 * and cross-origin OAuth returns in the same tab all see `alreadyHandled: true`.
 * Also strips the one-time `open_in_web` query param from the address bar.
 */
export function captureInitialAppEntry(): InitialAppEntrySnapshot | null {
  if (typeof window === "undefined") return null;
  if (initialEntry) return initialEntry;

  let alreadyHandled = false;
  try {
    alreadyHandled =
      window.sessionStorage.getItem(HANDLED_SESSION_STORAGE_KEY) === "1";
    window.sessionStorage.setItem(HANDLED_SESSION_STORAGE_KEY, "1");
  } catch {
    // If sessionStorage is blocked, treat as handled so we never loop-open.
    alreadyHandled = true;
  }

  const initialPathname = withoutBasePath(window.location.pathname);
  const rawPath =
    initialPathname + window.location.search + window.location.hash;
  const { path: cleanPath, hadParam: hadStayInWebParam } =
    stripOpenInWebParam(rawPath);
  if (hadStayInWebParam) {
    try {
      window.history.replaceState(window.history.state, "", withBasePath(cleanPath));
    } catch {
      // Ignore history mutation errors in restricted environments.
    }
  }

  initialEntry = {
    alreadyHandled,
    hadStayInWebParam,
    navigationType: readNavigationType(),
    sameOriginReferrer: isSameOriginReferrer(
      typeof document === "undefined" ? "" : document.referrer,
      window.location.origin,
    ),
    initialPathname,
    cleanPath,
    evaluationStarted: false,
  };
  return initialEntry;
}

/**
 * Build the current workspace return path (`pathname + search + hash`, minus
 * the one-time `open_in_web` param) for `/login?next=...`.
 */
export function buildCleanReturnPath(routedPathname: string): string {
  if (typeof window === "undefined") return routedPathname;
  const livePathname = withoutBasePath(window.location.pathname);
  const raw =
    livePathname === routedPathname
      ? livePathname + window.location.search + window.location.hash
      : routedPathname;
  return stripOpenInWebParam(raw).path;
}

interface CommonPreflightResult {
  entry: InitialAppEntrySnapshot;
  os: DesktopOS;
  target: DesktopHandoffTarget;
  deepLinkUrl: string;
}

function searchAndHashOf(path: string): string {
  const qIdx = path.indexOf("?");
  const hIdx = path.indexOf("#");
  if (qIdx === -1 && hIdx === -1) return "";
  if (qIdx === -1) return path.slice(hIdx);
  if (hIdx === -1) return path.slice(qIdx);
  return path.slice(Math.min(qIdx, hIdx));
}

function runCommonPreflight(): CommonPreflightResult | null {
  const entry = captureInitialAppEntry();
  if (!entry || entry.evaluationStarted) return null;
  if (entry.alreadyHandled) return null;
  if (entry.hadStayInWebParam) return null;
  if (entry.navigationType !== "navigate") return null;
  if (entry.sameOriginReferrer) return null;
  if (
    typeof document !== "undefined" &&
    document.visibilityState !== "visible"
  ) {
    return null;
  }
  if (!getDesktopAutoOpenPreference()) return null;

  const os = detectWebOS();
  if (!isDesktopOS(os)) return null;

  // Ensure the tab did not already SPA-navigate elsewhere while auth resolved,
  // allowing in-place canonical rewrites of the same issue (UUID → MUL-123).
  if (
    !isSameDesktopHandoffPathname(
      entry.initialPathname,
      withoutBasePath(window.location.pathname),
    )
  ) {
    return null;
  }

  const target = parseDesktopHandoffTarget(entry.cleanPath);
  if (!target) return null;

  const deepLinkUrl = buildWebDesktopDeepLink(target);
  if (!deepLinkUrl) return null;

  return { entry, os, target, deepLinkUrl };
}

/**
 * Synchronous unauthenticated auto-handoff check, called right before
 * WorkspaceLayout bounces a logged-out visitor to `/login?next=...`.
 */
export function tryUnauthenticatedDesktopHandoff(): boolean {
  const preflight = runCommonPreflight();
  if (!preflight) return false;

  const { entry, os, target, deepLinkUrl } = preflight;
  const confirmed = getConfirmedDesktop(os);
  if (!confirmed || !confirmedDesktopSupportsKind(confirmed, target.kind)) {
    entry.evaluationStarted = true;
    return false;
  }

  entry.evaluationStarted = true;
  useDesktopHandoffNoticeStore.getState().show({
    deepLinkUrl,
    kind: target.kind,
    sourcePath: target.path,
  });
  launchDesktopDeepLink(deepLinkUrl);
  return true;
}

/**
 * Workspace-layout hook that decides whether an external link arriving in a
 * fresh browser tab should automatically open in Multica Desktop.
 *
 * Runs at the `[workspaceSlug]/layout.tsx` boundary before workspace or page
 * content finishes loading. Unauthenticated visits are handled synchronously
 * right before the `/login?next=...` redirect via `tryUnauthenticatedDesktopHandoff`.
 */
export function useAuthenticatedDesktopAutoHandoff({
  userId,
  isAuthLoading,
}: {
  userId: string | null;
  isAuthLoading: boolean;
}): void {
  useEffect(() => {
    // Capture immediately on mount so the tab's first entry is recorded even
    // while auth is still settling.
    captureInitialAppEntry();
    if (isAuthLoading || !userId) return;

    const preflight = runCommonPreflight();
    if (!preflight) return;

    const { entry, os, target, deepLinkUrl } = preflight;
    const shouldAutoLaunch =
      canSilentlyAttemptUnconfirmedAutoOpen() ||
      getConfirmedDesktop(os) !== null;

    entry.evaluationStarted = true;
    void api
      .listRecentDesktopClients()
      .then((response) => {
        // Re-check live guards in case the user switched tabs, navigated,
        // disabled auto-open, or signed out while the request was in flight.
        if (
          typeof document !== "undefined" &&
          document.visibilityState !== "visible"
        ) {
          return;
        }
        if (!getDesktopAutoOpenPreference()) return;
        const currentPathname = withoutBasePath(window.location.pathname);
        if (
          !isSameDesktopHandoffPathname(entry.initialPathname, currentPathname)
        ) {
          return;
        }
        if (useAuthStore.getState().user?.id !== userId) return;

        const matchingOS = response.clients.find(
          (client) =>
            client.os === os && isWithinLast30Days(client.last_active_at),
        );
        if (!matchingOS) return;

        if (shouldAutoLaunch) {
          syncConfirmedDesktopVersion(os, matchingOS.version);
        }
        if (!supportsDesktopDeepLinkKind(matchingOS.version, target.kind)) {
          return;
        }

        const effectivePath =
          currentPathname === entry.initialPathname
            ? target.path
            : `${currentPathname}${searchAndHashOf(entry.cleanPath)}`;
        const effectiveTarget =
          parseDesktopHandoffTarget(effectivePath) ?? target;
        const effectiveDeepLinkUrl =
          buildWebDesktopDeepLink(effectiveTarget) ?? deepLinkUrl;

        if (!shouldAutoLaunch) {
          useDesktopHandoffNoticeStore.getState().show({
            deepLinkUrl: effectiveDeepLinkUrl,
            kind: effectiveTarget.kind,
            sourcePath: effectiveTarget.path,
            mode: "prompt",
            desktopVersion: matchingOS.version,
          });
          return;
        }

        useDesktopHandoffNoticeStore.getState().show({
          deepLinkUrl: effectiveDeepLinkUrl,
          kind: effectiveTarget.kind,
          sourcePath: effectiveTarget.path,
          mode: "opening",
          desktopVersion: matchingOS.version,
        });
        launchDesktopDeepLink(effectiveDeepLinkUrl);
      })
      .catch(() => {
        // Best-effort handoff: never interrupt loading the web page on error.
      });
  }, [isAuthLoading, userId]);
}
