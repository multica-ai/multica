"use client";

import { Suspense, useCallback, useEffect, useRef, useState } from "react";
import { useSearchParams, useRouter } from "next/navigation";
import { useQueryClient } from "@tanstack/react-query";
import { sanitizeNextUrl, useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { withBasePath } from "@/lib/base-path";
import { paths, resolvePostAuthDestination } from "@multica/core/paths";
import { api } from "@multica/core/api";
import { createLogger } from "@multica/core/logger";
import { twoFactorChallengeFromError } from "@multica/core/two-factor";
import type { TwoFactorChallenge, TwoFactorVerification, User } from "@multica/core/types";
import {
  CliAuthorizeCard,
  TwoFactorStep,
  validateCliCallback,
  redirectToCliCallback,
  peekGoogleOAuthState,
  consumeGoogleOAuthState,
  buildDesktopCallbackUrl,
} from "@multica/views/auth";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "@multica/views/i18n";
import { Loader2 } from "@multica/ui/icons";
import { CliCallbackError } from "@/features/auth/cli-callback-error";
import { setLoggedInCookie } from "@/features/auth/auth-cookie";
import { detectWebOS } from "@/platform/client-os";
import {
  confirmDesktopInstallation,
  isDesktopOS,
} from "@multica/core/desktop-handoff";
import { callbackErrorFrom, type CallbackError } from "./callback-error";

const authLogger = createLogger("auth.callback");

interface PendingCliAuth {
  token: string;
  email: string;
  callbackUrl: string;
  cliState: string;
}

interface DesktopHandoffState {
  token: string;
  nonce?: string;
}

/**
 * The account asked for a second step after the Google exchange. `flow` is
 * where this callback was headed, so answering the challenge ends in the same
 * place the exchange alone would have.
 */
interface PendingTwoFactor {
  challenge: TwoFactorChallenge;
  flow:
    | { kind: "cli"; callbackUrl: string; cliState: string }
    | { kind: "desktop"; nonce?: string; method?: "passkey" }
    | { kind: "web"; nextUrl: string | null };
}

/**
 * The sign-in page as the flow first opened it, so signing in again ends in
 * the same place: the CLI's callback, the Desktop app waiting on its nonce,
 * or the page the person was headed to. Everything in `flow` came out of the
 * OAuth state this page validated before the exchange.
 */
function loginUrlFor(flow: PendingTwoFactor["flow"]): string {
  const params = new URLSearchParams();
  if (flow.kind === "cli") {
    params.set("cli_callback", flow.callbackUrl);
    if (flow.cliState) params.set("cli_state", flow.cliState);
  } else if (flow.kind === "desktop") {
    params.set("platform", "desktop");
    if (flow.nonce) params.set("desktop_nonce", flow.nonce);
    // Without it the sign-in page would hand Desktop whatever session this
    // browser still has, which the person may already have turned down.
    if (flow.method) params.set("method", flow.method);
  } else if (flow.nextUrl) {
    params.set("next", flow.nextUrl);
  }
  const query = params.toString();
  return query ? `${paths.login()}?${query}` : paths.login();
}

function CallbackContent() {
  const { t } = useT("auth");
  const router = useRouter();
  const searchParams = useSearchParams();
  const qc = useQueryClient();
  const loginWithGoogle = useAuthStore((s) => s.loginWithGoogle);
  const completeTwoFactor = useAuthStore((s) => s.completeTwoFactor);
  const allowPrivateCliCallback = useConfigStore(
    (s) => s.allowPrivateCliCallback,
  );
  const configStatus = useConfigStore((s) => s.configStatus);
  const [error, setError] = useState<CallbackError | null>(null);
  const [desktopHandoff, setDesktopHandoff] =
    useState<DesktopHandoffState | null>(null);
  const [pendingCliAuth, setPendingCliAuth] = useState<PendingCliAuth | null>(
    null,
  );
  const [cliAuthorizing, setCliAuthorizing] = useState(false);
  const [twoFactor, setTwoFactor] = useState<PendingTwoFactor | null>(null);
  // Where "Back to sign in" leads once the second step has timed out.
  const [retryUrl, setRetryUrl] = useState<string | null>(null);
  // Single-use OAuth codes must only be exchanged once even if React StrictMode
  // re-invokes mount effects in development.
  const exchangedCodeRef = useRef<string | null>(null);

  // Where a web sign-in goes once there is a session, whether the Google
  // exchange alone produced it or the second step did.
  const continueWebLogin = useCallback(
    async (loggedInUser: User, nextUrl: string | null) => {
      const wsList = await api.listWorkspaces();
      qc.setQueryData(workspaceKeys.list(), wsList);
      const onboarded = loggedInUser.onboarded_at != null;

      // 1. nextUrl wins: a `next=/invite/<id>` always survives the OAuth
      //    round-trip — the user clicked a specific link and we should
      //    honor exactly that destination.
      if (nextUrl) {
        router.push(nextUrl);
        return;
      }

      // 2. Un-onboarded users may have pending invitations on their
      //    email even when no `next=` was carried (came from a fresh
      //    login on multica.ai instead of clicking the email link,
      //    or `state` was lost across the round-trip). Look them up by
      //    email and route to the batch /invitations page if any.
      //    Already-onboarded users skip this lookup — their new invites
      //    surface in the sidebar dropdown, not as a forced wall.
      if (!onboarded) {
        try {
          const invites = await api.listMyInvitations();
          if (invites.length > 0) {
            qc.setQueryData(workspaceKeys.myInvitations(), invites);
            router.push(paths.invitations());
            return;
          }
        } catch {
          // Network blip on the invite lookup is non-fatal — fall through
          // to the normal post-auth destination so the user isn't stuck
          // on a blank callback screen. Worst case they land on
          // /onboarding and the sidebar will surface invites later.
        }
      }

      // 3. Default: hand off to the resolver (onboarding for first-timers,
      //    first workspace for returning users, /workspaces/new for
      //    onboarded users with zero workspaces). Source-attribution
      //    backfill for onboarded users with no recorded source is
      //    handled by `<SourceBackfillModal />` inside the dashboard
      //    shell — not a route detour, so we route straight to dest.
      router.push(resolvePostAuthDestination(wsList, onboarded));
    },
    [qc, router],
  );

  useEffect(() => {
    const code = searchParams.get("code");
    const errorParam = searchParams.get("error");
    if (errorParam) {
      authLogger.warn("Google OAuth returned an error parameter", errorParam);
      setError(
        errorParam === "access_denied"
          ? { kind: "access_denied" }
          : { kind: "login_failed" },
      );
      return;
    }

    if (!code) {
      setError({ kind: "missing_code" });
      return;
    }

    if (exchangedCodeRef.current === code) {
      return;
    }

    const stateParam = searchParams.get("state");
    const peeked = peekGoogleOAuthState(stateParam);
    if (!peeked) {
      exchangedCodeRef.current = code;
      authLogger.warn("Google OAuth callback rejected due to missing or mismatched state");
      setError({ kind: "invalid_state" });
      return;
    }

    if (
      peeked.cliCallback &&
      !validateCliCallback(peeked.cliCallback, {
        allowPrivateIps: allowPrivateCliCallback,
      }) &&
      (configStatus === "idle" || configStatus === "loading") &&
      validateCliCallback(peeked.cliCallback, { allowPrivateIps: true })
    ) {
      return;
    }

    exchangedCodeRef.current = code;

    const oauthState = consumeGoogleOAuthState(stateParam);
    if (!oauthState) {
      authLogger.warn("Google OAuth callback state could not be consumed");
      setError({ kind: "invalid_state" });
      return;
    }

    const isDesktop = oauthState.platform === "desktop";
    const desktopNonce = oauthState.desktopNonce;
    const desktopMethod = oauthState.desktopMethod;
    const nextUrl = sanitizeNextUrl(oauthState.next ?? null);
    const cliCallback = oauthState.cliCallback ?? null;
    const cliState = oauthState.cliState ?? "";

    if (
      cliCallback !== null &&
      !validateCliCallback(cliCallback, {
        allowPrivateIps: allowPrivateCliCallback,
      })
    ) {
      setError({ kind: "invalid_cli_callback" });
      return;
    }

    const redirectUri = window.location.origin + withBasePath("/auth/callback");

    if (cliCallback) {
      // CLI login flow: exchange the Google code for a JWT, then require
      // explicit user confirmation showing the callback host before redirecting.
      api
        .googleLogin(code, redirectUri)
        .then(({ token, user }) => {
          setPendingCliAuth({
            token,
            email: user?.email ?? "",
            callbackUrl: cliCallback,
            cliState,
          });
        })
        .catch((err) => {
          const challenge = twoFactorChallengeFromError(err);
          if (challenge) {
            setTwoFactor({
              challenge,
              flow: { kind: "cli", callbackUrl: cliCallback, cliState },
            });
            return;
          }
          authLogger.error("CLI Google OAuth callback failed", err);
          setError(callbackErrorFrom(err));
        });
    } else if (isDesktop) {
      const os = detectWebOS();
      if (isDesktopOS(os)) {
        confirmDesktopInstallation({ os, source: "desktop_login" });
      }
      // Desktop flow: exchange code for token, then redirect via deep link
      api
        .googleLogin(code, redirectUri)
        .then(({ token }) => {
          setDesktopHandoff({ token, nonce: desktopNonce });
          window.location.href = buildDesktopCallbackUrl(token, desktopNonce);
        })
        .catch((err) => {
          const challenge = twoFactorChallengeFromError(err);
          if (challenge) {
            setTwoFactor({
              challenge,
              flow: { kind: "desktop", nonce: desktopNonce, method: desktopMethod },
            });
            return;
          }
          authLogger.error("Desktop Google OAuth callback failed", err);
          setError(callbackErrorFrom(err));
        });
    } else {
      // Normal web flow
      loginWithGoogle(code, redirectUri)
        .then((loggedInUser) => continueWebLogin(loggedInUser, nextUrl))
        .catch((err) => {
          const challenge = twoFactorChallengeFromError(err);
          if (challenge) {
            setTwoFactor({ challenge, flow: { kind: "web", nextUrl } });
            return;
          }
          authLogger.error("Web Google OAuth callback failed", err);
          setError(callbackErrorFrom(err));
        });
    }
  }, [
    searchParams,
    loginWithGoogle,
    continueWebLogin,
    allowPrivateCliCallback,
    configStatus,
  ]);

  // Answers the second step, then picks up where the exchange left off.
  const handleTwoFactorVerify = async (proof: TwoFactorVerification) => {
    if (!twoFactor) return;
    const { challenge, flow } = twoFactor;
    if (flow.kind === "web") {
      const loggedInUser = await completeTwoFactor(challenge.challenge, proof);
      await continueWebLogin(loggedInUser, flow.nextUrl);
      return;
    }
    // CLI and desktop hand the token on instead of starting a web session.
    const { token, user } = await api.verifyTwoFactorLogin({
      challenge: challenge.challenge,
      ...proof,
    });
    if (flow.kind === "cli") {
      setPendingCliAuth({
        token,
        email: user.email,
        callbackUrl: flow.callbackUrl,
        cliState: flow.cliState,
      });
    } else {
      setDesktopHandoff({ token, nonce: flow.nonce });
      window.location.href = buildDesktopCallbackUrl(token, flow.nonce);
    }
    setTwoFactor(null);
  };

  const errorDescription = (() => {
    if (!error) return null;
    switch (error.kind) {
      case "invalid_cli_callback":
        return null;
      case "invalid_state":
        return t(($) => $.web.callback.invalid_state);
      case "raw":
        return error.text;
      case "missing_code":
        return t(($) => $.web.callback.missing_code);
      case "access_denied":
        return t(($) => $.web.callback.access_denied);
      case "login_failed":
        return t(($) => $.web.callback.login_failed);
      case "account_disabled":
        return t(($) => $.web.callback.account_disabled);
      case "signup_prohibited":
        return t(($) => $.web.callback.signup_prohibited);
      case "email_not_allowed":
        return t(($) => $.web.callback.email_not_allowed);
      case "google_account_no_email":
        return t(($) => $.web.callback.google_account_no_email);
      case "oauth_code_invalid":
        return t(($) => $.web.callback.oauth_code_invalid);
      case "two_factor_expired":
        return t(($) => $.two_factor.expired);
    }
  })();

  if (twoFactor) {
    return (
      <TwoFactorStep
        methods={twoFactor.challenge.methods}
        onVerify={handleTwoFactorVerify}
        onPasskeyBegin={() => api.beginTwoFactorLoginPasskey(twoFactor.challenge.challenge)}
        onExpired={() => {
          setRetryUrl(loginUrlFor(twoFactor.flow));
          setTwoFactor(null);
          setError({ kind: "two_factor_expired" });
        }}
        onBack={() => {
          router.push(loginUrlFor(twoFactor.flow));
        }}
      />
    );
  }

  if (pendingCliAuth) {
    return (
      <CliAuthorizeCard
        email={pendingCliAuth.email}
        callbackUrl={pendingCliAuth.callbackUrl}
        loading={cliAuthorizing}
        onAuthorize={() => {
          setCliAuthorizing(true);
          setLoggedInCookie();
          redirectToCliCallback(
            pendingCliAuth.callbackUrl,
            pendingCliAuth.token,
            pendingCliAuth.cliState,
          );
        }}
        secondaryLabel={t(($) => $.cli.cancel)}
        onSecondaryAction={() => {
          router.push(paths.login());
        }}
      />
    );
  }

  if (desktopHandoff) {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardHeader className="text-center">
            <CardTitle className="text-display-sm">
              {t(($) => $.web.desktop_handoff.opening_title)}
            </CardTitle>
            <CardDescription>
              {t(($) => $.web.desktop_handoff.opening_description)}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex justify-center">
            <Button
              variant="outline"
              onClick={() => {
                window.location.href = buildDesktopCallbackUrl(
                  desktopHandoff.token,
                  desktopHandoff.nonce,
                );
              }}
            >
              {t(($) => $.web.desktop_handoff.open_button)}
            </Button>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (error?.kind === "invalid_cli_callback") return <CliCallbackError />;

  if (error) {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardHeader className="text-center">
            <CardTitle className="text-display-sm">
              {t(($) => $.web.callback.failed_title)}
            </CardTitle>
            <CardDescription>
              {errorDescription}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex justify-center">
            <a
              href={withBasePath(retryUrl ?? paths.login())}
              className="text-primary underline-offset-4 hover:underline"
            >
              {t(($) => $.web.callback.back_to_login)}
            </a>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className="flex min-h-screen items-center justify-center">
      <Card className="w-full max-w-sm">
        <CardHeader className="text-center">
          <CardTitle className="text-display-sm">
            {t(($) => $.web.callback.signing_in)}
          </CardTitle>
        </CardHeader>
        <CardContent className="flex justify-center">
          <Loader2 className="h-6 w-6 animate-spin motion-reduce:animate-none text-muted-foreground" />
        </CardContent>
      </Card>
    </div>
  );
}

export default function CallbackPage() {
  return (
    <Suspense fallback={null}>
      <CallbackContent />
    </Suspense>
  );
}
