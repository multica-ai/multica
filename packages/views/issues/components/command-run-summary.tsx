"use client";

import { useMemo, useState } from "react";
import { ChevronRight, Terminal } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { formatDuration } from "../../agents/components/agent-activity-hover-content";
import { useLocale, useT } from "../../i18n";
import { StepBody } from "../../common/task-transcript/agent-transcript-dialog";
import { formatStepDuration, type TraceCallStep } from "../../common/task-transcript/build-steps";
import { redactSecrets } from "../../common/task-transcript/redact";
import { commandInputKey, unwrapToolOutput } from "../../common/task-transcript/trace-event-presenter";

type Outcome = "success" | "failed" | "interrupted" | "unknown" | "pending";

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

interface CommandResult {
  outcome: Outcome;
  exitCode?: number;
  output: string;
}

// Only the shell adapter uses the Cursor envelope. JSON from other commands is stdout.
function commandResult(step: TraceCallStep, active: boolean, cancelled: boolean): CommandResult {
  if (!step.result) return { outcome: cancelled ? "interrupted" : active ? "pending" : "unknown", output: "" };
  const output = unwrapToolOutput(step.result.output ?? "");
  if (step.tool === "shell" && output.trimStart().startsWith("{")) {
    try {
      const envelope: unknown = JSON.parse(output);
      if (record(envelope) && envelope.isBackground !== true) {
        const result = envelope.success;
        if (record(result) && typeof result.exitCode === "number" && Number.isSafeInteger(result.exitCode)) {
          const streams = [result.stdout, result.stderr].filter((value): value is string => typeof value === "string");
          return {
            outcome: result.exitCode === 0 && !result.signal ? "success" : "failed",
            exitCode: result.exitCode,
            output: streams.length ? streams.filter(Boolean).join("\n") : output,
          };
        }
        if (record(envelope.failure)) return { outcome: "failed", output };
      }
    } catch { /* Older and truncated records may only have plain output. */ }
  }
  return { outcome: "unknown", output };
}

export function CommandRunSummary({ steps, active, trailing, cancelled, now, formatText }: {
  steps: TraceCallStep[];
  active: boolean;
  trailing: boolean;
  cancelled: boolean;
  now: number;
  formatText: (value: string) => string;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const milliseconds = useMemo(() => new Intl.NumberFormat(locale, { style: "unit", unit: "millisecond", unitDisplay: "short" }), [locale]);
  const [open, setOpen] = useState(false);
  const [limit, setLimit] = useState(12);
  const rows = useMemo(() => steps.map(step => {
    const input = step.call?.input;
    const key = commandInputKey(input);
    const command = key ? input?.[key] : step.tool;
    return { step, command: redactSecrets(formatText(String(command))), ...commandResult(step, active, cancelled) };
  }), [steps, active, cancelled, formatText]);
  const counts = { success: 0, failed: 0, interrupted: 0, unknown: 0, pending: 0 };
  for (const row of rows) counts[row.outcome]++;
  const live = active && (trailing || counts.pending > 0);
  const latest = rows[rows.length - 1]!;
  const elapsed = live && latest.outcome === "pending" && latest.step.startedAt ? formatDuration(latest.step.startedAt, now) : "";
  const allDecided = counts.success + counts.failed === rows.length;
  const totals = [
    !live && (counts.success > 0 || allDecided) && t(($) => $.inline_run.command_success, { n: counts.success }),
    (counts.failed > 0 || (!live && allDecided)) && t(($) => $.inline_run.command_failed, { n: counts.failed }),
    counts.interrupted > 0 && t(($) => $.inline_run.command_interrupted, { n: counts.interrupted }),
  ].filter(Boolean).join(" · ");
  const labels = {
    success: t(($) => $.inline_run.success_label), failed: t(($) => $.inline_run.failed_label),
    pending: t(($) => $.inline_run.pending_label), unknown: null,
    interrupted: t(($) => $.inline_run.interrupted_label),
  };
  return <details data-command-run={live ? "live" : "settled"} onToggle={event => setOpen(event.currentTarget.open)} className="min-w-0 text-label text-muted-foreground">
    <summary className="group flex h-7 min-w-0 cursor-pointer list-none items-center gap-1.5 whitespace-nowrap rounded-xs hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
      <Terminal aria-hidden className="size-3.5 shrink-0" />
      <span className={cn("shrink-0 tabular-nums", live && "motion-safe:animate-pulse")}>
        {live ? t(($) => $.inline_run.commands_running, { n: rows.length }) : t(($) => $.inline_run.commands, { count: rows.length })}
      </span>
      {totals && <span title={totals} className="min-w-0 truncate text-caption tabular-nums">· {totals}</span>}
      {live && <span className="min-w-0 flex-1 truncate text-label" title={latest.command}>
        {latest.command}
      </span>}
      {elapsed && <span className="shrink-0 text-caption tabular-nums">{elapsed}</span>}
      <ChevronRight aria-hidden className={cn("size-3 shrink-0 opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100", open && "rotate-90 opacity-100")} />
    </summary>
    {open && <div className="my-1 ml-1.5 min-w-0 border-l border-border pl-3">
      {rows.length > limit && <button type="button" className="py-1 text-caption" onClick={() => setLimit(limit + 12)}>
        {t(($) => $.inline_run.show_earlier, { count: rows.length - limit })}
      </button>}
      {rows.slice(-limit).map(({ step, command, outcome, exitCode, output }) => {
        const duration = step.durationMs;
        const hasOutput = output.trim().length > 0 || step.result?.output_truncated;
        const longCommand = command.includes("\n") || command.length > 80;
        const showInput = longCommand || Object.keys(step.call?.input ?? {}).length > 1;
        const expandable = hasOutput || showInput;
        const rowClass = "flex min-h-7 min-w-0 items-center gap-2 rounded-md px-1 text-body";
        const line = <>
          <Terminal aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
          <code className="min-w-0 flex-1 truncate font-sans text-foreground" title={command}>{command}</code>
          <span className="flex shrink-0 items-center gap-1.5 whitespace-nowrap text-caption tabular-nums">
            {exitCode !== undefined && <span className={cn(outcome === "failed" && "text-destructive")}>{t(($) => $.environments.exit_code, { code: exitCode })}</span>}
            {(exitCode === undefined || (outcome === "failed" && exitCode === 0)) && labels[outcome] && <span className={cn(outcome === "failed" && "text-destructive")}>{labels[outcome]}</span>}
            {duration !== undefined && <span>{duration < 1000 ? milliseconds.format(duration) : formatStepDuration(duration)}</span>}
          </span>
          {expandable && <ChevronRight aria-hidden className="size-3.5 shrink-0 group-open/command:rotate-90" />}
        </>;
        if (!expandable) return <div key={step.seq} className={rowClass}>{line}</div>;
        return <details key={step.seq} className="group/command min-w-0">
          <summary className={cn(rowClass, "cursor-pointer list-none hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden")}>{line}</summary>
          <div className="my-1 ml-6 space-y-1.5">
            {showInput && step.call && <div className="max-h-64 overflow-auto rounded-lg border bg-muted/40"><StepBody item={step.call} /></div>}
            {hasOutput && step.result && <div className="max-h-64 overflow-auto rounded-lg border bg-muted/40">
              <StepBody item={{ ...step.result, output }} />
            </div>}
          </div>
        </details>;
      })}
    </div>}
  </details>;
}
