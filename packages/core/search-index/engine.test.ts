// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import * as pinyinModule from "../search/pinyin";
import type { SearchIndexComment, SearchIndexIssue, SearchIndexProject } from "../types";
import {
  SearchIndexEngine,
  utf8Length,
  extractSnippet,
  splitSearchTerms,
  timestampMicros,
  toSearchIssueResult,
  toSearchProjectResult,
} from "./engine";

let seq = 0;

function issue(overrides: Partial<SearchIndexIssue> & { title: string }): SearchIndexIssue {
  seq += 1;
  const id = overrides.id ?? `00000000-0000-0000-0000-${String(seq).padStart(12, "0")}`;
  return {
    id,
    workspace_id: "ws",
    number: seq,
    identifier: `MUL-${overrides.number ?? seq}`,
    description: null,
    status: "todo",
    priority: "none",
    assignee_type: null,
    assignee_id: null,
    creator_type: "member",
    creator_id: "user",
    parent_issue_id: null,
    project_id: null,
    position: 0,
    stage: null,
    start_date: null,
    due_date: null,
    metadata: {},
    properties: {},
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    search_updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  } as SearchIndexIssue;
}

function comment(issueId: string, content: string, createdAt: string, id?: string): SearchIndexComment {
  seq += 1;
  return {
    id: id ?? `c0000000-0000-0000-0000-${String(seq).padStart(12, "0")}`,
    issue_id: issueId,
    content,
    created_at: createdAt,
  };
}

function project(overrides: Partial<SearchIndexProject> & { title: string }): SearchIndexProject {
  seq += 1;
  return {
    id: `p0000000-0000-0000-0000-${String(seq).padStart(12, "0")}`,
    workspace_id: "ws",
    description: null,
    icon: null,
    status: "planned",
    priority: "none",
    lead_type: null,
    lead_id: null,
    start_date: null,
    due_date: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    issue_count: 0,
    done_count: 0,
    resource_count: 0,
    search_updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  } as SearchIndexProject;
}

function engineWith(issues: SearchIndexIssue[], comments: SearchIndexComment[] = []) {
  const engine = new SearchIndexEngine();
  issues.forEach((i) => engine.upsertIssue(i));
  comments.forEach((c) => engine.upsertComment(c));
  return engine;
}

