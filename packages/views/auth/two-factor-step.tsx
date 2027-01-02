"use client";

import { useEffect, useRef, type ReactNode } from "react";
import type { PasskeyCeremony, TwoFactorVerification } from "@multica/core/types";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
  CardFooter,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { ExternalLink, KeyRound, Loader2 } from "@multica/ui/icons";
import { useT } from "../i18n";
import {
  TWO_FACTOR_METHODS,
  TwoFactorCodeEntry,
  TwoFactorError,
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
  const passkeyRef = useRef<HTMLButtonElement>(null);
  // Set when the person picks another method here, as opposed to arriving.
  const picked = useRef(false);

  // The code input takes focus on arrival, after switching method, and when a
  // rejected code hands the (disabled while sending) input back. The passkey
  // button takes it only when it was just picked: the row that was pressed
  // is gone, and the next Tab would otherwise skip the button.
  useEffect(() => {
    if (busy) return;
    if (method === "passkey") {
      if (picked.current) passkeyRef.current?.focus();
    } else {
      inputRef.current?.focus();
    }
    picked.current = false;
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

  // What is asked for now, then the other ways to answer, then the way out:
  // the same three bands as the email-code step this one follows.
  const sections = (
    <>
      <CardHeader className="text-center">
        {logo && <div className="mx-auto mb-4">{logo}</div>}
        <CardTitle className="text-display-sm text-balance">
          {t(($) => $.two_factor.title)}
        </CardTitle>
        <CardDescription className="text-balance">{description}</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        {method === "passkey" ? (
          <Button
            ref={passkeyRef}
            type="button"
            className="w-full"
            size="lg"
            disabled={busy}
            aria-busy={busy || undefined}
            onClick={entry.submit}
          >
            {busy ? (
              <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden="true" />
            ) : (
              <KeyRound aria-hidden="true" />
            )}
            {busy ? t(($) => $.two_factor.passkey_waiting) : t(($) => $.two_factor.passkey_button)}
          </Button>
        ) : method !== null ? (
          <form
            className="flex flex-col gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              entry.submit();
            }}
          >
            <TwoFactorCodeEntry
              method={method}
              code={entry.code}
              onCodeChange={entry.setCode}
              onComplete={entry.submitCode}
              disabled={busy}
              invalid={Boolean(entry.error)}
              shakeKey={entry.shakeKey}
              inputRef={inputRef}
            />
            {method === "recovery_code" ? (
              <Button
                type="submit"
                className="w-full"
                size="lg"
                disabled={busy || !entry.canSubmit}
                aria-busy={busy || undefined}
              >
                {busy ? (
                  <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden="true" />
                ) : null}
                {busy ? t(($) => $.two_factor.verifying) : t(($) => $.two_factor.verify)}
              </Button>
            ) : null}
          </form>
        ) : null}
        {method !== null ? (
          <>
            {/* Room is always kept for the rejection, so it does not push the
                other methods down. Two lines: none of them runs longer in any
                language, down to a 320px window. */}
            <div className="min-h-[2lh] text-body">
              {entry.error ? <TwoFactorError>{entry.error}</TwoFactorError> : null}
            </div>
            <TwoFactorMethodSwitch
              methods={offered}
              method={method}
              onMethodChange={(next) => {
                picked.current = true;
                entry.setMethod(next);
              }}
              disabled={busy}
            />
          </>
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
            <ExternalLink aria-hidden="true" />
            {t(($) => $.two_factor.browser_login)}
          </Button>
        ) : null}
      </CardContent>
      <CardFooter>
        <Button type="button" variant="ghost" className="w-full" disabled={busy} onClick={onBack}>
          {t(($) => $.common.back)}
        </Button>
      </CardFooter>
    </>
  );

  if (embedded) return sections;

  return (
    <div className="flex min-h-svh items-center justify-center px-4">
      <Card className="w-full max-w-sm">{sections}</Card>
    </div>
  );
}
