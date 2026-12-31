// @vitest-environment node
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { TimelineEntry } from "../types";
import { forgetRecentIssue, readRecentIssue, rememberRecentIssue } from "./recent-issues";
import { IdbIndexStore } from "./store";
import { commentRecord, issueRecord } from "./testing";

const issue = { ...issueRecord(1, "Example", "Description"), revision: 7, description_revision: 3 };
const scope = { service: "https://demo.invalid", workspaceId: "ws", userId: "member", issueId: issue.id };
const comment: TimelineEntry = {
  type: "comment", id: crypto.randomUUID(), actor_id: crypto.randomUUID(), actor_type: "member",
  content: "Read this yesterday", created_at: issue.created_at,
};
const activity: TimelineEntry = {
  ...comment, id: crypto.randomUUID(), type: "activity", action: "status_changed",
  details: { from: "todo", to: "done", original_title: "Private issue" },
};
let previous: unknown;
const comments = new Map<string, ReturnType<typeof commentRecord>>();
const db = new IdbIndexStore("fake");

beforeEach(() => {
  previous = undefined;
  comments.clear();
  comments.set(comment.id, commentRecord(comment.id, issue.id, comment.content!));
  vi.spyOn(IdbIndexStore, "withExisting").mockImplementation((_name, run) => run(db));
  vi.spyOn(db, "getIssues").mockResolvedValue(new Map([[issue.id, issue]]));
  vi.spyOn(db, "getComments").mockResolvedValue(comments);
  vi.spyOn(db, "updateHistory").mockImplementation(async (update) => {
    const { history, result } = update(previous);
    previous = history;
    return result;
  });
});

afterEach(() => {
  vi.restoreAllMocks();
  vi.useRealTimers();
});

function save(entries = [comment, activity], time = Date.now()) {
  return rememberRecentIssue(scope, issue, entries, time, new AbortController().signal);
}

it("joins existing text without copying bodies, private references, credentials or attachments", async () => {
  const signed = "https://demo.invalid/file?token=secret";
  const attachment = {
    id: "file", workspace_id: scope.workspaceId, issue_id: issue.id, comment_id: comment.id,
    chat_session_id: null, chat_message_id: null, uploader_type: "member", uploader_id: comment.actor_id,
    filename: "file.txt", url: signed, download_url: signed, markdown_url: signed, content_type: "text/plain",
    size_bytes: 4, created_at: issue.created_at,
  };
  await save([
    { ...comment, actor_avatar_url: signed, attachments: [attachment] },
    activity,
    { ...activity, action: "duplicate_marked", details: { title: "Private issue" } },
    { ...comment, optimistic_status: "pending" },
  ]);
  const raw = JSON.stringify(previous);
  for (const text of ["Example", "Description", "Read this", "Private issue", "token", "secret", "demo.invalid"]) {
    expect(raw).not.toContain(text);
  }
  const result = await readRecentIssue(scope);
  expect(result?.timeline).toEqual([comment, expect.objectContaining({ details: { from: "todo", to: "done" } })]);
  expect(result?.issue.title).toBe(issue.title);
  expect(result?.issue).not.toHaveProperty("blocked_by");
});

it("isolates the server, account, workspace and issue even with the same physical store", async () => {
  await save();
  for (const key of Object.keys(scope)) {
    expect(await readRecentIssue({ ...scope, [key]: "different" })).toBeNull();
  }
  await forgetRecentIssue(scope);
  expect(await readRecentIssue(scope)).toBeNull();
});

it("discards edited, missing or moved index rows, and ignores a late older save", async () => {
  await save();
  await save([comment], Date.now() - 500);
  for (const value of [commentRecord(comment.id, issue.id, "Different"), commentRecord(comment.id, "another", comment.content!)]) {
    comments.set(comment.id, value);
    expect((await readRecentIssue(scope))?.timeline.map((e) => e.id)).toEqual([activity.id]);
  }
  comments.clear();
  expect((await readRecentIssue(scope))?.timeline.map((e) => e.id)).toEqual([activity.id]);
  vi.mocked(db.getIssues).mockResolvedValue(new Map());
  expect(await readRecentIssue(scope)).toBeNull();
});

it("caps the recent window and expires it after one day", async () => {
  vi.useFakeTimers();
  const rows = Array.from({ length: 400 }, () => ({ ...activity, id: crypto.randomUUID() }));
  await save(rows);
  expect((await readRecentIssue(scope))?.timeline.map((r) => r.id)).toEqual(rows.slice(-256).map((r) => r.id));
  for (let i = 0; i < 12; i++) {
    const id = String(i);
    await rememberRecentIssue({ ...scope, issueId: id }, { ...issue, id }, [comment], Date.now(), new AbortController().signal);
  }
  expect(previous).toHaveLength(12);
  expect(await readRecentIssue(scope)).toBeNull();
  await save();
  vi.advanceTimersByTime(86_400_000);
  expect(await readRecentIssue(scope)).toBeNull();
  expect(previous).toEqual([]);
});

it("falls back on corrupt metadata, an aborted write or unavailable IndexedDB", async () => {
  previous = [{ rows: [{}] }];
  expect(await readRecentIssue(scope)).toBeNull();
  await rememberRecentIssue(scope, issue, [comment], Date.now(), AbortSignal.abort());
  expect(await readRecentIssue(scope)).toBeNull();
  vi.mocked(db.updateHistory).mockRejectedValue(new Error("Storage unavailable"));
  expect(await readRecentIssue(scope)).toBeNull();
  await expect(save()).resolves.toBeUndefined();
});

it("still offers read comments after a newer comment advances the indexed issue revision", async () => {
  await save();
  vi.mocked(db.getIssues).mockResolvedValue(new Map([[issue.id, { ...issue, revision: 8 }]]));
  expect((await readRecentIssue(scope))?.timeline[0]?.content).toBe(comment.content);
});
