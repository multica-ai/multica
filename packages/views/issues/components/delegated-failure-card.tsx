"use client";

import { useState } from "react";
import { AlertTriangle, ChevronRight, Loader2, RotateCcw, XCircle } from "@multica/ui/icons";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import type { DelegatedFailureContext, TimelineEntry } from "@multica/core/types";
import { api, dispatchReasonCode } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueRouteRef } from "@multica/core/issues/canonical-id";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { AppLink } from "../../navigation";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { failureReasonLabel } from "../../agents/components/tabs/task-failure";
import { ReadonlyContent } from "../../editor";

function resolveDelegatedFailureNames(
  df: DelegatedFailureContext | undefined,
  getActorName: (type: string, id: string) => string,
): { failedAgent: string; coordinator: string } {
  const failedAgent =
    df?.failed_agent_name ||
    (df?.failed_agent_id ? getActorName("agent", df.failed_agent_id) : "");
  const coordinator =
    df?.coordinator_agent_name ||
    (df?.coordinator_agent_id ? getActorName("agent", df.coordinator_agent_id) : "");
  return { failedAgent, coordinator };
}

function CrossIssueLink({
  issueId,
  identifier,
}: {
  issueId?: string;
  identifier: string;
}) {
  const paths = useWorkspacePaths();
  const linkRef = useIssueRouteRef(useWorkspaceId(), issueId ?? "");
  if (!issueId) {
    return <span className="font-medium text-foreground">{identifier}</span>;
  }
  return (
    <AppLink
      href={paths.issueDetail(linkRef)}
      newTabTitle={identifier}
      className="font-medium text-foreground underline decoration-muted-foreground/45 underline-offset-4 hover:decoration-foreground"
    >
      {identifier}
    </AppLink>
  );
}

function FormattedWithIssueLink({
  text,
  issueId,
  identifier,
}: {
  text: string;
  issueId?: string;
  identifier?: string;
}) {
  const at = identifier ? text.indexOf(identifier) : -1;
  if (!identifier || at < 0) return <>{text}</>;
  return (
    <>
      {text.slice(0, at)}
      <CrossIssueLink issueId={issueId} identifier={identifier} />
      {text.slice(at + identifier.length)}
    </>
  );
}

/**
 * Single-line Process Activity row rendered for childless delegated-failure
 * recovery signals not already represented by a `squad_handoff` activity
 * (cross-issue delegations and non-Direct same-issue delegations, MUL-10854).
 */
