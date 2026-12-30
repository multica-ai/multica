import { queryOptions } from "@tanstack/react-query";
import { api } from "../api";
import type { RunVerification } from "../types";

export const runVerificationKeys = {
  /** Every workspace's: a verification covers its machine in all of them. */
  everywhere: () => ["run-verification"] as const,
  all: (wsId: string) => ["run-verification", wsId] as const,
};

export const instructionChangeKeys = {
  detail: (wsId: string, id: string) => ["instruction-change", wsId, id] as const,
};

/** Null once the change no longer waits for the viewer. */
export function instructionChangeOptions(wsId: string, id: string) {
  return queryOptions({
    queryKey: instructionChangeKeys.detail(wsId, id),
    queryFn: () => api.getInstructionChange(id),
    enabled: Boolean(wsId && id),
  });
}

/**
 * The protected machines in this workspace, and the viewer's own runs that
 * wait for their two-step verification. Task and daemon events refresh it.
 * The server refuses it to guests, who never start runs: what they see too
 * enables it only once the viewer's role is known.
 */
export function runVerificationOptions(wsId: string, enabled = true) {
  return queryOptions({
    queryKey: runVerificationKeys.all(wsId),
    queryFn: () => api.getRunVerification(),
    enabled: enabled && Boolean(wsId),
  });
}

/** Whether the run waits for somebody's two-step verification. */
export function isHeldRun(task: { status?: string; needs_verification_from?: string }): boolean {
  return task.status === "deferred" && Boolean(task.needs_verification_from);
}

/** Whether every one of these runtimes is covered by the viewer's verification now. */
export function isVerifiedFor(
  data: RunVerification | undefined,
  runtimeIds: readonly string[],
  now: number,
): boolean {
  return runtimeIds.every((id) => {
    const machine = data?.machines.find((m) => m.runtime_id === id);
    // A machine that stopped asking for it needs none.
    return !machine || (machine.verified_until !== null && Date.parse(machine.verified_until) > now);
  });
}
