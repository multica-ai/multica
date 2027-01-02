import { z } from "zod";
import { IssueSchema } from "../api/schemas";
import type { Issue, TimelineEntry } from "../types";
import { IdbIndexStore, searchIndexDatabaseName } from "./store";

export interface HistoryScope {
  service: string;
  userId: string;
  workspaceId: string;
  issueId: string;
}

const maxAge = 24 * 60 * 60 * 1000;
const maxIssues = 12;
const maxEntries = 256;
const maxBytes = 128 * 1024;
const digest = z.string().regex(/^[0-9a-f]{64}$/);
const stamp = z.iso.datetime({ offset: true });
const actor = z.enum(["member", "agent", "squad", "system"]);
const fields = {
  id: z.uuid(), actor_type: actor, actor_id: z.uuid(), created_at: stamp,
};
const change = z.enum([
  "backlog", "todo", "in_progress", "in_review", "done", "blocked", "cancelled",
  "urgent", "high", "medium", "low", "none",
]);
const row = z.discriminatedUnion("type", [
  z.object({
    ...fields, type: z.literal("comment"), body: digest,
    parent_id: z.uuid().nullish(), revision: z.number().int().positive().optional(),
    updated_at: stamp.optional(), resolved_at: stamp.nullish(), pinned_at: stamp.nullish(),
    comment_type: z.enum(["comment", "reply"]).optional(),
  }),
  z.object({
    ...fields, type: z.literal("activity"),
    action: z.enum(["created", "description_updated", "status_changed", "priority_changed", "assignee_changed"]),
    details: z.object({ from: change, to: change }).optional(),
  }),
]);
const record = z.object({
  key: digest, savedAt: z.number(), issue: digest, rows: z.array(row).max(maxEntries),
});
type RecordData = z.infer<typeof record>;

// The index already holds the text. Keep only enough information to join
// known rows to it, never duplicate bodies, attachment URLs or arbitrary
// activity details (some references are redacted per reader).
async function fingerprint(value: unknown) {
  const bytes = new TextEncoder().encode(JSON.stringify(value));
  const hash = new Uint8Array(await crypto.subtle.digest("SHA-256", bytes));
  return Array.from(hash, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function scopeKey(scope: HistoryScope) {
  return fingerprint([scope.service, scope.userId, scope.workspaceId, scope.issueId]);
}

function issueFingerprint(issue: Issue) {
  // Adding a comment advances the issue revision even when none of its
  // displayed fields changed. Check the detail version against the live
  // response separately so that the earlier comments remain readable.
  return fingerprint([issue.id, issue.workspace_id, issue.project_id, issue.title, issue.description]);
}

function recent(previous: unknown) {
  const parsed = z.array(record).max(maxIssues).safeParse(previous);
  const now = Date.now();
  return parsed.success ? parsed.data.filter((entry) =>
    entry.savedAt <= now && now - entry.savedAt < maxAge) : [];
}

async function describeEntry(entry: TimelineEntry) {
  if (entry.optimistic_status || entry.deleted_at || entry.question || entry.reply_actions) return null;
  const candidate = entry.type === "comment"
    ? { ...entry, body: await fingerprint(entry.content) }
    : { ...entry, details: entry.action === "status_changed" || entry.action === "priority_changed"
      ? entry.details : undefined };
  const parsed = row.safeParse(candidate);
  return parsed.success ? parsed.data : null;
}

function inIndex<T>(scope: HistoryScope, fn: (store: IdbIndexStore) => Promise<T>) {
  const name = searchIndexDatabaseName(scope.userId, scope.workspaceId);
  return IdbIndexStore.withExisting(name, fn).catch(() => null);
}

export async function rememberRecentIssue(
  scope: HistoryScope, issue: Issue, timeline: TimelineEntry[], savedAt: number, signal: AbortSignal,
) {
  if (issue.id !== scope.issueId || issue.workspace_id !== scope.workspaceId) return;
  const key = await scopeKey(scope);
  const rows = (await Promise.all(timeline.slice(-maxEntries).map(describeEntry))).filter((r) => r !== null);
  const entry = { key, savedAt, issue: await issueFingerprint(issue), rows };
  const fits = rows.length > 0 && new TextEncoder().encode(JSON.stringify(entry)).length <= maxBytes;
  if (signal.aborted) return;
  await inIndex(scope, (store) => store.updateHistory((previous) => {
    const all = recent(previous);
    if (signal.aborted || all.some((e) => e.key === key && e.savedAt > savedAt)) {
      return { history: previous, result: null };
    }
    const rest = all.filter((e) => e.key !== key);
    return { history: fits ? [entry, ...rest].slice(0, maxIssues) : rest, result: null };
  }));
}

export async function forgetRecentIssue(scope: HistoryScope) {
  const key = await scopeKey(scope);
  await inIndex(scope, (store) => store.updateHistory((previous) => ({
    history: recent(previous).filter((e) => e.key !== key), result: null,
  })));
}

export async function readRecentIssue(scope: HistoryScope) {
  const key = await scopeKey(scope);
  return inIndex(scope, async (store) => {
    const saved = await store.updateHistory<RecordData | undefined>((previous) => {
      const all = recent(previous);
      return {
        history: Array.isArray(previous) && all.length === previous.length ? previous : all,
        result: all.find((e) => e.key === key),
      };
    });
    if (!saved) return null;
    const ids = saved.rows.filter((r) => r.type === "comment").map((r) => r.id);
    const [issues, comments] = await Promise.all([store.getIssues([scope.issueId]), store.getComments(ids)]);
    const issue = issues.get(scope.issueId);
    if (!issue || issue.id !== scope.issueId || issue.workspace_id !== scope.workspaceId ||
        !IssueSchema.safeParse(issue).success || await issueFingerprint(issue) !== saved.issue) return null;

    const rows = await Promise.all(saved.rows.map(async (entry): Promise<TimelineEntry | null> => {
      if (entry.type === "activity") return entry;
      const comment = comments.get(entry.id);
      if (comment?.issue_id !== issue.id || typeof comment.content !== "string" ||
          await fingerprint(comment.content) !== entry.body) return null;
      const { body: _body, ...metadata } = entry;
      return { ...metadata, content: comment.content };
    }));
    const timeline = rows.filter((r) => r !== null);
    if (!timeline.length) return null;
    // A project visible today says nothing about referenced projects.
    const preview: Issue = {
      id: issue.id, workspace_id: issue.workspace_id, project_id: issue.project_id,
      number: issue.number, identifier: issue.identifier, title: issue.title, description: issue.description,
      creator_type: issue.creator_type, creator_id: issue.creator_id,
      assignee_type: issue.assignee_type, assignee_id: issue.assignee_id,
      status: issue.status, priority: issue.priority, position: issue.position,
      stage: issue.stage, start_date: issue.start_date, due_date: issue.due_date,
      created_at: issue.created_at, updated_at: issue.updated_at,
      revision: issue.revision, description_revision: issue.description_revision,
      parent_issue_id: null, metadata: {}, properties: {},
    };
    return { issue: preview, timeline };
  });
}