describe("SearchIndexEngine.searchIssues ranking", () => {
  it("orders the relevance tiers the way server search does", () => {
    const at = (minute: number) => `2026-01-01T00:${String(minute).padStart(2, "0")}:00Z`;
    const commentAll = issue({ title: "unrelated five", search_updated_at: at(9) });
    const commentPhrase = issue({ title: "unrelated four", search_updated_at: at(8) });
    const descAll = issue({ title: "unrelated three", description: "gamma then alpha", search_updated_at: at(7) });
    const descPhrase = issue({ title: "unrelated two", description: "has alpha gamma inside", search_updated_at: at(6) });
    const titleAll = issue({ title: "gamma before alpha", search_updated_at: at(5) });
    const titleContains = issue({ title: "the alpha gamma here", search_updated_at: at(4) });
    const titleStarts = issue({ title: "alpha gamma first", search_updated_at: at(3) });
    const titleExact = issue({ title: "Alpha Gamma", search_updated_at: at(2) });
    const engine = engineWith(
      [commentAll, commentPhrase, descAll, descPhrase, titleAll, titleContains, titleStarts, titleExact],
      [
        comment(commentPhrase.id, "comment says alpha gamma", at(1)),
        comment(commentAll.id, "gamma and later alpha", at(1)),
      ],
    );

    const hits = engine.searchIssues({ q: "alpha gamma", include_closed: true });
    expect(hits.map((h) => h.id)).toEqual([
      titleExact.id,
      titleStarts.id,
      titleContains.id,
      titleAll.id,
      descPhrase.id,
      descAll.id,
      commentPhrase.id,
      commentAll.id,
    ]);
    expect(hits.map((h) => h.matchSource)).toEqual([
      "title",
      "title",
      "title",
      "title",
      "description",
      "description",
      "comment",
      "comment",
    ]);
  });

  it("breaks ties by status category, then precise activity timestamp, then id", () => {
    const backlog = issue({ title: "tie token", status: "backlog", search_updated_at: "2026-01-01T00:00:00.000009Z" });
    const inProgress = issue({ title: "tie token", status: "in_progress", search_updated_at: "2026-01-01T00:00:00Z" });
    const older = issue({ title: "tie token", status: "todo", search_updated_at: "2026-01-01T00:00:00.000001Z" });
    const newer = issue({ title: "tie token", status: "todo", search_updated_at: "2026-01-01T00:00:00.000002Z" });
    const sameA = issue({ id: "a0000000-0000-0000-0000-000000000000", title: "tie token", status: "blocked" });
    const sameB = issue({ id: "b0000000-0000-0000-0000-000000000000", title: "tie token", status: "blocked" });
    const engine = engineWith([backlog, sameB, older, inProgress, newer, sameA]);

    expect(
      engine.searchIssues({ q: "tie token" }, Date.parse("2026-01-01T00:01:00Z")).map((h) => h.id),
    ).toEqual([
      // started category (+4), tied timestamp broken by id
      inProgress.id,
      sameA.id,
      sameB.id,
      // unstarted category (+2), newest sub-second timestamp first
      backlog.id,
      newer.id,
      older.id,
    ]);
  });

  it("ranks recently worked done/custom-started issues ahead of stale starts-with issues", () => {
    const nowMs = Date.parse("2026-12-11T08:00:00Z");
    const staleStartsWith = issue({
      title: "search old spike",
      status: "in_progress",
      last_activity_at: "2026-09-01T08:00:00Z",
    });
    const recentDone = issue({
      title: "优化 search 排序",
      status: "done",
      last_activity_at: "2026-12-11T07:55:00Z",
    });
    const recentCustomStarted = issue({
      title: "重构 search 权重",
      status: "awaiting_decision",
      status_category: "started",
      last_activity_at: "2026-12-11T07:55:00Z",
    });
    const recentBacklog = issue({
      title: "整理 search 需求",
      status: "backlog",
      last_activity_at: "2026-12-11T07:55:00Z",
    });
    const engine = engineWith([staleStartsWith, recentDone, recentBacklog, recentCustomStarted]);

    expect(
      engine.searchIssues({ q: "search", include_closed: true }, nowMs).map((h) => h.id),
    ).toEqual([
      recentCustomStarted.id,
      recentBacklog.id,
      recentDone.id,
      staleStartsWith.id,
    ]);
  });

  it("lets fresh description matches beat year-old title hits while respecting recent title hits", () => {
    const nowMs = Date.parse("2026-12-11T08:00:00Z");
    const yearOldTitle = issue({
      title: "old mention issue",
      status: "backlog",
      last_activity_at: "2025-11-01T08:00:00Z",
    });
    const todayDesc = issue({
      title: "unrelated title",
      description: "discussing mention ranking today",
      status: "in_progress",
      last_activity_at: "2026-12-11T07:50:00Z",
    });
    const twoWeekTitle = issue({
      title: "recent mention tweak",
      status: "todo",
      last_activity_at: "2026-11-27T08:00:00Z",
    });
    const engine = engineWith([yearOldTitle, todayDesc, twoWeekTitle]);

    expect(
      engine.searchIssues({ q: "mention", include_closed: true }, nowMs).map((h) => h.id),
    ).toEqual([twoWeekTitle.id, todayDesc.id, yearOldTitle.id]);
  });

  it("demotes custom closed-category statuses just like built-in cancelled", () => {
    const nowMs = Date.parse("2026-12-11T08:00:00Z");
    const customClosed = issue({
      title: "needle leading match",
      status: "wontfix",
      status_category: "closed",
      last_activity_at: "2026-12-11T07:55:00Z",
    });
    const live = issue({
      title: "trailing needle match",
      status: "done",
      last_activity_at: "2026-12-11T07:50:00Z",
    });
    const engine = engineWith([customClosed, live]);

    expect(
      engine.searchIssues({ q: "needle", include_closed: true }, nowMs).map((h) => h.id),
    ).toEqual([live.id, customClosed.id]);
  });

  it("prefers last_activity_at over updated_at for recency scoring", () => {
    const nowMs = Date.parse("2026-12-11T08:00:00Z");
    const reorderedOld = issue({
      title: "alpha task one",
      status: "todo",
      updated_at: "2026-12-11T07:59:00Z",
      search_updated_at: "2026-12-11T07:59:00Z",
      last_activity_at: "2026-08-01T08:00:00Z",
    });
    const activelyWorked = issue({
      title: "alpha task two",
      status: "todo",
      updated_at: "2026-12-10T08:00:00Z",
      search_updated_at: "2026-12-10T08:00:00Z",
      last_activity_at: "2026-12-10T08:00:00Z",
    });
    const engine = engineWith([reorderedOld, activelyWorked]);

    expect(engine.searchIssues({ q: "alpha" }, nowMs).map((h) => h.id)).toEqual([
      activelyWorked.id,
      reorderedOld.id,
    ]);
  });

  it.each(["MUL", "V2", "A1"])("puts a %s identifier or bare number first, even without a text match", (prefix) => {
    const target = issue({ title: "no text overlap", number: 4242, identifier: `${prefix}-4242` });
    const textHit = issue({ title: "mentions 4242 in the title" });
    const engine = engineWith([textHit, target]);

    const byIdentifier = engine.searchIssues({ q: `  ${prefix.toLowerCase()}-4242  ` });
    expect(byIdentifier.map((h) => h.id)).toEqual([target.id]);
    expect(byIdentifier[0]!.matchSource).toBe("comment");

    expect(engine.searchIssues({ q: "4242" }).map((h) => h.id)).toEqual([target.id, textHit.id]);
  });

  it("keeps a cancelled digit-prefix identifier ahead of text hits before limiting", () => {
    const target = issue({ title: "no text overlap", number: 12, identifier: "V2-12", status: "cancelled" });
    const textHit = issue({ title: "notes about V2-12" });
    const engine = engineWith([textHit, target]);

    expect(engine.searchIssues({ q: "V2-12", include_closed: true, limit: 1 }).map((h) => h.id)).toEqual([target.id]);
    expect(engine.searchIssues({ q: "V2-12", limit: 1 }).map((h) => h.id)).toEqual([textHit.id]);
  });

  it("demotes cancelled issues unless the query targets them directly", () => {
    const cancelled = issue({ title: "billing export", status: "cancelled" });
    const live = issue({ title: "old billing export job", status: "done" });
    const engine = engineWith([cancelled, live]);

    expect(engine.searchIssues({ q: "billing", include_closed: true }).map((h) => h.id)).toEqual([live.id, cancelled.id]);
    expect(engine.searchIssues({ q: "Billing Export", include_closed: true }).map((h) => h.id)).toEqual([
      cancelled.id,
      live.id,
    ]);
  });

  it("drops terminal statuses unless include_closed, keeping unknown custom keys", () => {
    const open = issue({ title: "closure probe open" });
    const done = issue({ title: "closure probe done", status: "done" });
    const customDone = issue({ title: "closure probe shipped", status: "shipped", status_category: "done" });
    const customClosed = issue({ title: "closure probe dropped", status: "dropped", status_category: "closed" });
    const unknownKey = issue({ title: "closure probe legacy", status: "legacy_key" });
    const engine = engineWith([open, done, customDone, customClosed, unknownKey]);

    expect(new Set(engine.searchIssues({ q: "closure probe" }).map((h) => h.id))).toEqual(
      new Set([open.id, unknownKey.id]),
    );
    expect(engine.searchIssues({ q: "closure probe", include_closed: true })).toHaveLength(5);
  });

  it("lets terms spread across title, description and different comments", () => {
    const spread = issue({ title: "north part", description: "south part" });
    const partial = issue({ title: "north only" });
    const engine = engineWith(
      [spread, partial],
      [comment(spread.id, "east part", "2026-01-01T00:00:00Z"), comment(partial.id, "east part", "2026-01-01T00:00:00Z")],
    );

    const hits = engine.searchIssues({ q: "north south east" });
    expect(hits.map((h) => h.id)).toEqual([spread.id]);
    // No single comment holds every term, so there is no comment snippet.
    expect(hits[0]!.snippetCommentId).toBeNull();
  });

  it("ranks all terms in one comment above terms split across comments", () => {
    const same = issue({ title: "same comment" });
    const split = issue({ title: "split comments" });
    const at = "2026-01-01T00:00:00Z";
    const sameComment = comment(same.id, "red and blue", at);
    const engine = engineWith(
      [split, same],
      [sameComment, comment(split.id, "red", at), comment(split.id, "blue", at)],
    );

    const hits = engine.searchIssues({ q: "blue red" });
    expect(hits.map((h) => h.id)).toEqual([same.id, split.id]);
    expect(hits[0]!.snippetCommentId).toBe(sameComment.id);
  });

  it("picks the latest matching comment for the snippet", () => {
    const target = issue({ title: "snippet source" });
    const older = comment(target.id, "needle older", "2026-01-01T00:00:00.000001Z");
    const newer = comment(target.id, "needle newer", "2026-01-01T00:00:00.000002Z");
    const unrelated = comment(target.id, "nothing here", "2026-01-02T00:00:00Z");
    const engine = engineWith([target], [newer, unrelated, older]);

    expect(engine.searchIssues({ q: "needle" })[0]!.snippetCommentId).toBe(newer.id);
  });

  it("treats LIKE wildcards in the query as literal text", () => {
    const percent = issue({ title: "load 100% done" });
    const underscore = issue({ title: "a_b" });
    const decoy = issue({ title: "load 1000 done axb" });
    const engine = engineWith([percent, underscore, decoy]);

    expect(engine.searchIssues({ q: "100%" }).map((h) => h.id)).toEqual([percent.id]);
    // The server compares exact titles against the escaped phrase, so a title
    // with "_" never reaches the exact tier; it still starts with the phrase.
    const underscoreHits = engine.searchIssues({ q: "a_b" });
    expect(underscoreHits.map((h) => h.id)).toEqual([underscore.id]);
  });

  it("matches case-insensitively and splits on full-width spaces", () => {
    const target = issue({ title: "搜索 性能 Optimization" });
    const engine = engineWith([target]);

    expect(splitSearchTerms("搜索　optimization")).toEqual(["搜索", "optimization"]);
    expect(engine.searchIssues({ q: "OPTIMIZATION" }).map((h) => h.id)).toEqual([target.id]);
    expect(engine.searchIssues({ q: "optimization　搜索" }).map((h) => h.id)).toEqual([target.id]);
  });

  it("applies limit and offset after ranking, capped at 50", () => {
    const issues = Array.from({ length: 60 }, (_, i) =>
      issue({ title: `paged ${i}`, search_updated_at: `2026-01-01T00:00:${String(i).padStart(2, "0")}Z` }),
    );
    const engine = engineWith(issues);

    expect(engine.searchIssues({ q: "paged" })).toHaveLength(20);
    expect(engine.searchIssues({ q: "paged", limit: 500 })).toHaveLength(50);
    const second = engine.searchIssues({ q: "paged", limit: 5, offset: 5 });
    expect(second.map((h) => h.id)).toEqual(issues.slice(50, 55).reverse().map((i) => i.id));
  });

  it("forgets deleted issues and comments", () => {
    const target = issue({ title: "keeper" });
    const doomed = comment(target.id, "vanishing phrase", "2026-01-01T00:00:00Z");
    const engine = engineWith([target], [doomed]);
    expect(engine.searchIssues({ q: "vanishing" })).toHaveLength(1);

    engine.deleteComment(doomed.id);
    expect(engine.searchIssues({ q: "vanishing" })).toHaveLength(0);
    engine.upsertComment(comment(target.id, "orphan text", "2026-01-01T00:00:00Z"));
    engine.deleteIssues([target.id]);
    expect(engine.searchIssues({ q: "keeper" })).toHaveLength(0);
    expect(engine.size.comments).toBe(0);
  });
});

