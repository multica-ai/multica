"use client";

import { useState } from "react";
import { Loader2, RotateCcw } from "@multica/ui/icons";
import { toast } from "sonner";
import { api, dispatchReasonCode } from "@multica/core/api";
import type { AgentTask } from "@multica/core/types";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import { useT } from "../../i18n";

export function useRetryChoice(onRetry: (fresh: boolean) => void, error?: string | null) {
  const { t } = useT("issues");
  const { t: common } = useT("common");
  const [open, setOpen] = useState(false);
  // The task stores the provider message without the structured event code.
  const recoveryFailed = /work_recovery_required|send a new message to retry recovery/i.test(error ?? "");
  const choose = (fresh: boolean) => {
    setOpen(false);
    onRetry(fresh);
  };
  return {
    show: () => setOpen(true),
    dialog: open && (
      <AlertDialog open={open} onOpenChange={setOpen}>
        <AlertDialogContent onClick={(event) => event.stopPropagation()}>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.execution_log.retry_task_tooltip)}</AlertDialogTitle>
            <AlertDialogDescription>
              {recoveryFailed && <strong className="block">{t(($) => $.execution_log.retry_recovery)}</strong>}
              {t(($) => $.execution_log.retry_context)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter className="flex-wrap">
            <AlertDialogCancel>{common(($) => $.cancel)}</AlertDialogCancel>
            <AlertDialogAction variant={recoveryFailed ? "outline" : "default"} onClick={() => choose(false)}>
              {t(($) => $.execution_log.retry_resume)}
            </AlertDialogAction>
            <AlertDialogAction variant={recoveryFailed ? "default" : "outline"} onClick={() => choose(true)}>
              {t(($) => $.execution_log.retry_fresh)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    ),
  };
}

/** Retry only makes sense for terminal-but-not-success runs that weren't switched away. */
export function canRetryRun(task: AgentTask): boolean {
  return (task.status === "failed" || task.status === "cancelled") && !task.reassigned_to_task_id;
}

// Re-runs one specific past run. Shared by the execution log's rows and the
// Runs dialog so a failed run retries the same way wherever it is listed.
export function RetryRunButton({ task, issueId }: { task: AgentTask; issueId: string }) {
  const { t } = useT("issues");
  const [retrying, setRetrying] = useState(false);

  const handleRetry = async (fresh: boolean) => {
    if (retrying) return;
    setRetrying(true);
    try {
      // Passing task.id targets this row's agent — without it, the rerun
      // endpoint would fall back to the issue's current assignee and the wrong
      // agent would fire on rows whose agent has since been displaced
      // (reassignment, squad worker, or a one-off @-mention agent).
      if (fresh) await api.rerunIssue(issueId, task.id, true);
      else await api.rerunIssue(issueId, task.id);
    } catch (e) {
      // A rerun is re-gated on the operator's invoke permission (MUL-4525): a
      // structured 403 means the agent can't be triggered, not a transient
      // failure — localize it instead of echoing the server's generic message.
      toast.error(
        dispatchReasonCode(e) === "invocation_not_allowed"
          ? t(($) => $.execution_log.retry_blocked)
          : e instanceof Error
            ? e.message
            : t(($) => $.execution_log.retry_failed),
      );
    } finally {
      // Reset on both success and failure: the row stays mounted (its task.id
      // is unchanged), so leaving `retrying` true on success would pin the
      // button as a permanent spinner.
      setRetrying(false);
    }
  };

  const choice = useRetryChoice(handleRetry, task.error);
  return (
    <>
      {choice.dialog}
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type="button"
              onClick={choice.show}
              disabled={retrying}
              aria-label={t(($) => $.execution_log.retry_task_aria)}
            />
          }
          className="flex items-center justify-center rounded-xs p-1 text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground disabled:cursor-not-allowed disabled:opacity-50"
        >
          {retrying ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
          ) : (
            <RotateCcw className="h-3.5 w-3.5" />
          )}
        </TooltipTrigger>
        <TooltipContent>{t(($) => $.execution_log.retry_task_tooltip)}</TooltipContent>
      </Tooltip>
    </>
  );
}
