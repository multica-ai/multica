/**
 * Deterministic classification of intermediate agent-to-agent handoff comments
 * for default timeline folding (MUL-11552).
 *
 * Shared across Web, Desktop, and Mobile — pure TypeScript with zero React,
 * DOM, or platform APIs so every client applies the exact same rules.
 *
 * Core model ("Human-Boundary Anchors" + Real Routing Truth):
 *   - First comment of a thread (root) and first discussion of an issue always
 *     stay visible (keeps card context intact, never renders a "headless" card).
 *   - Any comment that crosses the human boundary (human-authored, explicit
 *     @member / @all mention, `squad_handoff` kind="human", structured Agent
 *     Question/answer), needs attention (active run, failed/cancelled run,
 *     system failure notice), or was marked important by a human (pinned,
 *     resolution, draft annotations, editing) is an always-visible anchor.
 *   - The final settled comment of a thread/round is never folded.
 *   - Server-authoritative `entry.handoff_foldable` (computed from actual task
 *     triggers, steering receipts, squad_handoff records, Go util.ParseMentions,
 *     and turn settlement) is preferred whenever present. When absent (legacy
 *     server or realtime WS comment before refetch), a strict client fallback
 *     requires concrete routing proof (squad_handoff, downstream task trigger,
 *     or explicit @agent/@squad mention carried forward) — never folding solely
 *     because a different agent spoke next.
 */

import { fromMarkdown } from "mdast-util-from-markdown";
import type { TimelineEntry } from "../types";
import { isDeletedComment } from "./comment-deletion";

export type MentionKind = "member" | "agent" | "squad" | "issue" | "all";

export interface ParsedMention {
  type: MentionKind;
  id: string;
}

const CANONICAL_MENTION_URL_RE = /^mention:\/\/(member|agent|squad|issue|all)\/([0-9a-fA-F-]+|all)$/;

type MdastNode = {
  type: string;
  url?: string;
  value?: string;
  children?: MdastNode[];
};

function collectVisibleLinkText(children: MdastNode[] | undefined, parts: string[]): void {
  if (!children || children.length === 0) return;
  for (const child of children) {
    if (child.type === "image") continue;
    if ((child.type === "text" || child.type === "inlineCode") && typeof child.value === "string") {
      parts.push(child.value);
      continue;
    }
    if (child.children) {
      collectVisibleLinkText(child.children, parts);
    }
  }
}

function hasVisibleLinkText(children: MdastNode[] | undefined): boolean {
  const parts: string[] = [];
  collectVisibleLinkText(children, parts);
  const label = parts.join("").trim();
  if (label.length === 0) return false;
  // Match Go's `util.parseMentionLink`: a bare "@" with no visible name after
  // it is not a valid mention label.
  const withoutLeadingAt = label.startsWith("@") ? label.slice(1).trim() : label;
  return withoutLeadingAt.length > 0;
}

/**
 * Extracts canonical Multica mentions from Markdown content using the CommonMark
 * AST, ignoring fenced code blocks, top-level inline code spans, and image nodes
 * while preserving inline-code formatted link labels (e.g. ``[@`Alice`](mention://...)``)
 * — matching Go's `util.ParseMentions`.
 */
export function extractCommentMentions(content: string | null | undefined): ParsedMention[] {
  if (!content || !content.includes("mention://")) return [];

  const tree = fromMarkdown(content) as unknown as MdastNode;
  const seen = new Set<string>();
  const result: ParsedMention[] = [];

  const walk = (node: MdastNode) => {
    if (node.type === "code" || node.type === "inlineCode" || node.type === "image") {
      return;
    }
    if (node.type === "link" && typeof node.url === "string") {
      const match = CANONICAL_MENTION_URL_RE.exec(node.url);
      if (match && hasVisibleLinkText(node.children)) {
        const type = match[1] as MentionKind;
        const id = match[2]!;
        const key = `${type}:${id}`;
        if (!seen.has(key)) {
          seen.add(key);
          result.push({ type, id });
        }
      }
      return;
    }
    if (node.children) {
      for (const child of node.children) walk(child);
    }
  };

  walk(tree);
  return result;
}

export function hasHumanMention(content: string | null | undefined): boolean {
  if (!content || (!content.includes("mention://member/") && !content.includes("mention://all/"))) {
    return false;
  }
  return extractCommentMentions(content).some((m) => m.type === "member" || m.type === "all");
}

export function extractAgentMentions(content: string | null | undefined): ParsedMention[] {
  if (!content || (!content.includes("mention://agent/") && !content.includes("mention://squad/"))) {
    return [];
  }
  return extractCommentMentions(content).filter((m) => m.type === "agent" || m.type === "squad");
}

