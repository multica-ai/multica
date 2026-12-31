"use client";

import { Suspense, useEffect, useSyncExternalStore } from "react";
import { useRouter, usePathname, useSearchParams } from "next/navigation";
import { PrefetchKind } from "next/dist/client/components/router-reducer/router-reducer-types";
import {
  NavigationProvider,
  type NavigationAdapter,
} from "@multica/views/navigation";
import {
  buildDesktopDeepLinkUrl,
  confirmDesktopInstallation,
  isDesktopOS,
  launchDesktopDeepLink,
  parseDesktopHandoffTarget,
} from "@multica/core/desktop-handoff";
import { detectWebOS } from "./client-os";
import {
  backToReturnPath,
  canGoBackInApp,
  pushWithReturnPath,
  replaceReturnEntry,
  returnEntryPath,
} from "./in-app-history";
import { withBasePath, withoutBasePath } from "@/lib/base-path";

/**
 * Web half of the `multica:navigate` bridge — the event shared content
 * (comments, chat, issue descriptions) fires when a link resolves to an in-app
 * destination. A plain click ("push") is a router push in place. A modifier
 * click normally never reaches here on web — real anchors leave it to the
 * browser — but the editor must intercept every click (contenteditable
 * anchors don't navigate natively), and for those `window.open` is the
 * closest the web can get: JS cannot open a background tab, so both tab
 * dispositions land as a foreground browser tab.
 */
function useInternalLinkHandler(router: ReturnType<typeof useRouter>) {
  useEffect(() => {
    const handler = (e: Event) => {
      const detail = (
        e as CustomEvent<{ path?: string; disposition?: string }>
      ).detail;
      const path = detail?.path;
      if (!path) return;
      if (
        detail?.disposition === "background-tab" ||
        detail?.disposition === "foreground-tab"
      ) {
        window.open(
          window.location.origin + withBasePath(path),
          "_blank",
          "noopener",
        );
        return;
      }
      router.push(path);
    };
    window.addEventListener("multica:navigate", handler);
    return () => window.removeEventListener("multica:navigate", handler);
  }, [router]);
}

/**
 * The fragment is client-only state Next.js never surfaces: `usePathname()`
 * drops it, and a `router.replace("/x#y")` mutates `window.location` without
 * a render of its own. Reading it through an external store re-reads the URL
 * on every render and re-renders on the events that change it behind React's
 * back, so `adapter.hash` is never a stale copy.
 */
function subscribeToHash(onStoreChange: () => void): () => void {
  window.addEventListener("hashchange", onStoreChange);
  window.addEventListener("popstate", onStoreChange);
  return () => {
    window.removeEventListener("hashchange", onStoreChange);
    window.removeEventListener("popstate", onStoreChange);
  };
}

/**
 * Whether `path` is the page on screen, whatever its query or fragment.
 * Compared with the live location, which a render's `pathname` can trail.
 */
function isCurrentPage(path: string): boolean {
  const { href, origin, pathname } = window.location;
  const target = new URL(withBasePath(path), href);
  return target.origin === origin && target.pathname === pathname;
}

/**
 * Whether `path` is the page on screen with a different query. Workspace pages
 * are client components that read the query through `useSearchParams`, so the
 * server has nothing new to send for one: the History API moves the URL without
 * a route payload request, and Next.js syncs it into its own router state.
 * A target with a fragment stays with the router, which scrolls to it.
 */
function changesOnlyQuery(path: string): boolean {
  const { href, search } = window.location;
  const target = new URL(path, href);
  return isCurrentPage(path) && target.search !== search && !target.hash;
}

/**
 * The return-path helpers use the History API, which works on browser URLs:
 * Next.js adds the base path only to its own router calls. Defined once so the
 * functions stay stable across renders for effects that depend on them.
 */
const returnPathNavigation = {
  pushWithReturnPath: (path) => pushWithReturnPath(withBasePath(path)),
  backToReturnPath: (path) => backToReturnPath(withBasePath(path)),
  returnEntryPath: (from) => {
    const path = returnEntryPath(withBasePath(from));
    return path === null ? null : withoutBasePath(path);
  },
  replaceReturnEntry: (path) => replaceReturnEntry(withBasePath(path)),
} satisfies Partial<NavigationAdapter>;

function NavigationProviderInner({
  children,
}: {
  children: React.ReactNode;
}) {
  const router = useRouter();
  const pathname = usePathname();
  const searchParams = useSearchParams();
  const hash = useSyncExternalStore(
    subscribeToHash,
    () => window.location.hash,
    () => "",
  );
  useInternalLinkHandler(router);

  const adapter: NavigationAdapter = {
    push: (path: string) => {
      if (changesOnlyQuery(path)) window.history.pushState(null, "", withBasePath(path));
      else router.push(path);
    },
    replace: (path: string) => {
      if (changesOnlyQuery(path)) window.history.replaceState(null, "", withBasePath(path));
      else router.replace(path);
    },
    back: router.back,
    forward: router.forward,
    canGoBack: canGoBackInApp,
    ...returnPathNavigation,
    pathname,
    searchParams: new URLSearchParams(searchParams.toString()),
    hash,
    getShareableUrl: (path: string) => {
      if (typeof window === "undefined" || !path.startsWith("/")) return path;
      return window.location.origin + withBasePath(path);
    },
    resolveHref: withBasePath,
    openInDesktop: (path: string) => {
      const target = parseDesktopHandoffTarget(path);
      if (!target) return;
      const deepLink = buildDesktopDeepLinkUrl(
        { ...target, path: withBasePath(target.path) },
        window.location.origin,
      );
      if (!deepLink) return;
      const os = detectWebOS();
      if (isDesktopOS(os)) {
        confirmDesktopInstallation({
          os,
          kind: target.kind,
          source: "open_click",
        });
      }
      launchDesktopDeepLink(deepLink);
    },
    // router.prefetch is a no-op in dev mode by Next.js design; in production
    // it warms the RSC payload + route chunk so the next push() commits with
    // no network round-trip. Safe to call repeatedly — Next dedupes internally.
    // FULL: workspace routes are dynamic, and the default prefetch stops at
    // their loading boundary, leaving the click to fetch the rest. Their
    // payload is a small client-component shell, so take all of it (MUL-9538).
    // The page on screen has nothing left to warm: its payload does not depend
    // on the query, so hovering the open Inbox row must not fetch it.
    prefetch: (path: string) => {
      if (isCurrentPage(path)) return;
      router.prefetch(path, { kind: PrefetchKind.FULL });
    },
  };

  return <NavigationProvider value={adapter}>{children}</NavigationProvider>;
}

export function WebNavigationProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <Suspense>
      <NavigationProviderInner>{children}</NavigationProviderInner>
    </Suspense>
  );
}
