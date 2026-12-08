"use client";

import { useMemo, useState } from "react";
import { Check, ChevronRight, Loader2, X } from "@multica/ui/icons";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import {
  isCallStep,
  isGroupRow,
  type TraceCallStep,
  type TraceRow,
} from "./build-steps";
import { redactSecrets } from "./redact";
import {
  describeSemanticStep,
  formatStepDuration,
  type SemanticStepVerbs,
} from "./semantic-step";
import { StepBody } from "./step-body";
import { StepIcon } from "./step-icon";
import {
  callDetailsHidden,
  HiddenDetails,
  HiddenDetailsNotice,
} from "./tool-details-hidden";

const DEFAULT_GROUP_LIMIT = 12;

export function useSemanticStepVerbs(): SemanticStepVerbs {
  const { t } = useT("agents");
  return useMemo(
    () => ({
      run: t(($) => $.transcript.step_verb_run),
      edit: t(($) => $.transcript.step_verb_edit),
      write: t(($) => $.transcript.step_verb_write),
      search: t(($) => $.transcript.step_verb_search),
      read: t(($) => $.transcript.step_verb_read),
      tool: t(($) => $.transcript.step_verb_tool),
      thinking: t(($) => $.transcript.step_verb_thinking),
      message: t(($) => $.transcript.step_verb_message),
      error: t(($) => $.transcript.step_verb_error),
      groupCount: (count: number) => t(($) => $.transcript.step_count, { count }),
      morePaths: (path: string, extra: number) =>
        t(($) => $.transcript.patch_summary_more, { path, extra }),
    }),
    [t],
  );
}

/**
 * Calm typographic rendering for agent thinking steps — replaces raw monospace
 * `<pre>` boxes with readable proportional text and a quiet vertical rule.
 */
function ThinkingStepBody({
  text,
  formatText,
}: {
  text: string;
  formatText?: (text: string) => string;
}) {
  const rendered = useMemo(
    () => redactSecrets(formatText ? formatText(text) : text).trim(),
    [text, formatText],
  );
  if (!rendered) return null;
  return (
    <div
      data-slot="thinking-prose"
      className="my-1 ml-1 border-l-2 border-border pl-2.5 py-0.5 text-caption leading-relaxed text-muted-foreground whitespace-pre-wrap break-words"
    >
      {rendered}
    </div>
  );
}

/**
 * Renders one paired call step, grouped batch, thinking block, message, or error.
 * Shared between Chat (`OuterProcessFold`) and Issue inline runs (`InlineCommentRun`)
 * so both surfaces speak the same semantic visual language and use smooth
 * `CollapsibleContent` height transitions instead of native `<details>` snaps.
 */