export type SquadHandoffKind = "dispatch" | "member" | "leader" | "human";

export interface SquadHandoffMeta {
  commentId: string;
  kind: SquadHandoffKind;
  toType?: string;
  toId?: string;
  round?: number;
  reason?: string;
}

/**
 * Indexes `squad_handoff` activity rows by `details.comment_id`.
 * `kind === "human"` always takes precedence over agent handoffs so human-boundary
 * anchors can never be downgraded by a companion activity row.
 */
export function indexSquadHandoffs(
  timeline: readonly TimelineEntry[],
): Map<string, SquadHandoffMeta> {
  const map = new Map<string, SquadHandoffMeta>();
  for (const entry of timeline) {
    if (entry.type !== "activity" || entry.action !== "squad_handoff") continue;
    const details = (entry.details ?? {}) as Record<string, unknown>;
    const commentId = typeof details.comment_id === "string" ? details.comment_id : "";
    const rawKind = typeof details.kind === "string" ? details.kind : "";
    if (!commentId) continue;
    if (rawKind !== "dispatch" && rawKind !== "member" && rawKind !== "leader" && rawKind !== "human") {
      continue;
    }
    const toType = typeof details.to_type === "string" ? details.to_type : undefined;
    const toId = typeof details.to_id === "string" ? details.to_id : undefined;
    const roundRaw = details.round;
    const round =
      typeof roundRaw === "number"
        ? roundRaw
        : typeof roundRaw === "string" && /^\d+$/.test(roundRaw)
          ? Number.parseInt(roundRaw, 10)
          : undefined;
    const reason = typeof details.reason === "string" ? details.reason : undefined;

    const existing = map.get(commentId);
    if (!existing) {
      map.set(commentId, { commentId, kind: rawKind, toType, toId, round, reason });
    } else if (rawKind === "human") {
      map.set(commentId, {
        commentId,
        kind: "human",
        toType,
        toId,
        round: Math.max(existing.round ?? 0, round ?? 0) || undefined,
        reason,
      });
    } else if (existing.kind !== "human" && (round ?? 0) > (existing.round ?? 0)) {
      map.set(commentId, {
        ...existing,
        round,
      });
    }
  }
  return map;
}

export interface HandoffActor {
  type: string;
  id: string;
  name?: string;
  avatarUrl?: string | null;
}

export interface HandoffFoldSummary {
  count: number;
  actors: HandoffActor[];
  /** Primary handoff kind when count === 1 (or derived from first entry). */
  singleKind?: "dispatch" | "member" | "leader";
  /** Target actor for a single handoff (when known). */
  singleTarget?: { type: string; id: string };
  /** Highest recorded back-and-forth round in this group (>= 2 indicates review rounds). */
  maxRound: number;
  firstAt: string;
  lastAt: string;
}

export interface HandoffFoldGroup<TRow> {
  kind: "handoff-fold";
  /** Stable group id derived from the first comment id in the group. */
  id: string;
  commentIds: string[];
  rows: TRow[];
  entries: TimelineEntry[];
  summary: HandoffFoldSummary;
  /** Next rendered actor after the group (preserved for sub-run re-summarization). */
  nextActor?: { type: string; id: string };
}

export interface VisibleHandoffRow<TRow> {
  kind: "row";
  row: TRow;
}

export type ThreadHandoffDisplayItem<TRow> = HandoffFoldGroup<TRow> | VisibleHandoffRow<TRow>;

export type ResolvedHandoffDisplayUnit<TRow> =
  | VisibleHandoffRow<TRow>
  | {
      kind: "handoff-folded";
      id: string;
      commentIds: string[];
      rows: TRow[];
      entries: TimelineEntry[];
      summary: HandoffFoldSummary;
    }
  | {
      kind: "handoff-expanded";
      id: string;
      commentIds: string[];
      rows: TRow[];
      entries: TimelineEntry[];
      summary: HandoffFoldSummary;
    };

export interface HandoffTaskRef {
  id: string;
  agent_id: string;
  status: string;
  created_at: string;
  trigger_comment_id?: string | null;
  coalesced_comment_ids?: readonly string[] | null;
  delivered_comment_ids?: readonly string[] | null;
}

export interface ThreadRowDescriptor {
  /** The comment entry if this row has a rendered comment. */
  entry?: TimelineEntry;
  /** Associated task when this row is a run slot (active, failed, or replied). */
  task?: HandoffTaskRef;
}

export function isActiveTaskStatus(status: string | undefined): boolean {
  return (
    status === "queued" ||
    status === "dispatched" ||
    status === "waiting_local_directory" ||
    status === "running"
  );
}

export function isFailedOrCancelledStatus(status: string | undefined): boolean {
  return status === "failed" || status === "cancelled";
}

