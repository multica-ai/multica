"use client";

import { useEffect, useRef, useState } from "react";
import { useAuthStore } from "@multica/core/auth";
import {
  classifyTwoFactorError,
  useBeginTwoFactorPasskeyRegistration,
  useFinishTwoFactorPasskeyRegistration,
  useRenameTwoFactorPasskey,
} from "@multica/core/two-factor";
import type {
  PasskeyCeremony,
  PasskeyCredentialJSON,
  PasskeyRegistration,
  TwoFactorMethod,
  TwoFactorPasskey,
  TwoFactorSetupAuthorization,
} from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { Input } from "@multica/ui/components/ui/input";
import { Loader2 } from "@multica/ui/icons";
import {
  createPasskey,
  isPasskeyAlreadyOnDevice,
  isPasskeyPromptDismissed,
} from "../../auth/passkey";
import { useT } from "../../i18n";
import {
  FormError,
  RecoveryCodesBody,
  RecoveryCodesFooter,
  RecoveryCodesHeader,
  SPINNER,
  StepBody,
  TwoFactorDialogShell,
  useDialogLock,
  useSetupAuthorization,
  useTwoFactorSettingsFailureMessage,
} from "./two-factor-dialog-parts";

const AUTHORIZE_FORM_ID = "two-factor-passkey-authorize";
const NAME_FORM_ID = "two-factor-passkey-name";
const PASSKEY_NAME_MAX = 64;

type AddPhase =
  | { at: "authorize" }
  /** The browser is asking for the passkey. */
  | { at: "prompt"; ceremony: PasskeyCeremony }
  /** The browser's prompt ended without a passkey; the ceremony still stands. */
  | { at: "retry"; ceremony: PasskeyCeremony; message: string }
  | { at: "saving" }
  | { at: "codes"; codes: string[] }
  | { at: "added"; passkey: TwoFactorPasskey }
  /** Nothing more to try from this dialog. */
  | { at: "stopped"; message: string };

/**
 * Adding a passkey: authorize it, let the browser create it, and send its
 * answer to the server. For an account without two-step verification that
 * turns it on, and the recovery codes come last; an account that already has
 * it on names the new passkey instead.
 *
 * The dialog stays open while the browser asks, while the answer is being
 * saved, and while recovery codes are on screen.
 */
export function TwoFactorPasskeyDialog({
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
        <AddPasskeyFlow
          enabled={enabled}
          proofMethods={proofMethods}
          setLocked={setLocked}
          onClose={close}
        />
      )}
    </TwoFactorDialogShell>
  );
}

