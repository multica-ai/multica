import type { TimelineEntry } from "@multica/core/types";
import { isQuietRun, type CommentRun } from "../components/comment-runs";

/** Quiet runs in a row it takes to fold them into one line. */
export const QUIET_RUN_FOLD_MIN = 2;

/** Consecutive quiet runs, and the activity between them, shown as one line. */
export interface QuietRunFold<G> {
  type: "run-fold";
  /** Keyed on the first run, so the fold keeps its open state as later runs join it. */
  id: string;
  runs: CommentRun[];
  groups: G[];
}

type TimelineGroup = { type: string; run?: CommentRun; entries?: readonly TimelineEntry[] };

function quietRun(group: TimelineGroup): CommentRun | undefined {
  return group.type === "run" && group.run && isQuietRun(group.run) ? group.run : undefined;
}

// What a person did between the runs is never folded away; it ends the fold.
function foldsBetweenRuns(group: TimelineGroup): boolean {
  return group.type === "activities" && !!group.entries?.every((entry) => entry.actor_type !== "member");
}

/**
 * Fold each stretch of {@link QUIET_RUN_FOLD_MIN} or more quiet runs, with the
 * agent and system activity between them, into one {@link QuietRunFold}. A
 * comment, a person's activity, or any other run ends the stretch; activity
 * after its last run stays outside.
 */
export function foldQuietRuns<G extends TimelineGroup>(groups: readonly G[]): (G | QuietRunFold<G>)[] {
  const out: (G | QuietRunFold<G>)[] = [];
  for (let i = 0; i < groups.length;) {
    const first = quietRun(groups[i]!);
    const runs = first ? [first] : [];
    let end = i;
    for (let j = i + 1; first && j < groups.length; j++) {
      const run = quietRun(groups[j]!);
      if (run) {
        runs.push(run);
        end = j;
      } else if (!foldsBetweenRuns(groups[j]!)) {
        break;
      }
    }
    if (!first || runs.length < QUIET_RUN_FOLD_MIN) {
      out.push(groups[i]!);
      i += 1;
      continue;
    }
    out.push({ type: "run-fold", id: `run-fold:${first.task.id}`, runs, groups: groups.slice(i, end + 1) });
    i = end + 1;
  }
  return out;
}
