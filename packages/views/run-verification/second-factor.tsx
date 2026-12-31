"use client";

import { useEffect, useRef, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { twoFactorStatusOptions } from "@multica/core/two-factor";
import type { TwoFactorVerification } from "@multica/core/types";
import { useWorkspacePaths } from "@multica/core/paths";
import { Button } from "@multica/ui/components/ui/button";
import {
  DialogClose,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { KeyRound, Loader2, ShieldCheck, XIcon } from "@multica/ui/icons";
import { TwoFactorCodeEntry, TwoFactorMethodSwitch } from "../auth/two-factor-code-entry";
import {
  usePasskeysUsable,
  useTwoFactorProofEntry,
  verificationMethods,
  type TwoFactorProofEntry,
} from "../auth/two-factor-proof";
import { useT } from "../i18n";
import { AppLink } from "../navigation";
import {
  FormError,
  ProofInstruction,
  useBeginPasskeyProof,
} from "../settings/components/two-factor-dialog-parts";

/** The frame of a dialog that asks: roomier than a form's, one column. */
export const SECOND_FACTOR_DIALOG = "gap-5 p-5";

export interface SecondFactor {
  /** Whether the account can answer here, once that is known. */
  state: "loading" | "failed" | "not_set_up" | "not_usable_here" | "ready";
  retry: () => void;
  entry: TwoFactorProofEntry;
}

/** One question for the account's second step, with the methods that work here. */
export function useSecondFactor(onProof: (proof: TwoFactorVerification) => Promise<void>): SecondFactor {
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const { data: status, isError, refetch } = useQuery({
    ...twoFactorStatusOptions(userId),
    enabled: !!userId,
  });
  const methods = verificationMethods(status, usePasskeysUsable());
  const beginPasskey = useBeginPasskeyProof();
  const entry = useTwoFactorProofEntry({ methods, beginPasskey, onProof });
  return {
    state: !status
      ? isError
        ? "failed"
        : "loading"
      : !status.enabled
        ? "not_set_up"
        : methods.length === 0
          ? "not_usable_here"
          : "ready",
    retry: () => void refetch(),
    entry,
  };
}

/**
 * The top of a dialog that asks: the mark of what it is, the way out, and one
 * sentence on what to do for the method in use. The dialog leaves its own
 * close button off; this one lines up with the mark.
 */
export function SecondFactorHeader({
  factor,
  asks = true,
  closeLabel,
  closable,
}: {
  factor: SecondFactor;
  /** Off once nothing is asked: an earlier verification still covers it. */
  asks?: boolean;
  closeLabel: string;
  /** Off while a request that must not be abandoned is out. */
  closable: boolean;
}) {
  const { t } = useT("auth");
  const { method } = factor.entry;
  return (
    <DialogHeader className="gap-4">
      <div className="flex min-h-9 items-center justify-between">
        <span className="flex size-9 items-center justify-center rounded-lg border border-surface-border bg-muted/60">
          <ShieldCheck className="size-5" aria-hidden="true" />
        </span>
        {closable ? (
          <DialogClose
            render={<Button variant="ghost" size="icon-lg" className="text-muted-foreground" />}
          >
            <XIcon aria-hidden="true" />
            <span className="sr-only">{closeLabel}</span>
          </DialogClose>
        ) : null}
      </div>
      <div className="flex flex-col gap-1">
        <DialogTitle className="text-title leading-tight font-semibold text-balance">
          {t(($) => $.two_factor.title)}
        </DialogTitle>
        {asks ? (
          <DialogDescription>
            {factor.state === "ready" && method ? (
              <ProofInstruction method={method} />
            ) : (
              t(($) => $.second_factor.description)
            )}
          </DialogDescription>
        ) : null}
      </div>
    </DialogHeader>
  );
}

/**
 * The body of a dialog that asks: the answer and the button that sends it,
 * then the other methods; or what to do before it can be asked. The button
 * submits the form it is in.
 */
export function SecondFactorFields({
  factor,
  onLeave,
  submitLabel,
  busy = factor.entry.busy,
  disabled = false,
}: {
  factor: SecondFactor;
  onLeave: () => void;
  /** What the button says for the method in use. */
  submitLabel: ReactNode;
  /** The answer is out, or what it started is. */
  busy?: boolean;
  /** There is nothing to send the answer for. */
  disabled?: boolean;
}) {
  const { t } = useT("auth");
  const paths = useWorkspacePaths();
  const { entry } = factor;
  const { method } = entry;
  // A rejected code hands the input back, emptied: typing goes on from there.
  const codeRef = useRef<HTMLInputElement>(null);
  const rejected = !busy && Boolean(entry.error);
  useEffect(() => {
    if (rejected) codeRef.current?.focus();
  }, [rejected]);
  switch (factor.state) {
    case "loading":
      return <Skeleton className="h-11 w-full" />;
    case "failed":
      return (
        <div role="alert" className="flex flex-col items-center gap-3 text-body text-muted-foreground">
          {t(($) => $.second_factor.load_failed)}
          <Button type="button" variant="outline" size="sm" onClick={factor.retry}>
            {t(($) => $.second_factor.retry)}
          </Button>
        </div>
      );
    case "ready":
      if (method === null) return null;
      return (
        <div className="flex flex-col gap-4">
          {method === "passkey" ? null : (
            <TwoFactorCodeEntry
              method={method}
              code={entry.code}
              onCodeChange={entry.setCode}
              disabled={busy}
              invalid={Boolean(entry.error)}
              shakeKey={entry.shakeKey}
              inputRef={codeRef}
              autoFocus
              size="lg"
            />
          )}
          {/* Under what it is about: the code, or the passkey's button. */}
          {entry.error && method !== "passkey" ? <FormError>{entry.error}</FormError> : null}
          <SecondFactorSubmit
            // A new button per method, so picking the passkey hands it the focus.
            key={method}
            autoFocus={method === "passkey"}
            icon={method === "passkey" ? <KeyRound aria-hidden="true" /> : null}
            busy={busy}
            disabled={disabled || !entry.canSubmit}
          >
            {submitLabel}
          </SecondFactorSubmit>
          {entry.error && method === "passkey" ? <FormError>{entry.error}</FormError> : null}
          <TwoFactorMethodSwitch
            methods={entry.methods}
            method={method}
            onMethodChange={entry.setMethod}
            disabled={busy}
            variant="cards"
          />
        </div>
      );
    default:
      return (
        <div className="flex flex-col items-center gap-3 text-center text-body text-pretty text-muted-foreground">
          {factor.state === "not_set_up"
            ? t(($) => $.second_factor.setup)
            : t(($) => $.two_factor.passkey_unavailable)}
          <Button
            variant="outline"
            size="sm"
            nativeButton={false}
            render={<AppLink href={paths.settings()} onClick={onLeave} />}
          >
            {t(($) => $.second_factor.open_settings)}
          </Button>
        </div>
      );
  }
}

/** The one button a dialog that asks is about: as wide as the dialog, a size up. */
export function SecondFactorSubmit({
  icon = null,
  busy,
  disabled,
  autoFocus,
  children,
}: {
  icon?: ReactNode;
  busy: boolean;
  disabled: boolean;
  autoFocus?: boolean;
  children: ReactNode;
}) {
  return (
    <Button
      type="submit"
      size="lg"
      className="h-11 w-full rounded-xl text-body-lg"
      autoFocus={autoFocus}
      disabled={busy || disabled}
      aria-busy={busy || undefined}
    >
      {busy ? (
        <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden="true" />
      ) : (
        icon
      )}
      {children}
    </Button>
  );
}