function AddPasskeyFlow({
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
  const failureMessage = useTwoFactorSettingsFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const begin = useBeginTwoFactorPasskeyRegistration();
  const finish = useFinishTwoFactorPasskeyRegistration();
  const [phase, setPhase] = useState<AddPhase>({ at: "authorize" });
  // When the ceremony in hand stops being answerable, in ms since the epoch.
  const deadline = useRef(0);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const save = (ceremony: PasskeyCeremony, credential: PasskeyCredentialJSON) => {
    // The dialog is gone; the passkey is not to be added behind its back.
    if (!mounted.current) return;
    setPhase({ at: "saving" });
    finish.mutateAsync({ userId, ceremony: ceremony.ceremony, credential }).then(
      (result: PasskeyRegistration) => {
        setPhase(
          result.recovery_codes.length > 0
            ? { at: "codes", codes: result.recovery_codes }
            : { at: "added", passkey: result.passkey },
        );
      },
      (err: unknown) => {
        const failure = classifyTwoFactorError(err);
        if (failure.kind === "passkey_exists" || failure.kind === "passkey_limit") {
          setPhase({ at: "stopped", message: failureMessage(failure) });
          return;
        }
        // The ceremony is spent, and a new one has to be authorized again.
        setPhase({ at: "authorize" });
        authorization.restart(
          failure.kind === "setup_expired"
            ? failureMessage(failure)
            : failure.kind === "other" && failure.message
              ? failure.message
              : t(($) => $.account.two_factor.passkey.failed),
        );
      },
    );
  };

  // The ceremony ran out while the browser was asking or the retry was
  // waiting: creating a passkey for it now would only be refused afterwards.
  const startOverIfExpired = () => {
    if (Date.now() < deadline.current) return false;
    setPhase({ at: "authorize" });
    authorization.restart(t(($) => $.account.two_factor.setup.expired));
    return true;
  };

  const prompt = (ceremony: PasskeyCeremony) => {
    if (startOverIfExpired()) return;
    setPhase({ at: "prompt", ceremony });
    createPasskey(ceremony.options).then(
      (credential) => save(ceremony, credential),
      (err: unknown) => {
        if (!mounted.current) return;
        if (isPasskeyAlreadyOnDevice(err)) {
          setPhase({ at: "stopped", message: t(($) => $.account.two_factor.passkey.exists) });
          return;
        }
        if (startOverIfExpired()) return;
        setPhase({
          at: "retry",
          ceremony,
          message: isPasskeyPromptDismissed(err)
            ? t(($) => $.account.two_factor.passkey.dismissed)
            : t(($) => $.account.two_factor.passkey.create_failed),
        });
      },
    );
  };

  const authorize = (granted: TwoFactorSetupAuthorization) =>
    begin.mutateAsync({ userId, authorization: granted }).then(
      (ceremony) => {
        deadline.current = Date.now() + ceremony.expires_in * 1000;
        prompt(ceremony);
      },
      (err: unknown) => {
        const failure = classifyTwoFactorError(err);
        // Asking again would end the same way.
        if (failure.kind === "passkeys_unavailable" || failure.kind === "passkey_limit") {
          setPhase({ at: "stopped", message: failureMessage(failure) });
          return;
        }
        throw err;
      },
    );

  const authorization = useSetupAuthorization({
    enabled,
    proofMethods,
    onAuthorize: authorize,
    describeFailure: failureMessage,
  });

  useDialogLock(setLocked, phase.at === "prompt" || phase.at === "saving" || phase.at === "codes");

  if (phase.at === "codes") {
    return (
      <>
        <RecoveryCodesHeader />
        <StepBody step="codes">
          <RecoveryCodesBody codes={phase.codes} />
        </StepBody>
        <RecoveryCodesFooter onSaved={onClose} />
      </>
    );
  }

  if (phase.at === "added") {
    return <PasskeyNameStep passkey={phase.passkey} added onClose={onClose} />;
  }

  const waiting = phase.at === "prompt" || phase.at === "saving";
  const description =
    phase.at === "authorize"
      ? authorization.description
      : phase.at === "prompt"
        ? t(($) => $.account.two_factor.passkey.prompt)
        : phase.at === "saving"
          ? t(($) => $.account.two_factor.passkey.saving)
          : null;

  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.account.two_factor.passkey.add_title)}</DialogTitle>
        {description ? <DialogDescription>{description}</DialogDescription> : null}
      </DialogHeader>

      <StepBody step={waiting ? "waiting" : phase.at}>
        {phase.at === "authorize" ? (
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
        ) : waiting ? (
          <div className="flex justify-center py-3" role="status" aria-busy="true">
            <Loader2
              className="size-5 animate-spin text-muted-foreground motion-reduce:animate-none"
              aria-hidden="true"
            />
          </div>
        ) : phase.at === "retry" ? (
          <p role="status" className="text-center text-body text-muted-foreground">
            {phase.message}
          </p>
        ) : (
          <FormError>{phase.message}</FormError>
        )}
      </StepBody>

      <DialogFooter>
        {phase.at === "stopped" ? (
          <Button key="close" type="button" variant="outline" onClick={onClose}>
            {t(($) => $.account.two_factor.passkey.close)}
          </Button>
        ) : (
          <Button key="cancel" type="button" variant="outline" onClick={onClose} disabled={waiting}>
            {t(($) => $.account.two_factor.setup.cancel)}
          </Button>
        )}
        {/* Keyed so one step's button replaces the other's instead of morphing into it. */}
        {phase.at === "authorize" ? (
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
        ) : phase.at === "retry" ? (
          <Button key="retry" type="button" onClick={() => prompt(phase.ceremony)}>
            {t(($) => $.account.two_factor.passkey.try_again)}
          </Button>
        ) : null}
      </DialogFooter>
    </>
  );
}

