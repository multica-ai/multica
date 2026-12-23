import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { ApiError } from "../api/errors";
import type { TwoFactorVerification } from "../types";
import { classifyTwoFactorError } from "./errors";
import { twoFactorKeys } from "./queries";

/**
 * The status is kept current here, on the mutations, so it holds whether or
 * not the dialog that sent the request is still open.
 *
 * Only the requesting account's status is touched, and only while it is still
 * cached: signing out clears the cache, so an answer that arrives after the
 * session ended (and someone else signed in) writes nothing.
 */
function refreshStatus(qc: QueryClient, userId: string) {
  const key = twoFactorKeys.status(userId);
  if (!qc.getQueryState(key)) return;
  void qc.invalidateQueries({ queryKey: key });
}

/**
 * Reads the status again when a failure says the one on screen is wrong, or
 * when the request may have taken effect without a readable answer.
 */
function syncStatusFromError(qc: QueryClient, userId: string, err: unknown) {
  const failure = classifyTwoFactorError(err);
  if (
    failure.kind === "already_enabled" ||
    failure.kind === "not_enabled" ||
    !(err instanceof ApiError)
  ) {
    refreshStatus(qc, userId);
  }
}

/** Emails the code that starts turning two-step verification on. */
export function useSendTwoFactorEmailCode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (_vars: { userId: string }) => api.sendTwoFactorEmailCode(),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Trades the emailed code for the authenticator secret to scan. */
export function useSetupTwoFactorTotp() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ emailCode }: { userId: string; emailCode: string }) =>
      api.setupTwoFactorTotp(emailCode),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/**
 * Turns two-step verification on. Resolves with the recovery codes, which
 * cannot be read again: keep them on screen until the person has saved them.
 */
export function useConfirmTwoFactorTotp() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ code }: { userId: string; code: string }) => api.confirmTwoFactorTotp(code),
    onSuccess: (_codes, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Replaces the recovery codes. Resolves with the new ones, shown once. */
export function useRegenerateTwoFactorRecoveryCodes() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ method, code }: { userId: string } & TwoFactorVerification) =>
      api.regenerateTwoFactorRecoveryCodes({ method, code }),
    onSuccess: (_codes, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Turns two-step verification off. */
export function useDisableTwoFactor() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ method, code }: { userId: string } & TwoFactorVerification) =>
      api.disableTwoFactor({ method, code }),
    onSuccess: (status, { userId }) => {
      const key = twoFactorKeys.status(userId);
      if (qc.getQueryState(key)) qc.setQueryData(key, status);
    },
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}
