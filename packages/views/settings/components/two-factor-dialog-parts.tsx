"use client";

import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import {
  classifyTwoFactorError,
  useBeginTwoFactorPasskeyVerification,
  useSendTwoFactorEmailCode,
  type TwoFactorFailure,
} from "@multica/core/two-factor";
import type { TwoFactorMethod, TwoFactorSetupAuthorization } from "@multica/core/types";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { InputOTP, InputOTPGroup, InputOTPSlot } from "@multica/ui/components/ui/input-otp";
import { Download, Loader2 } from "@multica/ui/icons";
import { copyText } from "@multica/ui/lib/clipboard";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import {
  TWO_FACTOR_METHOD_ICONS,
  TwoFactorCodeEntry,
  TwoFactorError,
  TwoFactorMethodSwitch,
  useTwoFactorFailureMessage,
} from "../../auth/two-factor-code-entry";
import { useTwoFactorProofEntry, type TwoFactorProofEntry } from "../../auth/two-factor-proof";
import { useT } from "../../i18n";

// What the two-step verification dialogs share (MUL-11964): the shell that
// can refuse to close, the animated body, the recovery codes screen, and the
// step that authorizes adding a method.

export const CODE_LENGTH = 6;
const RESEND_SECONDS = 60;
const RECOVERY_CODES_FILE = "multica-recovery-codes.txt";
const COPIED_MS = 2000;

export const SPINNER = (
  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />
);

/**
 * The frame of every dialog here. Its content is mounted with the popup, so
 * a flow's first request goes out on opening, and the flow can hold the
 * dialog open through `setLocked` while it shows something that exists
 * nowhere else or waits for a request it must not abandon. `close` always
 * closes.
 *
 * Mount a fresh instance per opening (`key`) so no input survives a close.
 */
export function TwoFactorDialogShell({
  open,
  onOpenChange,
  className,
  children,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  className?: string;
  children: (dialog: { setLocked: (locked: boolean) => void; close: () => void }) => ReactNode;
}) {
  const [locked, setLocked] = useState(false);
  // A step that wants focus takes it. Otherwise it stays on the dialog: on the
  // first control, it would mark the other sign-in method as the one to use.
  const popupRef = useRef<HTMLDivElement>(null);
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && locked) return;
        onOpenChange(next);
      }}
    >
      <DialogContent
        ref={popupRef}
        initialFocus={popupRef}
        className={cn("sm:max-w-md", className)}
        showCloseButton={!locked}
      >
        {children({ setLocked, close: () => onOpenChange(false) })}
      </DialogContent>
    </Dialog>
  );
}

/**
 * Tells the shell whether the flow can be closed. A layout effect, so the
 * lock is in place before the render that needs it can be clicked.
 */
export function useDialogLock(setLocked: (locked: boolean) => void, locked: boolean) {
  useLayoutEffect(() => {
    setLocked(locked);
  }, [setLocked, locked]);
}

/** A failure in a dialog step, worded the way the sign-in step words its own. */
export const FormError = TwoFactorError;

/**
 * The dialog body. Switching steps fades the old one out and the new one in,
 * and the body eases to each new height (a step switch, an inline error), so
 * the centered dialog never jumps.
 */
export function StepBody({ step, children }: { step: string; children: ReactNode }) {
  const reduceMotion = useReducedMotion();
  if (reduceMotion) return <div>{children}</div>;
  return (
    <AnimatedHeight reserveHeight>
      <AnimatePresence mode="wait" initial={false}>
        <StepPane key={step}>{children}</StepPane>
      </AnimatePresence>
    </AnimatedHeight>
  );
}

