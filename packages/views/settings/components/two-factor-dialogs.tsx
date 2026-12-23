"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { QRCode } from "react-qr-code";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import {
  classifyTwoFactorError,
  useConfirmTwoFactorTotp,
  useDisableTwoFactor,
  useRegenerateTwoFactorRecoveryCodes,
  useSendTwoFactorEmailCode,
  useSetupTwoFactorTotp,
} from "@multica/core/two-factor";
import type { TwoFactorMethod, TwoFactorTotpSetup } from "@multica/core/types";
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
import {
  TwoFactorCodeEntry,
  isTwoFactorCodeComplete,
  useTwoFactorFailureMessage,
} from "../../auth/two-factor-code-entry";
import { useT } from "../../i18n";

const CODE_LENGTH = 6;
const RESEND_SECONDS = 60;
const EMAIL_FORM_ID = "two-factor-setup-email";
const TOTP_FORM_ID = "two-factor-setup-totp";
const CONFIRM_FORM_ID = "two-factor-confirm";
const RECOVERY_CODES_FILE = "multica-recovery-codes.txt";
const COPIED_MS = 2000;
const TOTP_ONLY: readonly TwoFactorMethod[] = ["totp"];

const SPINNER = (
  <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" aria-hidden="true" />
);

/**
 * Turning two-step verification on: confirm the account email with a code
 * sent to it, scan the secret into an authenticator app and prove it with a
 * code, then save the recovery codes.
 *
 * The recovery codes exist only in this dialog, so from the moment the last
 * request is sent it stays open until the person says they saved them.
 *
 * Mount a fresh instance per opening (`key`) so no input survives a close.
 */
export function TwoFactorSetupDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const confirm = useConfirmTwoFactorTotp();
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const locked = confirm.isPending || recoveryCodes !== null;
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && locked) return;
        onOpenChange(next);
      }}
    >
      <DialogContent className="sm:max-w-md" showCloseButton={!locked}>
        {/* Mounted with the popup, so the email code is requested on opening. */}
        <SetupFlow
          confirm={confirm}
          recoveryCodes={recoveryCodes}
          onRecoveryCodes={setRecoveryCodes}
          onClose={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  );
}

