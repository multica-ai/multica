import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { AccountDeletionPreflight } from "../types";
import { classifyAccountDeletionError } from "./errors";
import { accountDeletionKeys } from "./queries";

/**
 * Both endpoints re-check the deletion on the server. When their answer
 * says the preflight on screen is out of date, the cache takes the server's
 * answer here, on the mutation, so it holds whether or not the dialog that
 * sent the request is still open.
 */
function syncPreflightFromError(qc: QueryClient, err: unknown) {
  const failure = classifyAccountDeletionError(err);
  if (failure.kind === "changed") {
    if (failure.preflight) {
      qc.setQueryData(accountDeletionKeys.preflight(), failure.preflight);
    } else {
      void qc.invalidateQueries({ queryKey: accountDeletionKeys.preflight() });
    }
    return;
  }
  if (failure.kind === "blocked") {
    qc.setQueryData<AccountDeletionPreflight>(accountDeletionKeys.preflight(), (old) =>
      old ? { ...old, blockers: failure.blockers, can_delete: false } : old,
    );
  }
}

/** Emails the code that confirms the deletion; `email` is typed back in. */
export function useSendAccountDeletionCode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (email: string) => api.sendAccountDeletionCode(email),
    onError: (err) => syncPreflightFromError(qc, err),
  });
}

/**
 * Permanently deletes the account. `workspace_ids_to_delete` is the list the
 * person confirmed, never a fresher one read at submit time. On success every
 * credential of the account is already refused: the caller signs out, which
 * also clears this cache. Attach that follow-up to the `mutateAsync` promise,
 * not to per-call `mutate` callbacks, so it runs even if the dialog is gone.
 */
export function useDeleteAccount() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (data: { email: string; code: string; workspace_ids_to_delete: string[] }) =>
      api.deleteAccount(data),
    onError: (err) => syncPreflightFromError(qc, err),
  });
}
