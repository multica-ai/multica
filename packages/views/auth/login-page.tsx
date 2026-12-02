"use client";

import { useState, useEffect, useCallback, useRef, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
  CardFooter,
} from "@multica/ui/components/ui/card";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { Label } from "@multica/ui/components/ui/label";
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSlot,
} from "@multica/ui/components/ui/input-otp";
import { useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { api } from "@multica/core/api";
import type { User } from "@multica/core/types";
import { useT } from "../i18n";
import { SegmentedToggle } from "../common/segmented-toggle";
import {
  validateCliCallback,
  formatCliCallbackHost,
  redirectToCliCallback,
} from "./cli-callback";
import { CliAuthorizeCard } from "./cli-authorize-card";
import {
  createGoogleOAuthState,
  type GoogleOAuthStateMetadata,
} from "./google-oauth-state";

export { validateCliCallback, formatCliCallbackHost, redirectToCliCallback };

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
  extra,
}: LoginPageProps) {
  const { t } = useT("auth");
  const qc = useQueryClient();
  const passwordAuthEnabled = useConfigStore((s) => s.passwordAuthEnabled);
  const needsSetup = useConfigStore((s) => s.needsSetup);
  const [step, setStep] = useState<"email" | "code" | "cli_confirm">("email");
  // null until the user picks a method. The default follows the deployment:
  // password where enabled, otherwise the email-code flow.
  const [mode, setMode] = useState<"code" | "password" | null>(null);
  const activeMode = mode ?? (passwordAuthEnabled ? "password" : "code");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [cooldown, setCooldown] = useState(0);
  const [existingUser, setExistingUser] = useState<User | null>(null);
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
      setLoading(true);
      setError("");
      try {
        await useAuthStore.getState().sendCode(email);
        setStep("code");
        setCode("");
        setCooldown(60);
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : `${t(($) => $.errors.send_failed)} ${t(($) => $.errors.server_unreachable)}`,
        );
      } finally {
        setLoading(false);
      }
    },
    [email, t],
  );

  const handleVerify = useCallback(
    async (value: string) => {
      if (value.length !== 6) return;
      setLoading(true);
      setError("");
      try {
        if (cliCallback) {
          // CLI path: verify credentials, then require an explicit confirmation
          // step showing the target callback host before redirecting the token.
          const { token, user } = await api.verifyCode(email, value);
          localStorage.setItem("multica_token", token);
          api.setToken(token);
          onTokenObtained?.();
          pendingCliTokenRef.current = token;
          authSourceRef.current = "verified";
          setExistingUser(user ?? ({ id: "", email, name: "" } as User));
          setStep("cli_confirm");
          setLoading(false);
          return;
        }

        // Normal path: seed the workspace list into the Query cache so the
        // caller's onSuccess can read it synchronously to compute a destination
        // URL (first workspace's slug, or /workspaces/new for zero-workspace
        // users).
        await useAuthStore.getState().verifyCode(email, value);
        const wsList = await api.listWorkspaces();
        qc.setQueryData(workspaceKeys.list(), wsList);
        onTokenObtained?.();
        onSuccess();
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : t(($) => $.errors.code_invalid),
        );
        setCode("");
        setLoading(false);
      }
    },
    [email, onSuccess, cliCallback, onTokenObtained, qc, t],
  );

  const handlePasswordLogin = useCallback(
    async (e?: React.FormEvent) => {
      e?.preventDefault();
      const normalizedEmail = email.trim();
      if (!normalizedEmail) {
        setError(t(($) => $.common.email_required));
        return;
      }
      if (!password) {
        setError(t(($) => $.errors.password_required));
        return;
      }
      setLoading(true);
      setError("");
      try {
        if (cliCallback) {
          // CLI path: verify the password, then require an explicit
          // confirmation step before redirecting the token.
          const { token, user } = await api.passwordLogin(
            normalizedEmail,
            password,
          );
          localStorage.setItem("multica_token", token);
          api.setToken(token);
          onTokenObtained?.();
          pendingCliTokenRef.current = token;
          authSourceRef.current = "verified";
          setExistingUser(
            user ?? ({ id: "", email: normalizedEmail, name: "" } as User),
          );
          setStep("cli_confirm");
          setLoading(false);
          return;
        }

        await useAuthStore
          .getState()
          .loginWithPassword(normalizedEmail, password);
        const wsList = await api.listWorkspaces();
        qc.setQueryData(workspaceKeys.list(), wsList);
        onTokenObtained?.();
        onSuccess();
      } catch (err) {
        setError(
          err instanceof Error
            ? err.message
            : t(($) => $.errors.password_invalid),
        );
        setLoading(false);
      }
    },
    [email, password, onSuccess, cliCallback, onTokenObtained, qc, t],
  );

  const handleResend = async () => {
    if (cooldown > 0) return;
    setError("");
    try {
      await useAuthStore.getState().sendCode(email);
      setCooldown(60);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t(($) => $.errors.resend_failed),
      );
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
    // eslint-disable-next-line no-restricted-syntax -- web OAuth redirect; Desktop passes onGoogleLogin and returns above
    window.location.href = `https://accounts.google.com/o/oauth2/v2/auth?${params}`;
  };

  // CLI confirm step

  if (step === "cli_confirm" && existingUser && cliCallback) {
    return (
      <CliAuthorizeCard
        logo={logo}
        email={existingUser.email}
        callbackUrl={cliCallback.url}
        loading={loading}
        error={error}
        onAuthorize={handleCliAuthorize}
        secondaryLabel={t(($) => $.cli.different_account)}
        onSecondaryAction={() => {
          pendingCliTokenRef.current = null;
          setExistingUser(null);
          setError("");
          setStep("email");
        }}
      />
    );
  }

  // Code verification step

  if (step === "code") {
    return (
      <div className="flex min-h-svh items-center justify-center">
        <Card className="w-full max-w-sm">
          <CardHeader className="text-center">
            {logo && <div className="mx-auto mb-4">{logo}</div>}
            <CardTitle className="text-display-sm">
              {t(($) => $.verify.title)}
            </CardTitle>
            <CardDescription>
              {t(($) => $.verify.description, { email })}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col items-center gap-4">
            <InputOTP
              autoFocus
              maxLength={6}
              value={code}
              onChange={(value) => {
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
            {error && (
              <p className="text-body text-destructive">{error}</p>
            )}
            <div className="flex items-center gap-2 text-body text-muted-foreground">
              <button
                type="button"
                onClick={handleResend}
                disabled={cooldown > 0}
                className="text-primary underline-offset-4 hover:underline disabled:text-muted-foreground disabled:no-underline disabled:cursor-not-allowed"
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
                setStep("email");
                setCode("");
                setError("");
              }}
            >
              {t(($) => $.common.back)}
            </Button>
          </CardFooter>
        </Card>
      </div>
    );
  }

  // First run: no accounts exist yet, so the only meaningful action is to
  // create the platform administrator. The setup endpoint closes as soon as the
  // first account exists.
  if (needsSetup && passwordAuthEnabled) {
    return (
      <div className="flex min-h-svh items-center justify-center">
        <SetupCard onSuccess={onSuccess} logo={logo} />
      </div>
    );
  }

  // Email step

  return (
    <div className="flex min-h-svh items-center justify-center">
      <Card className="w-full max-w-sm">
        <CardHeader className="text-center">
          {logo && <div className="mx-auto mb-4">{logo}</div>}
          <CardTitle className="text-display-sm">
            {t(($) => $.signin.title)}
          </CardTitle>
          <CardDescription>
            {passwordAuthEnabled && activeMode === "password"
              ? t(($) => $.signin.password_description)
              : t(($) => $.signin.description)}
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
          {passwordAuthEnabled && (
            <SegmentedToggle
              value={activeMode}
              options={[
                ["password", t(($) => $.signin.password_tab)],
                ["code", t(($) => $.signin.code_tab)],
              ]}
              onChange={(next) => {
                setMode(next);
                setError("");
              }}
              buttonClassName="px-3 py-1.5 text-body"
            />
          )}
          <form
            id="login-form"
            onSubmit={activeMode === "password" ? handlePasswordLogin : handleSendCode}
            className="space-y-4"
          >
            <div className="space-y-2">
              <Label htmlFor="login-email">{t(($) => $.common.email)}</Label>
              <Input
                id="login-email"
                type="email"
                placeholder={t(($) => $.common.email_placeholder)}
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                autoFocus
                required
              />
            </div>
            {passwordAuthEnabled && activeMode === "password" && (
              <div className="space-y-2">
                <Label htmlFor="login-password">
                  {t(($) => $.signin.password)}
                </Label>
                <Input
                  id="login-password"
                  type="password"
                  autoComplete="current-password"
                  placeholder={t(($) => $.signin.password_placeholder)}
                  value={password}
                  onChange={(e) => setPassword(e.target.value)}
                  required
                />
              </div>
            )}
            {error && (
              <p className="text-body text-destructive">{error}</p>
            )}
          </form>
        </CardContent>
        <CardFooter className="flex flex-col gap-3">
          <Button
            type="submit"
            form="login-form"
            className="w-full"
            size="lg"
            disabled={
              loading || !email || (activeMode === "password" && !password)
            }
          >
            {activeMode === "password"
              ? loading
                ? t(($) => $.signin.signing_in)
                : t(($) => $.signin.sign_in)
              : loading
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
              disabled={loading}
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
          {extra && <div className="w-full pt-1 text-center">{extra}</div>}
        </CardFooter>
      </Card>
    </div>
  );
}

