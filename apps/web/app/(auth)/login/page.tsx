"use client";

import { Suspense, useEffect, useRef, useState } from "react";
import { useSearchParams, useRouter } from "next/navigation";
import { useQueryClient, type QueryClient } from "@tanstack/react-query";
import { sanitizeNextUrl, useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import {
  workspaceKeys,
  workspaceListOptions,
} from "@multica/core/workspace/queries";
import {
  paths,
  resolvePostAuthDestination,
  useHasOnboarded,
} from "@multica/core/paths";
import { api } from "@multica/core/api";
import type { Workspace } from "@multica/core/types";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { Loader2 } from "@multica/ui/icons";
import { CliCallbackError } from "@/features/auth/cli-callback-error";
import { setLoggedInCookie } from "@/features/auth/auth-cookie";
import { LoginDesktopHandoffCard } from "@/components/desktop-handoff-card";
import { detectWebOS } from "@/platform/client-os";
import {
  buildDesktopDeepLinkUrl,
  confirmDesktopInstallation,
  isDesktopOS,
  launchDesktopDeepLink,
  parseDesktopHandoffTarget,
  useDesktopHandoffNoticeStore,
} from "@multica/core/desktop-handoff";
import Link from "next/link";
import {
  LoginPage,
  validateCliCallback,
  buildDesktopCallbackUrl,
  type GoogleOAuthStateMetadata,
} from "@multica/views/auth";
import { useT } from "@multica/views/i18n";

/**
 * Pick where a logged-in user with no explicit `?next=` should land.
 * Un-onboarded users with pending invitations on their email get routed to
 * the batch /invitations page; everyone else falls through to the standard
 * resolver. A network blip on listMyInvitations is non-fatal — we fall
 * through rather than trap the user on an error screen.
 */
async function resolveLoggedInDestination(
  qc: QueryClient,
  hasOnboarded: boolean,
  workspaces: Workspace[],
): Promise<string> {
  if (!hasOnboarded) {
    try {
      const invites = await api.listMyInvitations();
      if (invites.length > 0) {
        qc.setQueryData(workspaceKeys.myInvitations(), invites);
        return paths.invitations();
      }
    } catch {
      // fall through
    }
  }
  return resolvePostAuthDestination(workspaces, hasOnboarded);
}

function LoginPageContent() {
  const router = useRouter();
  const qc = useQueryClient();
  const { t } = useT("auth");
  const googleClientId = useConfigStore((state) => state.googleClientId);
  const allowPrivateCliCallback = useConfigStore(
    (state) => state.allowPrivateCliCallback,
  );
  const configStatus = useConfigStore((state) => state.configStatus);
  // Self-hosted deployments can hide the official download entry.
  const officialLinksHidden = useConfigStore(
    (state) => state.publicLinks.officialLinksHidden,
  );
  const user = useAuthStore((s) => s.user);
  const isLoading = useAuthStore((s) => s.isLoading);
  const searchParams = useSearchParams();

  const cliCallbackRaw = searchParams.get("cli_callback");
  const cliState = searchParams.get("cli_state") || "";
  const isValidCliCallback =
    cliCallbackRaw !== null &&
    validateCliCallback(cliCallbackRaw, {
      allowPrivateIps: allowPrivateCliCallback,
    });
  const awaitingPrivateCliConfig =
    cliCallbackRaw !== null &&
    !isValidCliCallback &&
    (configStatus === "idle" || configStatus === "loading") &&
    validateCliCallback(cliCallbackRaw, { allowPrivateIps: true });
  const invalidCliCallback =
    cliCallbackRaw !== null && !isValidCliCallback && !awaitingPrivateCliConfig;
  const platform = searchParams.get("platform");
  const desktopNonce = searchParams.get("desktop_nonce") || "";
  const isDesktopHandoff = platform === "desktop" && cliCallbackRaw === null;
  // Desktop sent the person here because the sign-in they chose needs a
  // passkey, which its own window cannot use.
  const passkeyIntent =
    isDesktopHandoff && searchParams.get("method") === "passkey";
  // `next` carries a protected URL the user was originally headed to
  // (e.g. /invite/{id}). With URL-driven workspaces there is no legacy
  // "/issues" default — if `next` is absent we decide after login based on
  // the user's workspace list. Sanitize first so a crafted `?next=https://evil`
  // cannot bounce the user off-origin after a successful login.
  const nextUrl = sanitizeNextUrl(searchParams.get("next"));

  // The account this browser was already signed in to when the page settled:
  // false for none, null until that is known.
  const [arrivalUserId, setArrivalUserId] = useState<string | false | null>(
    null,
  );
  if (!isLoading && arrivalUserId === null) {
    setArrivalUserId(user?.id ?? false);
  }
  // What to do with a session that was already here when Desktop asked for a
  // passkey sign-in. It may belong to another account than the passkey the
  // person means to use, so it is handed to Desktop only once they say so:
  // "ask" shows whose it is, "switch" signs in again, "continue" hands over.
  // A session for any other account was signed in to on this page, and is
  // the person's choice already.
  const [existingSession, setExistingSession] = useState<
    "ask" | "switch" | "continue"
  >("ask");
  const holdsExistingSession =
    passkeyIntent &&
    existingSession !== "continue" &&
    typeof arrivalUserId === "string" &&
    user?.id === arrivalUserId;

  const [desktopToken, setDesktopToken] = useState<string | null>(null);
  const [desktopError, setDesktopError] = useState("");
  const [isDesktopBrowser, setIsDesktopBrowser] = useState(false);
  const desktopHandoffStartedRef = useRef(false);
  const hasOnboarded = useHasOnboarded();

  useEffect(() => {
    const os = detectWebOS();
    const desktop = isDesktopOS(os);
    setIsDesktopBrowser(desktop);
    if (desktop && isDesktopHandoff) {
      confirmDesktopInstallation({ os, source: "desktop_login" });
    }
  }, [isDesktopHandoff]);

  // Latched once auth has been observed settled as logged-out on this page.
  // Any `user` that appears afterwards came from the login form in this
  // session — not from an existing session found on arrival.
  const settledLoggedOutRef = useRef(false);

  // Already authenticated ON ARRIVAL — honor ?next= or fall back to first
  // workspace (or /onboarding if the user has none). Skip this entire path
  // when the user arrived to authorize the CLI.
  useEffect(() => {
    if (isLoading) return;
    if (!user) {
      settledLoggedOutRef.current = true;
      return;
    }
    if (cliCallbackRaw !== null) return;
    if (isDesktopHandoff) {
      if (holdsExistingSession) return;
      if (desktopHandoffStartedRef.current) return;
      desktopHandoffStartedRef.current = true;
      // Desktop opened the browser for login but the web session is already
      // authenticated — mint a bearer token from the cookie session and hand
      // it off via deep link instead of silently redirecting to the workspace.
      api
        .issueCliToken()
        .then(({ token }) => {
          setDesktopToken(token);
          window.location.href = buildDesktopCallbackUrl(token, desktopNonce);
        })
        .catch((err) => {
          setDesktopError(
            err instanceof Error
              ? err.message
              : t(($) => $.web.desktop_handoff.prepare_failed),
          );
        });
      return;
    }
    // Fresh form login (issue #5009): `user` was written by verifyCode while
    // handleVerify was still fetching the workspace list, so this effect used
    // to read the not-yet-seeded list cache and race handleSuccess with a
    // replace to /workspaces/new. handleSuccess owns post-login navigation;
    // this effect only serves visitors who arrived already authenticated.
    if (settledLoggedOutRef.current) return;
    if (nextUrl) {
      router.replace(nextUrl);
      return;
    }
    // Fetch instead of reading the cache: on a fresh page load the cache is
    // cold, and `getQueryData() ?? []` would misroute a user who does have
    // workspaces to /workspaces/new. On fetch failure fall back to [] —
    // same destination the cold-cache read produced, rather than trapping
    // the user on the login page.
    void qc
      .ensureQueryData(workspaceListOptions())
      .catch(() => [] as Workspace[])
      .then((list) => resolveLoggedInDestination(qc, hasOnboarded, list))
      .then((dest) => router.replace(dest));
  }, [
    isLoading,
    user,
    router,
    nextUrl,
    cliCallbackRaw,
    isDesktopHandoff,
    holdsExistingSession,
    desktopNonce,
    hasOnboarded,
    qc,
    t,
  ]);

  const handleSuccess = async () => {
    useDesktopHandoffNoticeStore.getState().dismiss();
    if (isDesktopHandoff) {
      // The effect above hands the session over. Signing in again to the
      // account that was already here is the person choosing it.
      if (holdsExistingSession) setExistingSession("continue");
      return;
    }
    // Read the latest user snapshot directly — the closure's `hasOnboarded`
    // was captured before login completed and would be stale here.
    const currentUser = useAuthStore.getState().user;
    const onboarded = currentUser?.onboarded_at != null;
    if (nextUrl) {
      router.push(nextUrl);
      return;
    }
    const list = qc.getQueryData<Workspace[]>(workspaceKeys.list()) ?? [];
    router.push(await resolveLoggedInDestination(qc, onboarded, list));
  };

  // Build Google OAuth state metadata: stored in browser sessionStorage bound
  // to a random CSRF token rather than placed in plaintext in the OAuth state
  // parameter.
  const googleStatePayload: GoogleOAuthStateMetadata = {
    ...(platform === "desktop" ? { platform: "desktop" as const } : {}),
    ...(platform === "desktop" && desktopNonce ? { desktopNonce } : {}),
    ...(passkeyIntent ? { desktopMethod: "passkey" as const } : {}),
    ...(nextUrl ? { next: nextUrl } : {}),
    ...(cliCallbackRaw && isValidCliCallback
      ? { cliCallback: cliCallbackRaw }
      : {}),
    ...(cliCallbackRaw && isValidCliCallback && cliState
      ? { cliState }
      : {}),
  };

  if (awaitingPrivateCliConfig) {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardContent className="flex justify-center py-8">
            <Loader2 className="h-6 w-6 animate-spin motion-reduce:animate-none text-muted-foreground" />
          </CardContent>
        </Card>
      </div>
    );
  }

  if (invalidCliCallback) return <CliCallbackError />;

  if (holdsExistingSession && existingSession === "ask" && user) {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardHeader className="text-center">
            <CardTitle className="text-display-sm">
              {t(($) => $.web.desktop_handoff.account_title)}
            </CardTitle>
            <CardDescription>
              {t(($) => $.web.desktop_handoff.account_description, {
                email: user.email,
              })}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <Button size="lg" onClick={() => setExistingSession("continue")}>
              {t(($) => $.web.desktop_handoff.account_continue)}
            </Button>
            <Button
              size="lg"
              variant="outline"
              onClick={() => setExistingSession("switch")}
            >
              {t(($) => $.cli.different_account)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  // While the desktop handoff is in progress (or has produced a token/error),
  // render a dedicated screen instead of flashing the login form or redirecting
  // away to a workspace page.
  if (isDesktopHandoff && user && !holdsExistingSession) {
    if (desktopError) {
      return (
        <div className="flex min-h-screen items-center justify-center">
          <Card className="w-full max-w-sm">
            <CardHeader className="text-center">
              <CardTitle className="text-display-sm">
                {t(($) => $.web.desktop_handoff.failed_title)}
              </CardTitle>
              <CardDescription>{desktopError}</CardDescription>
            </CardHeader>
          </Card>
        </div>
      );
    }
    return (
      <div className="flex min-h-screen items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardHeader className="text-center">
            <CardTitle className="text-display-sm">
              {t(($) => $.web.desktop_handoff.opening_title)}
            </CardTitle>
            <CardDescription>
              {desktopToken
                ? t(($) => $.web.desktop_handoff.opening_description)
                : t(($) => $.web.desktop_handoff.preparing)}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex justify-center">
            {desktopToken ? (
              <Button
                variant="outline"
                onClick={() => {
                  window.location.href = buildDesktopCallbackUrl(
                    desktopToken,
                    desktopNonce,
                  );
                }}
              >
                {t(($) => $.web.desktop_handoff.open_button)}
              </Button>
            ) : (
              <Loader2 className="h-6 w-6 animate-spin motion-reduce:animate-none text-muted-foreground" />
            )}
          </CardContent>
        </Card>
      </div>
    );
  }

  const nextDesktopTarget =
    isDesktopBrowser && nextUrl ? parseDesktopHandoffTarget(nextUrl) : null;

  const openNextTargetLabel = (() => {
    if (!nextDesktopTarget) return null;
    if (nextDesktopTarget.kind === "issue") {
      return nextDesktopTarget.displayIdentifier
        ? t(($) => $.web.open_in_desktop_target.issue_identifier, {
            identifier: nextDesktopTarget.displayIdentifier,
          })
        : t(($) => $.web.open_in_desktop_target.issue);
    }
    if (nextDesktopTarget.kind === "chat") {
      return t(($) => $.web.open_in_desktop_target.chat);
    }
    if (nextDesktopTarget.kind === "project") {
      return t(($) => $.web.open_in_desktop_target.project);
    }
    return t(($) => $.web.open_in_desktop_target.doc);
  })();

  const handleOpenNextInDesktop = () => {
    if (!nextDesktopTarget) return;
    const deepLink = buildDesktopDeepLinkUrl(
      nextDesktopTarget,
      window.location.origin,
    );
    if (!deepLink) return;
    const os = detectWebOS();
    if (isDesktopOS(os)) {
      confirmDesktopInstallation({
        os,
        kind: nextDesktopTarget.kind,
        source: "open_click",
      });
    }
    launchDesktopDeepLink(deepLink);
  };

  return (
    <>
      <LoginPage
        onSuccess={handleSuccess}
        google={
          googleClientId
            ? {
                clientId: googleClientId,
                redirectUri: `${window.location.origin}/auth/callback`,
                statePayload: googleStatePayload,
              }
            : undefined
        }
        cliCallback={
          cliCallbackRaw && isValidCliCallback
            ? { url: cliCallbackRaw, state: cliState }
            : undefined
        }
        onTokenObtained={setLoggedInCookie}
        extra={
          nextDesktopTarget && openNextTargetLabel ? (
            <span className="text-caption text-muted-foreground">
              {t(($) => $.web.have_desktop)}{" "}
              <button
                type="button"
                onClick={handleOpenNextInDesktop}
                className="cursor-pointer font-medium text-foreground underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring rounded-xs"
              >
                {openNextTargetLabel}
              </button>
            </span>
          ) : officialLinksHidden ? undefined : (
            <span className="text-caption text-muted-foreground">
              {t(($) => $.web.prefer_desktop)}{" "}
              <Link
                href="/download"
                className="font-medium text-foreground underline decoration-foreground/30 underline-offset-4 hover:decoration-foreground/70"
              >
                {t(($) => $.web.download)}
              </Link>
            </span>
          )
        }
      />
      <LoginDesktopHandoffCard />
    </>
  );
}

export default function Page() {
  return (
    <Suspense fallback={null}>
      <LoginPageContent />
    </Suspense>
  );
}