describe("toSearchIssueResult", () => {
  it("returns the server row shape with comment and description snippets", () => {
    const record = issue({ title: "Snippet row", description: "The description mentions a Needle once." });
    const matched = comment(record.id, "A comment with the needle inside", "2026-01-01T00:00:00Z");
    const row = toSearchIssueResult(record, { id: record.id, matchSource: "comment", snippetCommentId: matched.id }, "needle", matched);

    expect(row).not.toHaveProperty("search_updated_at");
    expect(row.match_source).toBe("comment");
    expect(row.matched_comment_snippet).toBe("A comment with the needle inside");
    expect(row.matched_snippet).toBe(row.matched_comment_snippet);
    expect(row.matched_description_snippet).toBe("The description mentions a Needle once.");
  });

  it("omits snippets that do not apply", () => {
    const record = issue({ title: "needle in title", description: "nothing" });
    const row = toSearchIssueResult(record, { id: record.id, matchSource: "title", snippetCommentId: null }, "needle", null);
    expect(row.matched_snippet).toBeUndefined();
    expect(row.matched_comment_snippet).toBeUndefined();
    expect(row.matched_description_snippet).toBeUndefined();
  });
});

describe("extractSnippet", () => {
  it("centres on the match and marks cut ends", () => {
    const content = `${"a".repeat(100)}needle${"b".repeat(100)}`;
    expect(extractSnippet(content, "NEEDLE")).toBe(`...${"a".repeat(40)}needle${"b".repeat(80)}...`);
  });

  it("counts code points, not UTF-16 units", () => {
    const content = `${"字".repeat(50)}搜索${"😀".repeat(100)}`;
    expect(extractSnippet(content, "搜索")).toBe(`...${"字".repeat(40)}搜索${"😀".repeat(80)}...`);
  });

  it("falls back to the earliest word, then to the leading text", () => {
    expect(extractSnippet("first beta then alpha", "alpha beta")).toBe("first beta then alpha");
    const long = "x".repeat(130);
    expect(extractSnippet(long, "missing")).toBe(`${"x".repeat(120)}...`);
    expect(extractSnippet("short", "missing")).toBe("short");
  });
});

