"use client";

import { useQuery } from "@tanstack/react-query";
import { autopilotDetailOptions, autopilotRunsOptions } from "@multica/core/autopilots/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import type { AutopilotRun, InboxItem } from "@multica/core/types";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { CircleCheck, Loader2, Play, Zap } from "@multica/ui/icons";
import { useRunAutopilotNow } from "../../autopilots/components/use-run-autopilot-now";
import {
  AutopilotLimitActions,
  useAutopilotLimit,
  useFormatLimitDate,
} from "../../billing/autopilot-limit";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { AppLink } from "../../navigation";
import { InboxDetailLabel, useTypeLabels } from "./inbox-detail-label";

/**
 * The workspace ran out of autopilot runs. The notice follows the live
 * allowance rather than the moment it was sent: while runs are refused it
 * offers this reader's way out in place, and once they are admitted again it
 * says so and offers the run that was missed.
 */
export function AutopilotQuotaNotice({ item }: { item: InboxItem }) {
  const { t } = useT("billing");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const typeLabels = useTypeLabels();
  const formatDate = useFormatLimitDate();
  const wsId = item.workspace_id;
  const limit = useAutopilotLimit(wsId, { assumeReached: true });
  const details = item.details ?? {};

  if (limit.status === "available") {
    const trial = limit.summary?.trial;
    const trialEnd = trial?.state === "active" ? formatDate(trial.endsAt) : "";
    return (
      <>
        <h2 className="flex items-center gap-2 text-title font-semibold">
          <CircleCheck className="size-5 shrink-0 text-success" aria-hidden />
          {t(($) => $.autopilot_limit.recovered_title)}
        </h2>
        <p role="status" className="mt-3 text-body leading-relaxed">
          {trialEnd
            ? t(($) => $.autopilot_limit.recovered_trial, { date: trialEnd })
            : t(($) => $.autopilot_limit.recovered_body)}
        </p>
        <MissedAutopilotRun item={item} />
      </>
    );
  }

  // The live figures win: an add-on may have moved the limit since.
  const runs = limit.usage?.limit ?? (details.limit ? Number(details.limit) : null);
  const date = formatDate(limit.usage?.reset_at ?? details.reset_at);
  return (
    <>
      <h2 className="text-title font-semibold">{typeLabels[item.type]}</h2>
      <p className="mt-1 text-body text-muted-foreground">
        <InboxDetailLabel item={item} /> · {timeAgo(item.created_at)}
      </p>
      <div className="mt-4 whitespace-pre-wrap text-body leading-relaxed tabular-nums">
        {runs !== null && Number.isFinite(runs) && date ? (
          <>
            <p>
              {t(($) => $.autopilot_limit.stopped_until, {
                limit: new Intl.NumberFormat(locale).format(runs),
                date,
              })}
            </p>
            <p>{t(($) => $.autopilot_limit.manual_runs)}</p>
          </>
        ) : (
          item.body
        )}
      </div>
      <AutopilotLimitActions wsId={wsId} limit={limit} variant="notice" />
    </>
  );
}

const STARTED_RUN_STATUSES = new Set(["issue_created", "running", "completed"]);

/**
 * Whether the run got to work, even if it failed later; a refused one did not.
 * Only a failure to start carries a reason code. The links alone would not do:
 * deleting the issue a run created clears them.
 */
function runStarted(run: AutopilotRun): boolean {
  return (
    STARTED_RUN_STATUSES.has(run.status) ||
    (run.status === "failed" && (!run.reason_code || run.issue_id !== null || run.task_id !== null))
  );
}

/**
 * The autopilot whose refused run sent the notice. A schedule can simply run
 * now. A webhook run needs the event that triggered it, which a manual run does
 * not have, so that one leads to its deliveries instead.
 */
function MissedAutopilotRun({ item }: { item: InboxItem }) {
  const { t } = useT("billing");
  const paths = useWorkspacePaths();
  const wsId = item.workspace_id;
  const details = item.details ?? {};
  const autopilotId = details.autopilot_id ?? "";
  // Once the allowance has reset by itself, the missed run is old news.
  const current = !!details.reset_at && Date.parse(details.reset_at) > Date.now();
  const enabled = current && autopilotId.length > 0;
  const autopilot = useQuery({ ...autopilotDetailOptions(wsId, autopilotId), enabled }).data
    ?.autopilot;
  const runs = useQuery({ ...autopilotRunsOptions(wsId, autopilotId), enabled });
  const { runNow, isPending } = useRunAutopilotNow();
  if (!enabled || !autopilot || runs.isPending) return null;

  const missedAt = Date.parse(item.created_at);
  const ranSince = (runs.data ?? []).some(
    (run) => Date.parse(run.triggered_at) > missedAt && runStarted(run),
  );
  // One key per missed run, the same for everyone notified, so a second click,
  // window, recipient or lost answer cannot run it twice. The server frees it
  // if the attempt is refused. A notice from before the ID shares its creation
  // time instead: all recipients of a refusal are written together.
  const requestKey = `missed-run:${details.rejection_id || item.created_at}`;
  const canRunNow =
    !ranSince &&
    // Without the history, it may have run already: leave it to the autopilot's page.
    !runs.isError &&
    details.source !== "webhook" &&
    autopilot.status === "active" &&
    autopilot.can_write !== false;

  return (
    <div className="mt-6 flex max-w-2xl items-center gap-3 border-t pt-4">
      <Zap className="size-4 shrink-0 text-muted-foreground" aria-hidden />
      <div className="min-w-0 flex-1">
        <p className="truncate text-body font-medium">{autopilot.title}</p>
        <p className="text-label text-muted-foreground">
          {ranSince
            ? t(($) => $.autopilot_limit.ran_since)
            : t(($) => $.autopilot_limit.missed)}
        </p>
      </div>
      {canRunNow ? (
        <Button
          type="button"
          size="sm"
          className="shrink-0"
          disabled={isPending}
          onClick={() => void runNow(autopilotId, requestKey)}
        >
          {isPending ? (
            <Loader2 className="animate-spin motion-reduce:animate-none" aria-hidden />
          ) : (
            <Play aria-hidden />
          )}
          {t(($) => $.autopilot_limit.run_missed)}
        </Button>
      ) : (
        <AppLink
          href={paths.autopilotDetail(autopilotId)}
          className={buttonVariants({ variant: "outline", size: "sm", className: "shrink-0" })}
        >
          {t(($) => $.autopilot_limit.view_autopilot)}
        </AppLink>
      )}
    </div>
  );
}
