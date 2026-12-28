import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import {
  partitionThreadHandoffRows,
  resolveHandoffDisplayUnits,
  type HandoffTaskRef,
  type SquadHandoffMeta,
} from "@multica/core/issues/agent-handoff-fold";
import { redactSecrets } from "../../common/task-transcript/redact";
import {
  commentRunOutput,
  isRunFailureNotice,
  orderVisibleThreadRows,
  type CommentRun,
} from "../components/comment-runs";
import { deriveThreadResolution } from "../components/thread-utils";

/** The fields of a timeline row this needs; issue-detail's rows satisfy it. */
export type TimelineRowItem =
  | { kind: "run"; id: string; run: CommentRun; entry?: TimelineEntry }
  | { kind: "comment"; id: string; entry: TimelineEntry }
  | { kind: "resolved-bar"; id: string; entry: TimelineEntry }
  | { kind: "handoff-fold-bar"; id: string; entries: TimelineEntry[] }
  | { kind: "handoff-collapse-bar"; id: string }
  | { kind: "activity-group"; id: string }
  | { kind: "activity-stream"; id: string };

/** What the reader has folded: resolved threads they opened, threads they collapsed, handoffs. */
export interface TimelineFolds {
  expandedResolved: ReadonlySet<string>;
  collapsed: ReadonlySet<string>;
  /** Expanded handoff comment IDs (session overrides). */
  expandedHandoffs?: ReadonlySet<string>;
  /** Whether auto-folding intermediate agent handoffs is enabled (default false for legacy callers). */
  autoFoldAgentHandoffs?: boolean;
  /** Indexed `squad_handoff` activity metadata keyed by comment ID. */
  handoffsByComment?: ReadonlyMap<string, SquadHandoffMeta>;
  /** Issue tasks for real routing fallback when server `handoff_foldable` is absent. */
  handoffTasks?: readonly HandoffTaskRef[];
  /** Comment IDs exempt from handoff folding (e.g. draft annotations, active edits). */
  handoffExemptIds?: ReadonlySet<string>;
  /** When true (e.g. in-page Cmd+F indexing), include bodies inside folded handoff groups so find can reveal them. */
  includeFoldedHandoffs?: boolean;
}

/** A Markdown body a row renders: a comment, or the output of a run that posted none. */
export interface TimelineRowBody {
  /** The comment id, or {@link runOutputKey} for a run's output. */
  key: string;
  /** `comment-<anchorId>` brings the body into the DOM, as a deep link does. */
  anchorId: string;
  markdown: string;
}

/**
 * What a timeline row shows, from data, for work that must not mount it:
 * in-page find's index and the list's height estimates. It mirrors what
 * renders, so a folded or collapsed thread contributes only what stays on
 * screen.
 */
export type TimelineRowContent =
  | { shape: "activity" }
  | { shape: "resolved-bar" }
  | { shape: "collapsed-thread" }
  | { shape: "thread"; bodies: TimelineRowBody[] }
  | { shape: "run"; bodies: TimelineRowBody[] };

export function runOutputKey(taskId: string): string {
  return `run:${taskId}`;
}

function runOutputBody(run: CommentRun, anchorId: string): TimelineRowBody[] {
  // A run that replied renders the reply instead of its output.
  const output = run.hasReply ? null : commentRunOutput(run.task);
  return output ? [{ key: runOutputKey(run.task.id), anchorId, markdown: redactSecrets(output) }] : [];
}