export function DelegatedFailureActivityRow({
  entry,
  getActorName,
  timeAgo,
  locale,
}: {
  entry: TimelineEntry;
  getActorName: (type: string, id: string) => string;
  timeAgo: (dateStr: string) => string;
  locale: string;
}) {
  const { t } = useT("issues");
  const { t: tAgents } = useT("agents");
  const df = entry.delegated_failure;
  const { failedAgent, coordinator } = resolveDelegatedFailureNames(df, getActorName);

  const crossIssueIdent = df && !df.same_issue ? df.failed_issue_identifier : undefined;
  let text: string;
  if (crossIssueIdent && failedAgent && coordinator) {
    text = t(($) => $.delegated_failure.activity_cross_issue, {
      issue: crossIssueIdent,
      agent: failedAgent,
      coordinator,
    });
  } else if (crossIssueIdent && coordinator) {
    text = t(($) => $.delegated_failure.activity_cross_issue_generic_agent, {
      issue: crossIssueIdent,
      coordinator,
    });
  } else if (failedAgent && coordinator) {
    text = t(($) => $.delegated_failure.activity_same_issue, {
      agent: failedAgent,
      coordinator,
    });
  } else if (entry.content?.trim()) {
    text = entry.content.trim();
  } else {
    text = t(($) => $.delegated_failure.activity_generic);
  }

  const reasonHeading = df?.failure_reason
    ? failureReasonLabel(df.failure_reason, tAgents)
    : "";
  const errorSummary = df?.error_summary?.trim() || "";
  const hasDiagnosticTooltip = Boolean(reasonHeading || errorSummary);

  const labelContent = (
    <span className="truncate">
      <FormattedWithIssueLink
        text={text}
        issueId={df?.failed_issue_id}
        identifier={crossIssueIdent}
      />
    </span>
  );

  return (
    <div className="text-label text-muted-foreground" data-mc="delegated-failure-activity">
      <div className="flex items-center">
        <div className="relative z-10 mr-2 flex w-4 shrink-0 justify-center bg-background">
          <XCircle className="h-4 w-4 shrink-0 text-destructive" aria-hidden="true" />
        </div>
        <div className="flex min-w-0 flex-1 items-center gap-1">
          {hasDiagnosticTooltip ? (
            <Tooltip>
              <TooltipTrigger render={labelContent} />
              <TooltipContent side="top" align="start" className="max-w-sm">
                <div className="flex flex-col gap-0.5 text-left">
                  {reasonHeading && (
                    <span className="font-medium text-foreground">{reasonHeading}</span>
                  )}
                  {errorSummary && (
                    <span className="break-words font-mono text-caption text-muted-foreground">
                      {errorSummary}
                    </span>
                  )}
                </div>
              </TooltipContent>
            </Tooltip>
          ) : (
            labelContent
          )}
          <span className="ml-auto inline-flex max-w-48 shrink-0 items-center gap-1 truncate rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
            {t(($) => $.activity.squad_handoff_reason_run_failed)}
          </span>
          <Tooltip>
            <TooltipTrigger
              render={
                <span className="shrink-0 cursor-default text-caption tabular-nums">
                  {timeAgo(entry.created_at)}
                </span>
              }
            />
            <TooltipContent side="top">
              {new Date(entry.created_at).toLocaleString(locale)}
            </TooltipContent>
          </Tooltip>
        </div>
      </div>
    </div>
  );
}

/**
 * Compact muted root strip for historical delegated-failure recovery comments
 * that already have child replies attached, keeping legacy threads readable
 * without rendering the raw internal prompt card (MUL-10854).
 */
