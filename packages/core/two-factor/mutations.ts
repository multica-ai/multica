import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { ApiError } from "../api/errors";
import type {
  PasskeyCredentialJSON,
  TwoFactorSetupAuthorization,
  TwoFactorStatus,
  TwoFactorVerification,
} from "../types";
import { classifyTwoFactorError, isTwoFactorProofFailure } from "./errors";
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

/** Shows the status a change answered with, or reads it again without one. */
function applyStatus(qc: QueryClient, userId: string, status: TwoFactorStatus | null) {
  const key = twoFactorKeys.status(userId);
  if (!qc.getQueryState(key)) return;
  if (status) qc.setQueryData(key, status);
  else void qc.invalidateQueries({ queryKey: key });
}

/**
 * Reads the status again unless the failure only says the second step was
 * wrong: anything else may mean the status on screen is out of date, or that
 * the request took effect without a readable answer.
 */
function syncStatusFromError(qc: QueryClient, userId: string, err: unknown) {
  if (!(err instanceof ApiError) || !isTwoFactorProofFailure(classifyTwoFactorError(err))) {
    refreshStatus(qc, userId);
  }
}

/**
 * Reads the status again when a recovery code authorized a setup that has
 * only started. The code is spent the moment the server accepts it, so the
 * count on screen is one too high whether or not the setup is ever finished.
 */
function syncSpentRecoveryCode(
  qc: QueryClient,
  userId: string,
  authorization: TwoFactorSetupAuthorization,
) {
  if ("method" in authorization && authorization.method === "recovery_code") {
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

/**
 * Starts authenticator setup and resolves with the secret to scan. It takes
 * the emailed code while two-step verification is off, a second step while
 * it is on.
 */
export function useSetupTwoFactorTotp() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ authorization }: { userId: string; authorization: TwoFactorSetupAuthorization }) =>
      api.setupTwoFactorTotp(authorization),
    onSuccess: (_setup, { userId, authorization }) => syncSpentRecoveryCode(qc, userId, authorization),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/**
 * Finishes authenticator setup. Resolves with the recovery codes when that
 * turned two-step verification on; they cannot be read again, so keep them on
 * screen until the person has saved them. Resolves with an empty list when
 * the authenticator app was added to an account that already had it on.
 */
export function useConfirmTwoFactorTotp() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ code }: { userId: string; code: string }) => api.confirmTwoFactorTotp(code),
    onSuccess: (_codes, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Removes the authenticator app from an account that keeps a passkey. */
export function useRemoveTwoFactorTotp() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ proof }: { userId: string; proof: TwoFactorVerification }) =>
      api.removeTwoFactorTotp(proof),
    onSuccess: (status, { userId }) => applyStatus(qc, userId, status),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/**
 * Starts adding a passkey and resolves with the ceremony for the browser. It
 * takes the emailed code while two-step verification is off, a second step
 * while it is on.
 */
export function useBeginTwoFactorPasskeyRegistration() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ authorization }: { userId: string; authorization: TwoFactorSetupAuthorization }) =>
      api.beginTwoFactorPasskeyRegistration(authorization),
    onSuccess: (_ceremony, { userId, authorization }) => syncSpentRecoveryCode(qc, userId, authorization),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/**
 * Stores the passkey the browser created. `recovery_codes` is not empty when
 * that turned two-step verification on; they cannot be read again, so keep
 * them on screen until the person has saved them.
 */
export function useFinishTwoFactorPasskeyRegistration() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      ceremony,
      credential,
      name,
    }: {
      userId: string;
      ceremony: string;
      credential: PasskeyCredentialJSON;
      name?: string;
    }) => api.finishTwoFactorPasskeyRegistration({ ceremony, credential, name }),
    onSuccess: (_registration, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Starts the passkey ceremony that proves the second step for a settings change. */
export function useBeginTwoFactorPasskeyVerification() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (_vars: { userId: string }) => api.beginTwoFactorPasskeyVerification(),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

export function useRenameTwoFactorPasskey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, name }: { userId: string; id: string; name: string }) =>
      api.renameTwoFactorPasskey(id, name),
    onSuccess: (_passkey, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

export function useRemoveTwoFactorPasskey() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, proof }: { userId: string; id: string; proof: TwoFactorVerification }) =>
      api.removeTwoFactorPasskey(id, proof),
    onSuccess: (status, { userId }) => applyStatus(qc, userId, status),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Replaces the recovery codes. Resolves with the new ones, shown once. */
export function useRegenerateTwoFactorRecoveryCodes() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ proof }: { userId: string; proof: TwoFactorVerification }) =>
      api.regenerateTwoFactorRecoveryCodes(proof),
    onSuccess: (_codes, { userId }) => refreshStatus(qc, userId),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}

/** Turns two-step verification off. */
export function useDisableTwoFactor() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ proof }: { userId: string; proof: TwoFactorVerification }) =>
      api.disableTwoFactor(proof),
    onSuccess: (status, { userId }) => applyStatus(qc, userId, status),
    onError: (err, { userId }) => syncStatusFromError(qc, userId, err),
  });
}
