"use client";

import { useMemo, useState } from "react";
import { ChevronRight, Terminal } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { formatDuration } from "../../agents/components/agent-activity-hover-content";
import { useT } from "../../i18n";
import { StepBody } from "../../common/task-transcript/agent-transcript-dialog";
import { formatStepDuration, type TraceCallStep } from "../../common/task-transcript/build-steps";
import { redactSecrets } from "../../common/task-transcript/redact";
import { commandInputKey, unwrapToolOutput } from "../../common/task-transcript/trace-event-presenter";

type Outcome = "success" | "failed" | "interrupted" | "unknown" | "pending";

function record(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value);
}

// Cursor stores the typed shell result envelope, including its exit code.
// Other providers can return arbitrary stdout, including JSON written by a command.
function commandOutcome(step: TraceCallStep, active: boolean, cancelled: boolean): Outcome {
  if (!step.result) return cancelled ? "interrupted" : active ? "pending" : "unknown";
  if (step.tool !== "shell") return "unknown";
  const output = unwrapToolOutput(step.result.output ?? "");
  if (output.trimStart().startsWith("{")) {
    try {
      const envelope: unknown = JSON.parse(output);
      if (record(envelope) && envelope.isBackground !== true) {
        const result = envelope.success;
        if (record(result) && Number.isInteger(result.exitCode)) {
          return result.exitCode === 0 && !result.signal ? "success" : "failed";
        }
        if (record(envelope.failure)) return "failed";
      }
    } catch { /* Older and truncated records may only have plain output. */ }
  }
  return "unknown";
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
  const [open, setOpen] = useState(false);
  const [limit, setLimit] = useState(12);
  const rows = useMemo(() => steps.map(step => {
    const input = step.call?.input;
    const key = commandInputKey(input);
    const command = key ? input?.[key] : step.tool;
    return { step, command: redactSecrets(formatText(String(command))), outcome: commandOutcome(step, active, cancelled) };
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
      {live && <span className="min-w-0 flex-1 truncate font-mono text-caption" title={latest.command}>
        {latest.command}
      </span>}
      {elapsed && <span className="shrink-0 text-caption tabular-nums">{elapsed}</span>}
      <ChevronRight aria-hidden className={cn("size-3 shrink-0 opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100", open && "rotate-90 opacity-100")} />
    </summary>
    {open && <div className="my-1 ml-1.5 min-w-0 border-l border-border pl-3">
      {rows.length > limit && <button type="button" className="py-1 text-caption" onClick={() => setLimit(limit + 12)}>
        {t(($) => $.inline_run.show_earlier, { count: rows.length - limit })}
      </button>}
      {rows.slice(-limit).map(({ step, command, outcome }) => <details key={step.seq}>
        <summary className="flex min-w-0 cursor-pointer items-start gap-2 py-1">
          <code className="min-w-0 flex-1 break-all text-caption">{command}</code>
          {step.durationMs !== undefined && <span className="shrink-0 text-caption">{formatStepDuration(step.durationMs)}</span>}
          {labels[outcome] && <span className={cn("shrink-0 text-caption", outcome === "failed" && "text-destructive")}>{labels[outcome]}</span>}
        </summary>
        <div className="min-w-0 space-y-1 overflow-hidden pl-2">
          {step.call && <StepBody item={step.call} />}
          {step.result && <StepBody item={step.result} />}
        </div>
      </details>)}
    </div>}
  </details>;
}
