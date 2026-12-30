"use client";

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, SecondFactorCancelledError } from "@multica/core/api";
import { runVerificationKeys } from "@multica/core/run-verification";
import { classifyTwoFactorError, isTwoFactorProofFailure } from "@multica/core/two-factor";
import type { TwoFactorVerification } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import { KeyRound } from "@multica/ui/icons";
import { TwoFactorCodeEntry, TwoFactorMethodSwitch } from "../auth/two-factor-code-entry";
import { useT } from "../i18n";
import {
  FormError,
  ProofInstruction,
  SPINNER,
  StepBody,
  TwoFactorDialogShell,
  useDialogLock,
} from "../settings/components/two-factor-dialog-parts";
import { SecondFactorFields, useSecondFactor } from "./second-factor";

const FORM_ID = "second-factor-prompt";

interface PromptRequest {
  id: number;
  /** Sends the refused request again. Rejects to keep asking. */
  attempt: (proof: TwoFactorVerification) => Promise<void>;
  cancel: () => void;
}

/**
 * Answers `second_factor_required` for every request of this window: the
 * request waits while the dialog asks, and goes out again with the answer.
 * Mount it once, where the app's dialogs are.
 */
export function SecondFactorPromptHost() {
  const { t } = useT("auth");
  const qc = useQueryClient();
  const [requests, setRequests] = useState<readonly PromptRequest[]>([]);
  const [shown, setShown] = useState<PromptRequest | null>(null);
  const waiting = useRef(new Map<number, PromptRequest>());
  const nextId = useRef(0);
  const cancelledMessage = useRef("");
  cancelledMessage.current = t(($) => $.second_factor.cancelled);

  useEffect(() => {
    const pending = waiting.current;
    const uninstall = api.setSecondFactorPrompt(
      (attempt) =>
        new Promise((resolve, reject) => {
          const id = nextId.current++;
          const settle = () => {
            pending.delete(id);
            setRequests((all) => all.filter((request) => request.id !== id));
          };
          const request: PromptRequest = {
            id,
            attempt: (proof) =>
              attempt(proof).then(
                (answer) => {
                  settle();
                  resolve(answer);
                  // It may have verified the person for a machine for a while.
                  void qc.invalidateQueries({ queryKey: runVerificationKeys.everywhere() });
                },
                (err: unknown) => {
                  if (isTwoFactorProofFailure(classifyTwoFactorError(err))) throw err;
                  settle();
                  reject(err);
                },
              ),
            cancel: () => {
              settle();
              reject(new SecondFactorCancelledError(cancelledMessage.current));
            },
          };
          pending.set(id, request);
          setRequests((all) => [...all, request]);
        }),
    );
    return () => {
      uninstall();
      for (const request of [...pending.values()]) request.cancel();
    };
  }, [qc]);

  // The answered request stays on screen while the dialog closes.
  const current = requests[0] ?? null;
  if (current && current !== shown) setShown(current);
  if (!shown) return null;

  return (
    <TwoFactorDialogShell
      key={shown.id}
      open={current === shown}
      className="sm:max-w-sm"
      onOpenChange={(open) => {
        if (!open) shown.cancel();
      }}
    >
      {({ setLocked, close }) => (
        <PromptFlow attempt={shown.attempt} setLocked={setLocked} onClose={close} />
      )}
    </TwoFactorDialogShell>
  );
}

function PromptFlow({
  attempt,
  setLocked,
  onClose,
}: {
  attempt: PromptRequest["attempt"];
  setLocked: (locked: boolean) => void;
  onClose: () => void;
}) {
  const { t } = useT("auth");
  const factor = useSecondFactor(attempt);
  const { entry } = factor;
  const ready = factor.state === "ready";
  const { method } = entry;
  const passkey = method === "passkey";
  const hasAlternative = ready && method !== null && entry.methods.some((m) => m !== method);
  useDialogLock(setLocked, entry.busy);
  return (
    <>
      <DialogHeader>
        <DialogTitle>{t(($) => $.two_factor.title)}</DialogTitle>
        <DialogDescription>
          {ready && method ? (
            <ProofInstruction method={method} />
          ) : (
            t(($) => $.second_factor.description)
          )}
        </DialogDescription>
      </DialogHeader>
      <StepBody step={factor.state}>
        {ready && method ? (
          <form
            id={FORM_ID}
            className="flex flex-col gap-3"
            onSubmit={(event) => {
              event.preventDefault();
              entry.submit();
            }}
          >
            {passkey ? null : (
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
            <Button
              // A new button per method, so picking the passkey hands it the focus.
              key={method}
              type="submit"
              size="lg"
              className="w-full"
              autoFocus={passkey}
              disabled={entry.busy || !entry.canSubmit}
              aria-busy={entry.busy || undefined}
            >
              {entry.busy ? SPINNER : passkey ? <KeyRound aria-hidden="true" /> : null}
              {passkey
                ? entry.busy
                  ? t(($) => $.two_factor.passkey_waiting)
                  : t(($) => $.two_factor.passkey_button)
                : t(($) => $.second_factor.submit)}
            </Button>
            {entry.error ? <FormError>{entry.error}</FormError> : null}
          </form>
        ) : (
          <SecondFactorFields
            factor={factor}
            onLeave={onClose}
            instruction={false}
            showMethodSwitch={false}
          />
        )}
      </StepBody>
      <DialogFooter
        className={
          hasAlternative
            ? "flex-row items-center justify-between px-4 sm:justify-between"
            : "flex-row justify-end px-4"
        }
      >
        {hasAlternative && method ? (
          <div className="-ml-2 min-w-0">
            <TwoFactorMethodSwitch
              methods={entry.methods}
              method={method}
              onMethodChange={entry.setMethod}
              disabled={entry.busy}
              inline
            />
          </div>
        ) : null}
        <Button
          type="button"
          variant="outline"
          size="sm"
          className="shrink-0"
          onClick={onClose}
          disabled={entry.busy}
        >
          {t(($) => $.second_factor.cancel)}
        </Button>
      </DialogFooter>
    </>
  );
}
