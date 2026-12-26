import { collectDeliverableFiles, mergeDeliverableSources } from "@multica/core/attachments/deliverables";
import { isBuiltInIssueStatus } from "@multica/core/issue-statuses";
import { sortTimelineEntriesAsc } from "@multica/core/issues/timeline-sort";
import type { AgentTask, Issue, TimelineEntry } from "@multica/core/types";

type Actor = { type: string; id: string };
type Span = { start: number; end: number };
export type HistoryInput = {
  issue: Pick<Issue, "id" | "workspace_id" | "created_at" | "status" | "status_category" | "assignee_type" | "assignee_id">;
  timeline: readonly TimelineEntry[];
  inventory?: readonly TimelineEntry[];
  // Undefined means unavailable (including guests), not an empty run list.
  tasks?: readonly AgentTask[];
};

export type Visit = {
  id: string;
  status?: string;
  start: number | null;
  duration: number | null;
  owner?: Actor | null;
  workflow?: string;
  brief?: string;
  exit?: TimelineEntry;
  outcome: "returned" | "done" | "unknown";
  reviewFiles: Set<string>;
  events: Array<
    | { kind: "run"; task: AgentTask; retryOf?: string; duration: number | null }
    | { kind: "entry"; entry: TimelineEntry; files: string[]; replyTo?: TimelineEntry; source?: string }
  >;
};

function field(entry: TimelineEntry, key: string) {
  const value = entry.details?.[key];
  return typeof value === "string" && value ? value : undefined;
}

function assignee(entry: TimelineEntry, prefix: string) {
  const type = field(entry, prefix + "_type");
  const id = field(entry, prefix + "_id");
  return type && id ? { type, id } : undefined;
}

function time(iso?: string | null) {
  const ms = Date.parse(iso ?? "");
  return Number.isFinite(ms) ? ms : null;
}

// An attempt needs an observed start. Queue and dispatch times aren't execution.
function execution(task: AgentTask, now: number): Span | null {
  const start = time(task.started_at);
  const end = task.status === "running" ? now : time(task.completed_at);
  return start != null && end != null && end >= start ? { start, end } : null;
}

// Merge parallel execution before subtracting it from time awaiting review.
function union(spans: Span[]) {
  const merged: Span[] = [];
  for (const span of spans.sort((a, b) => a.start - b.start)) {
    const last = merged.at(-1);
    if (last && span.start <= last.end) last.end = Math.max(last.end, span.end);
    else merged.push(span);
  }
  return merged;
}

function reviewIdleTime(reviews: Span[], runs: Span[]) {
  let waiting = 0;
  let i = 0;
  for (const { start, end } of reviews) {
    waiting += end - start;
    while (runs[i] && runs[i]!.end <= start) i++;
    for (let j = i; j < runs.length && runs[j]!.start < end; j++) {
      const run = runs[j]!;
      waiting -= Math.min(run.end, end) - Math.max(run.start, start);
    }
  }
  return waiting;
}

function recordedComments({ issue, timeline, inventory }: HistoryInput) {
  // Overlapping thread reads may include an older revision after a tombstone.
  const latest = new Map<string, TimelineEntry>();
  for (const entry of timeline) {
    if (entry.type !== "comment" || entry.optimistic_status) continue;
    const prior = latest.get(entry.id);
    if (prior?.deleted_at || (!entry.deleted_at && (prior?.revision ?? 0) > (entry.revision ?? 0))) continue;
    latest.set(entry.id, entry);
  }
  const comments = mergeDeliverableSources(inventory ?? [], [...latest.values()])
    .map((e) => ({
      ...e, attachments: e.attachments?.filter((a) => a.workspace_id === issue.workspace_id &&
        (!a.issue_id || a.issue_id === issue.id) && (!a.comment_id || a.comment_id === e.id)),
    }));
  const byComment = new Map(comments.map((e) => [e.id, e]));
  const versions = new Map<string, string>();
  for (const file of collectDeliverableFiles(comments)) {
    file.versions.forEach((a, i) => versions.set(a.id, a.filename + (inventory ? " v" + (i + 1) : "")));
  }

  // The flat endpoint caps comments independently at 2,000 and provides no
  // cursor. Be conservative at the boundary, even for an exact fit.
  return { comments, versions, byComment, capped: latest.size >= 2000 };
}