export function SemanticStepRow({
  row,
  live = false,
  formatText,
  compact = false,
  renderStepBody,
}: {
  row: TraceRow;
  live?: boolean;
  formatText?: (text: string) => string;
  compact?: boolean;
  /** Optional override for callers/tests that substitute a custom StepBody. */
  renderStepBody?: (item: import("./build-timeline").TimelineItem) => React.ReactNode;
}) {
  const { t } = useT("agents");
  const verbs = useSemanticStepVerbs();
  const [open, setOpen] = useState(false);
  const [limit, setLimit] = useState(DEFAULT_GROUP_LIMIT);

  const grouped = isGroupRow(row);
  const call = isCallStep(row);
  const pending = call && live && !row.result;
  const detailsHidden = call && callDetailsHidden(row);
  const isError = !grouped && !call && row.kind === "error";
  const isThinking = !grouped && !call && row.kind === "thinking";

  const description = useMemo(
    () => describeSemanticStep(row, verbs, { formatText }),
    [row, verbs, formatText],
  );

  const durationLabel = useMemo(() => {
    const ms = grouped || call ? row.durationMs : undefined;
    return formatStepDuration(ms);
  }, [grouped, call, row]);

  const previewStep = grouped ? row.steps[0] : row;
  const hasExpandableBody = useMemo(() => {
    if (grouped) return row.steps.length > 0;
    if (call) {
      if (detailsHidden) return true;
      const hasInput = Boolean(row.call?.input && Object.keys(row.call.input).length > 0);
      const hasOutput = Boolean(row.result?.output && row.result.output.trim().length > 0);
      return hasInput || hasOutput || pending;
    }
    const content = row.item.content?.trim() ?? "";
    if (!content) return false;
    // Keep short single-line errors directly readable inline without a click.
    if (isError && !content.includes("\n") && content.length <= 180) return false;
    return true;
  }, [grouped, call, detailsHidden, row, pending, isError]);

  const bodyRenderer = renderStepBody ?? ((item) => <StepBody item={item} />);

  // Error rows without extra detail stay compact and immediately readable.
  if (isError && !hasExpandableBody) {
    return (
      <div
        data-slot="semantic-step-row"
        data-step-category="error"
        className={cn(
          "flex min-w-0 items-start gap-2 rounded-xs px-1 -mx-1 text-caption text-destructive",
          compact ? "py-1" : "py-1.5",
        )}
      >
        {previewStep && <StepIcon step={previewStep} className="mt-0.5 size-3.5 shrink-0 text-destructive" />}
        <span className="min-w-0 flex-1 break-words">{description.target || description.verb}</span>
      </div>
    );
  }

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <div
        data-slot="semantic-step-row"
        data-step-category={description.category}
        className="min-w-0 text-caption"
      >
        <TruncatedTooltip content={description.tooltip}>
          <CollapsibleTrigger
            disabled={!hasExpandableBody}
            className={cn(
              "group flex w-full min-w-0 items-center gap-2 rounded-xs px-1 -mx-1 text-left transition-colors",
              compact ? "py-1" : "py-1.5",
              hasExpandableBody
                ? "cursor-pointer hover:bg-accent/40 focus-visible:outline-solid focus-visible:outline-2 focus-visible:outline-ring"
                : "cursor-default",
            )}
          >
            {pending ? (
              <Loader2
                aria-hidden
                className="size-3.5 shrink-0 animate-spin text-info motion-reduce:animate-none"
              />
            ) : previewStep ? (
              <StepIcon
                step={previewStep}
                className={cn(
                  "size-3.5 shrink-0",
                  isError
                    ? "text-destructive"
                    : isThinking
                      ? "text-faint-foreground"
                      : description.category === "edit" || description.category === "write"
                        ? "text-brand"
                        : "text-muted-foreground",
                )}
              />
            ) : null}

            <span className="flex min-w-0 flex-1 items-baseline gap-1.5">
              {description.verb && (
                <span
                  className={cn(
                    "shrink-0 font-medium",
                    isError
                      ? "text-destructive"
                      : isThinking
                        ? "text-muted-foreground"
                        : "text-foreground",
                  )}
                >
                  {description.verb}
                </span>
              )}
              {description.target && (
                <span
                  className={cn(
                    "min-w-0 flex-1 truncate",
                    description.targetMono && "font-mono text-micro",
                    isError
                      ? "text-destructive"
                      : description.verb
                        ? "text-muted-foreground"
                        : "text-foreground",
                  )}
                >
                  {description.target}
                </span>
              )}
            </span>

            <span className="flex shrink-0 items-center gap-1.5 text-micro tabular-nums text-muted-foreground">
              {detailsHidden && <HiddenDetails />}
              {!detailsHidden && description.diffStat && (
                <span className="inline-flex items-center gap-1 font-mono">
                  {description.diffStat.added > 0 && (
                    <span className="text-success">+{description.diffStat.added}</span>
                  )}
                  {description.diffStat.removed > 0 && (
                    <span className="text-destructive">−{description.diffStat.removed}</span>
                  )}
                </span>
              )}
              {!detailsHidden && description.commandStatus === "passed" && (
                <Check
                  aria-label={t(($) => $.transcript.step_exit_passed)}
                  className="size-3 shrink-0 text-success"
                />
              )}
              {!detailsHidden && description.commandStatus === "failed" && (
                <X
                  aria-label={t(($) => $.transcript.step_exit_failed)}
                  className="size-3 shrink-0 text-destructive"
                />
              )}
              {durationLabel && (
                <span className="text-faint-foreground">{durationLabel}</span>
              )}
              {hasExpandableBody && (
                <ChevronRight
                  aria-hidden
                  className={cn(
                    "size-3 shrink-0 text-faint-foreground transition-transform duration-150 ease-[cubic-bezier(0.23,1,0.32,1)] motion-reduce:transition-none",
                    open && "rotate-90",
                  )}
                />
              )}
            </span>
          </CollapsibleTrigger>
        </TruncatedTooltip>

        {hasExpandableBody && (
          <CollapsibleContent>
            <div className="min-w-0 space-y-1.5 pl-5.5 pt-1 pb-1.5">
              {grouped ? (
                <>
                  {row.steps.length > limit && (
                    <button
                      type="button"
                      className="py-0.5 text-caption text-muted-foreground transition-colors hover:text-foreground"
                      onClick={() => setLimit((value) => value + DEFAULT_GROUP_LIMIT)}
                    >
                      {t(($) => $.transcript.show_earlier, {
                        count: row.steps.length - limit,
                      })}
                    </button>
                  )}
                  {row.steps.slice(-limit).map((step: TraceCallStep) => (
                    <SemanticStepRow
                      key={step.seq}
                      row={step}
                      live={live}
                      formatText={formatText}
                      compact={compact}
                      renderStepBody={renderStepBody}
                    />
                  ))}
                </>
              ) : call ? (
                detailsHidden ? (
                  <HiddenDetailsNotice className="space-y-0.5 py-1" />
                ) : (
                  <div className="space-y-1.5">
                    {row.call && (
                      <div className="overflow-hidden rounded-md border border-border/80 bg-surface">
                        {bodyRenderer(row.call)}
                      </div>
                    )}
                    {row.result?.output && row.result.output.trim().length > 0 && (
                      <div className="overflow-hidden rounded-md border border-border/60 bg-muted/30">
                        {bodyRenderer(row.result)}
                      </div>
                    )}
                    {pending && (
                      <p className="text-caption text-muted-foreground">
                        {t(($) => $.transcript.step_waiting_result)}
                      </p>
                    )}
                    {description.rawTool && (
                      <p className="font-mono text-micro text-faint-foreground">
                        {t(($) => $.transcript.step_raw_tool, { tool: description.rawTool })}
                      </p>
                    )}
                  </div>
                )
              ) : isThinking ? (
                <ThinkingStepBody text={row.item.content ?? ""} formatText={formatText} />
              ) : (
                <div className="overflow-hidden rounded-md border border-border/70 bg-surface">
                  {bodyRenderer(row.item)}
                </div>
              )}
            </div>
          </CollapsibleContent>
        )}
      </div>
    </Collapsible>
  );
}