/**
 * Renaming a passkey.
 *
 * Mount a fresh instance per opening (`key`) so no input survives a close.
 */
export function TwoFactorPasskeyRenameDialog({
  passkey,
  open,
  onOpenChange,
}: {
  passkey: TwoFactorPasskey;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <TwoFactorDialogShell open={open} onOpenChange={onOpenChange}>
      {({ close }) => <PasskeyNameStep passkey={passkey} onClose={close} />}
    </TwoFactorDialogShell>
  );
}

/**
 * The name of a passkey, as a dialog step: right after it was added (`added`),
 * where the name is optional, or as the whole rename dialog.
 */
function PasskeyNameStep({
  passkey,
  added = false,
  onClose,
}: {
  passkey: TwoFactorPasskey;
  added?: boolean;
  onClose: () => void;
}) {
  const { t } = useT("settings");
  const failureMessage = useTwoFactorSettingsFailureMessage();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const rename = useRenameTwoFactorPasskey();
  const [name, setName] = useState(passkey.name);
  const [error, setError] = useState<string | null>(null);

  const trimmed = name.trim();
  const changed = trimmed.length > 0 && trimmed !== passkey.name;

  const submit = () => {
    if (rename.isPending) return;
    if (!changed) {
      // Nothing to save. After adding, that means keeping the name it got.
      if (added) onClose();
      return;
    }
    setError(null);
    rename.mutateAsync({ userId, id: passkey.id, name: trimmed }).then(onClose, (err: unknown) => {
      const failure = classifyTwoFactorError(err);
      setError(
        failure.kind === "not_found"
          ? failureMessage(failure)
          : failure.kind === "other" && failure.message
            ? failure.message
            : t(($) => $.account.two_factor.passkey.rename_failed),
      );
    });
  };

  return (
    <>
      <DialogHeader>
        <DialogTitle>
          {added
            ? t(($) => $.account.two_factor.passkey.added_title)
            : t(($) => $.account.two_factor.passkey.rename_title)}
        </DialogTitle>
        {added ? (
          <DialogDescription>
            {t(($) => $.account.two_factor.passkey.added_description)}
          </DialogDescription>
        ) : null}
      </DialogHeader>

      <StepBody step="name">
        <form
          id={NAME_FORM_ID}
          className="flex flex-col gap-3"
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
        >
          <Input
            autoFocus
            type="text"
            value={name}
            onChange={(event) => {
              setName(event.target.value);
              setError(null);
            }}
            maxLength={PASSKEY_NAME_MAX}
            aria-label={t(($) => $.account.two_factor.passkey.name_label)}
            aria-invalid={Boolean(error)}
            autoComplete="off"
            disabled={rename.isPending}
          />
          {error ? <FormError>{error}</FormError> : null}
        </form>
      </StepBody>

      <DialogFooter>
        {added ? null : (
          <Button type="button" variant="outline" onClick={onClose} disabled={rename.isPending}>
            {t(($) => $.account.two_factor.setup.cancel)}
          </Button>
        )}
        <Button
          type="submit"
          form={NAME_FORM_ID}
          disabled={rename.isPending || (!added && !changed)}
          aria-busy={rename.isPending || undefined}
        >
          {rename.isPending ? SPINNER : null}
          {added
            ? t(($) => $.account.two_factor.passkey.done)
            : t(($) => $.account.two_factor.passkey.rename_save)}
        </Button>
      </DialogFooter>
    </>
  );
}