function runHistory({ issue, tasks }: HistoryInput, now: number) {
  // Quick-create runs predate the issue and have no row to jump to on it.
  const runs = new Map(tasks?.filter((task) => task.issue_id === issue.id && task.kind !== "quick_create")
    .map((task) => [task.id, task]));
  const executionSpans: Span[] = [];
  let knownExecution = tasks !== undefined;
  let retries: number | null = tasks ? 0 : null;
  const events: Visit["events"] = [];
  for (const task of runs.values()) {
    const span = execution(task, now);
    if (span) executionSpans.push(span);
    else if (task.started_at || ["completed", "running", "failed"].includes(task.status)) knownExecution = false;
    const parent = task.attribution?.retry_of_task_id ?? task.parent_task_id;
    const retryOf = parent && runs.get(parent)?.status === "failed" ? parent : undefined;
    if (retries != null) {
      if (retryOf) retries++;
      else if (parent ? !runs.has(parent) : (task.attempt ?? 1) > 1) retries = null;
    }
    events.push({ kind: "run", task, retryOf, duration: span ? span.end - span.start : null });
  }
  const merged = union(executionSpans);
  const executionMs = knownExecution ? merged.reduce((ms, r) => ms + r.end - r.start, 0) : null;

  return { runs, events, merged, executionMs, retries };
}

function statusHistory({ issue, timeline, tasks }: HistoryInput, now: number) {
  const recorded = new Map(timeline.filter((e) => e.type === "activity").map((e) => [e.id, e]));
  const activities = sortTimelineEntriesAsc([...recorded.values()].filter((e) => time(e.created_at) != null));
  const transitions = activities.filter((e) => e.action === "status_changed" ||
    e.action === "duplicate_marked" || (e.action === "duplicate_unmarked" && field(e, "to")));
  const created = time(issue.created_at);
  // The flat timeline keeps the newest activities, independently of files and
  // comments. Without creation we cannot date or attribute the missing prefix.
  const hasStart = created != null && activities.some((e) => e.action === "created");
  const visits: Visit[] = [];
  const reviews: Span[] = [];
  let blocked = 0;
  let incomplete = !hasStart || recorded.size !== activities.length;
  let owner: Actor | null | undefined;
  let activityIndex = 0;
  let custom = false;
  const closed = issue.status === "done" || issue.status === "cancelled" ||
    issue.status_category === "done" || issue.status_category === "closed";

  // Only an observed boundary can end a visit. A missing prefix, discontinuity
  // or stale last transition must not extend a status across an evidence gap.
  for (let i = 0; i <= transitions.length; i++) {
    const enter = transitions[i - 1];
    const exit = transitions[i];
    const start = enter ? time(enter.created_at) : hasStart ? created : null;
    const status = enter ? field(enter, "to") : !hasStart ? undefined : exit ? field(exit, "from") : issue.status;
    const end = exit ? time(exit.created_at) : closed ? start : now;
    const expected = exit ? field(exit, "from") : issue.status;
    const valid = !!status && status === expected && start != null && end != null && end >= start;
    const duration = valid && (!closed || exit || enter) ? end - start : null;
    if (duration == null) incomplete = true;
    if (status && !isBuiltInIssueStatus(status)) custom = true;
    if (valid && status === "in_review") reviews.push({ start, end });
    if (valid && status === "blocked") blocked += end - start;

    if (enter && (field(enter, "handoff_workflow") || field(enter, "handoff_to_id"))) owner = assignee(enter, "handoff_to");
    const to = exit && field(exit, "to");
    const returned = valid && status === "in_review" && (to === "todo" || to === "in_progress");
    const visit: Visit = {
      id: enter?.id ?? "initial", status, start, duration, owner, exit,
      workflow: enter && field(enter, "handoff_workflow"),
      brief: tasks && enter ? field(enter, "handoff_note") : undefined,
      outcome: returned ? "returned" : status === "done" || (valid && status === "in_review" && to === "done")
        ? "done" : "unknown",
      reviewFiles: new Set(),
      events: [],
    };
    while (activityIndex < activities.length) {
      const entry = activities[activityIndex++]!;
      if (entry === exit) break;
      if (entry.action === "assignee_changed") {
        if (visit.owner === undefined && status) visit.owner = assignee(entry, "from");
        owner = assignee(entry, "to") ?? null;
      } else if (entry.action !== "blocker_added" && entry.action !== "blocker_removed") continue;
      visit.events.push({ kind: "entry", entry, files: [] });
    }
    visits.push(visit);
    if (!valid) owner = undefined;
  }
  const last = visits.at(-1)!;
  if (last.status !== issue.status) {
    visits.push({ id: "current", status: issue.status, start: null, duration: null, outcome: "unknown", reviewFiles: new Set(), events: [] });
  }
  const current = visits.at(-1)!;
  if (current.owner === undefined && !current.events.some((e) => e.kind === "entry" && e.entry.action === "assignee_changed")) {
    current.owner = issue.assignee_id && issue.assignee_type ? { type: issue.assignee_type, id: issue.assignee_id } : null;
  }

  const finish = closed ? current.start : now;
  const elapsedMs = created != null && finish != null && finish >= created && (!closed || current.duration != null)
    ? finish - created : null;
  return { visits, incomplete, custom, reviews, elapsedMs, blocked };
}

