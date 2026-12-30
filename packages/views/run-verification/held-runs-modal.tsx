"use client";

import { useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueRouteRef, useWorkspacePaths } from "@multica/core/paths";
import {
  isVerifiedFor,
  runVerificationOptions,
  useReleaseHeldRuns,
} from "@multica/core/run-verification";
import type { HeldRun } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Dialog, DialogContent } from "@multica/ui/components/ui/dialog";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../common/actor-avatar";
import { useT } from "../i18n";
import { plainTriggerSummary } from "../issues/components/task-run-labels";
import { AppLink } from "../navigation";
import { FormError, StepBody } from "../settings/components/two-factor-dialog-parts";
import {
  SECOND_FACTOR_DIALOG,
  SecondFactorFields,
  SecondFactorHeader,
  SecondFactorSubmit,
  useSecondFactor,
} from "./second-factor";

/**
 * The viewer's runs that wait for their two-step verification. One answer
 * starts every checked run; while an earlier verification still covers their
 * machines, a click does.
 *
 * `data.taskIds` names the runs it was opened from. Only those start checked.
 */
export function HeldRunsModal({
  open,
  onClose,
  onOpenChangeComplete,
  data,
}: {
  open: boolean;
  onClose: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  data: Record<string, unknown> | null;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const query = useQuery(runVerificationOptions(wsId));
  const release = useReleaseHeldRuns(wsId);
  const openedFrom = data?.taskIds as readonly string[] | undefined;
  const [choices, setChoices] = useState<Readonly<Record<string, boolean>>>({});

  const runs = query.data?.held_runs ?? [];
  const isChecked = (run: HeldRun) =>
    choices[run.task_id] ?? (openedFrom === undefined || openedFrom.includes(run.task_id));
  const checked = runs.filter(isChecked);
  const taskIds = checked.map((run) => run.task_id);
  // With nothing checked it speaks for the whole list, so the code input stays.
  const verified = isVerifiedFor(
    query.data,
    (checked.length > 0 ? checked : runs).map((run) => run.runtime_id),
    Date.now(),
  );

  const factor = useSecondFactor((proof) => release.mutateAsync({ taskIds, proof }).then(onClose));
  const busy = release.isPending || factor.entry.busy;
  const asks = runs.length > 0 && !verified;
  const popupRef = useRef<HTMLDivElement>(null);
  const start = () => {
    if (verified) release.mutateAsync({ taskIds }).then(onClose, () => {});
    else factor.entry.submit();
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next && !busy) onClose();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        ref={popupRef}
        initialFocus={popupRef}
        className={cn("sm:max-w-md", SECOND_FACTOR_DIALOG)}
        showCloseButton={false}
      >
        <SecondFactorHeader
          factor={factor}
          asks={asks}
          closeLabel={t(($) => $.held_runs.close)}
          closable={!busy}
        />

        {query.isPending ? (
          <Skeleton className="h-14 w-full" />
        ) : query.isError && !query.data ? (
          <div role="alert" className="flex flex-col items-center gap-3 text-body text-muted-foreground">
            {t(($) => $.held_runs.load_failed)}
            <Button type="button" variant="outline" size="sm" onClick={() => void query.refetch()}>
              {t(($) => $.held_runs.retry)}
            </Button>
          </div>
        ) : runs.length === 0 ? (
          <p className="text-body text-muted-foreground">{t(($) => $.held_runs.empty)}</p>
        ) : (
          <form
            className="grid gap-4"
            onSubmit={(event) => {
              event.preventDefault();
              if (!busy && taskIds.length > 0) start();
            }}
          >
            <ul className="max-h-[40vh] overflow-y-auto rounded-lg border border-surface-border bg-muted/40 p-1">
              {runs.map((run) => (
                <HeldRunRow
                  key={run.task_id}
                  run={run}
                  checked={isChecked(run)}
                  // One run needs no choosing.
                  onCheckedChange={
                    runs.length > 1
                      ? (next) => setChoices((all) => ({ ...all, [run.task_id]: next }))
                      : undefined
                  }
                  disabled={busy}
                  onLeave={onClose}
                />
              ))}
            </ul>
            {asks ? (
              <StepBody step={factor.state}>
                <SecondFactorFields
                  factor={factor}
                  onLeave={onClose}
                  submitLabel={t(($) => $.held_runs.verify_and_start)}
                  busy={busy}
                  disabled={taskIds.length === 0}
                />
              </StepBody>
            ) : (
              <div className="flex flex-col gap-4">
                <SecondFactorSubmit busy={busy} disabled={taskIds.length === 0}>
                  {t(($) => $.held_runs.start, { count: taskIds.length })}
                </SecondFactorSubmit>
                {release.isError ? (
                  <FormError>{t(($) => $.held_runs.start_failed)}</FormError>
                ) : null}
              </div>
            )}
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}

function HeldRunRow({
  run,
  checked,
  onCheckedChange,
  disabled,
  onLeave,
}: {
  run: HeldRun;
  checked: boolean;
  onCheckedChange?: (checked: boolean) => void;
  disabled: boolean;
  onLeave: () => void;
}) {
  const { t } = useT("agents");
  const { t: tIssues } = useT("issues");
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const label = run.issue_id
    ? `${run.issue_identifier} ${run.issue_title}`
    : run.chat_session_id
      ? t(($) => $.held_runs.chat)
      : run.doc_id
        ? t(($) => $.held_runs.doc)
        : t(($) => $.held_runs.untitled);
  const href = run.issue_id
    ? paths.issueDetail(issueRouteRef({ id: run.issue_id, identifier: run.issue_identifier }))
    : run.chat_session_id
      ? paths.chatSession(run.chat_session_id)
      : run.doc_id
        ? paths.docDetail(run.doc_id)
        : null;
  const agent = getActorName("agent", run.agent_id);
  const summary = plainTriggerSummary(run.summary, tIssues(($) => $.execution_log.trigger_image));
  const details = [
    agent,
    run.autopilot ? t(($) => $.held_runs.autopilot) : null,
    // The comment that asked usually opens by naming the agent, as this line does.
    summary.startsWith(`@${agent} `) ? summary.slice(agent.length + 2) : summary,
  ].filter(Boolean);

  return (
    <li className="flex items-center gap-3 p-2">
      {onCheckedChange ? (
        <Checkbox
          checked={checked}
          onCheckedChange={(next) => onCheckedChange(next === true)}
          disabled={disabled}
          aria-label={label}
        />
      ) : null}
      <ActorAvatar actorType="agent" actorId={run.agent_id} size="lg" profileLink={false} />
      <div className="min-w-0 flex-1">
        {href ? (
          <AppLink
            href={href}
            onClick={onLeave}
            className="block truncate text-body font-medium text-foreground hover:underline"
          >
            {label}
          </AppLink>
        ) : (
          <p className="truncate text-body font-medium text-foreground">{label}</p>
        )}
        <p className="truncate text-caption text-muted-foreground">{details.join(" · ")}</p>
      </div>
    </li>
  );
}
