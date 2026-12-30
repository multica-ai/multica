"use client";

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { api, SecondFactorCancelledError } from "@multica/core/api";
import { runVerificationKeys } from "@multica/core/run-verification";
import { classifyTwoFactorError, isTwoFactorProofFailure } from "@multica/core/two-factor";
import type { TwoFactorVerification } from "@multica/core/types";
import { useT } from "../i18n";
import {
  StepBody,
  TwoFactorDialogShell,
  useDialogLock,
} from "../settings/components/two-factor-dialog-parts";
import {
  SECOND_FACTOR_DIALOG,
  SecondFactorFields,
  SecondFactorHeader,
  useSecondFactor,
} from "./second-factor";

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
      className={`sm:max-w-sm ${SECOND_FACTOR_DIALOG}`}
      ownCloseButton
      onOpenChange={(open) => {
        if (!open) shown.cancel();
      }}
    >
      {({ setLocked, locked, close }) => (
        <PromptFlow attempt={shown.attempt} setLocked={setLocked} locked={locked} onClose={close} />
      )}
    </TwoFactorDialogShell>
  );
}

function PromptFlow({
  attempt,
  setLocked,
  locked,
  onClose,
}: {
  attempt: PromptRequest["attempt"];
  setLocked: (locked: boolean) => void;
  locked: boolean;
  onClose: () => void;
}) {
  const { t } = useT("auth");
  const factor = useSecondFactor(attempt);
  const { entry } = factor;
  useDialogLock(setLocked, entry.busy);
  return (
    <>
      <SecondFactorHeader
        factor={factor}
        closeLabel={t(($) => $.second_factor.cancel)}
        closable={!locked}
      />
      <form
        onSubmit={(event) => {
          event.preventDefault();
          entry.submit();
        }}
      >
        <StepBody step={factor.state}>
          <SecondFactorFields
            factor={factor}
            onLeave={onClose}
            submitLabel={
              entry.method === "passkey"
                ? entry.busy
                  ? t(($) => $.two_factor.passkey_waiting)
                  : t(($) => $.two_factor.passkey_button)
                : t(($) => $.second_factor.submit)
            }
          />
        </StepBody>
      </form>
    </>
  );
}
