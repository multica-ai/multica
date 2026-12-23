"use client";

import { useCallback, type Ref } from "react";
import type { TwoFactorFailure } from "@multica/core/two-factor";
import type { TwoFactorMethod } from "@multica/core/types";
import { Input } from "@multica/ui/components/ui/input";
import { InputOTP, InputOTPGroup, InputOTPSlot } from "@multica/ui/components/ui/input-otp";
import { useLocale, useT } from "../i18n";

/** The methods this client can ask for, in the order they are offered. */
export const TWO_FACTOR_METHODS: readonly TwoFactorMethod[] = ["totp", "recovery_code"];
export const TWO_FACTOR_TOTP_LENGTH = 6;

/** Whether `code` is complete enough to send for `method`. */
export function isTwoFactorCodeComplete(method: TwoFactorMethod, code: string) {
  return method === "totp" ? code.length === TWO_FACTOR_TOTP_LENGTH : code.trim().length > 0;
}

/**
 * The sentence for a rejected code, shared by every prompt that asks for one.
 * A lockout says when it ends, as a time of day in the reader's locale.
 */
export function useTwoFactorFailureMessage() {
  const { t } = useT("auth");
  const locale = useLocale();
  return useCallback(
    (failure: TwoFactorFailure): string => {
      switch (failure.kind) {
        case "invalid_code":
          return t(($) => $.two_factor.code_invalid);
        case "rate_limited":
          return failure.retryAfterMs != null
            ? t(($) => $.two_factor.locked_until, {
                time: new Intl.DateTimeFormat(locale, { timeStyle: "short" }).format(
                  new Date(Date.now() + failure.retryAfterMs),
                ),
              })
            : t(($) => $.two_factor.locked);
        case "other":
          return failure.message ?? t(($) => $.two_factor.failed);
        default:
          return t(($) => $.two_factor.failed);
      }
    },
    [t, locale],
  );
}

/**
 * The code that proves two-step verification: six digits from an
 * authenticator app, or a recovery code typed as text, with a switch between
 * the two. The state lives with the caller, which also decides when to send:
 * `onComplete` fires when the sixth authenticator digit lands.
 */
export function TwoFactorCodeEntry({
  methods = TWO_FACTOR_METHODS,
  method,
  onMethodChange,
  code,
  onCodeChange,
  onComplete,
  disabled = false,
  error,
  shakeKey = 0,
  inputRef,
  autoFocus = false,
}: {
  /** Methods to offer; the switch shows only when there are two. */
  methods?: readonly TwoFactorMethod[];
  method: TwoFactorMethod;
  onMethodChange: (method: TwoFactorMethod) => void;
  code: string;
  onCodeChange: (code: string) => void;
  onComplete?: (code: string) => void;
  disabled?: boolean;
  error?: string | null;
  /** Increment to replay the shake on a repeated wrong code. */
  shakeKey?: number;
  inputRef?: Ref<HTMLInputElement>;
  autoFocus?: boolean;
}) {
  const { t } = useT("auth");
  const other = methods.find((m) => m !== method);

  return (
    <div className="flex w-full flex-col items-center gap-3">
      {method === "totp" ? (
        <InputOTP
          ref={inputRef}
          autoFocus={autoFocus}
          maxLength={TWO_FACTOR_TOTP_LENGTH}
          value={code}
          aria-label={t(($) => $.two_factor.totp_label)}
          aria-invalid={Boolean(error)}
          invalidShakeKey={shakeKey}
          disabled={disabled}
          onChange={(value) => {
            const digits = value.replace(/\D/g, "");
            onCodeChange(digits);
            if (digits.length === TWO_FACTOR_TOTP_LENGTH) onComplete?.(digits);
          }}
        >
          <InputOTPGroup>
            {Array.from({ length: TWO_FACTOR_TOTP_LENGTH }, (_, index) => (
              <InputOTPSlot key={index} index={index} />
            ))}
          </InputOTPGroup>
        </InputOTP>
      ) : (
        <Input
          ref={inputRef}
          autoFocus={autoFocus}
          type="text"
          value={code}
          onChange={(event) => onCodeChange(event.target.value)}
          aria-label={t(($) => $.two_factor.recovery_label)}
          aria-invalid={Boolean(error)}
          // eslint-disable-next-line no-restricted-syntax -- the code's shape, not words
          placeholder="XXXX-XXXX-XXXX-XXXX"
          autoComplete="off"
          autoCapitalize="characters"
          autoCorrect="off"
          spellCheck={false}
          disabled={disabled}
          className="text-center font-mono"
        />
      )}
      {error ? (
        <p role="alert" className="text-center text-body text-destructive">
          {error}
        </p>
      ) : null}
      {other ? (
        <button
          type="button"
          onClick={() => onMethodChange(other)}
          disabled={disabled}
          className="text-body text-primary underline-offset-4 hover:underline disabled:cursor-not-allowed disabled:text-muted-foreground disabled:no-underline"
        >
          {other === "recovery_code"
            ? t(($) => $.two_factor.use_recovery_code)
            : t(($) => $.two_factor.use_authenticator)}
        </button>
      ) : null}
    </div>
  );
}
