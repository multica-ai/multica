import type { TaskSubagent } from "@multica/core/types/events";
import type { DeliveredSteer } from "@multica/core/issues/run-steering";
import { groupSteps, type TraceRow, type TraceStep } from "./build-steps";
import { redactSecrets } from "./redact";

export interface TranscriptSteerStep {
  kind: "steer";
  steer: DeliveredSteer;
  startedAt: string;
}

export type TranscriptStep = TraceStep | TranscriptSteerStep;
export interface SubagentRow {
  kind: "subagent";
  seq: number;
  startedAt?: string;
  child: TaskSubagent;
  parent?: TaskSubagent;
  steps: TraceStep[];
}

export type TranscriptDisplayRow = TraceRow | TranscriptSteerStep | SubagentRow;

export function stepChild(step: TraceStep) {
  return step.kind === "call" ? (step.result ?? step.call)?.subagent : step.item.subagent;
}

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
export function groupTranscriptSteps(
  steps: TranscriptStep[],
  sessions?: ReadonlyMap<string, TaskSubagent>,
): TranscriptDisplayRow[] {
  const children = new Map<string, SubagentRow>();
  const rows: TranscriptDisplayRow[] = [];
  let agentSteps: TraceStep[] = [];
  for (const step of steps) {
    if (step.kind === "steer") {
      rows.push(...groupSteps(agentSteps), step);
      agentSteps = [];
    } else {
      const child = stepChild(step);
      if (!child) {
        agentSteps.push(step);
        continue;
      }
      let group = children.get(child.session_id);
      if (!group) {
        group = {
          kind: "subagent",
          seq: step.seq,
          startedAt: step.startedAt,
          child: sessions?.get(child.session_id) ?? child,
          parent: sessions?.get(child.parent_session_id),
          steps: [],
        };
        children.set(child.session_id, group);
        rows.push(...groupSteps(agentSteps), group);
        agentSteps = [];
      }
      // State-only patches update the header, with no blank log rows.
      if (step.kind === "call" || step.item.content) group.steps.push(step);
    }
  }
  rows.push(...groupSteps(agentSteps));
  return rows;
}