export function isProtectedRunStatus(status: string | undefined): boolean {
  return isActiveTaskStatus(status) || isFailedOrCancelledStatus(status);
}

function isCommentHardAnchor(
  entry: TimelineEntry,
  task: ThreadRowDescriptor["task"],
  handoffs: ReadonlyMap<string, SquadHandoffMeta>,
  exemptIds?: ReadonlySet<string>,
): boolean {
  if (isDeletedComment(entry)) return true;
  if (entry.actor_type !== "agent") return true;
  if (entry.comment_type === "system") return true;
  if (entry.optimistic_status === "pending" || entry.optimistic_status === "failed") return true;
  if (entry.pinned_at || entry.resolved_at) return true;
  if (entry.question || entry.question_answer) return true;
  if (entry.reply_actions && entry.reply_actions.length > 0) return true;
  if (exemptIds?.has(entry.id)) return true;
  if (task && isProtectedRunStatus(task.status)) return true;
  if (handoffs.get(entry.id)?.kind === "human") return true;
  if (hasHumanMention(entry.content)) return true;
  return false;
}

function summarizeHandoffEntries(
  entries: readonly TimelineEntry[],
  handoffsByComment: ReadonlyMap<string, SquadHandoffMeta>,
  nextActorAfterGroup?: { type: string; id: string },
): HandoffFoldSummary {
  const seen = new Set<string>();
  const actors: HandoffActor[] = [];
  let maxRound = 0;

  for (const entry of entries) {
    const key = `${entry.actor_type}:${entry.actor_id}`;
    if (!seen.has(key)) {
      seen.add(key);
      actors.push({
        type: entry.actor_type,
        id: entry.actor_id,
        name: entry.actor_name,
        avatarUrl: entry.actor_avatar_url,
      });
    }
    const meta = handoffsByComment.get(entry.id);
    if (meta?.round && meta.round > maxRound) {
      maxRound = meta.round;
    }
  }

  // Derive back-and-forth rounds when 2 agents alternate even without explicit
  // `squad_handoff` activity rows (e.g. historical or ad-hoc @agent loops).
  if (maxRound < 2 && actors.length === 2 && entries.length >= 3) {
    let transitions = 0;
    for (let i = 1; i < entries.length; i++) {
      if (entries[i]!.actor_id !== entries[i - 1]!.actor_id) transitions += 1;
    }
    if (transitions >= 2) {
      maxRound = Math.floor((transitions + 1) / 2) + 1;
    }
  }

  const first = entries[0]!;
  const last = entries[entries.length - 1]!;
  let singleKind: "dispatch" | "member" | "leader" | undefined;
  let singleTarget: { type: string; id: string } | undefined;

  if (entries.length === 1) {
    const meta = handoffsByComment.get(first.id);
    if (meta && meta.kind !== "human") {
      singleKind = meta.kind;
      if (meta.toType && meta.toId) {
        singleTarget = { type: meta.toType, id: meta.toId };
      }
    } else {
      const agentMentions = extractAgentMentions(first.content);
      if (agentMentions.length === 1) {
        singleKind = "member";
        singleTarget = { type: agentMentions[0]!.type, id: agentMentions[0]!.id };
      } else if (nextActorAfterGroup && nextActorAfterGroup.id !== first.actor_id) {
        singleKind = "member";
        singleTarget = nextActorAfterGroup;
      }
    }
  }

  return {
    count: entries.length,
    actors,
    singleKind,
    singleTarget,
    maxRound,
    firstAt: first.created_at,
    lastAt: last.created_at,
  };
}

interface CommentStamp {
  createdAt: string;
  ms: number;
  id: string;
}

function makeCommentStamp(createdAt: string, id: string): CommentStamp {
  const ms = Date.parse(createdAt);
  return { createdAt, ms, id };
}

function isStampStrictlyAfter(a: CommentStamp, b: CommentStamp): boolean {
  if (!Number.isNaN(a.ms) && !Number.isNaN(b.ms) && a.ms !== b.ms) {
    return a.ms > b.ms;
  }
  if (a.createdAt !== b.createdAt) return a.createdAt > b.createdAt;
  return a.id > b.id;
}

function isStampAtOrAfterTime(a: CommentStamp, ts: string | null | undefined): boolean {
  if (!ts) return true;
  const targetMs = Date.parse(ts);
  if (!Number.isNaN(a.ms) && !Number.isNaN(targetMs)) {
    return a.ms >= targetMs;
  }
  return a.createdAt >= ts;
}

interface SteerReceiptRef {
  taskId: string;
  status?: string;
  deliveredAt?: string | null;
}

