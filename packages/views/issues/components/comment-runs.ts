import type { AgentTask, TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { resolveRedirectedAnchorId } from "@multica/core/issues/delegated-failure";
import { commentSupplementReceipts, type DeliveredSteer } from "@multica/core/issues/run-steering";
import { isHeldRun } from "@multica/core/run-verification";

export type { DeliveredSteer } from "@multica/core/issues/run-steering";

export interface CommentRun {
  task: AgentTask;
  commentId?: string;
  /** Last covered input, or a published assignment reply's explicit parent. */
  anchorCommentId?: string;
  /** The comment already contains this run's reply; only append its activity. */
  hasReply: boolean;
  /** Messages delivered to this run while it worked, in timeline order. */
  steers?: readonly DeliveredSteer[];
}

/** What a comment header needs to open a run's transcript. */
export type CommentRunLog = Pick<CommentRun, "task" | "steers">;

export const EMPTY_COMMENT_RUNS: CommentRun[] = [];

/** Use the daemon's deliverable, never guess a final answer from progress text. */
export function commentRunOutput(task: AgentTask): string | null {
  if (task.status !== "completed" || !task.result || typeof task.result !== "object") return null;
  return "comment" in task.result && typeof task.result.comment === "string" && task.result.comment.trim()
    ? task.result.comment : null;
}

/**
 * A finished top-level run that left nothing to read: no reply, no output.
 * Repeated ones, like a babysitter's scheduled checks, fold together in the
 * timeline (MUL-10549). Failed and cancelled runs stay out: they need someone.
 */
export function isQuietRun(run: CommentRun): boolean {
  return run.task.status === "completed" && !run.hasReply && !run.anchorCommentId && !commentRunOutput(run.task);
}

export function isActiveCommentRun(task: AgentTask): boolean {
  return ["queued", "dispatched", "waiting_local_directory", "running"].includes(task.status) || isHeldRun(task);
}

/**
 * The comment the platform posts for a run that ended in failure: the raw
 * error, authored as the agent. It restates how the run ended, so the run
 * block renders in its place instead of a second, differently worded copy
 * (MUL-7692).
 */
export function isRunFailureNotice(entry: TimelineEntry, task: AgentTask): boolean {
  return entry.actor_type === "agent" && entry.comment_type === "system"
    && entry.source_task_id === task.id
    && (task.status === "failed" || task.status === "cancelled");
}

/** Published replies own their log entry even while the agent finishes its run. */
export function showCommentRunInHeader(run: CommentRun): boolean {
  return run.hasReply && (isActiveCommentRun(run.task) || run.task.status === "completed");
}

/** Invalidated or reassigned queued input is history, not an agent response to the new text. */
function isObsoleteCommentRun(task: AgentTask): boolean {
  return task.status === "cancelled"
    && (task.cancelled_by_comment_change === true || Boolean(task.reassigned_to_task_id))
    && !task.dispatched_at && !task.started_at && !task.delivered_comment_ids?.length;
}

const EMPTY_ANCHOR_REDIRECTS: ReadonlyMap<string, string | null> = new Map();

/** Anchor each run on its latest covered input; associate replies by task identity. */
export function buildCommentRunView(
  tasks: readonly AgentTask[],
  timeline: readonly TimelineEntry[],
  previous = new Map<string, CommentRun[]>(),
  anchorRedirects: ReadonlyMap<string, string | null> = EMPTY_ANCHOR_REDIRECTS,
  previousEarlierLogs: ReadonlyMap<string, Map<string, CommentRunLog>> = new Map(),
): { timeline: readonly TimelineEntry[]; runs: Map<string, CommentRun[]>; standaloneRuns: CommentRun[]; earlierLogs: Map<string, Map<string, CommentRunLog>> } {
  // Quick create owns the issue's creation, not a turn inside the issue. The
  // backend links that task to the issue after success so it remains available
  // in Execution history, but it must not become an unanchored Activity block.
  const inlineTasks = tasks.filter((task) => task.kind !== "quick_create");
  const comments = new Map(timeline.filter((entry) => entry.type === "comment").map((entry) => [entry.id, entry]));
  const supplementalByTask = new Map<string, string[]>();
  const steersByTask = new Map<string, DeliveredSteer[]>();
  for (const entry of comments.values()) {
    // One message can steer several turns; it is input to each of them.
    for (const receipt of commentSupplementReceipts(entry)) {
      const ids = supplementalByTask.get(receipt.task_id) ?? [];
      ids.push(entry.id);
      supplementalByTask.set(receipt.task_id, ids);
      if (receipt.status !== "delivered" || !receipt.delivered_at || isDeletedComment(entry)) continue;
      const steers = steersByTask.get(receipt.task_id) ?? [];
      if (steers.at(-1)?.id === entry.id) continue;
      steers.push({ id: entry.id, actorType: entry.actor_type, actorId: entry.actor_id, content: entry.content ?? "", deliveredAt: receipt.delivered_at });
      steersByTask.set(receipt.task_id, steers);
    }
  }
  const timelineOrder = new Map(timeline.map((entry, index) => [entry.id, index]));
  const threadRoot = (id: string): string | undefined => {
    const seen = new Set<string>();
    let entry = comments.get(id);
    while (entry?.parent_id) {
      if (seen.has(entry.id)) return undefined;
      seen.add(entry.id);
      entry = comments.get(entry.parent_id);
    }
    return entry?.id;
  };
  const replies = new Map<string, TimelineEntry>();
  for (const entry of comments.values()) {
    if (!entry.source_task_id || entry.actor_type !== "agent") continue;
    const prior = replies.get(entry.source_task_id);
    if (!prior || entry.created_at > prior.created_at || (entry.created_at === prior.created_at && entry.id > prior.id)) {
      replies.set(entry.source_task_id, entry);
    }
  }
  const topLevelOutputs = new Map<string, TimelineEntry[]>();
  for (const entry of comments.values()) {
    if (!entry.source_task_id || entry.actor_type !== "agent" || entry.parent_id) continue;
    const outputs = topLevelOutputs.get(entry.source_task_id) ?? [];
    outputs.push(entry);
    topLevelOutputs.set(entry.source_task_id, outputs);
  }
  const byTask = new Map(inlineTasks.map((task) => [task.id, task]));
  const priorAnchors = new Map([...previous.values()].flatMap((runs) => runs.map((run) => [run.task.id, run.anchorCommentId] as const)));
  const placements: CommentRun[] = [];
  const parents = new Map<string, string | undefined>();
  const postReplySteeredTasks = new Set<string>();
  for (const task of [...inlineTasks].sort((a, b) => a.created_at.localeCompare(b.created_at) || a.id.localeCompare(b.id))) {
    const reply = replies.get(task.id);
    if (isObsoleteCommentRun(task) && !reply) continue;
    let anchorId: string | undefined;
    let source: AgentTask | undefined = task;
    const visited = new Set<string>();
    while (!anchorId && source && !visited.has(source.id)) {
      visited.add(source.id);
      // Before claim, the receipt is empty (or belongs to a previous claim).
      // Dispatch can precede receipt persistence; retain the planned anchor
      // until delivery is known, or if the run terminates before dispatch.
      const usesPlannedCoverage = source.status === "queued" || isHeldRun(source)
        || (source.status === "dispatched" && !source.delivered_comment_ids?.length)
        || ((source.status === "cancelled" || source.status === "failed")
          && !source.dispatched_at && !source.started_at);
      const baseIds = !usesPlannedCoverage && source.delivered_comment_ids !== undefined
        ? source.delivered_comment_ids
        : [source.trigger_comment_id, ...(source.coalesced_comment_ids ?? [])];
      const rawIds = [
        ...baseIds,
        // Guidance that reached the run after its reply is not that reply's input.
        ...supplementsBeforeReply([
          ...(source.supplement_comment_ids ?? []),
          ...(supplementalByTask.get(source.id) ?? []),
        ], comments, reply, source.id, timelineOrder),
      ];
      const ids = [...new Set(
        rawIds.flatMap((id) => {
          if (!id) return [];
          const resolved = resolveRedirectedAnchorId(id, anchorRedirects);
          return resolved ? [resolved] : [];
        }),
      )];
      const candidates = ids.flatMap((id) => id && comments.has(id) ? [comments.get(id)!] : []);
      const latestCandidateId = () => [...candidates].sort((a, b) => b.created_at.localeCompare(a.created_at)
        || (timelineOrder.get(b.id) ?? -1) - (timelineOrder.get(a.id) ?? -1))[0]?.id;
      const resolvedTriggerId = resolveRedirectedAnchorId(source.trigger_comment_id, anchorRedirects);
      // Task events can arrive before their comments. Preserve the intended
      // anchor even when it cannot be rendered yet; it is not an assignment.
      anchorId = resolvedTriggerId && ids.includes(resolvedTriggerId)
        ? resolvedTriggerId
        : latestCandidateId() ?? ids.find((id) => !!id);
      // A same-thread batch answers its latest covered input: the comment its
      // reply hangs under and quotes when the two are apart (MUL-7628). Before
      // claim, a newly coalesced trigger moves the anchor down. After claim,
      // `ids` comes from delivered_comment_ids and freezes the anchor at the
      // actual delivery boundary. Wait for missing comments instead of guessing
      // their thread; historical batches spanning several threads retain their
      // trigger.
      const root = candidates[0] && threadRoot(candidates[0].id);
      if (root && candidates.length === ids.filter(Boolean).length
        && candidates.every((entry) => threadRoot(entry.id) === root)) {
        anchorId = latestCandidateId();
      }
      const priorAnchor = resolveRedirectedAnchorId(priorAnchors.get(source.id), anchorRedirects);
      if (priorAnchor && ids.includes(priorAnchor) && candidates.length < ids.filter(Boolean).length) {
        // Realtime task metadata can arrive before a new trigger comment; keep
        // the existing visible slot in that window. If the prior slot itself
        // disappeared, the comment was deleted, so fall back to the latest
        // remaining covered input instead of hiding the run and its reply.
        anchorId = comments.has(priorAnchor) ? priorAnchor : latestCandidateId() ?? priorAnchor;
      }
      source = source.parent_task_id ? byTask.get(source.parent_task_id) : undefined;
    }
    // Covered input anchors project the run's top-level output into its thread
    // (MUL-7548). An assignment without input keeps each output's own parent;
    // its published reply also owns the log's position in that thread.
    if (anchorId && reply && reply.id !== anchorId) {
      for (const output of topLevelOutputs.get(task.id) ?? []) parents.set(output.id, anchorId);
      parents.set(reply.id, anchorId);
    }
    // If an active, cancelled, or failed run already published an earlier reply
    // and then received follow-up guidance (steer) after that reply, display
    // the run block under the latest post-reply steer instead of hiding ongoing
    // work inside — or jumping a stopped/failed card back up to — the earlier
    // reply above the guidance (#13545). The earlier reply stays in place with
    // an `earlierLogs` header button; once a new reply is posted, or if the run
    // completes without another reply, it folds back into the reply's header.
    let postReplyAnchorId: string | undefined;
    const keepsPostReplyRow = isActiveCommentRun(task) || task.status === "cancelled" || task.status === "failed";
    if (reply && !isRunFailureNotice(reply, task) && keepsPostReplyRow) {
      const postReplyIds = [
        ...new Set(
          supplementsAfterReply(
            [
              ...(task.supplement_comment_ids ?? []),
              ...(supplementalByTask.get(task.id) ?? []),
            ],
            comments,
            reply,
            task.id,
            timelineOrder,
          ).flatMap((id) => {
            if (!id) return [];
            const resolved = resolveRedirectedAnchorId(id, anchorRedirects);
            return resolved && comments.has(resolved) ? [resolved] : [];
          }),
        ),
      ];
      if (postReplyIds.length > 0) {
        const postReplyComments = postReplyIds
          .map((id) => comments.get(id)!)
          .filter((entry) => !isDeletedComment(entry));
        postReplyComments.sort(
          (a, b) =>
            b.created_at.localeCompare(a.created_at) ||
            (timelineOrder.get(b.id) ?? -1) - (timelineOrder.get(a.id) ?? -1),
        );
        postReplyAnchorId = postReplyComments[0]?.id;
      }
    }
    if (postReplyAnchorId) {
      postReplySteeredTasks.add(task.id);
      placements.push({
        task,
        commentId: postReplyAnchorId,
        anchorCommentId: postReplyAnchorId,
        hasReply: false,
        steers: steersByTask.get(task.id),
      });
    } else {
      placements.push({ task, commentId: reply?.id ?? anchorId,
        anchorCommentId: anchorId ?? reply?.parent_id ?? undefined, hasReply: !!reply, steers: steersByTask.get(task.id) });
    }
  }
  // Use the same projected tree for run grouping, replies, resolution, and navigation.
  const cyclic = new Set<string>();
  for (const id of parents.keys()) {
    const seen = new Set([id]);
    let parent = parents.get(id);
    while (parent) {
      if (seen.has(parent)) { cyclic.add(id); break; }
      seen.add(parent);
      parent = parents.has(parent) ? parents.get(parent) : comments.get(parent)?.parent_id ?? undefined;
    }
  }
  for (const id of cyclic) parents.delete(id);
  const projected = timeline.map((entry) => {
    const parent = parents.get(entry.id);
    return parents.has(entry.id) && (entry.parent_id ?? undefined) !== parent
      ? { ...entry, parent_id: parent } : entry;
  });
  const projectedComments = new Map(projected.filter((entry) => entry.type === "comment").map((entry) => [entry.id, entry]));
  function projectedRoot(id: string) {
    let root = projectedComments.get(id);
    if (!root) return;
    const ancestors = new Set([root.id]);
    while (root.parent_id && projectedComments.has(root.parent_id) && !ancestors.has(root.parent_id)) {
      root = projectedComments.get(root.parent_id)!;
      ancestors.add(root.id);
    }
    return root;
  }
  // Earlier outputs link to the transcript without creating another run slot.
  const earlierLogs = new Map<string, Map<string, CommentRunLog>>();
  for (const entry of comments.values()) {
    if (entry.actor_type !== "agent" || !entry.source_task_id || isDeletedComment(entry)) continue;
    const task = byTask.get(entry.source_task_id);
    if (!task || (replies.get(task.id) === entry && !postReplySteeredTasks.has(task.id)) || isRunFailureNotice(entry, task)) continue;
    const root = projectedRoot(entry.id);
    if (!root) continue;
    const logs = earlierLogs.get(root.id) ?? new Map<string, CommentRunLog>();
    logs.set(entry.id, { task, steers: steersByTask.get(task.id) });
    earlierLogs.set(root.id, logs);
  }
  // Keep an unchanged thread's map so its memoized comment card does not rerender.
  for (const [root, logs] of earlierLogs) {
    const prior = previousEarlierLogs.get(root);
    if (prior?.size === logs.size && [...logs].every(([id, log]) => {
      const before = prior.get(id);
      return before?.task === log.task && sameSteers(before.steers, log.steers);
    })) {
      earlierLogs.set(root, prior);
    }
  }
  const grouped = new Map<string, CommentRun[]>();
  for (const run of placements) {
    const root = projectedRoot(run.anchorCommentId ?? run.commentId ?? "");
    if (!root) continue;
    const rows = grouped.get(root.id) ?? [];
    rows.push(run);
    grouped.set(root.id, rows);
  }
  // Preserve memoized comment cards when a different thread receives an event.
  for (const [root, rows] of grouped) {
    const prior = previous.get(root);
    if (prior?.length === rows.length && rows.every((row, i) =>
      row.task === prior[i]!.task && row.commentId === prior[i]!.commentId && row.anchorCommentId === prior[i]!.anchorCommentId && row.hasReply === prior[i]!.hasReply
      && sameSteers(row.steers, prior[i]!.steers))) {
      grouped.set(root, prior);
    }
  }
  // Missing comment data must not turn a thread-owned run into a root block.
  return {
    timeline: projected,
    runs: grouped,
    earlierLogs,
    standaloneRuns: placements.filter((run) => !run.anchorCommentId),
  };
}

function sameSteers(a: readonly DeliveredSteer[] = [], b: readonly DeliveredSteer[] = []): boolean {
  return a.length === b.length && a.every((steer, i) => {
    const other = b[i]!;
    return steer.id === other.id && steer.content === other.content && steer.deliveredAt === other.deliveredAt
      && steer.actorType === other.actorType && steer.actorId === other.actorId;
  });
}

/**
 * Where a run block sits among comments — in the top-level timeline, or among
 * one thread's replies.
 *
 * Once a run publishes a reply, the reply's own time owns the slot (MUL-7211).
 * This keeps the card's timestamp in chronological order even after a long
 * queue wait or execution, and in a thread it lets two agents asked in a row
 * read in the order they replied (MUL-7628). A run that failed or completed
 * without a reply sorts when it ended.
 *
 * Until then, an active run keeps its enqueue-time slot (MUL-7632). Parking it
 * at the live end would insert every later comment above an already visible
 * assignment block, including a mention that starts another agent's run. A run
 * cancelled before posting a reply keeps the slot it had while active, so
 * cancelling never moves the block.
 */
function publishedReply(run: CommentRun, entryById: ReadonlyMap<string, TimelineEntry>): TimelineEntry | undefined {
  return run.hasReply && run.commentId ? entryById.get(run.commentId) : undefined;
}

function runSortTime(run: CommentRun, entryById: ReadonlyMap<string, TimelineEntry>): number {
  const reply = publishedReply(run, entryById);
  if (reply) return Date.parse(reply.created_at);
  if (isActiveCommentRun(run.task) || run.task.status === "cancelled") {
    return Date.parse(run.task.created_at);
  }
  return Date.parse(run.task.completed_at ?? run.task.created_at);
}

/**
 * Merge runs into a list of comments in reading order: standalone runs into
 * the top-level timeline, or a thread's runs into its replies.
 *
 * A run that published a reply REPLACES that comment's own slot — the block
 * renders the comment, so leaving both would double it.
 */
export function orderTimelineWithRuns(
  entries: readonly TimelineEntry[],
  runs: readonly CommentRun[],
  entryById: ReadonlyMap<string, TimelineEntry>,
): (TimelineEntry | CommentRun)[] {
  const slotted = new Set(runs.filter((run) => run.hasReply).map((run) => run.commentId));
  const sortTime = (item: TimelineEntry | CommentRun): number =>
    "task" in item ? runSortTime(item, entryById) : Date.parse(item.created_at);
  // Ties are ordinary, not exotic: the API serializes timestamps to whole
  // seconds (util.TimestampToString), so a reply and the comment next to it
  // routinely share one. Break them on the row that OWNS the slot — the reply
  // for a run that published one, never the task behind it — so equal
  // timestamps keep the server's `created_at ASC, id ASC` order, the same
  // invariant sortTimelineEntriesAsc holds for the flat cache. Un-replied runs
  // follow comments at the same second so a run never sorts ahead of the
  // comment that triggered it.
  const isUnrepliedRun = (item: TimelineEntry | CommentRun): boolean =>
    "task" in item && !publishedReply(item, entryById);
  const slotRow = (item: TimelineEntry | CommentRun): { created_at: string; id: string } =>
    "task" in item ? publishedReply(item, entryById) ?? item.task : item;
  return [...entries.filter((entry) => !slotted.has(entry.id)), ...runs].sort((a, b) => {
    const left = sortTime(a), right = sortTime(b);
    if (left !== right) return left < right ? -1 : 1;
    const leftRank = isUnrepliedRun(a) ? 1 : 0;
    const rightRank = isUnrepliedRun(b) ? 1 : 0;
    if (leftRank !== rightRank) return leftRank - rightRank;
    const leftRow = slotRow(a), rightRow = slotRow(b);
    return leftRow.created_at.localeCompare(rightRow.created_at) || leftRow.id.localeCompare(rightRow.id);
  });
}

/**
 * The rows an open thread shows. Folded behind the reply that resolved it
 * (`foldedTo`), only that reply stays, with any run still working on the root
 * or on it; otherwise every reply and run, in reading order.
 */
export function orderVisibleThreadRows(
  root: TimelineEntry,
  replies: readonly TimelineEntry[],
  runs: readonly CommentRun[],
  foldedTo: string | null,
): (TimelineEntry | ThreadRunSlot)[] {
  if (!foldedTo) return orderThreadWithRuns(root, replies, runs);
  const resolution = replies.find((reply) => reply.id === foldedTo);
  return orderThreadWithRuns(root, resolution ? [resolution] : [], runs.filter((run) => !run.hasReply
    && (run.anchorCommentId === root.id || run.anchorCommentId === foldedTo)));
}

/** A run's slot in a thread. */
export interface ThreadRunSlot {
  run: CommentRun;
  /** The run's latest comment, which the slot renders once it exists. */
  reply?: TimelineEntry;
  /** The input the run answers, when other rows separate the two. */
  replyTo?: TimelineEntry;
}

/**
 * A thread's replies and runs in reading order. Every posted comment sits at
 * its own time, a run's included (MUL-7211): two agents asked in a row read
 * in the order they answered, and a run's progress reads before a comment
 * written after it (MUL-7628). A run's slot is its latest comment. A run
 * still working with nothing posted stays right after the input it answers
 * — the latest one it covers — the way an active standalone run keeps its
 * enqueue slot (MUL-7632), and cancelling it leaves it there. A run whose
 * reply is the root heads the thread instead.
 */
export function orderThreadWithRuns(
  root: TimelineEntry,
  replies: readonly TimelineEntry[],
  runs: readonly CommentRun[],
): (TimelineEntry | ThreadRunSlot)[] {
  const entryById = new Map([root, ...replies].map((entry) => [entry.id, entry]));
  const threadRuns = runs.filter((run) => run.anchorCommentId && !(run.hasReply && run.commentId === root.id));
  const inputAnchored = new Set(threadRuns.filter((run) => !run.hasReply
    && (isActiveCommentRun(run.task) || run.task.status === "cancelled")));
  const rows = orderTimelineWithRuns(replies, threadRuns.filter((run) => !inputAnchored.has(run)), entryById);
  // `runs` arrive in enqueue order: each input-anchored run goes after the row
  // that shows its input (none for the root), and after anything that happened
  // before it was enqueued, earlier runs included. A retry answers the same
  // input as the attempt it retries but starts after that attempt ended, so it
  // reads below it (MUL-7692).
  for (const run of inputAnchored) {
    const enqueuedAt = Date.parse(run.task.created_at);
    let index = rows.findIndex((item) => ("task" in item ? publishedReply(item, entryById)?.id : item.id) === run.anchorCommentId) + 1;
    while (index < rows.length) {
      const row = rows[index]!;
      const rowTime = "task" in row ? runSortTime(row, entryById) : Date.parse(row.created_at);
      if (rowTime > enqueuedAt) break;
      index += 1;
    }
    rows.splice(index, 0, run);
  }
  // The comment directly above a run, past the run's own earlier comments. A
  // tombstone renders nothing; a run without a visible reply renders its
  // activity block, which no input can be.
  const commentAbove = (index: number, run: CommentRun): string | undefined => {
    for (const item of rows.slice(0, index).reverse()) {
      if ("task" in item) {
        const reply = publishedReply(item, entryById);
        return reply && !isDeletedComment(reply) ? reply.id : undefined;
      }
      if (!isDeletedComment(item) && item.source_task_id !== run.task.id) return item.id;
    }
    return root.id;
  };
  return rows.map((item, index) => {
    if (!("task" in item)) return item;
    const reply = publishedReply(item, entryById);
    const anchor = item.anchorCommentId ? entryById.get(item.anchorCommentId) : undefined;
    const isDelegatedRecovery = item.task.attribution?.evidence?.kind === "delegated_failure";
    const replyTo = anchor && anchor.id !== reply?.id && !isDeletedComment(anchor)
      && !(isDelegatedRecovery && anchor.id === root.id)
      && anchor.id !== commentAbove(index, item) ? anchor : undefined;
    return { run: item, reply, replyTo };
  });
}

function classifySupplementRelativeToReply(
  comment: TimelineEntry,
  reply: TimelineEntry,
  taskId: string,
  timelineOrder?: ReadonlyMap<string, number>,
): "before" | "after" | "ignore" {
  // The API serializes comment times to whole seconds; compare at that grain.
  const replySecond = Math.floor(Date.parse(reply.created_at) / 1000);
  const commentSecond = Math.floor(Date.parse(comment.created_at) / 1000);
  const commentOrder = timelineOrder?.get(comment.id);
  const replyOrder = timelineOrder?.get(reply.id);
  const postedAfterReply =
    commentSecond > replySecond ||
    (commentSecond === replySecond &&
      commentOrder !== undefined &&
      replyOrder !== undefined &&
      commentOrder > replyOrder);

  const receipt = commentSupplementReceipts(comment).find((candidate) => candidate.task_id === taskId);
  if (receipt) {
    if (receipt.status === "failed") return "ignore";
    if (receipt.status === "pending") {
      return postedAfterReply ? "after" : "ignore";
    }
  }
  const arrived = receipt?.delivered_at ?? comment.created_at;
  const arrivedSecond = Math.floor(Date.parse(arrived) / 1000);
  if (arrivedSecond > replySecond) return "after";
  if (arrivedSecond === replySecond && postedAfterReply) return "after";
  return "before";
}

/**
 * Guidance a member added to a run counts as an input that run answers only
 * when it reached the run before the run's latest comment. A reply posted
 * earlier cannot be answering it; without this, the thread quoted the late
 * guidance on that reply ("Replying to …" pointing at a later message).
 *
 * Arrival is the receipt's delivery time for this run: a comment written
 * before the reply can still reach the run after it. Guidance still in flight,
 * or whose delivery failed, never reached the run. A delivered receipt without
 * a delivery time (older servers), or no receipt at all, falls back to the
 * comment's own time. Guidance not loaded yet, or a run without a comment,
 * keeps every id so the wait-for-missing-comments logic still applies.
 */
export function supplementsBeforeReply<T extends string | null | undefined>(
  supplementIds: readonly T[],
  comments: ReadonlyMap<string, TimelineEntry>,
  reply: TimelineEntry | undefined,
  taskId: string,
  timelineOrder?: ReadonlyMap<string, number>,
): T[] {
  if (!reply) return [...supplementIds];
  return supplementIds.filter((id) => {
    const comment = id ? comments.get(id) : undefined;
    if (!comment) return true;
    return classifySupplementRelativeToReply(comment, reply, taskId, timelineOrder) === "before";
  });
}

/**
 * Guidance that reached an already-replied run after its latest published reply
 * (including same-second steers explicitly posted after the reply in timeline
 * order, and in-flight pending steers posted after the reply). Shares
 * `classifySupplementRelativeToReply` with `supplementsBeforeReply` so the two
 * are mutually exclusive for loaded comments.
 */
export function supplementsAfterReply<T extends string | null | undefined>(
  supplementIds: readonly T[],
  comments: ReadonlyMap<string, TimelineEntry>,
  reply: TimelineEntry | undefined,
  taskId: string,
  timelineOrder?: ReadonlyMap<string, number>,
): T[] {
  if (!reply) return [];
  return supplementIds.filter((id) => {
    const comment = id ? comments.get(id) : undefined;
    if (!comment || isDeletedComment(comment)) return false;
    return classifySupplementRelativeToReply(comment, reply, taskId, timelineOrder) === "after";
  });
}
