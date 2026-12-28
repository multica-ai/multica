import type { DeliveredSteer } from "@multica/core/issues/run-steering";
import { groupSteps, type TraceRow, type TraceStep } from "./build-steps";
import { redactSecrets } from "./redact";

export interface TranscriptSteerStep {
  kind: "steer";
  steer: DeliveredSteer;
  startedAt: string;
}

export type TranscriptStep = TraceStep | TranscriptSteerStep;
export type TranscriptDisplayRow = TraceRow | TranscriptSteerStep;

export function transcriptRowKey(row: TranscriptDisplayRow): string {
  return row.kind === "steer" ? `steer:${row.steer.id}` : `step:${row.seq}`;
}

/** Keep agent sequence order; place replies at their confirmed delivery time. */
export function interleaveTranscriptSteers(steps: TraceStep[], steers: readonly DeliveredSteer[]): TranscriptStep[] {
  const pending = [...steers].sort((a, b) => Date.parse(a.deliveredAt) - Date.parse(b.deliveredAt));
  const result: TranscriptStep[] = [];
  let next = 0;
  const appendSteer = (steer: DeliveredSteer) => {
    result.push({
      kind: "steer",
      steer: { ...steer, content: redactSecrets(steer.content) },
      startedAt: steer.deliveredAt,
    });
  };
  for (const step of steps) {
    const startedAt = Date.parse(step.startedAt ?? "");
    while (next < pending.length && Date.parse(pending[next]!.deliveredAt) <= startedAt) {
      appendSteer(pending[next]!);
      next += 1;
    }
    result.push(step);
  }
  while (next < pending.length) {
    appendSteer(pending[next]!);
    next += 1;
  }
  return result;
}

/** A reply breaks tool adjacency even when the calls use the same tool. */
export function groupTranscriptSteps(steps: TranscriptStep[]): TranscriptDisplayRow[] {
  const rows: TranscriptDisplayRow[] = [];
  let agentSteps: TraceStep[] = [];
  for (const step of steps) {
    if (step.kind === "steer") {
      rows.push(...groupSteps(agentSteps), step);
      agentSteps = [];
    } else {
      agentSteps.push(step);
    }
  }
  rows.push(...groupSteps(agentSteps));
  return rows;
}
