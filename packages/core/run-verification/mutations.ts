import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { issueKeys } from "../issues/queries";
import { runtimeKeys } from "../runtimes/queries";
import type { TwoFactorVerification } from "../types";
import { runVerificationKeys } from "./queries";

/**
 * Turns a machine's two-step verification on, off (`null`), or changes how long
 * one lasts. The API client asks for the second step it takes.
 */
export function useSetRunVerification(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ runtimeId, windowSeconds }: { runtimeId: string; windowSeconds: number | null }) =>
      api.setRunVerification(runtimeId, windowSeconds),
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: runVerificationKeys.all(wsId) }),
        qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) }),
      ]),
  });
}

/** Ends the viewer's own verification for a machine before its time. */
export function useEndRunVerification(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (runtimeId: string) => api.endRunVerification(runtimeId),
    onSettled: () => qc.invalidateQueries({ queryKey: runVerificationKeys.all(wsId) }),
  });
}

/**
 * Starts the named held runs. `proof` verifies for their machines at the same
 * time; leave it out when the viewer already is verified for all of them.
 */
export function useReleaseHeldRuns(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ taskIds, proof }: { taskIds: string[]; proof?: TwoFactorVerification }) =>
      api.releaseHeldRuns(taskIds, proof),
    onSuccess: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: runVerificationKeys.all(wsId) }),
        qc.invalidateQueries({ queryKey: issueKeys.tasksAll() }),
      ]),
  });
}

/** Cancels one of the viewer's held runs. */
export function useCancelHeldRun(wsId: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (taskId: string) => api.cancelTaskById(taskId),
    onSettled: () => qc.invalidateQueries({ queryKey: runVerificationKeys.all(wsId) }),
  });
}