function getEntrySteerReceipts(entry: TimelineEntry): SteerReceiptRef[] {
  if (entry.supplements && entry.supplements.length > 0) {
    return entry.supplements.map((rec) => ({
      taskId: rec.task_id,
      status: rec.status,
      deliveredAt: rec.delivered_at ?? null,
    }));
  }
  if (entry.supplement_task_id || entry.supplement_status) {
    return [
      {
        taskId: entry.supplement_task_id ?? "",
        status: entry.supplement_status,
        deliveredAt: entry.supplement_delivered_at ?? null,
      },
    ];
  }
  return [];
}

type ClientTaskLinkKind = "delivered" | "trigger" | "coalesced" | "excluded";

interface ClientTaskLink {
  task: HandoffTaskRef;
  kind: ClientTaskLinkKind;
}

function taskUsesPlannedCoverage(task: HandoffTaskRef): boolean {
  if (task.status === "queued") return true;
  return (
    (task.status === "dispatched" || task.status === "waiting_local_directory") &&
    !(task.delivered_comment_ids && task.delivered_comment_ids.length > 0)
  );
}

/**
 * Called only after `evaluateClientDownstreamPickup` found no delivery, trigger,
 * planned-coverage, or valid steer link for `entry` on `task`. Returns true when
 * `task` carries concrete provenance showing it did NOT run for `entry` (an
 * explicit delivery receipt, a different trigger/planned set, or a task created
 * strictly before `entry`).
 */
function knownTaskCannotCarryEntry(task: HandoffTaskRef, entry: TimelineEntry): boolean {
  if (task.delivered_comment_ids && task.delivered_comment_ids.length > 0) return true;
  if (task.trigger_comment_id) return true;
  if (task.coalesced_comment_ids && task.coalesced_comment_ids.length > 0) return true;
  if (task.created_at && entry.created_at && task.created_at < entry.created_at) return true;
  return false;
}

function buildDownstreamTaskIndex(
  tasks: readonly HandoffTaskRef[] | undefined,
  taskLatestReply: ReadonlyMap<string, CommentStamp>,
): {
  byId: Map<string, HandoffTaskRef>;
  linksByComment: Map<string, ClientTaskLink[]>;
  latestReply: ReadonlyMap<string, CommentStamp>;
} {
  const byId = new Map<string, HandoffTaskRef>();
  const linksByComment = new Map<string, ClientTaskLink[]>();
  if (!tasks || tasks.length === 0) {
    return { byId, linksByComment, latestReply: taskLatestReply };
  }
  const add = (
    commentId: string | null | undefined,
    task: HandoffTaskRef,
    kind: ClientTaskLinkKind,
  ) => {
    if (!commentId) return;
    let list = linksByComment.get(commentId);
    if (!list) {
      list = [];
      linksByComment.set(commentId, list);
    }
    if (!list.some((l) => l.task.id === task.id && l.kind === kind)) {
      list.push({ task, kind });
    }
  };
  for (const task of tasks) {
    byId.set(task.id, task);
    const delivered = task.delivered_comment_ids;
    if (delivered && delivered.length > 0) {
      const deliveredSet = new Set(delivered);
      for (const cid of delivered) add(cid, task, "delivered");
      if (task.trigger_comment_id && !deliveredSet.has(task.trigger_comment_id)) {
        add(task.trigger_comment_id, task, "excluded");
      }
      if (task.coalesced_comment_ids) {
        for (const cid of task.coalesced_comment_ids) {
          if (!deliveredSet.has(cid)) add(cid, task, "excluded");
        }
      }
    } else if (taskUsesPlannedCoverage(task)) {
      add(task.trigger_comment_id, task, "trigger");
      if (task.coalesced_comment_ids) {
        for (const cid of task.coalesced_comment_ids) add(cid, task, "coalesced");
      }
    } else {
      const triggerCid = task.trigger_comment_id ?? null;
      add(triggerCid, task, "trigger");
      if (task.coalesced_comment_ids) {
        for (const cid of task.coalesced_comment_ids) {
          if (cid !== triggerCid) add(cid, task, "excluded");
        }
      }
    }
  }
  return { byId, linksByComment, latestReply: taskLatestReply };
}

/**
 * Evaluates downstream task triggers, delivered/excluded planned inputs, and
 * steering receipts on `entry` in client-fallback mode (when server
 * `handoff_foldable` is absent). Returns:
 *   - `"picked-up"`: confirmed handoff carried forward by another agent
 *   - `"not-picked-up"`: downstream link existed (e.g. excluded planned input,
 *     failed steer, silent target after delivery, or silent leader) and was NOT
 *     carried forward — caller must NOT fall back to heuristic mention matching
 *   - `"none"`: no task/steer link recorded for this comment
 */
