"use client";

import { useState, useEffect, useCallback, useRef, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
  CardFooter,
} from "@multica/ui/components/ui/card";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { copyText } from "@multica/ui/lib/clipboard";
import { Label } from "@multica/ui/components/ui/label";
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSlot,
} from "@multica/ui/components/ui/input-otp";
import { KeyRound } from "@multica/ui/icons";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/errors";
import { classifyTwoFactorError, twoFactorChallengeFromError } from "@multica/core/two-factor";
import type { TwoFactorChallenge, TwoFactorVerification, User } from "@multica/core/types";
import { useT } from "../i18n";
import {
  validateCliCallback,
  formatCliCallbackHost,
  externalNavigation,
  redirectToCliCallback,
} from "./cli-callback";
import { CliAuthorizeCard } from "./cli-authorize-card";
import { TwoFactorStep } from "./two-factor-step";
import { getPasskey, isPasskeyPromptDismissed } from "./passkey";
import { usePasskeysUsable } from "./two-factor-proof";
import {
  createGoogleOAuthState,
  type GoogleOAuthStateMetadata,
} from "./google-oauth-state";

export { validateCliCallback, formatCliCallbackHost, redirectToCliCallback };

const TERMS_URL = "https://multica.ai/terms";
const PRIVACY_URL = "https://multica.ai/privacy";
const OTP_ERROR_CLEAR_DELAY_MS = 260;

function LocalVerificationCode({ code, disabled }: { code: string; disabled: boolean }) {
  const { t } = useT("auth");
  const [copied, setCopied] = useState(false);
  const [copyFailed, setCopyFailed] = useState(false);

  const handleCopy = async () => {
    let success = false;
    try {
      success = await copyText(code);
    } catch {
      // Clipboard permissions vary by browser; manual copying stays available.
    }
    setCopied(success);
    setCopyFailed(!success);
  };

  return (
    <div className="flex w-full flex-col items-center gap-2">
      <code className="select-all font-mono text-title-lg tracking-widest">{code}</code>
      <Button type="button" variant="outline" size="sm" onClick={handleCopy} disabled={disabled}>
        <CopyCheckIcon copied={copied} />
        <span aria-live="polite">{copied ? t(($) => $.verify.copied) : t(($) => $.verify.copy_code)}</span>
      </Button>
      {copyFailed && (
        <p role="alert" className="text-center text-body text-destructive">
          {t(($) => $.verify.copy_failed)}
        </p>
      )}
    </div>
  );
}

// Types

interface GoogleAuthConfig {
  clientId: string;
  redirectUri: string;
  /** Metadata stored in browser sessionStorage bound to the random OAuth CSRF state. */
  statePayload?: GoogleOAuthStateMetadata;
}

interface CliCallbackConfig {
  /** Validated localhost callback URL */
  url: string;
  /** Opaque state to pass back to CLI */
  state: string;
}

interface LoginPageProps {
  /** Logo element rendered above the title */
  logo?: ReactNode;
  /** Called after successful login. The workspace list is seeded into React
   *  Query before this fires, so the caller can compute a destination URL. */
  onSuccess: () => void;
  /** Google OAuth config. Omit to disable Google login. */
  google?: GoogleAuthConfig;
  /** CLI callback config for authorizing CLI tools. */
  cliCallback?: CliCallbackConfig;
  /** Called after a token is obtained (e.g. to set cookies). */
  onTokenObtained?: () => void;
  /** Override Google login handler (e.g. desktop opens browser externally). When provided, renders the Google button even if `google` config is omitted. */
  onGoogleLogin?: () => void;
  /**
   * Opens sign-in in the browser. An app window that cannot use passkeys
   * passes it: signing in with a passkey goes there, and the second step
   * offers it to an account whose only method is one.
   */
  onBrowserLogin?: () => void;
  /** Slot rendered at the bottom of the sign-in card, below the
   *  Google button. The web shell uses it for a "Prefer the desktop
   *  app?" prompt; desktop omits it (a download prompt inside the app
   *  would be absurd). */
  extra?: ReactNode;
}

// Component

