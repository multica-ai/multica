"use client";

import { useAuthStore } from "@multica/core/auth";
import { useModalStore } from "@multica/core/modals";
import { isHeldRun } from "@multica/core/run-verification";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../i18n";

/**
 * Whose two-step verification a run waits for, worded for the viewer. Null
 * when it is not held. `mine` is when the viewer can start it.
 */
export function useHeldRun(
  run: Parameters<typeof isHeldRun>[0],
): { label: string; mine: boolean } | null {
  const { t } = useT("agents");
  const { getActorName } = useActorName();
  const userId = useAuthStore((s) => s.user?.id);
  if (!isHeldRun(run) || !run.needs_verification_from) return null;
  const mine = run.needs_verification_from === userId;
  return {
    mine,
    label: mine
      ? t(($) => $.held_runs.waiting)
      : t(($) => $.held_runs.waiting_for, { name: getActorName("member", run.needs_verification_from) }),
  };
}

/**
 * Opens the dialog that starts the viewer's held runs: `taskId`, or without one
 * everything that waits. Solid, since nothing happens until it is pressed.
 */
export function HeldRunVerifyButton({
  taskId,
  size = "xs",
  className,
}: {
  taskId?: string;
  size?: "xs" | "sm";
  className?: string;
}) {
  const { t } = useT("agents");
  return (
    <Button
      type="button"
      size={size}
      className={className}
      onClick={() => useModalStore.getState().open("held-runs", taskId ? { taskIds: [taskId] } : null)}
    >
      {t(($) => $.held_runs.verify)}
    </Button>
  );
}