function evaluateClientDownstreamPickup(
  entry: TimelineEntry,
  taskIndex: ReturnType<typeof buildDownstreamTaskIndex>,
): "picked-up" | "not-picked-up" | "none" {
  const eStamp = makeCommentStamp(entry.created_at, entry.id);
  let hadLink = false;

  const downstream = (taskIndex.linksByComment.get(entry.id) ?? []).filter(
    (l) => l.task.agent_id !== entry.actor_id,
  );
  for (const link of downstream) {
    hadLink = true;
    if (link.kind === "excluded") continue;
    if (isActiveTaskStatus(link.task.status)) return "picked-up";
    const latest = taskIndex.latestReply.get(link.task.id);
    if (latest && isStampStrictlyAfter(latest, eStamp)) return "picked-up";
  }

  for (const rec of getEntrySteerReceipts(entry)) {
    const task = rec.taskId ? taskIndex.byId.get(rec.taskId) : undefined;
    if (task && task.agent_id === entry.actor_id) continue;
    hadLink = true;
    if (rec.status === "failed") continue;
    if (rec.status === "pending" || rec.status === "delivering") {
      if (task && isActiveTaskStatus(task.status)) return "picked-up";
      continue;
    }
    if (rec.status === "delivered") {
      if (task && isActiveTaskStatus(task.status)) return "picked-up";
      const latest = rec.taskId ? taskIndex.latestReply.get(rec.taskId) : undefined;
      if (
        latest &&
        isStampStrictlyAfter(latest, eStamp) &&
        isStampAtOrAfterTime(latest, rec.deliveredAt)
      ) {
        return "picked-up";
      }
    }
  }

  return hadLink ? "not-picked-up" : "none";
}

/**
 * Classifies a thread's reply rows (everything after the thread root, which
 * always stays visible) into visible rows and consecutive folded agent-handoff
 * groups.
 *
 * Rows MUST be passed in chronological reading order (same order `CommentCard`
 * and mobile `CommentCard` render them).
 */