export function DelegatedFailureLegacyRootStrip({
  entry,
}: {
  entry: TimelineEntry;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const [expanded, setExpanded] = useState(false);

  const df = entry.delegated_failure;
  const { failedAgent, coordinator } = resolveDelegatedFailureNames(df, getActorName);
  const crossIssueIdent = df && !df.same_issue ? df.failed_issue_identifier : undefined;

  let summary: string;
  if (crossIssueIdent && failedAgent && coordinator) {
    summary = t(($) => $.delegated_failure.activity_cross_issue, {
      issue: crossIssueIdent,
      agent: failedAgent,
      coordinator,
    });
  } else if (failedAgent && coordinator) {
    summary = t(($) => $.delegated_failure.activity_same_issue, {
      agent: failedAgent,
      coordinator,
    });
  } else {
    summary = t(($) => $.delegated_failure.legacy_root_fallback);
  }

  return (
    <div className="px-4 max-md:px-3 py-2.5 bg-muted/40" data-mc="delegated-failure-legacy-root">
      <div className="flex items-center gap-2 text-label text-muted-foreground">
        <RotateCcw className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        <span className="min-w-0 flex-1 truncate">
          <FormattedWithIssueLink
            text={summary}
            issueId={df?.failed_issue_id}
            identifier={crossIssueIdent}
          />
        </span>
        <Tooltip>
          <TooltipTrigger
            render={
              <span className="shrink-0 cursor-default text-caption tabular-nums">
                {timeAgo(entry.created_at)}
              </span>
            }
          />
          <TooltipContent side="top">
            {new Date(entry.created_at).toLocaleString(locale)}
          </TooltipContent>
        </Tooltip>
        {entry.content && (
          <button
            type="button"
            onClick={() => setExpanded((prev) => !prev)}
            className="inline-flex shrink-0 items-center gap-0.5 rounded-sm px-1 py-0.5 text-caption text-muted-foreground transition-colors hover:bg-muted hover:text-foreground cursor-pointer"
            aria-expanded={expanded}
            aria-label={t(($) => $.delegated_failure.legacy_root_toggle)}
          >
            <ChevronRight
              className={cn("h-3.5 w-3.5 transition-transform", expanded && "rotate-90")}
              aria-hidden="true"
            />
          </button>
        )}
      </div>
      {expanded && entry.content && (
        <div className="mt-2 pl-5.5 text-caption text-muted-foreground">
          <ReadonlyContent content={entry.content} attachments={entry.attachments} />
        </div>
      )}
    </div>
  );
}

/**
 * Prominent alert card shown when automatic recovery for a delegated failure
 * has stopped after exhausting its bounded coordinator attempts (MUL-10854).
 * Replaces raw UUIDs and English directives with localized copy and a direct
 * Retry task action.
 */
export function DelegatedFailureExhaustionBanner({
  issueId,
  entry,
  canRetry,
}: {
  issueId: string;
  entry: TimelineEntry;
  canRetry: boolean;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const [retrying, setRetrying] = useState(false);

  const df = entry.delegated_failure;
  const { failedAgent, coordinator } = resolveDelegatedFailureNames(df, getActorName);
  const crossIssueIdent = df && !df.same_issue ? df.failed_issue_identifier : undefined;
  const attempts = df?.max_attempts ?? 3;
  const failedTaskId = df?.failed_task_id || entry.source_task_id || "";
  const retryIssueId = df ? (df.same_issue ? issueId : df.failed_issue_id) : issueId;
  const showRetry = canRetry && Boolean(failedTaskId && retryIssueId);

  let description: string;
  if (crossIssueIdent && failedAgent && coordinator) {
    description = t(($) => $.delegated_failure.exhausted_desc_cross_issue, {
      issue: crossIssueIdent,
      agent: failedAgent,
      coordinator,
      attempts,
    });
  } else if (failedAgent && coordinator) {
    description = t(($) => $.delegated_failure.exhausted_desc_same_issue, {
      agent: failedAgent,
      coordinator,
      attempts,
    });
  } else if (entry.content?.trim()) {
    description = entry.content.trim();
  } else {
    description = t(($) => $.delegated_failure.exhausted_desc_generic, { attempts });
  }

  const handleRetry = async () => {
    if (retrying || !retryIssueId || !failedTaskId) return;
    setRetrying(true);
    try {
      await api.rerunIssue(retryIssueId, failedTaskId);
    } catch (e) {
      toast.error(
        dispatchReasonCode(e) === "invocation_not_allowed"
          ? t(($) => $.execution_log.retry_blocked)
          : e instanceof Error
            ? e.message
            : t(($) => $.execution_log.retry_failed),
      );
    } finally {
      setRetrying(false);
    }
  };

  return (
    <div
      className="flex items-start gap-3 px-4 max-md:px-3 py-3.5 bg-destructive/5"
      data-mc="delegated-failure-exhausted"
    >
      <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
      <div className="min-w-0 flex-1 space-y-1">
        <div className="text-body font-medium text-foreground">
          {t(($) => $.delegated_failure.exhausted_title)}
        </div>
        <p className="text-label leading-relaxed text-muted-foreground">
          <FormattedWithIssueLink
            text={description}
            issueId={df?.failed_issue_id}
            identifier={crossIssueIdent}
          />
        </p>
      </div>
      {showRetry && (
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={handleRetry}
          disabled={retrying}
          className="shrink-0"
          aria-label={t(($) => $.execution_log.retry_task_aria)}
        >
          {retrying ? (
            <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
          ) : (
            <RotateCcw className="h-3.5 w-3.5" />
          )}
          {t(($) => $.execution_log.retry_task_tooltip)}
        </Button>
      )}
    </div>
  );
}