describe("SearchIndexEngine.searchProjects", () => {
  it("ranks title tiers above description and demotes cancelled projects", () => {
    const exact = project({ title: "Roadmap" });
    const starts = project({ title: "Roadmap 2027" });
    const contains = project({ title: "The roadmap refresh" });
    const described = project({ title: "Planning", description: "covers the roadmap" });
    const cancelled = project({ title: "Old roadmap", status: "cancelled" });
    const completed = project({ title: "Roadmap done", status: "completed" });
    const engine = new SearchIndexEngine();
    [cancelled, described, contains, starts, exact, completed].forEach((p) => engine.upsertProject(p));

    expect(engine.searchProjects({ q: "roadmap" }).map((h) => h.id)).toEqual([
      exact.id,
      starts.id,
      contains.id,
      described.id,
    ]);
    const all = engine.searchProjects({ q: "roadmap", include_closed: true });
    expect(all.map((h) => h.id).at(-1)).toBe(cancelled.id);
    expect(all.find((h) => h.id === described.id)?.matchSource).toBe("description");

    const row = toSearchProjectResult(described, { id: described.id, matchSource: "description" }, "roadmap");
    expect(row.matched_snippet).toBe("covers the roadmap");
    expect(row).not.toHaveProperty("search_updated_at");
  });

  it("leaves archived projects out unless asked, then ranks them last", () => {
    const live = project({ title: "Billing revamp" });
    const cancelled = project({ title: "Billing v1", status: "cancelled" });
    const archived = project({ title: "Billing pilot", archived_at: "2026-02-01T00:00:00Z" });
    const exactArchived = project({ title: "Billing", archived_at: "2026-02-01T00:00:00Z" });
    const engine = new SearchIndexEngine();
    [archived, exactArchived, cancelled, live].forEach((p) => engine.upsertProject(p));

    expect(engine.searchProjects({ q: "billing", include_closed: true }).map((h) => h.id)).toEqual([
      live.id,
      cancelled.id,
    ]);
    expect(
      engine.searchProjects({ q: "billing", include_closed: true, include_archived: true }).map((h) => h.id),
    ).toEqual([exactArchived.id, live.id, cancelled.id, archived.id]);
  });
});