export function partitionThreadHandoffRows<TRow>(
  rows: readonly TRow[],
  describe: (row: TRow) => ThreadRowDescriptor,
  options: {
    enabled: boolean;
    handoffsByComment?: ReadonlyMap<string, SquadHandoffMeta>;
    exemptIds?: ReadonlySet<string>;
    /** Issue tasks for real routing verification when server flag is absent. */
    tasks?: readonly HandoffTaskRef[];
  },
): ThreadHandoffDisplayItem<TRow>[] {
  if (!options.enabled || rows.length === 0) {
    return rows.map((row) => ({ kind: "row", row }));
  }

  const handoffs = options.handoffsByComment ?? EMPTY_HANDOFF_MAP;
  const descriptors = rows.map(describe);

  const taskLatestReply = new Map<string, CommentStamp>();
  const combinedTasks: HandoffTaskRef[] = options.tasks ? [...options.tasks] : [];
  const seenTaskIds = new Set(combinedTasks.map((t) => t.id));
  for (const d of descriptors) {
    if (d.entry && !isDeletedComment(d.entry) && d.entry.comment_type !== "system" && d.entry.source_task_id) {
      const stamp = makeCommentStamp(d.entry.created_at, d.entry.id);
      const prev = taskLatestReply.get(d.entry.source_task_id);
      if (!prev || isStampStrictlyAfter(stamp, prev)) {
        taskLatestReply.set(d.entry.source_task_id, stamp);
      }
    }
    if (d.task && !seenTaskIds.has(d.task.id)) {
      seenTaskIds.add(d.task.id);
      combinedTasks.push({
        id: d.task.id,
        agent_id: d.task.agent_id,
        status: d.task.status,
        created_at: d.task.created_at,
        trigger_comment_id: d.task.trigger_comment_id ?? null,
        coalesced_comment_ids: d.task.coalesced_comment_ids ?? null,
        delivered_comment_ids: d.task.delivered_comment_ids ?? null,
      });
    }
  }
  const taskIndex = buildDownstreamTaskIndex(combinedTasks, taskLatestReply);

  const foldable: boolean[] = new Array(rows.length).fill(false);

  for (let i = 0; i < rows.length; i++) {
    const desc = descriptors[i]!;
    const entry = desc.entry;
    if (!entry) continue;
    if (isCommentHardAnchor(entry, desc.task, handoffs, options.exemptIds)) continue;

    // Respect explicit server-authoritative classification when present.
    if (entry.handoff_foldable === false) continue;

    // Never fold the settled tail (must have subsequent live agent comment or
    // active agent run before any human comment). For heuristic fallback
    // (`squad_handoff` / `@agent`), ignore comments authored by a known task
    // and active task slots — if those tasks had received `entry`,
    // `evaluateClientDownstreamPickup` would already have returned "picked-up".
    let hasSubsequentAgentWork = false;
    const fallbackCarrierAgentIds = new Set<string>();
    for (let j = i + 1; j < rows.length; j++) {
      const next = descriptors[j]!;
      if (next.entry && isDeletedComment(next.entry)) continue;
      if (next.entry && next.entry.actor_type === "member") break;
      if (next.entry && next.entry.actor_type === "agent" && next.entry.comment_type !== "system") {
        hasSubsequentAgentWork = true;
        const nextTask = next.entry.source_task_id
          ? taskIndex.byId.get(next.entry.source_task_id)
          : undefined;
        if (!nextTask || !knownTaskCannotCarryEntry(nextTask, entry)) {
          fallbackCarrierAgentIds.add(next.entry.actor_id);
        }
      } else if (next.task && isActiveTaskStatus(next.task.status)) {
        hasSubsequentAgentWork = true;
        if (!knownTaskCannotCarryEntry(next.task, entry)) {
          fallbackCarrierAgentIds.add(next.task.agent_id);
        }
      }
    }
    if (!hasSubsequentAgentWork) continue;

    if (entry.handoff_foldable === true) {
      foldable[i] = true;
      continue;
    }

    // Strict client fallback (legacy server / realtime WS comment before refetch):
    // require concrete proof of agent-to-agent handoff, respecting failed steer
    // receipts and chronological reply ordering.
    const pickup = evaluateClientDownstreamPickup(entry, taskIndex);
    if (pickup === "picked-up") {
      foldable[i] = true;
      continue;
    }
    if (pickup === "not-picked-up") {
      continue;
    }

    const meta = handoffs.get(entry.id);
    const hasAgentHandoffMeta =
      meta != null && meta.kind !== "human" && (!meta.toType || meta.toType === "agent");
    if (hasAgentHandoffMeta) {
      const targetOk =
        meta.toId
          ? fallbackCarrierAgentIds.has(meta.toId)
          : Array.from(fallbackCarrierAgentIds).some((aid) => aid !== entry.actor_id);
      if (targetOk) {
        foldable[i] = true;
        continue;
      }
    }

    const agentMentions = extractAgentMentions(entry.content).filter(
      (m) => m.type === "squad" || m.id !== entry.actor_id,
    );
    if (agentMentions.length > 0) {
      const hasSquadMention = agentMentions.some((m) => m.type === "squad");
      const targetReplied = hasSquadMention
        ? Array.from(fallbackCarrierAgentIds).some((aid) => aid !== entry.actor_id)
        : agentMentions.some((m) => fallbackCarrierAgentIds.has(m.id));
      if (targetReplied) {
        foldable[i] = true;
      }
    }
  }

  // Group consecutive foldable rows into HandoffFoldGroup items.
  const items: ThreadHandoffDisplayItem<TRow>[] = [];
  let i = 0;
  while (i < rows.length) {
    if (!foldable[i]) {
      items.push({ kind: "row", row: rows[i]! });
      i += 1;
      continue;
    }
    const groupRows: TRow[] = [];
    const groupEntries: TimelineEntry[] = [];
    const commentIds: string[] = [];
    while (i < rows.length && foldable[i]) {
      const entry = descriptors[i]!.entry!;
      groupRows.push(rows[i]!);
      groupEntries.push(entry);
      commentIds.push(entry.id);
      i += 1;
    }

    let nextActor: { type: string; id: string } | undefined;
    for (let k = i; k < rows.length; k++) {
      const next = descriptors[k]!;
      if (next.entry && !isDeletedComment(next.entry)) {
        nextActor = { type: next.entry.actor_type, id: next.entry.actor_id };
        break;
      }
      if (next.task) {
        nextActor = { type: "agent", id: next.task.agent_id };
        break;
      }
    }

    items.push({
      kind: "handoff-fold",
      id: `handoff-fold:${groupEntries[0]!.id}`,
      commentIds,
      rows: groupRows,
      entries: groupEntries,
      summary: summarizeHandoffEntries(groupEntries, handoffs, nextActor),
      nextActor,
    });
  }

  return items;
}

export interface TopLevelTimelineDescriptor {
  /** Whether this timeline item is a comment/run thread (as opposed to activity). */
  isDiscussion: boolean;
  /** The root comment entry if this item is a comment or replied run. */
  entry?: TimelineEntry;
  /** Live replies in this thread (non-deleted). */
  liveReplyCount?: number;
  /**
   * True when this discussion carries any active, failed, or cancelled run card
   * (even before any text reply is posted). Never fold away live/failed run cards.
   */
  hasProtectedRuns?: boolean;
  /** Associated standalone task (if any). */
  task?: ThreadRowDescriptor["task"];
}

