"use client";

import { useState } from "react";
import { QRCode } from "react-qr-code";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import {
  classifyTwoFactorError,
  useConfirmTwoFactorTotp,
  useDisableTwoFactor,
  useRegenerateTwoFactorRecoveryCodes,
  useRemoveTwoFactorPasskey,
  useRemoveTwoFactorTotp,
  useSetupTwoFactorTotp,
  type TwoFactorFailure,
} from "@multica/core/two-factor";
import type {
  TwoFactorMethod,
  TwoFactorPasskey,
  TwoFactorTotpSetup,
  TwoFactorVerification,
} from "@multica/core/types";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { Button } from "@multica/ui/components/ui/button";
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { copyText } from "@multica/ui/lib/clipboard";
import { TwoFactorCodeEntry } from "../../auth/two-factor-code-entry";
import { useTwoFactorProofEntry } from "../../auth/two-factor-proof";
import { useT } from "../../i18n";
import {
  CODE_LENGTH,
  FormError,
  ProofFields,
  RecoveryCodesBody,
  RecoveryCodesFooter,
  RecoveryCodesHeader,
  SPINNER,
  StepBody,
  TwoFactorDialogShell,
  useBeginPasskeyProof,
  useCopied,
  useDialogLock,
  useSetupAuthorization,
  useTwoFactorSettingsFailureMessage,
} from "./two-factor-dialog-parts";

const AUTHORIZE_FORM_ID = "two-factor-setup-authorize";
const TOTP_FORM_ID = "two-factor-setup-totp";
const CONFIRM_FORM_ID = "two-factor-confirm";

/**
 * Setting up an authenticator app: authorize it, scan the secret into the
 * app and prove it with a code. For an account without two-step verification
 * that turns it on, and the recovery codes come last; an account that already
 * has it on adds the app as one more method.
 *
 * The recovery codes exist only in this dialog, so from the moment the last
 * request is sent it stays open until the person says they saved them.
 */