function SetupFlow({
  confirm,
  recoveryCodes,
  onRecoveryCodes,
  onClose,
}: {
  confirm: ReturnType<typeof useConfirmTwoFactorTotp>;
  recoveryCodes: string[] | null;
  onRecoveryCodes: (codes: string[]) => void;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const failureMessage = useTwoFactorFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const email = useAuthStore((s) => s.user?.email ?? "");
  const sendCode = useSendTwoFactorEmailCode();
  const setup = useSetupTwoFactorTotp();

  const [totp, setTotp] = useState<TwoFactorTotpSetup | null>(null);
  const [emailCode, setEmailCode] = useState("");
  const [totpCode, setTotpCode] = useState("");
  const [sendState, setSendState] = useState<"sending" | "sent" | "failed">("sending");
  const [cooldown, setCooldown] = useState(0);
  const [codeError, setCodeError] = useState<string | null>(null);
  const [shakeKey, setShakeKey] = useState(0);
  const [formError, setFormError] = useState<string | null>(null);
  const requestedRef = useRef(false);
  const [secretCopied, showSecretCopied] = useCopied();

  const step = recoveryCodes ? "codes" : totp ? "totp" : "email";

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
        setFormError(
          failure.kind === "already_enabled"
            ? t(($) => $.account.two_factor.setup.already_enabled)
            : ((failure.kind === "other" && failure.message) ||
                t(($) => $.account.two_factor.setup.send_failed)),
        );
      },
    );
  };

  // Opening the dialog asks for the code; there is nothing to click first.
  useEffect(() => {
    if (requestedRef.current || !userId) return;
    requestedRef.current = true;
    requestEmailCode();
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per opening
  }, [userId]);

  const handleFailure = (err: unknown, at: "email" | "totp") => {
    const failure = classifyTwoFactorError(err);
    const clearCode = () => {
      if (at === "email") setEmailCode("");
      else setTotpCode("");
      setShakeKey((k) => k + 1);
    };
    switch (failure.kind) {
      case "invalid_code":
        clearCode();
        setCodeError(
          at === "email"
            ? t(($) => $.account.two_factor.setup.email_code_invalid)
            : failureMessage(failure),
        );
        return;
      case "rate_limited":
        clearCode();
        setCodeError(failureMessage(failure));
        return;
      case "setup_expired":
        // The secret is gone, and a new one takes a new emailed code.
        setTotp(null);
        setTotpCode("");
        setEmailCode("");
        setCodeError(null);
        requestEmailCode();
        setFormError(t(($) => $.account.two_factor.setup.expired));
        return;
      case "already_enabled":
        setFormError(t(($) => $.account.two_factor.setup.already_enabled));
        return;
      default:
        setFormError(
          (failure.kind === "other" && failure.message) ||
            t(($) => $.account.two_factor.setup.failed),
        );
    }
  };

  const submitEmailCode = () => {
    if (emailCode.length !== CODE_LENGTH || setup.isPending) return;
    setCodeError(null);
    setFormError(null);
    setup.mutateAsync({ userId, emailCode }).then(
      (result) => setTotp(result),
      (err: unknown) => handleFailure(err, "email"),
    );
  };

  const submitTotpCode = () => {
    if (totpCode.length !== CODE_LENGTH || confirm.isPending) return;
    setCodeError(null);
    setFormError(null);
    confirm.mutateAsync({ userId, code: totpCode }).then(onRecoveryCodes, (err: unknown) =>
      handleFailure(err, "totp"),
    );
  };

  const copySecret = async () => {
    if (!totp) return;
    if (await copyText(totp.secret)) showSecretCopied();
    else toast.error(t(($) => $.account.two_factor.copy_failed));
  };

  if (recoveryCodes) {
    return (
      <>
        <RecoveryCodesHeader />
        <StepBody step={step}>
          <RecoveryCodesBody codes={recoveryCodes} />
        </StepBody>
        <RecoveryCodesFooter onSaved={onClose} />
      </>
    );
  }

  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.account.two_factor.setup.title)}</DialogTitle>
        {totp ? (
          <DialogDescription>
            {t(($) => $.account.two_factor.setup.scan_description)}
          </DialogDescription>
        ) : sendState !== "failed" ? (
          <DialogDescription aria-live="polite">
            {sendState === "sent"
              ? t(($) => $.account.two_factor.setup.email_description, { email })
              : t(($) => $.account.two_factor.setup.email_sending, { email })}
          </DialogDescription>
        ) : null}
      </DialogHeader>

      <StepBody step={step}>
        {totp ? (
          <form
            id={TOTP_FORM_ID}
            className="flex flex-col items-center gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              submitTotpCode();
            }}
          >
            <div className="rounded-md border bg-white p-3">
              <QRCode value={totp.otpauth_url} size={176} />
            </div>
            <div className="flex w-full flex-col items-center gap-1">
              <p className="text-center text-caption text-muted-foreground">
                {t(($) => $.account.two_factor.setup.secret_label)}
              </p>
              <div className="flex max-w-full items-center gap-1">
                <code className="rounded-xs bg-muted px-1.5 py-0.5 font-mono text-caption break-all select-all">
                  {totp.secret}
                </code>
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-xs"
                  aria-label={t(($) => $.account.two_factor.setup.copy_secret)}
                  onClick={() => void copySecret()}
                >
                  <CopyCheckIcon copied={secretCopied} />
                </Button>
              </div>
            </div>
            <TwoFactorCodeEntry
              methods={TOTP_ONLY}
              method="totp"
              onMethodChange={() => {}}
              code={totpCode}
              onCodeChange={(value) => {
                setTotpCode(value);
                setCodeError(null);
              }}
              disabled={confirm.isPending}
              error={codeError}
              shakeKey={shakeKey}
              autoFocus
            />
            {formError ? <FormError>{formError}</FormError> : null}
          </form>
        ) : (
          <form
            id={EMAIL_FORM_ID}
            className="flex flex-col items-center gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              submitEmailCode();
            }}
          >
            <InputOTP
              autoFocus
              maxLength={CODE_LENGTH}
              value={emailCode}
              onChange={(value) => {
                setEmailCode(value.replace(/\D/g, ""));
                setCodeError(null);
              }}
              disabled={setup.isPending}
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
                setFormError(null);
                requestEmailCode();
              }}
              disabled={sendState === "sending" || cooldown > 0 || setup.isPending}
              aria-busy={sendState === "sending" || undefined}
            >
              {sendState === "sending" ? SPINNER : null}
              {cooldown > 0
                ? t(($) => $.account.two_factor.setup.resend_in, { seconds: cooldown })
                : t(($) => $.account.two_factor.setup.resend_code)}
            </Button>
            {formError ? <FormError>{formError}</FormError> : null}
          </form>
        )}
      </StepBody>

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={confirm.isPending}>
          {t(($) => $.account.two_factor.setup.cancel)}
        </Button>
        {/* Keyed so one step's button replaces the other's instead of morphing into it. */}
        {totp ? (
          <Button
            key="confirm"
            type="submit"
            form={TOTP_FORM_ID}
            disabled={totpCode.length !== CODE_LENGTH || confirm.isPending}
            aria-busy={confirm.isPending || undefined}
          >
            {confirm.isPending ? SPINNER : null}
            {confirm.isPending
              ? t(($) => $.account.two_factor.setup.submitting)
              : t(($) => $.account.two_factor.setup.submit)}
          </Button>
        ) : (
          <Button
            key="continue"
            type="submit"
            form={EMAIL_FORM_ID}
            disabled={emailCode.length !== CODE_LENGTH || setup.isPending}
            aria-busy={setup.isPending || undefined}
          >
            {setup.isPending ? SPINNER : null}
            {t(($) => $.account.two_factor.setup.continue)}
          </Button>
        )}
      </DialogFooter>
    </>
  );
}