/**
 * Classifies consecutive top-level standalone agent-handoff threads (no replies,
 * no active/failed/cancelled run cards, not the first discussion on the issue,
 * not human/anchor/settled tail) into compact top-level handoff fold groups.
 */
export function partitionTopLevelHandoffs<TItem>(
  items: readonly TItem[],
  describe: (item: TItem) => TopLevelTimelineDescriptor,
  options: {
    enabled: boolean;
    handoffsByComment?: ReadonlyMap<string, SquadHandoffMeta>;
    exemptIds?: ReadonlySet<string>;
    tasks?: readonly HandoffTaskRef[];
  },
): ThreadHandoffDisplayItem<TItem>[] {
  if (!options.enabled || items.length === 0) {
    return items.map((row) => ({ kind: "row", row }));
  }

  const handoffs = options.handoffsByComment ?? EMPTY_HANDOFF_MAP;
  const descriptors = items.map(describe);

  const taskLatestReply = new Map<string, CommentStamp>();
  const combinedTasks: HandoffTaskRef[] = options.tasks ? [...options.tasks] : [];
  const seenTaskIds = new Set(combinedTasks.map((t) => t.id));
  for (const d of descriptors) {
    if (d.entry && !isDeletedComment(d.entry) && d.entry.comment_type !== "system" && d.entry.source_task_id) {
      const stamp = makeCommentStamp(d.entry.created_at, d.entry.id);
      const prev = taskLatestReply.get(d.entry.source_task_id);
      if (!prev || isStampStrictlyAfter(stamp, prev)) {
        taskLatestReply.set(d.entry.source_task_id, stamp);
      }
    }
    if (d.task && !seenTaskIds.has(d.task.id)) {
      seenTaskIds.add(d.task.id);
      combinedTasks.push({
        id: d.task.id,
        agent_id: d.task.agent_id,
        status: d.task.status,
        created_at: d.task.created_at,
        trigger_comment_id: d.task.trigger_comment_id ?? null,
        coalesced_comment_ids: d.task.coalesced_comment_ids ?? null,
        delivered_comment_ids: d.task.delivered_comment_ids ?? null,
      });
    }
  }
  const taskIndex = buildDownstreamTaskIndex(combinedTasks, taskLatestReply);

  // Always keep the first discussion item on the issue visible
  // ("keep first visible, fold only middle").
  const firstDiscussionIndex = descriptors.findIndex((d) => d.isDiscussion);

  const foldable: boolean[] = new Array(items.length).fill(false);

  for (let i = 0; i < items.length; i++) {
    if (i === firstDiscussionIndex) continue;
    const desc = descriptors[i]!;
    if (!desc.isDiscussion || !desc.entry) continue;
    // Threads carrying replies or active/failed/cancelled run cards stay visible.
    if ((desc.liveReplyCount ?? 0) > 0) continue;
    if (desc.hasProtectedRuns) continue;
    if (isCommentHardAnchor(desc.entry, desc.task, handoffs, options.exemptIds)) continue;

    const entry = desc.entry;
    if (entry.handoff_foldable === false) continue;

    let hasSubsequentAgentWork = false;
    const fallbackCarrierAgentIds = new Set<string>();
    for (let j = i + 1; j < items.length; j++) {
      const next = descriptors[j]!;
      if (!next.isDiscussion) continue;
      if (next.entry && isDeletedComment(next.entry)) continue;
      if (next.entry && next.entry.actor_type === "member") break;
      if (next.entry && next.entry.actor_type === "agent" && next.entry.comment_type !== "system") {
        hasSubsequentAgentWork = true;
        const nextTask = next.entry.source_task_id
          ? taskIndex.byId.get(next.entry.source_task_id)
          : undefined;
        if (!nextTask || !knownTaskCannotCarryEntry(nextTask, entry)) {
          fallbackCarrierAgentIds.add(next.entry.actor_id);
        }
      } else if (next.task && isActiveTaskStatus(next.task.status)) {
        hasSubsequentAgentWork = true;
        if (!knownTaskCannotCarryEntry(next.task, entry)) {
          fallbackCarrierAgentIds.add(next.task.agent_id);
        }
      }
    }
    if (!hasSubsequentAgentWork) continue;

    if (entry.handoff_foldable === true) {
      foldable[i] = true;
      continue;
    }

    const pickup = evaluateClientDownstreamPickup(entry, taskIndex);
    if (pickup === "picked-up") {
      foldable[i] = true;
      continue;
    }
    if (pickup === "not-picked-up") {
      continue;
    }

    const meta = handoffs.get(entry.id);
    const hasAgentHandoffMeta =
      meta != null && meta.kind !== "human" && (!meta.toType || meta.toType === "agent");
    if (hasAgentHandoffMeta) {
      const targetOk =
        meta.toId
          ? fallbackCarrierAgentIds.has(meta.toId)
          : Array.from(fallbackCarrierAgentIds).some((aid) => aid !== entry.actor_id);
      if (targetOk) {
        foldable[i] = true;
        continue;
      }
    }

    const agentMentions = extractAgentMentions(entry.content).filter(
      (m) => m.type === "squad" || m.id !== entry.actor_id,
    );
    if (agentMentions.length > 0) {
      const hasSquadMention = agentMentions.some((m) => m.type === "squad");
      const targetReplied = hasSquadMention
        ? Array.from(fallbackCarrierAgentIds).some((aid) => aid !== entry.actor_id)
        : agentMentions.some((m) => fallbackCarrierAgentIds.has(m.id));
      if (targetReplied) {
        foldable[i] = true;
      }
    }
  }

  const out: ThreadHandoffDisplayItem<TItem>[] = [];
  let i = 0;
  while (i < items.length) {
    if (!foldable[i]) {
      out.push({ kind: "row", row: items[i]! });
      i += 1;
      continue;
    }
    const groupRows: TItem[] = [];
    const groupEntries: TimelineEntry[] = [];
    const commentIds: string[] = [];
    while (i < items.length && foldable[i]) {
      const entry = descriptors[i]!.entry!;
      groupRows.push(items[i]!);
      groupEntries.push(entry);
      commentIds.push(entry.id);
      i += 1;
    }

    let nextActor: { type: string; id: string } | undefined;
    for (let k = i; k < items.length; k++) {
      const next = descriptors[k]!;
      if (!next.isDiscussion) continue;
      if (next.entry && !isDeletedComment(next.entry)) {
        nextActor = { type: next.entry.actor_type, id: next.entry.actor_id };
        break;
      }
      if (next.task) {
        nextActor = { type: "agent", id: next.task.agent_id };
        break;
      }
    }

    out.push({
      kind: "handoff-fold",
      id: `handoff-fold:${groupEntries[0]!.id}`,
      commentIds,
      rows: groupRows,
      entries: groupEntries,
      summary: summarizeHandoffEntries(groupEntries, handoffs, nextActor),
      nextActor,
    });
  }

  return out;
}