export function TwoFactorSetupDialog({
  enabled,
  proofMethods,
  open,
  onOpenChange,
}: {
  /** Whether two-step verification was on when the dialog opened. */
  enabled: boolean;
  /** The methods the account can prove itself with; used when `enabled`. */
  proofMethods: readonly TwoFactorMethod[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <TwoFactorDialogShell open={open} onOpenChange={onOpenChange}>
      {({ setLocked, close }) => (
        <SetupFlow
          enabled={enabled}
          proofMethods={proofMethods}
          setLocked={setLocked}
          onClose={close}
        />
      )}
    </TwoFactorDialogShell>
  );
}

function SetupFlow({
  enabled,
  proofMethods,
  setLocked,
  onClose,
}: {
  enabled: boolean;
  proofMethods: readonly TwoFactorMethod[];
  setLocked: (locked: boolean) => void;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const settingsFailureMessage = useTwoFactorSettingsFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const setup = useSetupTwoFactorTotp();
  const confirm = useConfirmTwoFactorTotp();

  const [totp, setTotp] = useState<TwoFactorTotpSetup | null>(null);
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);
  const [totpCode, setTotpCode] = useState("");
  const [codeError, setCodeError] = useState<string | null>(null);
  const [shakeKey, setShakeKey] = useState(0);
  const [formError, setFormError] = useState<string | null>(null);
  const [secretCopied, showSecretCopied] = useCopied();

  // With two-step verification on, "already" is about the app, not the feature.
  const failureMessage = (failure: TwoFactorFailure) =>
    enabled && failure.kind === "already_enabled"
      ? t(($) => $.account.two_factor.setup.already_added)
      : settingsFailureMessage(failure);

  const authorization = useSetupAuthorization({
    enabled,
    proofMethods,
    onAuthorize: (granted) =>
      setup.mutateAsync({ userId, authorization: granted }).then((result) => setTotp(result)),
    describeFailure: failureMessage,
  });

  useDialogLock(setLocked, confirm.isPending || recoveryCodes !== null);

  const step = recoveryCodes ? "codes" : totp ? "totp" : "authorize";

  const submitTotpCode = () => {
    if (totpCode.length !== CODE_LENGTH || confirm.isPending) return;
    setCodeError(null);
    setFormError(null);
    confirm.mutateAsync({ userId, code: totpCode }).then(
      (codes) => {
        // Codes come with turning two-step verification on, not with adding
        // a method to an account that has it.
        if (codes.length > 0) {
          setRecoveryCodes(codes);
          return;
        }
        toast.success(t(($) => $.account.two_factor.toast_totp_added));
        onClose();
      },
      (err: unknown) => {
        const failure = classifyTwoFactorError(err);
        switch (failure.kind) {
          case "invalid_code":
          case "rate_limited":
            setTotpCode("");
            setShakeKey((k) => k + 1);
            setCodeError(failureMessage(failure));
            return;
          case "setup_expired":
            // The secret is gone, and a new one has to be authorized again.
            setTotp(null);
            setTotpCode("");
            setCodeError(null);
            authorization.restart(failureMessage(failure));
            return;
          default:
            setFormError(failureMessage(failure));
        }
      },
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

  const description = totp
    ? t(($) => $.account.two_factor.setup.scan_description)
    : authorization.description;

  return (
    <>
      <DialogHeader>
        <DialogTitle>
          {enabled
            ? t(($) => $.account.two_factor.setup.add_title)
            : t(($) => $.account.two_factor.setup.title)}
        </DialogTitle>
        {description ? <DialogDescription>{description}</DialogDescription> : null}
      </DialogHeader>

      <StepBody step={step}>
        {totp ? (
          <form
            id={TOTP_FORM_ID}
            // Two groups, further apart than the things inside them: what
            // goes into the app, then the code that comes out of it.
            className="flex flex-col items-center gap-5"
            onSubmit={(event) => {
              event.preventDefault();
              submitTotpCode();
            }}
          >
            <div className="flex w-full flex-col items-center gap-3">
              <div className="rounded-md border bg-white p-3">
                <QRCode value={totp.otpauth_url} size={176} />
              </div>
              <div className="flex w-full flex-col items-center gap-1">
                <p className="text-center text-caption text-pretty text-muted-foreground">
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
            </div>
            <div className="flex w-full flex-col items-center gap-3">
              <TwoFactorCodeEntry
                method="totp"
                code={totpCode}
                onCodeChange={(value) => {
                  setTotpCode(value);
                  setCodeError(null);
                }}
                disabled={confirm.isPending}
                invalid={Boolean(codeError)}
                shakeKey={shakeKey}
                autoFocus
              />
              {codeError ? <FormError>{codeError}</FormError> : null}
              {formError ? <FormError>{formError}</FormError> : null}
            </div>
          </form>
        ) : (
          <form
            id={AUTHORIZE_FORM_ID}
            className="flex flex-col items-center gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              authorization.submit();
            }}
          >
            {authorization.fields}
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
            {enabled
              ? t(($) => $.account.two_factor.set_up)
              : confirm.isPending
                ? t(($) => $.account.two_factor.setup.submitting)
                : t(($) => $.account.two_factor.setup.submit)}
          </Button>
        ) : (
          <Button
            key="continue"
            type="submit"
            form={AUTHORIZE_FORM_ID}
            disabled={!authorization.canSubmit || authorization.busy}
            aria-busy={authorization.busy || undefined}
          >
            {authorization.busy ? SPINNER : null}
            {t(($) => $.account.two_factor.setup.continue)}
          </Button>
        )}
      </DialogFooter>
    </>
  );
}

/** A change to two-step verification that the account has to prove first. */
export type TwoFactorConfirmAction =
  | { kind: "regenerate" }
  | { kind: "disable" }
  | { kind: "remove_totp" }
  | { kind: "remove_passkey"; passkey: TwoFactorPasskey };

/**
 * Replacing the recovery codes, turning two-step verification off, or
 * removing one of its methods. Each asks for a passkey, a current
 * authenticator code or a recovery code first. New recovery codes are shown
 * the way setup shows them, and hold the dialog open the same way.
 */
export function TwoFactorConfirmDialog({
  action,
  proofMethods,
  open,
  onOpenChange,
}: {
  action: TwoFactorConfirmAction;
  /** The methods the account can prove itself with. */
  proofMethods: readonly TwoFactorMethod[];
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <TwoFactorDialogShell open={open} onOpenChange={onOpenChange}>
      {({ setLocked, close }) => (
        <ConfirmFlow
          action={action}
          proofMethods={proofMethods}
          setLocked={setLocked}
          onClose={close}
        />
      )}
    </TwoFactorDialogShell>
  );
}

function ConfirmFlow({
  action,
  proofMethods,
  setLocked,
  onClose,
}: {
  action: TwoFactorConfirmAction;
  proofMethods: readonly TwoFactorMethod[];
  setLocked: (locked: boolean) => void;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const failureMessage = useTwoFactorSettingsFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const regenerate = useRegenerateTwoFactorRecoveryCodes();
  const disable = useDisableTwoFactor();
  const removeTotp = useRemoveTwoFactorTotp();
  const removePasskey = useRemoveTwoFactorPasskey();
  const beginPasskey = useBeginPasskeyProof();
  const [recoveryCodes, setRecoveryCodes] = useState<string[] | null>(null);

  const done = (message: string) => {
    toast.success(message);
    onClose();
  };

  const run = (proof: TwoFactorVerification): Promise<void> => {
    switch (action.kind) {
      case "regenerate":
        return regenerate.mutateAsync({ userId, proof }).then(setRecoveryCodes);
      case "disable":
        return disable
          .mutateAsync({ userId, proof })
          .then(() => done(t(($) => $.account.two_factor.toast_disabled)));
      case "remove_totp":
        return removeTotp
          .mutateAsync({ userId, proof })
          .then(() => done(t(($) => $.account.two_factor.toast_totp_removed)));
      case "remove_passkey":
        return removePasskey
          .mutateAsync({ userId, id: action.passkey.id, proof })
          .then(() => done(t(($) => $.account.two_factor.toast_passkey_removed)));
    }
  };

  const entry = useTwoFactorProofEntry({
    methods: proofMethods,
    beginPasskey,
    onProof: run,
    describeFailure: failureMessage,
  });

  useDialogLock(setLocked, entry.busy || recoveryCodes !== null);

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

  const copy = (() => {
    switch (action.kind) {
      case "regenerate":
        return {
          title: t(($) => $.account.two_factor.confirm.regenerate_title),
          description: t(($) => $.account.two_factor.confirm.regenerate_description),
          submit: t(($) => $.account.two_factor.confirm.regenerate_submit),
        };
      case "disable":
        return {
          title: t(($) => $.account.two_factor.confirm.disable_title),
          description: t(($) => $.account.two_factor.confirm.disable_description),
          submit: t(($) => $.account.two_factor.confirm.disable_submit),
        };
      case "remove_totp":
        return {
          title: t(($) => $.account.two_factor.confirm.remove_totp_title),
          description: t(($) => $.account.two_factor.confirm.remove_totp_description),
          submit: t(($) => $.account.two_factor.remove),
        };
      case "remove_passkey":
        return {
          title: t(($) => $.account.two_factor.confirm.remove_passkey_title),
          description: t(($) => $.account.two_factor.confirm.remove_passkey_description, {
            name: action.passkey.name,
          }),
          submit: t(($) => $.account.two_factor.remove),
        };
    }
  })();

  return (
    <>
      <DialogHeader>
        <DialogTitle>{copy.title}</DialogTitle>
        <DialogDescription>{copy.description}</DialogDescription>
      </DialogHeader>

      <StepBody step="confirm">
        <form
          id={CONFIRM_FORM_ID}
          className="flex flex-col items-center gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            entry.submit();
          }}
        >
          <ProofFields entry={entry} />
        </form>
      </StepBody>

      <DialogFooter>
        <Button type="button" variant="outline" onClick={onClose} disabled={entry.busy}>
          {t(($) => $.account.two_factor.confirm.cancel)}
        </Button>
        <Button
          type="submit"
          form={CONFIRM_FORM_ID}
          variant={action.kind === "regenerate" ? "default" : "destructive"}
          disabled={entry.busy || !entry.canSubmit}
          aria-busy={entry.busy || undefined}
        >
          {entry.busy ? SPINNER : null}
          {copy.submit}
        </Button>
      </DialogFooter>
    </>
  );
}
