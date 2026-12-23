"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { classifyTwoFactorError } from "@multica/core/two-factor";
import type { TwoFactorMethod } from "@multica/core/types";
import {
  Card,
  CardHeader,
  CardTitle,
  CardDescription,
  CardContent,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";
import {
  TWO_FACTOR_METHODS,
  TwoFactorCodeEntry,
  isTwoFactorCodeComplete,
  useTwoFactorFailureMessage,
} from "./two-factor-code-entry";

export interface TwoFactorStepProps {
  logo?: ReactNode;
  /** What the server accepts for this challenge. Ones this client does not know are left out. */
  methods: readonly string[];
  /**
   * Answers the challenge, then carries on with whatever follows sign-in.
   * Reject with the server's error to keep the person on this step. Once it
   * resolves the step stays busy: the caller is moving on.
   */
  onVerify: (method: TwoFactorMethod, code: string) => Promise<void>;
  /** The challenge is unknown, expired or out of attempts: sign-in starts over. */
  onExpired: () => void;
  onBack: () => void;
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
  onExpired,
  onBack,
  embedded = false,
}: TwoFactorStepProps) {
  const { t } = useT("auth");
  const failureMessage = useTwoFactorFailureMessage();
  const offered = TWO_FACTOR_METHODS.filter((m) => methods.includes(m));
  const [method, setMethod] = useState<TwoFactorMethod>(offered[0] ?? "totp");
  const [code, setCode] = useState("");
  const [error, setError] = useState("");
  const [shakeKey, setShakeKey] = useState(0);
  const [verifying, setVerifying] = useState(false);
  const inputRef = useRef<HTMLInputElement>(null);

  // On arrival, after switching method, and when a rejected code hands the
  // (disabled while sending) input back.
  useEffect(() => {
    if (!verifying) inputRef.current?.focus();
  }, [verifying, method]);

  const submit = (value: string) => {
    if (verifying || !isTwoFactorCodeComplete(method, value)) return;
    setVerifying(true);
    setError("");
    onVerify(method, value.trim()).then(
      () => {},
      (err: unknown) => {
        const failure = classifyTwoFactorError(err);
        if (failure.kind === "challenge_expired") {
          onExpired();
          return;
        }
        setVerifying(false);
        setCode("");
        setShakeKey((k) => k + 1);
        setError(failureMessage(failure));
      },
    );
  };

  const sections = (
    <div className="flex flex-col gap-4">
      <CardHeader className="text-center">
        {logo && <div className="mx-auto mb-4">{logo}</div>}
        <CardTitle className="text-display-sm">{t(($) => $.two_factor.title)}</CardTitle>
        <CardDescription>
          {offered.length === 0
            ? t(($) => $.two_factor.unsupported)
            : method === "totp"
              ? t(($) => $.two_factor.totp_description)
              : t(($) => $.two_factor.recovery_description)}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col items-center gap-3">
        {offered.length > 0 ? (
          <form
            className="flex w-full flex-col items-center gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              submit(code);
            }}
          >
            <TwoFactorCodeEntry
              methods={offered}
              method={method}
              onMethodChange={(next) => {
                setMethod(next);
                setCode("");
                setError("");
              }}
              code={code}
              onCodeChange={(value) => {
                if (error) setError("");
                setCode(value);
              }}
              onComplete={submit}
              disabled={verifying}
              error={error}
              shakeKey={shakeKey}
              inputRef={inputRef}
            />
            {method === "recovery_code" ? (
              <Button
                type="submit"
                className="w-full"
                size="lg"
                disabled={verifying || !isTwoFactorCodeComplete(method, code)}
              >
                {verifying ? t(($) => $.two_factor.verifying) : t(($) => $.two_factor.verify)}
              </Button>
            ) : null}
          </form>
        ) : null}
        <Button
          type="button"
          variant="ghost"
          className="w-full"
          disabled={verifying}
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
