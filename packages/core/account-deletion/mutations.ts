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
 *
 * Only the requesting account's preflight is touched, and only while it is
 * still cached: signing out clears the cache, so an answer that arrives after
 * the session ended (and someone else signed in) writes nothing.
 */
function syncPreflightFromError(qc: QueryClient, userId: string, err: unknown) {
  const key = accountDeletionKeys.preflight(userId);
  if (!qc.getQueryState(key)) return;
  const failure = classifyAccountDeletionError(err);
  if (failure.kind === "changed") {
    if (failure.preflight) {
      qc.setQueryData(key, failure.preflight);
    } else {
      void qc.invalidateQueries({ queryKey: key });
    }
    return;
  }
  if (failure.kind === "blocked") {
    qc.setQueryData<AccountDeletionPreflight>(key, (old) =>
      old ? { ...old, blockers: failure.blockers, can_delete: false } : old,
    );
  }
}

/**
 * Emails the code that confirms the deletion. `email` is typed back in;
 * `userId` is the signed-in account sending it.
 */
export function useSendAccountDeletionCode() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ email }: { userId: string; email: string }) => api.sendAccountDeletionCode(email),
    onError: (err, { userId }) => syncPreflightFromError(qc, userId, err),
  });
}

/**
 * Permanently deletes the account `userId` is signed in as.
 * `workspace_ids_to_delete` is the list the person confirmed, never a fresher
 * one read at submit time. On success every credential of the account is
 * already refused: the caller signs out, which also clears this cache. Attach
 * that follow-up to the `mutateAsync` promise, not to per-call `mutate`
 * callbacks, so it runs even if the dialog is gone, and check it is still that
 * account that is signed in.
 */
export function useDeleteAccount() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({
      email,
      code,
      workspace_ids_to_delete,
    }: {
      userId: string;
      email: string;
      code: string;
      workspace_ids_to_delete: string[];
    }) => api.deleteAccount({ email, code, workspace_ids_to_delete }),
    onError: (err, { userId }) => syncPreflightFromError(qc, userId, err),
  });
}