/**
 * Resolves `partitionThreadHandoffRows` / `partitionTopLevelHandoffs` output
 * against the per-comment session expansion set (`expandedIds`).
 *
 * Crucially, expansion intent is preserved **per comment**: when a pinned middle
 * comment is unpinned (merging two expanded neighbors into one run) or a new
 * handoff arrives after an expanded group, already-expanded comments stay
 * expanded while only unexpanded comments render behind a fold bar. Header
 * hidden counts and rendered hidden bars are therefore always 100% identical.
 */
export function resolveHandoffDisplayUnits<TRow>(
  units: readonly ThreadHandoffDisplayItem<TRow>[],
  expandedIds: ReadonlySet<string> | undefined,
  handoffsByComment?: ReadonlyMap<string, SquadHandoffMeta>,
): ResolvedHandoffDisplayUnit<TRow>[] {
  const handoffs = handoffsByComment ?? EMPTY_HANDOFF_MAP;
  const resolved: ResolvedHandoffDisplayUnit<TRow>[] = [];

  for (const unit of units) {
    if (unit.kind === "row") {
      resolved.push(unit);
      continue;
    }
    let idx = 0;
    while (idx < unit.commentIds.length) {
      const isExpanded = Boolean(expandedIds?.has(unit.commentIds[idx]!));
      const subRows: TRow[] = [];
      const subEntries: TimelineEntry[] = [];
      const subIds: string[] = [];
      while (
        idx < unit.commentIds.length &&
        Boolean(expandedIds?.has(unit.commentIds[idx]!)) === isExpanded
      ) {
        subIds.push(unit.commentIds[idx]!);
        subRows.push(unit.rows[idx]!);
        subEntries.push(unit.entries[idx]!);
        idx += 1;
      }
      const nextEntry = unit.entries[idx];
      const nextActor = nextEntry
        ? { type: nextEntry.actor_type, id: nextEntry.actor_id }
        : unit.nextActor;
      const summary =
        subIds.length === unit.commentIds.length
          ? unit.summary
          : summarizeHandoffEntries(subEntries, handoffs, nextActor);
      resolved.push({
        kind: isExpanded ? "handoff-expanded" : "handoff-folded",
        id: `${isExpanded ? "handoff-expanded" : "handoff-folded"}:${subIds[0]!}`,
        commentIds: subIds,
        rows: subRows,
        entries: subEntries,
        summary,
      });
    }
  }

  return resolved;
}

const EMPTY_HANDOFF_MAP: ReadonlyMap<string, SquadHandoffMeta> = new Map();