export function LoginPage({
  logo,
  onSuccess,
  google,
  cliCallback,
  onTokenObtained,
  onGoogleLogin,
  onBrowserLogin,
  extra,
}: LoginPageProps) {
  const { t } = useT("auth");
  const qc = useQueryClient();
  const reduceMotion = useReducedMotion();
  const [step, setStep] = useState<"email" | "code" | "two_factor" | "cli_confirm">("email");
  const [email, setEmail] = useState("");
  const [code, setCode] = useState("");
  const [localVerification, setLocalVerification] = useState<{ code?: string } | null>(null);
  const sendCodeRequest = useRef(0);
  const [error, setError] = useState("");
  const [otpShakeKey, setOtpShakeKey] = useState(0);
  const [loading, setLoading] = useState(false);
  // The browser is asking for a passkey, or its answer is being checked.
  const [passkeyPending, setPasskeyPending] = useState(false);
  const [cooldown, setCooldown] = useState(0);
  const [existingUser, setExistingUser] = useState<User | null>(null);
  // Set while the account's second step is pending: the email code was
  // accepted, but there is no session until this challenge is answered.
  const [twoFactor, setTwoFactor] = useState<TwoFactorChallenge | null>(null);
  const otpInputRef = useRef<HTMLInputElement>(null);
  const otpClearTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const cancelPendingOtpClear = useCallback(() => {
    if (otpClearTimerRef.current !== null) {
      clearTimeout(otpClearTimerRef.current);
      otpClearTimerRef.current = null;
    }
  }, []);

  useEffect(() => cancelPendingOtpClear, [cancelPendingOtpClear]);
  // Tracks how the session was detected so handleCliAuthorize uses the matching
  // token source (cookie → issueCliToken, localStorage → stored token,
  // verified → freshly verified OTP token awaiting explicit CLI confirmation).
  const authSourceRef = useRef<"cookie" | "localStorage" | "verified">("cookie");
  const pendingCliTokenRef = useRef<string | null>(null);
  // The last session ended because the server rejected its credential, not
  // because the user asked to leave. Without saying so, landing here reads as
  // the app having lost their work for no reason.
  const sessionExpired = useAuthStore((state) => state.expired);
  const accessNotAllowed = useAuthStore((state) => state.accessNotAllowed);
  // The Terms of Service cover the hosted service only; a self-hosted
  // instance is governed by its operator, so it shows no consent line.
  const hostedService = useConfigStore((s) => s.daemonSetupTarget === "cloud");
  // A passkey signs in on its own when the server says so. A window that
  // cannot use passkeys sends the person to a browser that can.
  const passkeySignInAvailable = useConfigStore((s) => s.passkeySignInAvailable);
  const passkeysUsableHere = usePasskeysUsable();
  const offerPasskey = passkeySignInAvailable && (passkeysUsableHere || Boolean(onBrowserLogin));

  // Check for existing session when CLI callback is present.
  // Prioritises cookie auth (= current browser session) to avoid authorising
  // the CLI with a stale or mismatched localStorage token.
  useEffect(() => {
    if (!cliCallback) return;

    // Snapshot the token before probing. The probe below is *expected* to 401
    // for a token-mode session, and a 401 ends the session — clearing this
    // very key — so reading it after the probe would always come back null
    // and the fallback could never run.
    const storedToken = localStorage.getItem("multica_token");

    // Ensure no stale bearer token interferes — we want to test the cookie first.
    api.setToken(null);

    api
      .getMe()
      .then((user) => {
        authSourceRef.current = "cookie";
        setExistingUser(user);
        setStep("cli_confirm");
      })
      .catch(() => {
        // Cookie auth failed — fall back to the token this browser had.
        if (!storedToken) return;

        localStorage.setItem("multica_token", storedToken);
        api.setToken(storedToken);
        api
          .getMe()
          .then((user) => {
            authSourceRef.current = "localStorage";
            setExistingUser(user);
            setStep("cli_confirm");
          })
          .catch(() => {
            api.setToken(null);
            localStorage.removeItem("multica_token");
          });
      });
  }, [cliCallback]);

  useEffect(() => () => { sendCodeRequest.current += 1; }, []);

  // Cooldown timer for resend
  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => clearTimeout(timer);
  }, [cooldown]);

  const handleSendCode = useCallback(
    async (e?: React.FormEvent) => {
      e?.preventDefault();
      if (!email) {
        setError(t(($) => $.common.email_required));
        return;
      }
      const request = ++sendCodeRequest.current;
      setLoading(true);
      setError("");
      setLocalVerification(null);
      try {
        const response = await useAuthStore.getState().sendCode(email);
        if (request !== sendCodeRequest.current) return;
        setLocalVerification(response?.local_verification_code ? { code: response.local_verification_code } : null);
        setStep("code");
        setCode("");
        setCooldown(60);
      } catch (err) {
        if (request !== sendCodeRequest.current) return;
        setError(
          err instanceof Error
            ? err.message
            : `${t(($) => $.errors.send_failed)} ${t(($) => $.errors.server_unreachable)}`,
        );
      } finally {
        if (request === sendCodeRequest.current) setLoading(false);
      }
    },
    [email, t],
  );

  // What follows a sign-in, whichever step completed it (the email code, or
  // the second step when the account has two-step verification on).

  // CLI path: hold the fresh token and require an explicit confirmation step
  // showing the target callback host before redirecting it.
  const continueToCliConfirm = useCallback(
    ({ token, user }: { token: string; user?: User | null }) => {
      localStorage.setItem("multica_token", token);
      api.setToken(token);
      onTokenObtained?.();
      pendingCliTokenRef.current = token;
      authSourceRef.current = "verified";
      setExistingUser(user ?? ({ id: "", email, name: "" } as User));
      setTwoFactor(null);
      setStep("cli_confirm");
      setLoading(false);
    },
    [email, onTokenObtained],
  );

  // Normal path: seed the workspace list into the Query cache so the
  // caller's onSuccess can read it synchronously to compute a destination
  // URL (first workspace's slug, or /workspaces/new for zero-workspace
  // users).
  const continueSignedIn = useCallback(async () => {
    const wsList = await api.listWorkspaces();
    qc.setQueryData(workspaceKeys.list(), wsList);
    onTokenObtained?.();
    onSuccess();
  }, [qc, onTokenObtained, onSuccess]);

  const handleVerify = useCallback(
    async (value: string) => {
      if (value.length !== 6) return;
      setLocalVerification((current) => current && {});
      setLoading(true);
      setError("");
      try {
        if (cliCallback) {
          continueToCliConfirm(await api.verifyCode(email, value));
          return;
        }

        await useAuthStore.getState().verifyCode(email, value);
        await continueSignedIn();
      } catch (err) {
        const challenge = twoFactorChallengeFromError(err);
        if (challenge) {
          cancelPendingOtpClear();
          setTwoFactor(challenge);
          setCode("");
          setLoading(false);
          setStep("two_factor");
          return;
        }
        setError(
          err instanceof Error
            ? err.message
            : t(($) => $.errors.code_invalid),
        );
        setOtpShakeKey((k) => k + 1);
        setLoading(false);
        cancelPendingOtpClear();
        if (reduceMotion) {
          setCode("");
          queueMicrotask(() => otpInputRef.current?.focus());
        } else {
          // Keep the rejected digits visible in red while the 200ms shake plays,
          // then clear and refocus so the user can immediately retype.
          otpClearTimerRef.current = setTimeout(() => {
            otpClearTimerRef.current = null;
            setCode("");
            otpInputRef.current?.focus();
          }, OTP_ERROR_CLEAR_DELAY_MS);
        }
      }
    },
    [email, cliCallback, continueToCliConfirm, continueSignedIn, t, reduceMotion, cancelPendingOtpClear],
  );

  // The second step ends in the same place the email code would have: the
  // CLI confirmation when authorizing a CLI, otherwise a session in the store.
  const handleTwoFactorVerify = useCallback(
    async (proof: TwoFactorVerification) => {
      if (!twoFactor) return;
      if (cliCallback) {
        continueToCliConfirm(
          await api.verifyTwoFactorLogin({ challenge: twoFactor.challenge, ...proof }),
        );
        return;
      }
      await useAuthStore.getState().completeTwoFactor(twoFactor.challenge, proof);
      await continueSignedIn();
    },
    [twoFactor, cliCallback, continueToCliConfirm, continueSignedIn],
  );

  // A passkey is both steps at once: the device is what the person has, and
  // it signs only after checking who is holding it. So this ends where a
  // finished sign-in does, never at the second step.
  const handlePasskeyLogin = useCallback(async () => {
    setPasskeyPending(true);
    setError("");
    try {
      const ceremony = await api.beginPasskeyLogin();
      let credential;
      try {
        credential = await getPasskey(ceremony.options);
      } catch (err) {
        setError(
          isPasskeyPromptDismissed(err)
            ? t(($) => $.two_factor.passkey_dismissed)
            : t(($) => $.two_factor.passkey_failed),
        );
        setPasskeyPending(false);
        return;
      }
      const answer = { ceremony: ceremony.ceremony, credential };
      if (cliCallback) {
        continueToCliConfirm(await api.completePasskeyLogin(answer));
        setPasskeyPending(false);
        return;
      }
      await useAuthStore.getState().loginWithPasskey(answer);
      // Stays pending: the page is on its way out.
      await continueSignedIn();
    } catch (err) {
      const failure = classifyTwoFactorError(err);
      setError(
        failure.kind === "passkeys_unavailable"
          ? t(($) => $.two_factor.passkey_unavailable)
          : failure.kind !== "passkey_failed" && err instanceof ApiError && err.message
            ? err.message
            : t(($) => $.two_factor.passkey_failed),
      );
      setPasskeyPending(false);
    }
  }, [cliCallback, continueToCliConfirm, continueSignedIn, t]);

  const handleTwoFactorPasskeyBegin = useCallback(async () => {
    if (!twoFactor) throw new Error("No sign-in is waiting for a second step");
    return api.beginTwoFactorLoginPasskey(twoFactor.challenge);
  }, [twoFactor]);

  const leaveTwoFactor = useCallback((message: string) => {
    setTwoFactor(null);
    setCode("");
    setError(message);
    setStep("email");
  }, []);

  const handleResend = async () => {
    if (cooldown > 0 || loading) return;
    const request = ++sendCodeRequest.current;
    cancelPendingOtpClear();
    setLoading(true);
    setError("");
    setCode("");
    setLocalVerification((current) => current && {});
    try {
      const response = await useAuthStore.getState().sendCode(email);
      if (request !== sendCodeRequest.current) return;
      setLocalVerification(response?.local_verification_code ? { code: response.local_verification_code } : null);
      setCooldown(60);
    } catch (err) {
      if (request !== sendCodeRequest.current) return;
      setError(
        err instanceof Error ? err.message : t(($) => $.errors.resend_failed),
      );
    } finally {
      if (request === sendCodeRequest.current) setLoading(false);
    }
  };

  const handleCliAuthorize = async () => {
    if (!cliCallback) return;
    setLoading(true);

    try {
      let token: string;

      if (authSourceRef.current === "verified") {
        const verifiedToken = pendingCliTokenRef.current;
        if (!verifiedToken) throw new Error("token missing");
        token = verifiedToken;
      } else if (authSourceRef.current === "localStorage") {
        // Session was detected via localStorage — reuse that token directly.
        const stored = localStorage.getItem("multica_token");
        if (!stored) throw new Error("token missing");
        token = stored;
      } else {
        // Session was detected via cookie — obtain a bearer token from the server.
        const res = await api.issueCliToken();
        token = res.token;
      }

      onTokenObtained?.();
      redirectToCliCallback(cliCallback.url, token, cliCallback.state);
    } catch {
      pendingCliTokenRef.current = null;
      setError(t(($) => $.errors.cli_auth_failed));
      setExistingUser(null);
      setStep("email");
      setLoading(false);
    }
  };

  const handleGoogleLogin = () => {
    if (onGoogleLogin) {
      onGoogleLogin();
      return;
    }
    if (!google) return;
    const state = createGoogleOAuthState(google.statePayload);
    const params = new URLSearchParams({
      client_id: google.clientId,
      redirect_uri: google.redirectUri,
      response_type: "code",
      scope: "openid email profile",
      access_type: "offline",
      prompt: "select_account",
      state,
    });
    externalNavigation.assign(`https://accounts.google.com/o/oauth2/v2/auth?${params}`);
  };

  const activeStep =
    step === "cli_confirm" && existingUser && cliCallback
      ? "cli_confirm"
      : step === "two_factor" && twoFactor
        ? "two_factor"
        : step === "code"
          ? "code"
          : "email";

  return (
    <div className="flex min-h-svh flex-col items-center justify-center gap-6">
      <Card className="w-full max-w-sm py-0" data-slot="login-card">
        <AnimatedHeight>
          <motion.div
            key={activeStep}
            data-slot="login-step-pane"
            data-step={activeStep}
            initial={reduceMotion ? false : { opacity: 0, y: 4 }}
            animate={{ opacity: 1, y: 0 }}
            transition={
              reduceMotion
                ? { duration: 0 }
                : { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
            }
            className="flex flex-col gap-4 pt-4 pb-4 has-data-[slot=card-footer]:pb-0"
          >
            {activeStep === "cli_confirm" && existingUser && cliCallback ? (
              <CliAuthorizeCard
                embedded
                logo={logo}
                email={existingUser.email}
                callbackUrl={cliCallback.url}
                loading={loading}
                error={error}
                onAuthorize={handleCliAuthorize}
                secondaryLabel={t(($) => $.cli.different_account)}
                onSecondaryAction={() => {
                  cancelPendingOtpClear();
                  pendingCliTokenRef.current = null;
                  setExistingUser(null);
                  setError("");
                  setStep("email");
                }}
              />
            ) : activeStep === "two_factor" && twoFactor ? (
              <TwoFactorStep
                embedded
                logo={logo}
                methods={twoFactor.methods}
                onVerify={handleTwoFactorVerify}
                onPasskeyBegin={handleTwoFactorPasskeyBegin}
                onBrowserLogin={onBrowserLogin}
                onExpired={() => leaveTwoFactor(t(($) => $.two_factor.expired))}
                onBack={() => leaveTwoFactor("")}
              />
            ) : activeStep === "code" ? (
              <>
                <CardHeader className="text-center">
                  {logo && <div className="mx-auto mb-4">{logo}</div>}
                  <CardTitle className="text-display-sm">
                    {localVerification ? t(($) => $.verify.local_title) : t(($) => $.verify.title)}
                  </CardTitle>
                  <CardDescription>
                    {localVerification ? email : t(($) => $.verify.description, { email })}
                  </CardDescription>
                </CardHeader>
                <CardContent className="flex flex-col items-center gap-4">
                  <InputOTP
                    ref={otpInputRef}
                    autoFocus
                    maxLength={6}
                    value={code}
                    aria-invalid={Boolean(error)}
                    invalidShakeKey={otpShakeKey}
                    onChange={(value) => {
                      cancelPendingOtpClear();
                      if (error) setError("");
                      setCode(value);
                      if (value.length === 6) handleVerify(value);
                    }}
                    disabled={loading}
                  >
                    <InputOTPGroup>
                      <InputOTPSlot index={0} />
                      <InputOTPSlot index={1} />
                      <InputOTPSlot index={2} />
                      <InputOTPSlot index={3} />
                      <InputOTPSlot index={4} />
                      <InputOTPSlot index={5} />
                    </InputOTPGroup>
                  </InputOTP>
                  {localVerification?.code && (
                    <LocalVerificationCode key={localVerification.code} code={localVerification.code} disabled={loading} />
                  )}
                  {error && (
                    <p
                      role="alert"
                      className="text-center text-body text-destructive"
                    >
                      {error}
                    </p>
                  )}
                  <div className="flex items-center gap-2 text-body text-muted-foreground">
                    <button
                      type="button"
                      onClick={handleResend}
                      disabled={cooldown > 0 || loading}
                      className="tabular-nums text-primary underline-offset-4 hover:underline disabled:text-muted-foreground disabled:no-underline disabled:cursor-not-allowed"
                    >
                      {cooldown > 0
                        ? t(($) => $.verify.resend_cooldown, { seconds: cooldown })
                        : t(($) => $.verify.resend)}
                    </button>
                  </div>
                </CardContent>
                <CardFooter>
                  <Button
                    type="button"
                    variant="ghost"
                    className="w-full"
                    onClick={() => {
                      cancelPendingOtpClear();
                      sendCodeRequest.current += 1;
                      setLocalVerification(null);
                      setLoading(false);
                      setStep("email");
                      setCode("");
                      setError("");
                    }}
                  >
                    {t(($) => $.common.back)}
                  </Button>
                </CardFooter>
              </>
            ) : (
              <>
                <CardHeader className="text-center">
                  {logo && <div className="mx-auto mb-4">{logo}</div>}
                  <CardTitle className="text-display-sm">
                    {t(($) => $.signin.title)}
                  </CardTitle>
                  <CardDescription>
                    {t(($) => $.signin.description)}
                  </CardDescription>
                </CardHeader>
                <CardContent className="space-y-4">
                  {sessionExpired && (
                    <Alert>
                      <AlertDescription>
                        {accessNotAllowed
                          ? t(($) => $.errors.access_not_allowed)
                          : t(($) => $.errors.session_expired)}
                      </AlertDescription>
                    </Alert>
                  )}
                  <form id="login-form" onSubmit={handleSendCode} className="space-y-4">
                    <div className="space-y-2">
                      <Label htmlFor="login-email">{t(($) => $.common.email)}</Label>
                      <Input
                        id="login-email"
                        type="email"
                        placeholder={t(($) => $.common.email_placeholder)}
                        value={email}
                        onChange={(e) => {
                          sendCodeRequest.current += 1;
                          setLocalVerification(null);
                          setLoading(false);
                          setEmail(e.target.value);
                        }}
                        autoFocus
                        required
                      />
                    </div>
                    {error && (
                      <p role="alert" className="text-body text-destructive">{error}</p>
                    )}
                  </form>
                </CardContent>
                <CardFooter className="flex flex-col gap-3">
                  <Button
                    type="submit"
                    form="login-form"
                    className="w-full"
                    size="lg"
                    disabled={!email || loading || passkeyPending}
                  >
                    {loading
                      ? t(($) => $.signin.sending)
                      : t(($) => $.signin.continue)}
                  </Button>
                  {(google || onGoogleLogin) && (
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full"
                      size="lg"
                      onClick={handleGoogleLogin}
                      disabled={loading || passkeyPending}
                    >
                      <svg className="mr-2 h-4 w-4" viewBox="0 0 24 24">
                        <path
                          d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92a5.06 5.06 0 0 1-2.2 3.32v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.1z"
                          fill="#4285F4"
                        />
                        <path
                          d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z"
                          fill="#34A853"
                        />
                        <path
                          d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z"
                          fill="#FBBC05"
                        />
                        <path
                          d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z"
                          fill="#EA4335"
                        />
                      </svg>
                      {t(($) => $.signin.google)}
                    </Button>
                  )}
                  {offerPasskey && (
                    <Button
                      type="button"
                      variant="outline"
                      className="w-full"
                      size="lg"
                      onClick={passkeysUsableHere ? handlePasskeyLogin : onBrowserLogin}
                      disabled={loading || passkeyPending}
                      aria-busy={passkeyPending || undefined}
                    >
                      <KeyRound className="mr-2 h-4 w-4" />
                      {passkeyPending
                        ? t(($) => $.two_factor.passkey_waiting)
                        : t(($) => $.signin.passkey)}
                    </Button>
                  )}
                  {extra && <div className="w-full pt-1 text-center">{extra}</div>}
                </CardFooter>
              </>
            )}
          </motion.div>
        </AnimatedHeight>
      </Card>
      {activeStep === "email" && hostedService && <TermsConsent />}
    </div>
  );
}

function TermsConsent() {
  const { t } = useT("auth");
  // Each link stays on one line so the sentence never breaks inside a name.
  const linkClassName =
    "whitespace-nowrap underline decoration-muted-foreground/40 underline-offset-4 hover:text-foreground hover:decoration-foreground/60";
  return (
    <p className="max-w-xs text-balance text-center text-caption text-muted-foreground">
      {t(($) => $.signin.consent.prefix)}
      <a href={TERMS_URL} target="_blank" rel="noopener noreferrer" className={linkClassName}>
        {t(($) => $.signin.consent.terms)}
      </a>
      {t(($) => $.signin.consent.and)}
      <a href={PRIVACY_URL} target="_blank" rel="noopener noreferrer" className={linkClassName}>
        {t(($) => $.signin.consent.privacy)}
      </a>
      {t(($) => $.signin.consent.suffix)}
    </p>
  );
}