function StepPane({ children }: { children: ReactNode }) {
  // The step on its way out takes no clicks and no focus.
  const isPresent = useIsPresent();
  return (
    <motion.div
      inert={!isPresent}
      initial={{ opacity: 0 }}
      animate={{ opacity: 1, transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ opacity: 0, transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.div>
  );
}

/** `copied` turns on for a moment after `show()`, for the copy button's check mark. */
export function useCopied(): [copied: boolean, show: () => void] {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(
    () => () => {
      if (timerRef.current !== null) clearTimeout(timerRef.current);
    },
    [],
  );
  const show = () => {
    if (timerRef.current !== null) clearTimeout(timerRef.current);
    setCopied(true);
    timerRef.current = setTimeout(() => {
      timerRef.current = null;
      setCopied(false);
    }, COPIED_MS);
  };
  return [copied, show];
}

export function RecoveryCodesHeader() {
  const { t } = useT("settings");
  return (
    <DialogHeader>
      <DialogTitle>{t(($) => $.account.two_factor.codes.title)}</DialogTitle>
      <DialogDescription>{t(($) => $.account.two_factor.codes.description)}</DialogDescription>
    </DialogHeader>
  );
}

export function RecoveryCodesBody({ codes }: { codes: string[] }) {
  const { t } = useT("settings");
  const [copied, showCopied] = useCopied();

  const copy = async () => {
    if (await copyText(codes.join("\n"))) showCopied();
    else toast.error(t(($) => $.account.two_factor.copy_failed));
  };

  const download = () => {
    const url = URL.createObjectURL(
      new Blob([`${codes.join("\n")}\n`], { type: "text/plain;charset=utf-8" }),
    );
    const link = document.createElement("a");
    link.href = url;
    link.download = RECOVERY_CODES_FILE;
    link.style.display = "none";
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
    window.setTimeout(() => URL.revokeObjectURL(url), 1000);
  };

  return (
    <div className="grid gap-3">
      <ul
        data-slot="recovery-codes"
        className="grid grid-cols-1 gap-x-6 gap-y-1.5 rounded-lg border border-surface-border bg-muted/50 px-4 py-3 font-mono text-body sm:grid-cols-2"
      >
        {codes.map((code) => (
          <li key={code} className="text-center select-all">
            {code}
          </li>
        ))}
      </ul>
      <div className="flex justify-center gap-2">
        <Button type="button" variant="outline" size="sm" onClick={() => void copy()}>
          <CopyCheckIcon copied={copied} />
          {t(($) => $.account.two_factor.codes.copy)}
        </Button>
        <Button type="button" variant="outline" size="sm" onClick={download}>
          <Download aria-hidden="true" />
          {t(($) => $.account.two_factor.codes.download)}
        </Button>
      </div>
    </div>
  );
}

/** The only way out of a dialog that is showing recovery codes. */
export function RecoveryCodesFooter({ onSaved }: { onSaved: () => void }) {
  const { t } = useT("settings");
  return (
    <DialogFooter>
      <Button type="button" onClick={onSaved}>
        {t(($) => $.account.two_factor.codes.saved)}
      </Button>
    </DialogFooter>
  );
}

/**
 * The sentence for a failed change to two-step verification. A rejected
 * proof reads the way it does at sign-in; the rest say what is out of date
 * or in the way.
 */
export function useTwoFactorSettingsFailureMessage() {
  const { t } = useT("settings");
  const proofMessage = useTwoFactorFailureMessage();
  return (failure: TwoFactorFailure): string => {
    switch (failure.kind) {
      case "invalid_code":
      case "passkey_failed":
      case "passkey_missing":
      case "rate_limited":
        return proofMessage(failure);
      case "already_enabled":
        return t(($) => $.account.two_factor.setup.already_enabled);
      case "not_enabled":
        return t(($) => $.account.two_factor.confirm.not_enabled);
      case "last_method":
        return t(($) => $.account.two_factor.confirm.last_method);
      case "setup_expired":
        return t(($) => $.account.two_factor.setup.expired);
      case "passkeys_unavailable":
        return t(($) => $.account.two_factor.passkey.unavailable);
      case "passkey_limit":
        return t(($) => $.account.two_factor.passkey.limit);
      case "passkey_exists":
        return t(($) => $.account.two_factor.passkey.exists);
      case "not_found":
        return t(($) => $.account.two_factor.passkey.not_found);
      case "other":
        return failure.message ?? t(($) => $.account.two_factor.failed);
      default:
        return t(($) => $.account.two_factor.failed);
    }
  };
}

/**
 * Starts the ceremony that proves a change with one of the account's
 * passkeys, for `useTwoFactorProofEntry`.
 */
export function useBeginPasskeyProof() {
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const begin = useBeginTwoFactorPasskeyVerification();
  return () => begin.mutateAsync({ userId });
}

/** What to do for `method`, in one sentence. */
export function ProofInstruction({ method }: { method: TwoFactorMethod }) {
  const { t } = useT("settings");
  const { t: tAuth } = useT("auth");
  return method === "passkey"
    ? t(($) => $.account.two_factor.confirm.passkey_description)
    : method === "totp"
      ? tAuth(($) => $.two_factor.totp_description)
      : tAuth(($) => $.two_factor.recovery_description);
}

/**
 * A second-step prompt inside a dialog: what to do for the method in use,
 * marked with that method's icon, the code input when it takes one, what
 * went wrong, and the other methods. It lines up with the dialog's title, and
 * the dialog's own button submits it.
 */
export function ProofFields({
  entry,
  instruction = true,
  showMethodSwitch = true,
}: {
  entry: TwoFactorProofEntry;
  /** Off where the dialog's description already is the instruction. */
  instruction?: boolean;
  /** Off where the dialog places alternative methods in its footer. */
  showMethodSwitch?: boolean;
}) {
  const { method } = entry;
  if (method === null) return null;
  const Icon = TWO_FACTOR_METHOD_ICONS[method];
  const hasSwitch = showMethodSwitch && entry.methods.some((m) => m !== method);
  if (!instruction && method === "passkey" && !entry.error && !hasSwitch) return null;
  return (
    <div className="flex w-full flex-col gap-3">
      {instruction ? (
        <p className="flex items-start gap-3 rounded-lg border border-surface-border bg-muted/40 p-3 text-body text-pretty text-foreground">
          <Icon className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
          <span className="min-w-0">
            <ProofInstruction method={method} />
          </span>
        </p>
      ) : null}
      {method === "passkey" ? null : (
        <TwoFactorCodeEntry
          method={method}
          code={entry.code}
          onCodeChange={entry.setCode}
          disabled={entry.busy}
          invalid={Boolean(entry.error)}
          shakeKey={entry.shakeKey}
          autoFocus
        />
      )}
      {entry.error ? <FormError>{entry.error}</FormError> : null}
      {/* Pulled out by the rows' own padding, so their icons meet the text's edge. */}
      {hasSwitch ? (
        <div className="-mx-2">
          <TwoFactorMethodSwitch
            methods={entry.methods}
            method={method}
            onMethodChange={entry.setMethod}
            disabled={entry.busy}
          />
        </div>
      ) : null}
    </div>
  );
}

/** The first step of adding a method, for the dialog that hosts it to lay out. */
export interface SetupAuthorizationStep {
  /** What goes under the dialog title while this step shows; null for nothing. */
  description: ReactNode;
  /** The contents of the step's form. */
  fields: ReactNode;
  canSubmit: boolean;
  /** Sending, or sent and accepted: the dialog is moving on. */
  busy: boolean;
  submit: () => void;
  /** Back to this step after what it authorized ran out, saying why. */
  restart: (notice: string) => void;
}

/**
 * The step that authorizes adding a sign-in method. An account without
 * two-step verification confirms its email with a code sent on opening; an
 * account that has it on proves it with a method it already has.
 *
 * `onAuthorize` sends the authorization with the request it is for. Reject
 * with the server's error to stay on this step.
 */
export function useSetupAuthorization({
  enabled,
  proofMethods,
  onAuthorize,
  describeFailure,
}: {
  /** Whether two-step verification was on when the dialog opened. */
  enabled: boolean;
  /** The methods the account can prove itself with; used when `enabled`. */
  proofMethods: readonly TwoFactorMethod[];
  onAuthorize: (authorization: TwoFactorSetupAuthorization) => Promise<void>;
  describeFailure: (failure: TwoFactorFailure) => string;
}): SetupAuthorizationStep {
  const { t } = useT("settings");
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const email = useAuthStore((s) => s.user?.email ?? "");
  const sendCode = useSendTwoFactorEmailCode();
  const beginPasskey = useBeginPasskeyProof();

  const [emailCode, setEmailCode] = useState("");
  const [sendState, setSendState] = useState<"sending" | "sent" | "failed">("sending");
  const [cooldown, setCooldown] = useState(0);
  const [codeError, setCodeError] = useState<string | null>(null);
  const [shakeKey, setShakeKey] = useState(0);
  const [notice, setNotice] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const requestedRef = useRef(false);

  const proof = useTwoFactorProofEntry({
    methods: enabled ? proofMethods : [],
    beginPasskey,
    onProof: onAuthorize,
    describeFailure,
  });

  useEffect(() => {
    if (cooldown <= 0) return;
    const timer = setTimeout(() => setCooldown((c) => c - 1), 1000);
    return () => clearTimeout(timer);
  }, [cooldown]);

  // Whether a send is in flight is read from sendState, which the request's
  // own promise settles. The first send starts in a mount effect, and React's
  // development double-mount detaches the mutation observer in between, so its
  // isPending would never clear.
  const sending = useRef(false);
  const requestEmailCode = () => {
    if (!userId || sending.current) return;
    sending.current = true;
    setSendState("sending");
    sendCode.mutateAsync({ userId }).then(
      () => {
        sending.current = false;
        setSendState("sent");
        setCooldown(RESEND_SECONDS);
      },
      (err: unknown) => {
        sending.current = false;
        const failure = classifyTwoFactorError(err);
        if (failure.kind === "rate_limited") {
          // Asked again within a minute (the dialog was reopened): the code
          // sent before still works.
          setSendState("sent");
          setCooldown(Math.max(1, Math.ceil((failure.retryAfterMs ?? RESEND_SECONDS * 1000) / 1000)));
          return;
        }
        setSendState("failed");
        setNotice(
          failure.kind === "other"
            ? (failure.message ?? t(($) => $.account.two_factor.setup.send_failed))
            : describeFailure(failure),
        );
      },
    );
  };

  // Opening the dialog asks for the code; there is nothing to click first.
  useEffect(() => {
    if (enabled || requestedRef.current || !userId) return;
    requestedRef.current = true;
    requestEmailCode();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  }, [userId]);

  if (enabled) {
    return {
      description: null,
      fields: (
        <>
          <ProofFields entry={proof} />
          {notice && !proof.error ? <FormError className="w-full text-left">{notice}</FormError> : null}
        </>
      ),
      canSubmit: proof.canSubmit,
      busy: proof.busy,
      submit: () => {
        setNotice(null);
        proof.submit();
      },
      restart: (why) => {
        proof.reset();
        setNotice(why);
      },
    };
  }

  const submitEmailCode = () => {
    if (emailCode.length !== CODE_LENGTH || submitting) return;
    setCodeError(null);
    setNotice(null);
    setSubmitting(true);
    onAuthorize({ emailCode }).then(
      () => {},
      (err: unknown) => {
        setSubmitting(false);
        const failure = classifyTwoFactorError(err);
        if (failure.kind === "invalid_code" || failure.kind === "rate_limited") {
          setEmailCode("");
          setShakeKey((k) => k + 1);
          setCodeError(
            failure.kind === "invalid_code"
              ? t(($) => $.account.two_factor.setup.email_code_invalid)
              : describeFailure(failure),
          );
          return;
        }
        setNotice(describeFailure(failure));
      },
    );
  };

  return {
    description:
      sendState === "failed" ? null : (
        <span aria-live="polite">
          {sendState === "sent"
            ? t(($) => $.account.two_factor.setup.email_description, { email })
            : t(($) => $.account.two_factor.setup.email_sending, { email })}
        </span>
      ),
    fields: (
      <>
        <InputOTP
          autoFocus
          maxLength={CODE_LENGTH}
          value={emailCode}
          onChange={(value) => {
            setEmailCode(value.replace(/\D/g, ""));
            setCodeError(null);
          }}
          disabled={submitting}
          aria-label={t(($) => $.account.two_factor.setup.email_code_label)}
          aria-invalid={!!codeError}
          invalidShakeKey={shakeKey}
        >
          <InputOTPGroup>
            {Array.from({ length: CODE_LENGTH }, (_, index) => (
              <InputOTPSlot key={index} index={index} />
            ))}
          </InputOTPGroup>
        </InputOTP>
        {codeError ? <FormError>{codeError}</FormError> : null}
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="tabular-nums"
          onClick={() => {
            setNotice(null);
            requestEmailCode();
          }}
          disabled={sendState === "sending" || cooldown > 0 || submitting}
          aria-busy={sendState === "sending" || undefined}
        >
          {sendState === "sending" ? SPINNER : null}
          {cooldown > 0
            ? t(($) => $.account.two_factor.setup.resend_in, { seconds: cooldown })
            : t(($) => $.account.two_factor.setup.resend_code)}
        </Button>
        {notice ? <FormError>{notice}</FormError> : null}
      </>
    ),
    canSubmit: emailCode.length === CODE_LENGTH,
    busy: submitting,
    submit: submitEmailCode,
    restart: (why) => {
      // What was authorized is gone, and authorizing again takes a new
      // emailed code.
      setSubmitting(false);
      setEmailCode("");
      setCodeError(null);
      requestEmailCode();
      setNotice(why);
    },
  };
}