// A thread card (CommentCard): its root's body, then its open rows.
function threadContent(
  itemId: string,
  root: TimelineEntry,
  threadReplies: ReadonlyMap<string, readonly TimelineEntry[]>,
  commentRuns: ReadonlyMap<string, readonly CommentRun[]>,
  folds: TimelineFolds,
): TimelineRowContent {
  if (folds.collapsed.has(root.id)) return { shape: "collapsed-thread" };
  const bodies: TimelineRowBody[] = [];
  const add = (key: string, anchorId: string, markdown: string | null | undefined) => {
    if (markdown) bodies.push({ key, anchorId, markdown });
  };
  const replies = [...(threadReplies.get(root.id) ?? [])];
  const runs = commentRuns.get(root.id) ?? [];
  // A failure notice heading its thread shows as the run's block instead.
  const notice = runs.some((run) => run.hasReply && run.commentId === root.id && isRunFailureNotice(root, run.task));
  if (!isDeletedComment(root) && !notice) add(root.id, itemId, root.content);
  const resolution = deriveThreadResolution(root, replies);
  const foldedTo = resolution.kind === "reply" && !folds.expandedResolved.has(root.id) ? resolution.resolutionId : null;
  const visibleRows = orderVisibleThreadRows(root, replies, runs, foldedTo);
  const foldHandoffs =
    Boolean(folds.autoFoldAgentHandoffs) && !foldedTo && !folds.includeFoldedHandoffs;
  const displayUnits = foldHandoffs
    ? resolveHandoffDisplayUnits(
        partitionThreadHandoffRows(
          visibleRows,
          (row) => ("run" in row ? { entry: row.reply, task: row.run.task } : { entry: row }),
          {
            enabled: true,
            handoffsByComment: folds.handoffsByComment,
            exemptIds: folds.handoffExemptIds,
            tasks: folds.handoffTasks,
          },
        ),
        folds.expandedHandoffs,
        folds.handoffsByComment,
      )
    : visibleRows.map((row) => ({ kind: "row" as const, row }));

  const addRow = (row: (typeof visibleRows)[number]) => {
    if (!("run" in row)) {
      if (!isDeletedComment(row)) add(row.id, row.id, row.content);
      return;
    }
    const reply = row.reply && !isDeletedComment(row.reply) && !isRunFailureNotice(row.reply, row.run.task)
      ? row.reply : undefined;
    if (reply) add(reply.id, reply.id, reply.content);
    else bodies.push(...runOutputBody(row.run, row.run.task.id));
  };

  for (const unit of displayUnits) {
    if (unit.kind === "row") {
      addRow(unit.row);
      continue;
    }
    if (unit.kind === "handoff-expanded") {
      for (const row of unit.rows) addRow(row);
    }
  }
  return { shape: "thread", bodies };
}

export function timelineRowContent(
  item: TimelineRowItem,
  threadReplies: ReadonlyMap<string, readonly TimelineEntry[]>,
  commentRuns: ReadonlyMap<string, readonly CommentRun[]>,
  folds: TimelineFolds,
): TimelineRowContent {
  // Process groups and the flattened activity stream have no Markdown body to find.
  if (item.kind === "activity-group" || item.kind === "activity-stream") return { shape: "activity" };
  if (item.kind === "resolved-bar" || item.kind === "handoff-collapse-bar") return { shape: "resolved-bar" };
  if (item.kind === "handoff-fold-bar") {
    if (!folds.includeFoldedHandoffs) return { shape: "resolved-bar" };
    const bodies: TimelineRowBody[] = [];
    for (const entry of item.entries) {
      if (!isDeletedComment(entry) && entry.content) {
        bodies.push({ key: entry.id, anchorId: entry.id, markdown: entry.content });
      }
    }
    return { shape: "thread", bodies };
  }
  if (item.kind === "comment") return threadContent(item.id, item.entry, threadReplies, commentRuns, folds);
  const reply = item.entry;
  if (!reply) return { shape: "run", bodies: runOutputBody(item.run, item.id) };
  // Folded behind its resolution bar.
  if (reply.resolved_at && !folds.expandedResolved.has(reply.id)) return { shape: "resolved-bar" };
  // A notice nobody replied to shows as the run's block, without output.
  if (isRunFailureNotice(reply, item.run.task)
    && !(threadReplies.get(reply.id) ?? []).some((entry) => !isDeletedComment(entry))) {
    return { shape: "run", bodies: [] };
  }
  return threadContent(item.id, reply, threadReplies, commentRuns, folds);
}