describe("timestampMicros", () => {
  it("keeps sub-millisecond order", () => {
    expect(timestampMicros("2026-01-01T00:00:00.000002Z")).toBeGreaterThan(timestampMicros("2026-01-01T00:00:00.000001Z"));
    expect(timestampMicros("2026-01-01T00:00:00.1Z")).toBe(timestampMicros("2026-01-01T00:00:00.100000Z"));
    expect(timestampMicros("2026-01-01T08:00:00+08:00")).toBe(timestampMicros("2026-01-01T00:00:00Z"));
  });
});

describe("text budget accounting", () => {
  it("counts UTF-8 bytes the way the server's text_bytes does", () => {
    expect(utf8Length("abc")).toBe(3);
    expect(utf8Length("é")).toBe(2);
    expect(utf8Length("搜索")).toBe(6);
    expect(utf8Length("😀")).toBe(4);
  });

  it("follows upserts, updates, and deletes", () => {
    const engine = new SearchIndexEngine();
    const record = issue({ title: "abc", description: "搜索" });
    engine.upsertIssue(record);
    engine.upsertComment(comment(record.id, "hello", "2026-01-01T00:00:00Z", "c-1"));
    engine.upsertProject(project({ title: "p", description: "é" }));
    expect(engine.textBytes).toBe(3 + 6 + 5 + 1 + 2);

    engine.upsertIssue({ ...record, title: "abcd", description: null });
    expect(engine.textBytes).toBe(4 + 5 + 1 + 2);

    engine.deleteIssues([record.id]);
    expect(engine.textBytes).toBe(1 + 2);
    engine.clear();
    expect(engine.textBytes).toBe(0);
  });
});

