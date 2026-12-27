"use client";

import { use, useEffect } from "react";
import { useQuery } from "@tanstack/react-query";
import { useRouter, usePathname } from "next/navigation";
import { WorkspaceSlugProvider, paths } from "@multica/core/paths";
import { workspaceBySlugOptions } from "@multica/core/workspace";
import { setCurrentWorkspace } from "@multica/core/platform";
import { useAuthStore } from "@multica/core/auth";
import { NoAccessPage } from "@multica/views/workspace/no-access-page";
import { AppShellSkeleton } from "@multica/views/layout";
import { useWorkspaceSeen } from "@multica/views/workspace/use-workspace-seen";
import { useDesktopHandoffNoticeStore } from "@multica/core/desktop-handoff";
import { workspaceSlugFromPathname } from "@/lib/workspace-slug-from-pathname";
import {
  buildCleanReturnPath,
  tryUnauthenticatedDesktopHandoff,
  useAuthenticatedDesktopAutoHandoff,
} from "@/platform/desktop-handoff";

export default function WorkspaceLayout({
  children,
  params,
}: {
  children: React.ReactNode;
  params: Promise<{ workspaceSlug: string }>;
}) {
  const { workspaceSlug } = use(params);
  const user = useAuthStore((s) => s.user);
  const isAuthLoading = useAuthStore((s) => s.isLoading);
  const loggedOut = useAuthStore((s) => s.loggedOut);
  const accessNotAllowed = useAuthStore((s) => s.accessNotAllowed);
  const router = useRouter();
  const pathname = usePathname();

  // Auto-handoff external detail links to Multica Desktop once auth settles
  // for signed-in visitors. Runs here so it starts in parallel with workspace
  // resolution instead of waiting for page content.
  useAuthenticatedDesktopAutoHandoff({
    userId: user?.id ?? null,
    isAuthLoading,
  });

  // Workspace routes require auth. If user is unauthenticated (initial visit
  // without a session, token expired, another tab logged out, etc.), bounce
  // to /login. Carry `next` (including query and `#comment-...`) unless the
  // user explicitly signed out or the account is not allowed, so switching
  // accounts does not redirect back to the previous user's page.
  useEffect(() => {
    if (isAuthLoading || user) return;
    if (loggedOut || accessNotAllowed) {
      useDesktopHandoffNoticeStore.getState().dismiss();
      router.replace(paths.login());
      return;
    }
    tryUnauthenticatedDesktopHandoff();
    const next = buildCleanReturnPath(pathname);
    router.replace(
      next ? `${paths.login()}?next=${encodeURIComponent(next)}` : paths.login(),
    );
  }, [isAuthLoading, user, loggedOut, accessNotAllowed, pathname, router]);

  // Hard onboarding gate. Authenticated user but onboarded_at NULL means
  // they bypassed /onboarding (typed the URL, deeplink, etc.). Redirect
  // back so the questionnaire + Step 3 finish. The reverse gate lives in
  // `apps/web/app/(auth)/onboarding/page.tsx` — onboarded users hitting
  // /onboarding bounce out to their workspace. Together those two effects
  // make `onboarded_at` the single source of truth for "may access /<slug>/*".
  useEffect(() => {
    if (user && user.onboarded_at == null) {
      router.replace(paths.onboarding());
    }
  }, [user, router]);

  // Resolve workspace by slug through the shared workspace-list query. A
  // warm auth bootstrap reuses its cache; a cold route fetches it directly.
  // Keep it disabled until identity has been verified.
  const { data: workspace } = useQuery({
    ...workspaceBySlugOptions(workspaceSlug),
    enabled: !!user,
  });

  // Sync routed workspace identity during render so the first child request has
  // the correct workspace header. Gate this global write on the live pathname:
  // App Router can retain old layouts whose rerenders would otherwise switch the
  // singleton and realtime connection back to a stale workspace.
  if (workspace && workspaceSlug === workspaceSlugFromPathname(pathname)) {
    setCurrentWorkspace(workspaceSlug, workspace.id);
  }

  // Cookie write (last_workspace_slug) — proxy reads it on next page load
  // to redirect unauthenticated-URL hits to the user's last workspace.
  useEffect(() => {
    if (!workspace || typeof document === "undefined") return;
    const oneYear = 60 * 60 * 24 * 365;
    const secure = location.protocol === "https:" ? "; Secure" : "";
    document.cookie = `last_workspace_slug=${encodeURIComponent(workspaceSlug)}; path=/; max-age=${oneYear}; SameSite=Lax${secure}`;
  }, [workspace, workspaceSlug]);

  // Remember whether this slug has resolved before. Used below to avoid
  // flashing NoAccessPage during active workspace removal (delete, leave,
  // or realtime eviction) — in those cases the caller is navigating away
  // and we just need to hold null briefly.
  const hasBeenSeen = useWorkspaceSeen(workspaceSlug, !!workspace);

  const loadingIndicator = <AppShellSkeleton />;

  if (isAuthLoading) return loadingIndicator;
  // Don't render children until workspace is resolved. useWorkspaceId()
  // throws when the list hasn't populated or the slug is unknown — gating
  // here makes that invariant hold for every descendant.
  // The selector returns undefined until the list has resolved, including
  // after an initial request failure. It returns null only when an
  // authoritative list does not contain this slug.
  if (workspace === undefined) return loadingIndicator;
  if (workspace === null) {
    // If we've resolved this slug before in this session, it was just
    // removed from our list (deleted/left/evicted). A navigate is almost
    // certainly in flight — render null to avoid a NoAccessPage flash.
    if (hasBeenSeen) return null;
    // Otherwise: the URL points at a workspace the user never had access
    // to. Show explicit feedback instead of silently redirecting. Doesn't
    // distinguish 404 vs 403 to avoid letting attackers enumerate slugs.
    return <NoAccessPage />;
  }

  return (
    <WorkspaceSlugProvider slug={workspaceSlug}>
      {children}
    </WorkspaceSlugProvider>
  );
}