function SetupCard({ onSuccess, logo }: { onSuccess: () => void; logo?: ReactNode }) {
  const { t } = useT("auth");
  const qc = useQueryClient();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const handleSubmit = async (event: React.FormEvent) => {
    event.preventDefault();
    const normalizedEmail = email.trim();
    if (!normalizedEmail) {
      setError(t(($) => $.common.email_required));
      return;
    }
    if (password.length < 8) {
      setError(t(($) => $.setup.password_too_short));
      return;
    }
    if (password !== confirmPassword) {
      setError(t(($) => $.setup.password_mismatch));
      return;
    }
    setLoading(true);
    setError("");
    try {
      await useAuthStore.getState().setupInstance({
        name: name.trim() || undefined,
        email: normalizedEmail,
        password,
      });
      const wsList = await api.listWorkspaces();
      qc.setQueryData(workspaceKeys.list(), wsList);
      onSuccess();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : t(($) => $.setup.failed),
      );
      setLoading(false);
    }
  };

  return (
    <Card className="w-full max-w-sm">
      <CardHeader className="text-center">
        {logo && <div className="mx-auto mb-4">{logo}</div>}
        <CardTitle className="text-display-sm">
          {t(($) => $.setup.title)}
        </CardTitle>
        <CardDescription>{t(($) => $.setup.description)}</CardDescription>
      </CardHeader>
      <CardContent>
        <form id="setup-form" onSubmit={handleSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="setup-name">{t(($) => $.setup.name)}</Label>
            <Input
              id="setup-name"
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder={t(($) => $.setup.name_placeholder)}
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="setup-email">{t(($) => $.common.email)}</Label>
            <Input
              id="setup-email"
              type="email"
              autoComplete="email"
              value={email}
              onChange={(event) => setEmail(event.target.value)}
              placeholder={t(($) => $.common.email_placeholder)}
              autoFocus
              required
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="setup-password">{t(($) => $.setup.password)}</Label>
            <Input
              id="setup-password"
              type="password"
              autoComplete="new-password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              required
            />
          </div>
          <div className="space-y-2">
            <Label htmlFor="setup-confirm-password">
              {t(($) => $.setup.confirm_password)}
            </Label>
            <Input
              id="setup-confirm-password"
              type="password"
              autoComplete="new-password"
              value={confirmPassword}
              onChange={(event) => setConfirmPassword(event.target.value)}
              required
            />
          </div>
          {error && <p className="text-body text-destructive">{error}</p>}
        </form>
      </CardContent>
      <CardFooter>
        <Button
          type="submit"
          form="setup-form"
          className="w-full"
          size="lg"
          disabled={
            loading || !email || !password || !confirmPassword
          }
        >
          {loading
            ? t(($) => $.setup.submitting)
            : t(($) => $.setup.submit)}
        </Button>
      </CardFooter>
    </Card>
  );
}