describe("SearchIndexEngine lightweight title/identifier search (MUL-11685)", () => {
  it("skips comments and descriptions in searchIssuesLite and scope=title, eliminating comment noise", () => {
    const titleHit = issue({ number: 11685, identifier: "MUL-11685", title: "优化搜索性能" });
    const descOnly = issue({ number: 10001, identifier: "MUL-10001", title: "无关标题", description: "这里提到搜索和 Lambda" });
    const commentOnly = issue({ number: 10002, identifier: "MUL-10002", title: "另一个无关标题" });
    const engine = engineWith(
      [descOnly, commentOnly, titleHit],
      [comment(commentOnly.id, "评论里提到了搜索和 Lambda", "2026-01-01T00:00:00Z")],
    );

    const lite = engine.searchIssuesLite({ q: "搜索", include_closed: true });
    expect(lite.map((item) => item.id)).toEqual([titleHit.id]);
    expect(lite[0]).toMatchObject({
      id: titleHit.id,
      identifier: "MUL-11685",
      number: 11685,
      title: "优化搜索性能",
      status: "todo",
      match_source: "title",
    });

    // scope: "title" on searchIssues shares the same comment/description exclusion.
    expect(engine.searchIssues({ q: "搜索", scope: "title", include_closed: true }).map((h) => h.id)).toEqual([
      titleHit.id,
    ]);
    // Full-text Cmd+K search still finds all three.
    expect(engine.searchIssues({ q: "搜索", include_closed: true })).toHaveLength(3);
  });

  it("supports partial identifiers and cached pinyin in searchIssuesLite and searchProjectsLite", () => {
    const i1 = issue({ number: 11685, identifier: "MUL-11685", title: "优化 comment 中 @ 搜索性能" });
    const i2 = issue({ number: 1168, identifier: "MUL-1168", title: "历史任务" });
    const p1 = project({ title: "搜索与索引引擎", icon: "🔎", description: "不该命中 descOnly" });
    const p2 = project({ title: "其他项目", description: "描述里含搜索" });
    const engine = engineWith([i1, i2]);
    engine.upsertProject(p1);
    engine.upsertProject(p2);

    // Partial identifier prefix matches MUL-11685 while exact MUL-1168 ranks first.
    expect(engine.searchIssuesLite({ q: "MUL-1168", include_closed: true }).map((i) => i.identifier)).toEqual([
      "MUL-1168",
      "MUL-11685",
    ]);
    // Pinyin matches full Chinese title in worker RAM.
    expect(engine.searchIssuesLite({ q: "sousuo", include_closed: true }).map((i) => i.identifier)).toEqual([
      "MUL-11685",
    ]);
    // Project lite search matches title + pinyin and skips description-only matches.
    expect(engine.searchProjectsLite({ q: "搜索", include_closed: true, include_archived: true }).map((p) => p.id)).toEqual([
      p1.id,
    ]);
    expect(engine.searchProjectsLite({ q: "suoyin", include_closed: true, include_archived: true })).toEqual([
      expect.objectContaining({ id: p1.id, title: "搜索与索引引擎", icon: "🔎", match_source: "title" }),
    ]);
  });

  it("carries relational filter fields on SearchIssueLite directly from RAM", () => {
    const duplicateOf = {
      id: "orig-1",
      identifier: "MUL-1",
      title: "Original issue",
      status: "todo" as const,
    };
    const childDup = issue({
      number: 202,
      identifier: "MUL-202",
      title: "Search picker candidate",
      project_id: "proj-42",
      parent_issue_id: "parent-9",
      duplicate_of: duplicateOf,
    });
    const engine = engineWith([childDup]);
    const hits = engine.searchIssuesLite({ q: "picker", include_closed: true });
    expect(hits).toHaveLength(1);
    expect(hits[0]).toMatchObject({
      id: childDup.id,
      project_id: "proj-42",
      parent_issue_id: "parent-9",
      duplicate_of: duplicateOf,
    });
  });

  it("prepares pinyin incrementally on upsert, reuses on unchanged title, and does zero recomputes across >16,384 unique Chinese titles", () => {
    const engine = new SearchIndexEngine();
    const COUNT = 17_000;
    for (let i = 1; i <= COUNT; i++) {
      const title =
        i === COUNT
          ? `搜索性能极速索引任务 ${i}`
          : `工作区任务模块排期记录 ${i}`;
      engine.upsertIssue(
        issue({
          id: `large-${i}`,
          number: i,
          identifier: `MUL-${i}`,
          title,
        }),
      );
    }

    const spy = vi.spyOn(pinyinModule, "buildPinyinEntry");
    try {
      // Cold first query + consecutive typing queries across 17,000 unique titles:
      // zero pinyin conversions during search (no cache-cap thrashing).
      for (const q of ["s", "ss", "ssx", "ssxn", "ssxn"]) {
        const hits = engine.searchIssuesLite({ q, limit: 15, include_closed: true });
        expect(hits.some((h) => h.id === `large-${COUNT}`)).toBe(true);
      }
      expect(spy).toHaveBeenCalledTimes(0);

      // Re-upserting with unchanged title (e.g. status change) reuses stored pinyin.
      engine.upsertIssue(
        issue({
          id: `large-${COUNT}`,
          number: COUNT,
          identifier: `MUL-${COUNT}`,
          title: `搜索性能极速索引任务 ${COUNT}`,
          status: "in_progress",
        }),
      );
      expect(spy).toHaveBeenCalledTimes(0);

      // Updating the title recomputes once and updates matches; deleting recycles the entry.
      engine.upsertIssue(
        issue({
          id: `large-${COUNT}`,
          number: COUNT,
          identifier: `MUL-${COUNT}`,
          title: "全新中文索引目标",
        }),
      );
      expect(spy).toHaveBeenCalledTimes(1);
      expect(engine.searchIssuesLite({ q: "qxzw", include_closed: true }).map((h) => h.id)).toEqual([
        `large-${COUNT}`,
      ]);
      expect(engine.searchIssuesLite({ q: "ssxn", include_closed: true })).toEqual([]);

      engine.deleteIssues([`large-${COUNT}`]);
      expect(engine.searchIssuesLite({ q: "qxzw", include_closed: true })).toEqual([]);
    } finally {
      spy.mockRestore();
    }
  });

  it("stratifies active ahead of done/completed and cancelled BEFORE TopK limit in lite search, keeping direct hits exempt", () => {
    const recentDoneIssues = Array.from({ length: 20 }, (_, i) =>
      issue({
        id: `done-${i}`,
        number: 500 + i,
        identifier: `MUL-${500 + i}`,
        title: `AI completed task ${i}`,
        status: "done",
        status_category: "done",
        last_activity_at: "2026-12-20T12:00:00Z",
        updated_at: "2026-12-20T12:00:00Z",
      }),
    );
    const olderActiveIssue = issue({
      id: "active-old",
      number: 12,
      identifier: "MUL-12",
      title: "AI older active todo",
      status: "todo",
      status_category: "unstarted",
      last_activity_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    });
    const cancelledIssue = issue({
      id: "cancelled-new",
      number: 600,
      identifier: "MUL-600",
      title: "AI cancelled task",
      status: "cancelled",
      status_category: "closed",
      last_activity_at: "2026-12-21T00:00:00Z",
      updated_at: "2026-12-21T00:00:00Z",
    });

    const engine = engineWith([...recentDoneIssues, olderActiveIssue, cancelledIssue]);
    const issueHits = engine.searchIssuesLite(
      { q: "AI", limit: 20, include_closed: true },
      Date.parse("2026-12-21T00:00:00Z"),
    );
    expect(issueHits).toHaveLength(20);
    // Older active todo MUST rank first instead of being crowded out by 20 recent done issues.
    expect(issueHits[0]!.id).toBe("active-old");
    expect(issueHits.some((h) => h.id === "cancelled-new")).toBe(false);

    // Direct hit on a done/cancelled issue stays exempt at index 0.
    const directDone = engine.searchIssuesLite({ q: "MUL-500", limit: 5, include_closed: true });
    expect(directDone[0]!.id).toBe("done-0");
    const directCancelled = engine.searchIssuesLite({ q: "MUL-600", limit: 5, include_closed: true });
    expect(directCancelled[0]!.id).toBe("cancelled-new");

    // Same lifecycle stratification for searchProjectsLite: 8 recent completed projects
    // must never crowd out an older active project under limit=8.
    for (let i = 0; i < 8; i++) {
      engine.upsertProject(
        project({
          id: `proj-done-${i}`,
          title: `AI Completed Project ${i}`,
          status: "completed",
          updated_at: "2026-12-20T12:00:00Z",
        }),
      );
    }
    engine.upsertProject(
      project({
        id: "proj-active-old",
        title: "AI Active Roadmap",
        status: "in_progress",
        updated_at: "2026-01-01T00:00:00Z",
      }),
    );
    const projectHits = engine.searchProjectsLite({
      q: "AI",
      limit: 8,
      include_closed: true,
      include_archived: true,
    });
    expect(projectHits).toHaveLength(8);
    expect(projectHits[0]!.id).toBe("proj-active-old");

    // Direct title hit on a completed project stays exempt at index 0.
    const directProj = engine.searchProjectsLite({
      q: "AI Completed Project 0",
      limit: 8,
      include_closed: true,
      include_archived: true,
    });
    expect(directProj[0]!.id).toBe("proj-done-0");
  });
});

