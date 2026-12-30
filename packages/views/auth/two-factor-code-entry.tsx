"use client";

import { useCallback, type ReactNode, type Ref } from "react";
import type { TwoFactorFailure } from "@multica/core/two-factor";
import type { TwoFactorCodeMethod, TwoFactorMethod } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { InputOTP, InputOTPGroup, InputOTPSlot } from "@multica/ui/components/ui/input-otp";
import { ChevronRight, FileText, KeyRound, Smartphone } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useLocale, useT } from "../i18n";

/** The methods this client can ask for, in the order they are offered. */
export const TWO_FACTOR_METHODS: readonly TwoFactorMethod[] = ["passkey", "totp", "recovery_code"];
export const TWO_FACTOR_TOTP_LENGTH = 6;
/** One icon per method, wherever a method is named: sign-in, settings, dialogs. */
export const TWO_FACTOR_METHOD_ICONS = {
  passkey: KeyRound,
  totp: Smartphone,
  recovery_code: FileText,
} as const satisfies Record<TwoFactorMethod, unknown>;

/** Whether `code` is complete enough to send for `method`. */
export function isTwoFactorCodeComplete(method: TwoFactorCodeMethod, code: string) {
  return method === "totp" ? code.length === TWO_FACTOR_TOTP_LENGTH : code.trim().length > 0;
}

/**
 * The sentence for a rejected second step, shared by every prompt that asks
 * for one. A lockout says when it ends, as a time of day in the reader's
 * locale.
 */
export function useTwoFactorFailureMessage() {
  const { t } = useT("auth");
  const locale = useLocale();
  return useCallback(
    (failure: TwoFactorFailure): string => {
      switch (failure.kind) {
        case "invalid_code":
          return t(($) => $.two_factor.code_invalid);
        case "passkey_failed":
          return t(($) => $.two_factor.passkey_failed);
        case "passkey_missing":
        case "passkeys_unavailable":
          return t(($) => $.two_factor.passkey_unavailable);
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
 * The other ways of proving the second step, one row each. Renders nothing
 * when `method` is the only one offered.
 */
export function TwoFactorMethodSwitch({
  methods,
  method,
  onMethodChange,
  disabled = false,
  inline = false,
}: {
  methods: readonly TwoFactorMethod[];
  method: TwoFactorMethod;
  onMethodChange: (method: TwoFactorMethod) => void;
  disabled?: boolean;
  /** Quiet single-action footer switch instead of stacked rows. */
  inline?: boolean;
}) {
  const { t } = useT("auth");
  const others = methods.filter((m) => m !== method);
  if (others.length === 0) return null;
  return (
    <div
      data-slot="two-factor-methods"
      className={inline ? "flex flex-wrap items-center gap-1" : "flex w-full flex-col gap-0.5"}
    >
      {others.map((other) => {
        const Icon = TWO_FACTOR_METHOD_ICONS[other];
        const label =
          other === "passkey"
            ? t(($) => $.two_factor.use_passkey)
            : other === "recovery_code"
              ? t(($) => $.two_factor.use_recovery_code)
              : t(($) => $.two_factor.use_authenticator);
        if (inline) {
          return (
            <Button
              key={other}
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => onMethodChange(other)}
              disabled={disabled}
              className="h-auto min-h-7 justify-start gap-2 px-2 py-1 text-left font-normal whitespace-normal text-muted-foreground hover:text-foreground"
            >
              <Icon className="size-3.5 shrink-0" aria-hidden="true" />
              <span>{label}</span>
            </Button>
          );
        }
        return (
          <Button
            key={other}
            type="button"
            variant="ghost"
            size="sm"
            onClick={() => onMethodChange(other)}
            disabled={disabled}
            // A row, not a pill: the label wraps in the longer languages
            // instead of being cut.
            className="h-auto min-h-8 w-full justify-start gap-2 px-2 py-1 text-left font-normal whitespace-normal text-muted-foreground hover:text-foreground"
          >
            <Icon className="size-3.5 shrink-0" aria-hidden="true" />
            <span className="min-w-0 flex-1">{label}</span>
            <ChevronRight className="size-3.5 text-faint-foreground" aria-hidden="true" />
          </Button>
        );
      })}
    </div>
  );
}

/**
 * The code that proves two-step verification: six digits from an
 * authenticator app, or a recovery code typed as text. The state lives with
 * the caller, which also words a rejection and decides when to send:
 * `onComplete` fires when the sixth authenticator digit lands.
 */
export function TwoFactorCodeEntry({
  method,
  code,
  onCodeChange,
  onComplete,
  disabled = false,
  invalid = false,
  shakeKey = 0,
  inputRef,
  autoFocus = false,
}: {
  method: TwoFactorCodeMethod;
  code: string;
  onCodeChange: (code: string) => void;
  onComplete?: (code: string) => void;
  disabled?: boolean;
  /** The last code was turned down. */
  invalid?: boolean;
  /** Increment to replay the shake on a repeated wrong code. */
  shakeKey?: number;
  inputRef?: Ref<HTMLInputElement>;
  autoFocus?: boolean;
}) {
  const { t } = useT("auth");

  if (method === "totp") {
    return (
      // Centered by its parent, at its own width: the field behind the six
      // boxes is wider than they are, and a box stretched across a clipped
      // card would let it scroll the card sideways.
      <div className="flex justify-center">
        <InputOTP
          ref={inputRef}
          autoFocus={autoFocus}
          maxLength={TWO_FACTOR_TOTP_LENGTH}
          value={code}
          aria-label={t(($) => $.two_factor.totp_label)}
          aria-invalid={invalid}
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
              <InputOTPSlot
                key={index}
                index={index}
                className="size-10 text-title-sm font-medium"
              />
            ))}
          </InputOTPGroup>
        </InputOTP>
      </div>
    );
  }
  return (
    <Input
      ref={inputRef}
      autoFocus={autoFocus}
      type="text"
      value={code}
      onChange={(event) => onCodeChange(event.target.value)}
      aria-label={t(($) => $.two_factor.recovery_label)}
      aria-invalid={invalid}
      // eslint-disable-next-line no-restricted-syntax -- the code's shape, not words
      placeholder="XXXX-XXXX-XXXX-XXXX"
      autoComplete="off"
      autoCapitalize="characters"
      autoCorrect="off"
      spellCheck={false}
      disabled={disabled}
      className="text-center font-mono"
    />
  );
}

/** Why a second step was turned down, under the control it is about. */
export function TwoFactorError({ children, className }: { children: ReactNode; className?: string }) {
  return (
    <p role="alert" className={cn("text-center text-body text-balance text-destructive", className)}>
      {children}
    </p>
  );
}
