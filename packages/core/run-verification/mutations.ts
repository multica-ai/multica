import { useMutation, useQueryClient } from "@tanstack/react-query";
import { api } from "../api";
import { inboxKeys } from "../inbox/queries";
import { issueKeys } from "../issues/queries";
import { runtimeKeys } from "../runtimes/queries";
import type { TwoFactorVerification } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { instructionChangeKeys, runVerificationKeys } from "./queries";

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

/**
 * Confirms or rejects new instructions an agent run submitted. The API client
 * asks for the second step a confirmation takes.
 */
export function useDecideInstructionChange(wsId: string, id: string) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (decision: "confirm" | "reject") =>
      decision === "confirm" ? api.confirmInstructionChange(id) : api.rejectInstructionChange(id),
    onSuccess: () => {
      qc.setQueryData(instructionChangeKeys.detail(wsId, id), null);
      return Promise.all([
        qc.invalidateQueries({ queryKey: inboxKeys.all(wsId) }),
        qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) }),
      ]);
    },
    // Replaced, expired or outdated since it was loaded: show which.
    onError: () => qc.invalidateQueries({ queryKey: instructionChangeKeys.detail(wsId, id) }),
  });
}
