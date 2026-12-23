"use client";

import { useEffect, useRef, type ReactNode } from "react";
import type { PasskeyCeremony, TwoFactorVerification } from "@multica/core/types";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { Loader2 } from "@multica/ui/icons";
import { useT } from "../i18n";
import {
  TWO_FACTOR_METHODS,
  TwoFactorCodeEntry,
  TwoFactorMethodSwitch,
} from "./two-factor-code-entry";
import { usePasskeysUsable, useTwoFactorProofEntry } from "./two-factor-proof";

export interface TwoFactorStepProps {
  logo?: ReactNode;
  /**
   * What the account can answer this challenge with. Ones this client does
   * not know or cannot use here are left out.
   */
  methods: readonly string[];
  /**
   * Answers the challenge, then carries on with whatever follows sign-in.
   * Reject with the server's error to keep the person on this step. Once it
   * resolves the step stays busy: the caller is moving on.
   */
  onVerify: (proof: TwoFactorVerification) => Promise<void>;
  /**
   * Starts the passkey ceremony for this challenge. Without it a passkey is
   * not offered.
   */
  onPasskeyBegin?: () => Promise<PasskeyCeremony>;
  /** The challenge is unknown, expired or out of attempts: sign-in starts over. */
  onExpired: () => void;
  onBack: () => void;
  /**
   * Opens sign-in in the browser. Offered when the account signs in with a
   * passkey and this window cannot use one.
   */
  onBrowserLogin?: () => void;
  /** Render only the inner card sections when hosted inside an outer animated Card. */
  embedded?: boolean;
}

/**
 * The second step of sign-in for an account with two-step verification on.
 * Every sign-in path renders this one form (the login page after an email
 * code, the Google callback after the exchange) and differs only in what
 * `onVerify` does with the session.
 */
export function TwoFactorStep({
  logo,
  methods,
  onVerify,
  onPasskeyBegin,
  onExpired,
  onBack,
  onBrowserLogin,
  embedded = false,
}: TwoFactorStepProps) {
  const { t } = useT("auth");
  const passkeyHere = usePasskeysUsable() && Boolean(onPasskeyBegin);
  const offered = TWO_FACTOR_METHODS.filter(
    (m) => methods.includes(m) && (m !== "passkey" || passkeyHere),
  );
  // The account's passkey cannot be used in this window and it has no
  // authenticator app to fall back on: a browser, or a recovery code, is the
  // way in.
  const passkeyOutOfReach =
    methods.includes("passkey") && !passkeyHere && !offered.includes("totp");
  const entry = useTwoFactorProofEntry({
    methods: offered,
    beginPasskey: onPasskeyBegin,
    onProof: onVerify,
    onFailure: (failure) => {
      if (failure.kind !== "challenge_expired") return false;
      onExpired();
      return true;
    },
  });
  const { method, busy } = entry;
  const inputRef = useRef<HTMLInputElement>(null);

  // On arrival, after switching method, and when a rejected code hands the
  // (disabled while sending) input back.
  useEffect(() => {
    if (!busy) inputRef.current?.focus();
  }, [busy, method]);

  const description = passkeyOutOfReach
    ? method === "recovery_code"
      ? t(($) => $.two_factor.passkey_out_of_reach)
      : t(($) => $.two_factor.passkey_browser_only)
    : method === null
      ? t(($) => $.two_factor.unsupported)
      : method === "passkey"
        ? t(($) => $.two_factor.passkey_description)
        : method === "totp"
          ? t(($) => $.two_factor.totp_description)
          : t(($) => $.two_factor.recovery_description);

  const sections = (
    <div className="flex flex-col gap-4">
      <CardHeader className="text-center">
        {logo && <div className="mx-auto mb-4">{logo}</div>}
        <CardTitle className="text-display-sm">{t(($) => $.two_factor.title)}</CardTitle>
        <CardDescription>{description}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col items-center gap-3">
        {method === "passkey" ? (
          <div className="flex w-full flex-col items-center gap-3">
            <Button
              type="button"
              className="w-full"
              size="lg"
              disabled={busy}
              aria-busy={busy || undefined}
              onClick={entry.submit}
            >
              {busy ? (
                <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden="true" />
              ) : null}
              {busy
                ? t(($) => $.two_factor.passkey_waiting)
                : t(($) => $.two_factor.passkey_button)}
            </Button>
            {entry.error ? (
              <p role="alert" className="text-center text-body text-destructive">
                {entry.error}
              </p>
            ) : null}
            <TwoFactorMethodSwitch
              methods={offered}
              method={method}
              onMethodChange={entry.setMethod}
              disabled={busy}
            />
          </div>
        ) : method !== null ? (
          <form
            className="flex w-full flex-col items-center gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              entry.submit();
            }}
          >
            <TwoFactorCodeEntry
              methods={offered}
              method={method}
              onMethodChange={entry.setMethod}
              code={entry.code}
              onCodeChange={entry.setCode}
              onComplete={entry.submitCode}
              disabled={busy}
              error={entry.error}
              shakeKey={entry.shakeKey}
              inputRef={inputRef}
            />
            {method === "recovery_code" ? (
              <Button
                type="submit"
                className="w-full"
                size="lg"
                disabled={busy || !entry.canSubmit}
              >
                {busy ? t(($) => $.two_factor.verifying) : t(($) => $.two_factor.verify)}
              </Button>
            ) : null}
          </form>
        ) : null}
        {passkeyOutOfReach && onBrowserLogin ? (
          <Button
            type="button"
            variant="outline"
            className="w-full"
            size="lg"
            disabled={busy}
            onClick={onBrowserLogin}
          >
            {t(($) => $.two_factor.browser_login)}
          </Button>
        ) : null}
        <Button
          type="button"
          variant="ghost"
          className="w-full"
          disabled={busy}
          onClick={onBack}
        >
          {t(($) => $.common.back)}
        </Button>
      </CardContent>
    </div>
  );

  if (embedded) return sections;

  return (
    <div className="flex min-h-svh items-center justify-center">
      <Card className="w-full max-w-sm">{sections}</Card>
    </div>
  );
}
