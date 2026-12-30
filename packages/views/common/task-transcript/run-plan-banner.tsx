"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import { providerDisplayName } from "@multica/core/runtimes";
import {
  CheckCircle2,
  ChevronDown,
  Circle,
  CircleAlert,
  CircleSlash,
  ListChecks,
  Loader2,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { PanelDisclosure } from "../../layout/panel-nav";
import { redactSecrets } from "./redact";
import {
  isRunPlanSupportedProvider,
  PLAN_SUPPORTED_PROVIDER_LABELS,
  type RunPlan,
} from "./task-plan";

// Prominent agent step-plan progress banner shared by the inline run card in
// issue timelines and the full-log transcript dialog. In "dialog" mode the
// numbered checklist starts expanded by default so full-log readers see every
// step immediately; in "inline" mode it starts as a compact summary banner and
// auto-collapses once the run finishes.

export interface RunPlanBannerProps {
  plan: RunPlan;
  /** True while the run is actively executing. */
  live?: boolean;
  /**
   * "dialog" renders as a full-width accented banner inside AgentTranscriptDialog
   * (expanded by default); "inline" renders as a framed card inside InlineCommentRun
   * (collapsed by default).
   */
  variant: "dialog" | "inline";
  /** Override whether the step checklist starts expanded. Defaults to true for "dialog". */
  defaultOpen?: boolean;
  className?: string;
}

export function RunPlanBanner({
  plan,
  live = false,
  variant,
  defaultOpen,
  className,
}: RunPlanBannerProps) {
  const { t } = useT("agents");
  const initialOpen = defaultOpen ?? variant === "dialog";
  const [open, setOpen] = useState(initialOpen);
  const listId = useId();
  const summaryId = useId();

  // Auto-collapse inline timeline cards when a live run completes so settled
  // cards stay tidy; keep dialog mode expanded when it defaults open.
  const prevLiveRef = useRef(live);
  useEffect(() => {
    if (!initialOpen && prevLiveRef.current && !live) {
      setOpen(false);
    }
    prevLiveRef.current = live;
  }, [initialOpen, live]);

  const percent = plan.total > 0 ? Math.round((plan.completed / plan.total) * 100) : 0;
  const allDone = plan.total > 0 && plan.completed >= plan.total;
  const hasFailed = !allDone && plan.steps.some((step) => step.status === "failed");
  const skippedCount = plan.steps.filter((step) => step.status === "skipped").length;
  const isDialog = variant === "dialog";

  // Redact plan step texts before rendering or exposing via title / aria-label
  // because plan steps originate from tool input rather than output.
  const currentStepText = plan.current?.text ?? null;
  const redactedCurrentText = useMemo(
    () => (currentStepText ? redactSecrets(currentStepText) : null),
    [currentStepText],
  );
  const redactedSteps = useMemo(
    () => plan.steps.map((step) => ({ ...step, text: redactSecrets(step.text) })),
    [plan.steps],
  );

  const surfaceClass = allDone
    ? isDialog
      ? "border-b border-success/25 border-l-[3px] border-l-success bg-success/[0.06] dark:bg-success/[0.10]"
      : "rounded-lg border border-success/25 border-l-[3px] border-l-success bg-success/[0.05] dark:bg-success/[0.09]"
    : hasFailed && !live
      ? isDialog
        ? "border-b border-destructive/25 border-l-[3px] border-l-destructive bg-destructive/[0.05] dark:bg-destructive/[0.10]"
        : "rounded-lg border border-destructive/25 border-l-[3px] border-l-destructive bg-destructive/[0.04] dark:bg-destructive/[0.09]"
      : live
        ? isDialog
          ? "border-b border-brand/25 border-l-[3px] border-l-brand bg-brand/[0.06] dark:bg-brand/[0.10]"
          : "rounded-lg border border-brand/25 border-l-[3px] border-l-brand bg-brand/[0.05] dark:bg-brand/[0.09]"
        : isDialog
          ? "border-b border-border border-l-[3px] border-l-muted-foreground/40 bg-muted/50"
          : "rounded-lg border border-border border-l-[3px] border-l-muted-foreground/40 bg-muted/45";

  const badgeClass = allDone
    ? "bg-success/15 text-success"
    : hasFailed && !live
      ? "bg-destructive/15 text-destructive"
      : live
        ? "bg-brand/15 text-brand"
        : "bg-muted text-foreground";

  const planLabel = t(($) => $.transcript.plan_label);
  const allDoneText = allDone
    ? t(($) => $.transcript.plan_all_done, { count: plan.total })
    : null;
  const skippedSummaryText =
    !allDone && !redactedCurrentText && skippedCount > 0
      ? t(($) => $.transcript.plan_skipped_summary, { count: skippedCount })
      : null;
  const progressSummary = allDoneText
    ? `${plan.completed}/${plan.total} · ${allDoneText}`
    : redactedCurrentText
      ? `${plan.completed}/${plan.total} · ${redactedCurrentText}`
      : skippedSummaryText
        ? `${plan.completed}/${plan.total} · ${skippedSummaryText}`
        : `${plan.completed}/${plan.total}`;
  const toggleAriaLabel = open
    ? t(($) => $.transcript.plan_hide_steps)
    : t(($) => $.transcript.plan_open_steps);

  return (
    <div
      className={cn("@container/plan shrink-0 overflow-hidden", surfaceClass, className)}
      data-run-plan={variant}
      data-plan-state={allDone ? "completed" : hasFailed && !live ? "failed" : live ? "active" : "stopped"}
    >
      <span id={summaryId} className="sr-only">
        {progressSummary}
      </span>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-label={toggleAriaLabel}
        aria-describedby={summaryId}
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        className={cn(
          "group/plan flex w-full min-w-0 flex-wrap items-center gap-x-2 gap-y-1.5 text-left transition-colors outline-none hover:bg-foreground/[0.03] focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring @[30rem]/plan:flex-nowrap @[30rem]/plan:gap-x-3",
          isDialog ? "px-3 py-2 @[28rem]/plan:px-5 @[28rem]/plan:py-3" : "px-3 py-2",
        )}
      >
        {/* Leading icon + bold label */}
        <span className="inline-flex shrink-0 items-center gap-1.5">
          {allDone ? (
            <CheckCircle2 aria-hidden className="size-4 shrink-0 text-success" />
          ) : (
            <ListChecks
              aria-hidden
              className={cn("size-4 shrink-0", live ? "text-brand" : "text-muted-foreground")}
            />
          )}
          <span className="text-caption font-semibold text-foreground">{planLabel}</span>
        </span>

        {/* High-contrast progress bar */}
        <span
          className="h-2 min-w-8 flex-1 max-w-28 overflow-hidden rounded-full bg-foreground/10 dark:bg-foreground/15 @[30rem]/plan:w-28 @[30rem]/plan:flex-none"
          role="progressbar"
          aria-label={planLabel}
          aria-valuemin={0}
          aria-valuemax={plan.total}
          aria-valuenow={plan.completed}
          aria-valuetext={`${plan.completed}/${plan.total} (${percent}%)`}
        >
          <span
            className={cn(
              "block h-full rounded-full transition-[width] duration-200 ease-ui-out",
              allDone || plan.completed > 0 ? "bg-success" : "bg-brand",
            )}
            style={{ width: `${percent}%` }}
          />
        </span>

        {/* Numeric count + percentage pill */}
        <span
          className={cn(
            "inline-flex shrink-0 items-center gap-1 rounded-full px-2 py-0.5 text-micro font-semibold tabular-nums",
            badgeClass,
          )}
        >
          <span>
            {plan.completed}/{plan.total}
          </span>
          <span className="hidden opacity-75 @[22rem]/plan:inline">· {percent}%</span>
        </span>

        {/* Active step highlight or settled summary */}
        {allDoneText ? (
          <span
            className="order-last min-w-0 basis-full truncate text-caption font-medium text-success @[30rem]/plan:order-none @[30rem]/plan:basis-auto @[30rem]/plan:flex-1"
            title={allDoneText}
          >
            {allDoneText}
          </span>
        ) : redactedCurrentText ? (
          <span
            className="order-last inline-flex min-w-0 basis-full items-center gap-1.5 @[30rem]/plan:order-none @[30rem]/plan:basis-auto @[30rem]/plan:flex-1"
            title={redactedCurrentText}
          >
            {live && plan.current?.status === "in_progress" ? (
              <Loader2
                aria-hidden
                className="size-3.5 shrink-0 animate-spin text-brand motion-reduce:animate-none"
              />
            ) : plan.current?.status === "failed" ? (
              <CircleAlert aria-hidden className="size-3.5 shrink-0 text-destructive" />
            ) : null}
            <span
              className={cn(
                "min-w-0 truncate text-caption font-medium",
                plan.current?.status === "failed" ? "text-destructive" : "text-foreground",
              )}
            >
              {redactedCurrentText}
            </span>
          </span>
        ) : skippedSummaryText ? (
          <span
            className="order-last min-w-0 basis-full truncate text-caption font-medium text-muted-foreground @[30rem]/plan:order-none @[30rem]/plan:basis-auto @[30rem]/plan:flex-1"
            title={skippedSummaryText}
          >
            {skippedSummaryText}
          </span>
        ) : (
          <span className="hidden min-w-0 flex-1 @[30rem]/plan:inline" />
        )}

        {/* Expand / collapse cue */}
        <span className="ml-auto inline-flex shrink-0 items-center gap-1 rounded-md px-1.5 py-0.5 text-micro font-medium text-muted-foreground transition-colors group-hover/plan:bg-background/70 group-hover/plan:text-foreground">
          <span className="hidden @[26rem]/plan:inline">
            {open
              ? t(($) => $.transcript.plan_hide_steps)
              : t(($) => $.transcript.plan_all_steps, { count: plan.total })}
          </span>
          <ChevronDown
            aria-hidden
            className={cn("size-3.5 shrink-0 transition-transform duration-150", open && "rotate-180")}
          />
        </span>
      </button>

      <PanelDisclosure open={open} id={listId}>
        <ol
          className={cn(
            "flex max-h-64 flex-col gap-1 overflow-y-auto border-t border-border/60",
            isDialog ? "px-3 py-2 @[28rem]/plan:px-5 @[28rem]/plan:py-3" : "px-3 py-2",
          )}
        >
          {redactedSteps.map((step, index) => {
            const isStepActive = step.status === "in_progress";
            const isStepDone = step.status === "completed";
            const isStepSkipped = step.status === "skipped";
            const isStepFailed = step.status === "failed";
            return (
              <li
                key={step.id ?? index}
                className={cn(
                  "flex items-start gap-2 rounded-md px-2 py-1 text-caption",
                  isStepActive && "bg-brand/10 font-medium text-foreground",
                  isStepFailed && "bg-destructive/10 font-medium text-destructive",
                  (isStepDone || isStepSkipped) && "text-muted-foreground",
                  !isStepActive && !isStepDone && !isStepSkipped && !isStepFailed && "text-foreground",
                )}
              >
                {isStepDone ? (
                  <CheckCircle2 aria-hidden className="mt-0.5 size-3.5 shrink-0 text-success" />
                ) : isStepFailed ? (
                  <CircleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-destructive" />
                ) : isStepSkipped ? (
                  <CircleSlash aria-hidden className="mt-0.5 size-3.5 shrink-0 text-faint-foreground" />
                ) : isStepActive ? (
                  live ? (
                    <Loader2
                      aria-hidden
                      className="mt-0.5 size-3.5 shrink-0 animate-spin text-brand motion-reduce:animate-none"
                    />
                  ) : (
                    <Circle aria-hidden className="mt-0.5 size-3.5 shrink-0 text-brand" />
                  )
                ) : (
                  <Circle aria-hidden className="mt-0.5 size-3.5 shrink-0 text-faint-foreground" />
                )}
                <span className="shrink-0 text-micro tabular-nums text-muted-foreground">
                  {index + 1}.
                </span>
                <span
                  className={cn(
                    "min-w-0 flex-1 break-words",
                    (isStepDone || isStepSkipped) && "line-through decoration-muted-foreground/50",
                  )}
                >
                  {step.text}
                </span>
                {isStepActive && live && (
                  <span className="ml-2 shrink-0 rounded-full bg-brand/15 px-1.5 py-0.5 text-micro font-medium text-brand">
                    {t(($) => $.transcript.plan_in_progress)}
                  </span>
                )}
                {isStepFailed && (
                  <span className="ml-2 shrink-0 rounded-full bg-destructive/15 px-1.5 py-0.5 text-micro font-medium text-destructive">
                    {t(($) => $.transcript.plan_failed)}
                  </span>
                )}
                {isStepSkipped && (
                  <span className="ml-2 shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-micro font-medium text-muted-foreground">
                    {t(($) => $.transcript.plan_skipped)}
                  </span>
                )}
              </li>
            );
          })}
        </ol>
      </PanelDisclosure>
    </div>
  );
}

// Quiet single-line explanation inside AgentTranscriptDialog when a run has no
// step plan, distinguishing unsupported runtimes from supported runs that have
// not (or did not) publish a step breakdown.
export interface RunPlanEmptyHintProps {
  live?: boolean;
  runtimeProvider?: string | null;
  providerLabel?: string | null;
  className?: string;
}

export function RunPlanEmptyHint({
  live = false,
  runtimeProvider,
  providerLabel,
  className,
}: RunPlanEmptyHintProps) {
  const { t } = useT("agents");

  const normalizedProvider = runtimeProvider?.trim() || null;
  const unsupported = normalizedProvider !== null && !isRunPlanSupportedProvider(normalizedProvider);
  const reason: "unsupported" | "live" | "completed" = unsupported
    ? "unsupported"
    : live
      ? "live"
      : "completed";

  const resolvedProviderName =
    providerLabel?.trim() ||
    (normalizedProvider ? providerDisplayName(normalizedProvider) : "");
  const supportedList = PLAN_SUPPORTED_PROVIDER_LABELS.join(" / ");

  const hintText =
    reason === "unsupported"
      ? t(($) => $.transcript.plan_no_plan_unsupported, {
          provider: resolvedProviderName,
          supported: supportedList,
        })
      : reason === "live"
        ? t(($) => $.transcript.plan_no_plan_live)
        : t(($) => $.transcript.plan_no_plan_completed);

  return (
    <div
      className={cn(
        "@container/plan shrink-0 border-b border-border bg-muted/25",
        className,
      )}
      data-run-plan-empty={reason}
    >
      <div className="flex min-w-0 items-start gap-1.5 px-3 py-1.5 text-caption text-muted-foreground @[28rem]/plan:px-5">
        <ListChecks
          aria-hidden
          className="mt-0.5 size-3.5 shrink-0 text-faint-foreground"
        />
        <span className="shrink-0 font-medium text-muted-foreground">
          {t(($) => $.transcript.plan_label)}
        </span>
        <span aria-hidden className="shrink-0 text-faint-foreground">
          ·
        </span>
        <span className="min-w-0 flex-1 break-words leading-snug">{hintText}</span>
      </div>
    </div>
  );
}