type HistoryEvent = Visit["events"][number];
function stamp(event: HistoryEvent) {
  return time(event.kind === "entry" ? event.entry.created_at : event.task.started_at ?? event.task.created_at);
}

function key(event: HistoryEvent) {
  return event.kind === "entry" ? event.entry.id : event.task.id;
}

function compare(a: HistoryEvent, b: HistoryEvent) {
  return (stamp(a) ?? 0) - (stamp(b) ?? 0) || key(a).localeCompare(key(b));
}

// A review can change hands without a status change. Replay assignments in
// order so a former reviewer cannot identify a file on behalf of the next one.
function recordReviewFiles(visit: Visit, versions: Map<string, string>) {
  let owner = visit.owner;
  for (const event of visit.events) {
    if (event.kind !== "entry") continue;
    const { entry, replyTo } = event;
    if (entry.type === "activity") {
      if (entry.action === "assignee_changed") owner = assignee(entry, "to") ?? null;
      continue;
    }
    const reviewer = owner?.type === entry.actor_type && owner.id === entry.actor_id;
    const decided = visit.exit?.actor_type === entry.actor_type && visit.exit.actor_id === entry.actor_id;
    if ((!reviewer && !decided) || replyTo?.attachments?.length !== 1 || replyTo.id === entry.id) continue;
    const at = time(entry.created_at);
    const posted = time(replyTo.created_at);
    const file = replyTo.attachments[0]!;
    const uploaded = time(file.created_at);
    const version = versions.get(file.id);
    if (at != null && posted != null && posted <= at && uploaded != null && uploaded <= at && version) {
      visit.reviewFiles.add(version);
    }
  }
}

export function workflowHistory(input: HistoryInput, now: number) {
  const { runs, events, merged, executionMs, retries } = runHistory(input, now);
  const { comments, versions, byComment, capped } = recordedComments(input);
  const { visits, incomplete, custom, reviews, elapsedMs, blocked } = statusHistory(input, now);
  let partial = incomplete || !input.inventory || capped;
  // A reply names its actual parent. Recency, filename and the current
  // workflow say nothing about which delivery a reviewer responded to.
  for (const entry of comments) {
    const source = entry.source_task_id && runs.has(entry.source_task_id) ? entry.source_task_id : undefined;
    const files = [...new Set(entry.attachments?.map((a) => versions.get(a.id) ?? a.filename))];
    events.push({ kind: "entry", entry, files, source, replyTo: byComment.get(entry.parent_id ?? "") });
  }
  let index = 0;
  for (const event of events.sort(compare)) {
    const at = stamp(event);
    if (at == null) {
      partial = true;
      continue;
    }
    while (index + 1 < visits.length) {
      const next = visits[index + 1]!;
      if (next.start == null || next.start > at || (next.start === at && next.id > key(event))) break;
      index++;
    }
    visits[index]!.events.push(event);
  }
  for (const visit of visits) {
    visit.events.sort(compare);
    if (visit.status === "in_review" && visit.duration != null && input.inventory) recordReviewFiles(visit, versions);
  }
  return {
    visits, versions, partial, elapsedMs, executionMs, retries,
    reviewMs: incomplete || custom || (executionMs == null && reviews.length > 0)
      ? null : reviewIdleTime(reviews, merged),
    blockedMs: incomplete || custom ? null : blocked,
    rework: incomplete || custom ? null : visits.filter((v) => v.outcome === "returned").length,
  };
}
