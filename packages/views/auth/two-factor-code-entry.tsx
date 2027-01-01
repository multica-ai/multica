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
  variant = "rows",
}: {
  methods: readonly TwoFactorMethod[];
  method: TwoFactorMethod;
  onMethodChange: (method: TwoFactorMethod) => void;
  disabled?: boolean;
  /**
   * `cards` sets them apart under a rule that says "or", each a bordered
   * option: for a prompt that ends in its own button, which they follow.
   */
  variant?: "rows" | "cards";
}) {
  const { t } = useT("auth");
  const others = methods.filter((m) => m !== method);
  if (others.length === 0) return null;
  const cards = variant === "cards";
  const rows = others.map((other) => {
    const Icon = TWO_FACTOR_METHOD_ICONS[other];
    return (
      <Button
        key={other}
        type="button"
        variant={cards ? "outline" : "ghost"}
        onClick={() => onMethodChange(other)}
        disabled={disabled}
        // A row, not a pill: the label wraps in the longer languages
        // instead of being cut.
        className={cn(
          "h-auto w-full justify-start gap-3 px-3 py-2 text-left font-normal whitespace-normal",
          cards ? "min-h-13 rounded-xl text-body-lg" : "min-h-9",
        )}
      >
        {cards ? (
          <span className="flex size-7 shrink-0 items-center justify-center rounded-md border border-surface-border bg-muted/60 text-muted-foreground">
            <Icon className="size-4" aria-hidden="true" />
          </span>
        ) : (
          <Icon className="size-4 text-muted-foreground" aria-hidden="true" />
        )}
        <span className="min-w-0 flex-1">
          {other === "passkey"
            ? t(($) => $.two_factor.use_passkey)
            : other === "recovery_code"
              ? t(($) => $.two_factor.use_recovery_code)
              : t(($) => $.two_factor.use_authenticator)}
        </span>
        <ChevronRight className="size-4 text-faint-foreground" aria-hidden="true" />
      </Button>
    );
  });
  if (!cards) {
    return (
      <div data-slot="two-factor-methods" className="flex w-full flex-col gap-0.5">
        {rows}
      </div>
    );
  }
  return (
    <div data-slot="two-factor-methods" className="flex w-full flex-col gap-4">
      <div className="flex items-center gap-3 text-label text-muted-foreground">
        <span className="h-px flex-1 bg-surface-border" aria-hidden="true" />
        {t(($) => $.two_factor.or)}
        <span className="h-px flex-1 bg-surface-border" aria-hidden="true" />
      </div>
      <div className="flex flex-col gap-2">{rows}</div>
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
  size = "default",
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
  /** `lg` draws the six boxes as tall as the large button they sit above. */
  size?: "default" | "lg";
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
                // 40px keeps six of them inside a 320px window.
                className={size === "lg" ? "size-10 text-title-sm font-medium sm:size-11" : undefined}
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