export type TwoFactorConfirmAction = "regenerate" | "disable";

/**
 * Replacing the recovery codes or turning two-step verification off. Both ask
 * for a current authenticator code or a recovery code first. New recovery
 * codes are shown the way setup shows them, and hold the dialog open the same
 * way.
 *
 * Mount a fresh instance per opening (`key`) so no input survives a close.
 */
export function TwoFactorConfirmDialog({
  action,
  open,
  onOpenChange,
}: {
  action: TwoFactorConfirmAction;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const regenerate = useRegenerateTwoFactorRecoveryCodes();
  const disable = useDisableTwoFactor();
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const pending = regenerate.isPending || disable.isPending;
  const locked = pending || recoveryCodes !== null;
  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && locked) return;
        onOpenChange(next);
      }}
    >
      <DialogContent className="sm:max-w-md" showCloseButton={!locked}>
        <ConfirmFlow
          action={action}
          regenerate={regenerate}
          disable={disable}
          recoveryCodes={recoveryCodes}
          onRecoveryCodes={setRecoveryCodes}
          onClose={() => onOpenChange(false)}
        />
      </DialogContent>
    </Dialog>
  );
}

function ConfirmFlow({
  action,
  regenerate,
  disable,
  recoveryCodes,
  onRecoveryCodes,
  onClose,
}: {
  action: TwoFactorConfirmAction;
  regenerate: ReturnType<typeof useRegenerateTwoFactorRecoveryCodes>;
  disable: ReturnType<typeof useDisableTwoFactor>;
  recoveryCodes: string[] | null;
  onRecoveryCodes: (codes: string[]) => void;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const { t: tAuth } = useT("auth");
  const failureMessage = useTwoFactorFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const [method, setMethod] = useState<TwoFactorMethod>("totp");
  const [code, setCode] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [shakeKey, setShakeKey] = useState(0);
  const pending = regenerate.isPending || disable.isPending;

  const submit = () => {
    if (pending || !isTwoFactorCodeComplete(method, code)) return;
    setError(null);
    const proof = { userId, method, code: code.trim() };
    const onError = (err: unknown) => {
      const failure = classifyTwoFactorError(err);
      setCode("");
      setShakeKey((k) => k + 1);
      setError(
        failure.kind === "not_enabled"
          ? t(($) => $.account.two_factor.confirm.not_enabled)
          : failureMessage(failure),
      );
    };
    if (action === "regenerate") {
      regenerate.mutateAsync(proof).then(onRecoveryCodes, onError);
      return;
    }
    disable.mutateAsync(proof).then(() => {
      toast.success(t(($) => $.account.two_factor.toast_disabled));
      onClose();
    }, onError);
  };

  if (recoveryCodes) {
    return (
      <>
        <RecoveryCodesHeader />
        <StepBody step="codes">
          <RecoveryCodesBody codes={recoveryCodes} />
        </StepBody>
        <RecoveryCodesFooter onSaved={onClose} />
      </>
    );
  }

  return (
    <>
      <DialogHeader>
        <DialogTitle>
          {action === "regenerate"
            ? t(($) => $.account.two_factor.confirm.regenerate_title)
            : t(($) => $.account.two_factor.confirm.disable_title)}
        </DialogTitle>
        <DialogDescription>
          {action === "regenerate"
            ? t(($) => $.account.two_factor.confirm.regenerate_description)
            : t(($) => $.account.two_factor.confirm.disable_description)}
        </DialogDescription>
      </DialogHeader>

      <StepBody step="confirm">
        <form
          id={CONFIRM_FORM_ID}
          className="flex flex-col items-center gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <p className="text-center text-body text-muted-foreground">
            {method === "totp"
              ? tAuth(($) => $.two_factor.totp_description)
              : tAuth(($) => $.two_factor.recovery_description)}
          </p>
          <TwoFactorCodeEntry
            method={method}
            onMethodChange={(next) => {
              setMethod(next);
              setCode("");
              setError(null);
            }}
            code={code}
            onCodeChange={(value) => {
              setCode(value);
              setError(null);
            }}
            disabled={pending}
            error={error}
            shakeKey={shakeKey}
            autoFocus
          />
        </form>
      </StepBody>

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={pending}>
          {t(($) => $.account.two_factor.confirm.cancel)}
        </Button>
        <Button
          type="submit"
          form={CONFIRM_FORM_ID}
          variant={action === "disable" ? "destructive" : "default"}
          disabled={pending || !isTwoFactorCodeComplete(method, code)}
          aria-busy={pending || undefined}
        >
          {pending ? SPINNER : null}
          {action === "regenerate"
            ? t(($) => $.account.two_factor.confirm.regenerate_submit)
            : t(($) => $.account.two_factor.confirm.disable_submit)}
        </Button>
      </DialogFooter>
    </>
  );
}

function FormError({ children }: { children: ReactNode }) {
  return (
    <p role="alert" className="text-center text-body text-destructive">
      {children}
    </p>
  );
}

/**
 * The dialog body. Switching steps fades the old one out and the new one in,
 * and the body eases to each new height (a step switch, an inline error), so
 * the centered dialog never jumps.
 */
function StepBody({ step, children }: { step: string; children: ReactNode }) {
  const reduceMotion = useReducedMotion();
  if (reduceMotion) return <div>{children}</div>;
  return (
    <AnimatedHeight>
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
function useCopied(): [copied: boolean, show: () => void] {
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

function RecoveryCodesHeader() {
  const { t } = useT("settings");
  return (
    <DialogHeader>
      <DialogTitle>{t(($) => $.account.two_factor.codes.title)}</DialogTitle>
      <DialogDescription>{t(($) => $.account.two_factor.codes.description)}</DialogDescription>
    </DialogHeader>
  );
}

function RecoveryCodesBody({ codes }: { codes: string[] }) {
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
function RecoveryCodesFooter({ onSaved }: { onSaved: () => void }) {
  const { t } = useT("settings");
  return (
    <DialogFooter>
      <Button type="button" onClick={onSaved}>
        {t(($) => $.account.two_factor.codes.saved)}
      </Button>
    </DialogFooter>
  );
}