describe("diacritics", () => {
  const load = (titles: string[]) => {
    const engine = new SearchIndexEngine();
    const rows = titles.map((title) => issue({ title }));
    rows.forEach((row) => engine.upsertIssue(row));
    const titleOf = (id: string) => rows.find((row) => row.id === id)!.title;
    return {
      engine,
      rows,
      full: (q: string) => engine.searchIssues({ q }).map((hit) => titleOf(hit.id)),
      lite: (q: string) => engine.searchIssuesLite({ q }).map((hit) => hit.title),
    };
  };

  it.each([
    ["dang nhap", "Lỗi Đăng Nhập"],
    ["đăng nhập", "Loi dang nhap"],
    ["duong", "Đường dẫn"],
    ["lodz orsted", "Łódź Ørsted"],
    ["ŁÓDŹ ØRSTED", "lodz orsted"],
    ["đuong", "duong dan"],
  ])("finds %s in %s", (q, title) => {
    const { full, lite } = load([title]);
    expect(full(q)).toEqual([title]);
    expect(lite(q)).toEqual([title]);
  });

  it("finds text typed with combining marks", () => {
    const { full } = load(["đăng nhập".normalize("NFD")]);
    expect(full("dang nhap")).toHaveLength(1);
  });

  it("matches descriptions, comments and projects across diacritics", () => {
    const engine = new SearchIndexEngine();
    const inDescription = issue({ title: "a", description: "Không đăng nhập được" });
    const inComment = issue({ title: "b" });
    engine.upsertIssue(inDescription);
    engine.upsertIssue(inComment);
    engine.upsertComment(comment(inComment.id, "Đã đăng nhập", "2026-01-02T00:00:00Z"));
    engine.upsertProject(project({ title: "Cổng đăng nhập" }));

    expect(engine.searchIssues({ q: "dang nhap" }).map((h) => [h.id, h.matchSource])).toEqual(
      expect.arrayContaining([
        [inDescription.id, "description"],
        [inComment.id, "comment"],
      ]),
    );
    expect(engine.searchProjects({ q: "dang nhap" })).toHaveLength(1);
    expect(engine.searchProjectsLite({ q: "dang nhap" })).toHaveLength(1);
  });

  it("cuts the snippet around a match across diacritics", () => {
    const content = `${"x ".repeat(100).normalize("NFD")}Đăng nhập ${"y ".repeat(100)}`;
    expect(extractSnippet(content, "dang nhap")).toContain("Đăng nhập");
    expect(extractSnippet(`${"ở ".repeat(100).normalize("NFD")}dang nhap`, "đăng nhập")).toContain("dang nhap");
  });
});
