// Import only dependency-free modules: this file runs inside the search index
// worker, and the issues/search barrels pull in React and the API client.
import { BUILT_IN_STATUS_CATEGORY, normalizeIssueStatusCategory } from "../issues/config/status";
import {
  buildPinyinEntry,
  isPinyinQuery,
  matchesPinyinEntry,
  type PinyinEntry,
} from "../search/pinyin";
import type {
  Issue,
  IssueStatus,
  IssueStatusCategory,
  ProjectStatus,
  SearchIndexComment,
  SearchIndexIssue,
  SearchIndexProject,
  SearchIssueResult,
  SearchProjectResult,
} from "../types";

/**
 * In-memory search over one workspace's local index (MUL-7754).
 *
 * Matching and ranking mirror the server's `/api/issues/search` and
 * `/api/projects/search` (buildSearchQuery / buildProjectSearchQuery in
 * server/internal/handler) so a local result list is the one the server would
 * return. Only lowercased text lives here; full records are read back from the
 * store for the page being returned, which keeps memory close to one copy of
 * the text.
 */

export const DEFAULT_SEARCH_LIMIT = 20;
export const MAX_SEARCH_LIMIT = 50;

export type SearchScope = "full" | "title";

export interface IssueSearchParams {
  q: string;
  limit?: number;
  offset?: number;
  include_closed?: boolean;
  /** Projects only: archived projects are left out unless asked for. */
  include_archived?: boolean;
  /**
   * `"full"` (default) mirrors server full-text search across title,
   * description, and comments. `"title"` restricts matching to identifier/title
   * (plus cached pinyin) for inline `@` / `#` and picker surfaces — skipping
   * the workspace-wide comment scan and description text.
   */
  scope?: SearchScope;
  /** Issues only: the workspace's current prefix, see `withIssuePrefix`. */
  issue_prefix?: string;
}

export type ProjectSearchParams = IssueSearchParams;

/** Minimal issue projection served directly from worker RAM without IndexedDB reads. */
export interface SearchIssueLite {
  id: string;
  identifier: string;
  number: number;
  title: string;
  status: IssueStatus;
  status_category?: IssueStatusCategory;
  project_id?: string | null;
  parent_issue_id?: string | null;
  duplicate_of?: Issue["duplicate_of"];
  match_source?: SearchIssueResult["match_source"];
}

/** Minimal project projection served directly from worker RAM without IndexedDB reads. */
export interface SearchProjectLite {
  id: string;
  title: string;
  icon: string | null;
  status: ProjectStatus;
  archived_at: string | null;
  match_source?: SearchProjectResult["match_source"];
}

export interface SearchIssuesLiteResponse {
  issues: SearchIssueLite[];
}

export interface SearchProjectsLiteResponse {
  projects: SearchProjectLite[];
}

export interface IssueHit {
  id: string;
  matchSource: SearchIssueResult["match_source"];
  /** Latest comment containing the phrase (or every term), for the snippet. */
  snippetCommentId: string | null;
}

export interface ProjectHit {
  id: string;
  matchSource: SearchProjectResult["match_source"];
}

interface IssueEntry {
  id: string;
  identifier: string;
  identifierLower: string;
  number: number;
  status: IssueStatus;
  statusCategory: IssueStatusCategory | null;
  terminal: boolean;
  projectId: string | null;
  parentIssueId: string | null;
  duplicateOf: Issue["duplicate_of"];
  rawTitle: string;
  title: string;
  pinyin: PinyinEntry | null;
  description: string;
  activityAt: number;
  bytes: number;
}

interface CommentEntry {
  id: string;
  issueId: string;
  content: string;
  createdAt: number;
  bytes: number;
}

interface ProjectEntry {
  id: string;
  status: ProjectStatus;
  archived: boolean;
  archivedAt: string | null;
  icon: string | null;
  rawTitle: string;
  title: string;
  pinyin: PinyinEntry | null;
  description: string;
  updatedAt: number;
  bytes: number;
}

/**
 * Renames an issue, and the issues it refers to, to the workspace's current
 * prefix. A stored identifier keeps the prefix it was downloaded with: changing
 * the prefix writes no issue, so catch-up never sends those records again.
 */
export function withIssuePrefix<
  T extends Pick<Issue, "duplicate_of" | "blocked_by"> & { identifier: string },
>(issue: T, prefix: string | undefined): T {
  // Workspaces from before prefixes existed store none, and the server derives
  // one; their stored identifiers already carry it.
  if (!prefix) return issue;
  const rename = <R extends { identifier: string }>(ref: R): R => ({
    ...ref,
    identifier: ref.identifier.replace(/^.*(?=-\d+$)/, prefix),
  });
  const renamed = rename(issue);
  if (issue.duplicate_of) renamed.duplicate_of = rename(issue.duplicate_of);
  if (issue.blocked_by) renamed.blocked_by = issue.blocked_by.map(rename);
  return renamed;
}

/** UTF-8 length without encoding, the measure the server's text_bytes uses. */
export function utf8Length(s: string): number {
  let bytes = 0;
  for (let i = 0; i < s.length; i++) {
    const code = s.charCodeAt(i);
    if (code < 0x80) bytes += 1;
    else if (code < 0x800) bytes += 2;
    else if (code >= 0xd800 && code <= 0xdbff && i + 1 < s.length) {
      // A surrogate pair is one 4-byte code point.
      bytes += 4;
      i++;
    } else bytes += 3;
  }
  return bytes;
}

// Go's unicode.IsSpace, which the server splits terms on.
const SEARCH_SPACE = /[\t\n\v\f\r \u0085\u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000]+/;

export function splitSearchTerms(q: string): string[] {
  return q.split(SEARCH_SPACE).filter((term) => term !== "");
}

/**
 * The server compares exact titles against the LIKE-escaped phrase, so a title
 * containing `_`, `%` or `\` never counts as an exact match. Kept on purpose.
 */
function escapeLike(s: string): string {
  return s.replace(/\\/g, "\\\\").replace(/%/g, "\\%").replace(/_/g, "\\_");
}

/**
 * Microseconds since the epoch from an RFC 3339 timestamp, keeping the
 * sub-millisecond digits the server orders by (Date only keeps milliseconds).
 */
export function timestampMicros(value: string): number {
  const match = /^(.*?)(?:\.(\d+))?(Z|[+-]\d{2}:\d{2})$/.exec(value);
  if (!match) {
    const ms = Date.parse(value);
    return Number.isNaN(ms) ? 0 : ms * 1000;
  }
  const seconds = Date.parse(`${match[1]}${match[3]}`);
  if (Number.isNaN(seconds)) return 0;
  const fraction = (match[2] ?? "").slice(0, 6).padEnd(6, "0");
  return seconds * 1000 + Number(fraction);
}

const RECENCY_HALF_LIFE_SECONDS = 14 * 86_400;

function resolveStatusCategory(
  issue: Pick<SearchIndexIssue, "status" | "status_category">,
): IssueStatusCategory | null {
  // Unknown legacy keys return null so they stay searchable (not excluded as
  // terminal), matching the server.
  return (
    (issue.status_category ? normalizeIssueStatusCategory(issue.status_category) : null) ??
    (Object.hasOwn(BUILT_IN_STATUS_CATEGORY, issue.status)
      ? BUILT_IN_STATUS_CATEGORY[issue.status as keyof typeof BUILT_IN_STATUS_CATEGORY]
      : null)
  );
}

function statusBonusForCategory(category: IssueStatusCategory | null): number {
  if (category === "started") return 4;
  if (category === "unstarted") return 2;
  return 0;
}

/** Server parseQueryNumber: "MUL-123", "V2-12", or a bare "123". */
function parseQueryNumber(query: string): number | null {
  const q = query.trim();
  const match = /^[a-z][a-z0-9]*-(\d+)$/i.exec(q) ?? /^(\d+)$/.exec(q);
  if (!match) return null;
  const n = Number.parseInt(match[1]!, 10);
  return Number.isInteger(n) && n > 0 ? n : null;
}

export class SearchIndexEngine {
  private readonly issues = new Map<string, IssueEntry>();
  private readonly comments = new Map<string, CommentEntry>();
  private readonly projects = new Map<string, ProjectEntry>();

  private bytes = 0;

  get size(): { issues: number; comments: number; projects: number } {
    return { issues: this.issues.size, comments: this.comments.size, projects: this.projects.size };
  }

  /**
   * UTF-8 bytes of every title, description, and comment held, counted the
   * way the manifest's text_bytes is, so the memory budget can be enforced as
   * the workspace grows and not only when the copy is first built.
   */
  get textBytes(): number {
    return this.bytes;
  }

  clear(): void {
    this.issues.clear();
    this.comments.clear();
    this.projects.clear();
    this.bytes = 0;
  }

  upsertIssue(issue: SearchIndexIssue): void {
    const description = issue.description ?? "";
    const statusCategory = resolveStatusCategory(issue);
    const identifier = issue.identifier ?? "";
    const prev = this.issues.get(issue.id);
    const pinyin =
      prev && prev.rawTitle === issue.title
        ? prev.pinyin
        : buildPinyinEntry(issue.title);
    const entry: IssueEntry = {
      id: issue.id,
      identifier,
      identifierLower: identifier.toLowerCase(),
      number: issue.number,
      status: issue.status as IssueStatus,
      statusCategory,
      terminal: statusCategory === "done" || statusCategory === "closed",
      projectId: issue.project_id ?? null,
      parentIssueId: issue.parent_issue_id ?? null,
      duplicateOf: issue.duplicate_of ?? null,
      rawTitle: issue.title,
      title: issue.title.toLowerCase(),
      pinyin,
      description: description.toLowerCase(),
      activityAt: timestampMicros(issue.last_activity_at || issue.search_updated_at || issue.updated_at),
      bytes: utf8Length(issue.title) + utf8Length(description),
    };
    this.bytes += entry.bytes - (prev?.bytes ?? 0);
    this.issues.set(issue.id, entry);
  }

  upsertComment(comment: SearchIndexComment): void {
    const entry: CommentEntry = {
      id: comment.id,
      issueId: comment.issue_id,
      content: comment.content.toLowerCase(),
      createdAt: timestampMicros(comment.created_at),
      bytes: utf8Length(comment.content),
    };
    this.bytes += entry.bytes - (this.comments.get(comment.id)?.bytes ?? 0);
    this.comments.set(comment.id, entry);
  }

  upsertProject(project: SearchIndexProject): void {
    const description = project.description ?? "";
    const prev = this.projects.get(project.id);
    const pinyin =
      prev && prev.rawTitle === project.title
        ? prev.pinyin
        : buildPinyinEntry(project.title);
    const entry: ProjectEntry = {
      id: project.id,
      status: project.status as ProjectStatus,
      archived: !!project.archived_at,
      archivedAt: project.archived_at ?? null,
      icon: project.icon ?? null,
      rawTitle: project.title,
      title: project.title.toLowerCase(),
      pinyin,
      description: description.toLowerCase(),
      updatedAt: timestampMicros(project.search_updated_at || project.updated_at),
      bytes: utf8Length(project.title) + utf8Length(description),
    };
    this.bytes += entry.bytes - (prev?.bytes ?? 0);
    this.projects.set(project.id, entry);
  }

  /** Removes the issues and every comment on them. */
  deleteIssues(ids: readonly string[]): void {
    if (ids.length === 0) return;
    const doomed = new Set(ids);
    for (const id of doomed) {
      this.bytes -= this.issues.get(id)?.bytes ?? 0;
      this.issues.delete(id);
    }
    for (const [id, comment] of this.comments) {
      if (doomed.has(comment.issueId)) {
        this.bytes -= comment.bytes;
        this.comments.delete(id);
      }
    }
  }

  deleteComment(id: string): void {
    this.bytes -= this.comments.get(id)?.bytes ?? 0;
    this.comments.delete(id);
  }

  deleteProject(id: string): void {
    this.bytes -= this.projects.get(id)?.bytes ?? 0;
    this.projects.delete(id);
  }

  searchIssues(params: IssueSearchParams, nowMs = Date.now()): IssueHit[] {
    if (params.scope === "title") {
      return this.searchIssueTitles(params, nowMs).map((entry) => ({
        id: entry.id,
        matchSource: "title" as const,
        snippetCommentId: null,
      }));
    }
    const phrase = params.q.toLowerCase();
    if (phrase === "") return [];
    const terms = splitSearchTerms(phrase);
    const multi = terms.length > 1;
    const number = parseQueryNumber(params.q);
    const escapedPhrase = escapeLike(phrase);
    const nowMicros = nowMs * 1000;

    // One pass over the comments, keeping per-issue flags and the latest
    // comment that can supply a snippet.
    interface CommentAgg {
      phrase: boolean;
      terms: boolean[];
      allTerms: boolean;
      snippet: CommentEntry | null;
    }
    const byIssue = new Map<string, CommentAgg>();
    // Reused per comment: this loop runs over every comment in the workspace.
    const termHits = terms.map(() => false);
    for (const comment of this.comments.values()) {
      const content = comment.content;
      const hasPhrase = content.includes(phrase);
      let anyTerm = false;
      let allTerms = multi;
      if (multi) {
        for (let i = 0; i < terms.length; i++) {
          const hit = content.includes(terms[i]!);
          termHits[i] = hit;
          if (hit) anyTerm = true;
          else allTerms = false;
        }
      }
      if (!hasPhrase && !anyTerm) continue;
      let agg = byIssue.get(comment.issueId);
      if (!agg) {
        agg = { phrase: false, terms: terms.map(() => false), allTerms: false, snippet: null };
        byIssue.set(comment.issueId, agg);
      }
      agg.phrase ||= hasPhrase;
      if (multi) {
        for (let i = 0; i < terms.length; i++) {
          if (termHits[i]) agg.terms[i] = true;
        }
      }
      agg.allTerms ||= allTerms;
      if (hasPhrase || allTerms) {
        const current = agg.snippet;
        if (
          !current ||
          comment.createdAt > current.createdAt ||
          (comment.createdAt === current.createdAt && comment.id > current.id)
        ) {
          agg.snippet = comment;
        }
      }
    }

    const { offset, limit } = page(params);
    // Only the requested page is needed, so keep the best offset+limit
    // candidates instead of sorting every match (tens of thousands for a
    // common word in a large workspace).
    const top = new TopK<IssueCandidate>(offset + limit, compareIssueCandidates);
    const titleTerms = terms.map(() => false);
    const descriptionTerms = terms.map(() => false);
    for (const issue of this.issues.values()) {
      if (!params.include_closed && issue.terminal) continue;
      const title = issue.title;
      const titleExact = title === escapedPhrase;
      const titleStartsWith = title.startsWith(phrase);
      const titlePhrase = title.includes(phrase);
      let titleAllTerms = multi;
      if (multi) {
        for (let i = 0; i < terms.length; i++) {
          titleTerms[i] = title.includes(terms[i]!);
          if (!titleTerms[i]) titleAllTerms = false;
        }
      }
      // Once the title matched, it outranks anything the description could
      // add, so the server never evaluates the description; neither do we.
      const titleMatched = titlePhrase || titleAllTerms;
      const description = issue.description;
      const descriptionPhrase = !titleMatched && description.includes(phrase);
      let descriptionAllTerms = multi;
      if (multi) {
        for (let i = 0; i < terms.length; i++) {
          descriptionTerms[i] = !titleMatched && description.includes(terms[i]!);
          if (!descriptionTerms[i]) descriptionAllTerms = false;
        }
      }
      const numberExact = number !== null && issue.number === number;
      const comments = byIssue.get(issue.id);
      const commentPhrase = comments?.phrase ?? false;

      let eligible = titlePhrase || descriptionPhrase || commentPhrase || numberExact;
      if (!eligible && multi) {
        eligible = true;
        for (let i = 0; i < terms.length; i++) {
          if (!(titleTerms[i] || descriptionTerms[i] || (comments?.terms[i] ?? false))) {
            eligible = false;
            break;
          }
        }
      }
      if (!eligible) continue;

      const directRank = numberExact ? 0 : titleExact ? 1 : 2;
      let matchScore = 14;
      if (titleStartsWith) matchScore = 60;
      else if (titlePhrase) matchScore = 55;
      else if (titleAllTerms) matchScore = 48;
      else if (descriptionPhrase) matchScore = 32;
      else if (descriptionAllTerms) matchScore = 28;
      else if (commentPhrase) matchScore = 22;
      else if (multi && comments?.allTerms) matchScore = 18;

      const ageSeconds = Math.max(0, (nowMicros - issue.activityAt) / 1_000_000);
      const recencyScore = 30 / (1 + ageSeconds / RECENCY_HALF_LIFE_SECONDS);
      const statusBonus = statusBonusForCategory(issue.statusCategory);

      const candidate: IssueCandidate = {
        id: issue.id,
        cancelledRank:
          (issue.status === "cancelled" || issue.statusCategory === "closed") && !(titleExact || numberExact)
            ? 1
            : 0,
        directRank,
        searchScore: matchScore + recencyScore + statusBonus,
        activityAt: issue.activityAt,
        matchSource: titleMatched ? "title" : descriptionPhrase || descriptionAllTerms ? "description" : "comment",
        snippetCommentId: comments?.snippet?.id ?? null,
      };
      top.offer(candidate);
    }

    return top
      .sorted()
      .slice(offset)
      .map((c) => ({ id: c.id, matchSource: c.matchSource, snippetCommentId: c.snippetCommentId }));
  }

  /**
   * Fast RAM-only title/identifier issue search for inline `@` / `#` pickers.
   * Skips all comments, descriptions, and IndexedDB lookups while adding cached
   * pinyin and partial-identifier matching (`MUL-116` -> `MUL-11685`).
   */
  searchIssuesLite(params: IssueSearchParams, nowMs = Date.now()): SearchIssueLite[] {
    return this.searchIssueTitles(params, nowMs).map((issue) =>
      withIssuePrefix<SearchIssueLite>(
        {
          id: issue.id,
          identifier: issue.identifier,
          number: issue.number,
          title: issue.rawTitle,
          status: issue.status,
          ...(issue.statusCategory ? { status_category: issue.statusCategory } : {}),
          project_id: issue.projectId,
          parent_issue_id: issue.parentIssueId,
          duplicate_of: issue.duplicateOf,
          match_source: "title",
        },
        params.issue_prefix,
      ),
    );
  }

  private searchIssueTitles(params: IssueSearchParams, nowMs: number): IssueEntry[] {
    const phrase = params.q.trim().toLowerCase();
    if (phrase === "") return [];
    const terms = splitSearchTerms(phrase);
    const multi = terms.length > 1;
    const number = parseQueryNumber(phrase);
    const escapedPhrase = escapeLike(phrase);
    const nowMicros = nowMs * 1000;
    const { offset, limit } = page(params);
    const top = new TopK<TitleIssueCandidate>(offset + limit, compareIssueCandidates);
    const canMatchPinyin = isPinyinQuery(phrase);
    const prefix = params.issue_prefix?.toLowerCase();

    for (const issue of this.issues.values()) {
      if (!params.include_closed && issue.terminal) continue;
      const numberExact = number !== null && issue.number === number;
      const identifier = prefix ? `${prefix}-${issue.number}` : issue.identifierLower;
      const identifierContains = identifier !== "" && identifier.includes(phrase);
      const title = issue.title;
      const titlePhrase = title.includes(phrase);
      let titleAllTerms = false;
      if (multi && !titlePhrase) {
        titleAllTerms = true;
        for (let i = 0; i < terms.length; i++) {
          if (!title.includes(terms[i]!)) {
            titleAllTerms = false;
            break;
          }
        }
      }
      const pinyinHit =
        canMatchPinyin &&
        issue.pinyin !== null &&
        !numberExact &&
        !identifierContains &&
        !titlePhrase &&
        !titleAllTerms &&
        matchesPinyinEntry(issue.pinyin, phrase);

      if (
        !numberExact &&
        !identifierContains &&
        !titlePhrase &&
        !titleAllTerms &&
        !pinyinHit
      ) {
        continue;
      }

      const identifierExact = identifierContains && identifier === phrase;
      const identifierStartsWith =
        identifierContains && !identifierExact && identifier.startsWith(phrase);
      const titleExact = titlePhrase && title === escapedPhrase;
      const titleStartsWith = titlePhrase && title.startsWith(phrase);

      const directRank = numberExact || identifierExact ? 0 : titleExact ? 1 : 2;
      let matchScore = 14;
      if (identifierStartsWith) matchScore = 64;
      else if (titleStartsWith) matchScore = 60;
      else if (identifierContains) matchScore = 58;
      else if (titlePhrase) matchScore = 55;
      else if (titleAllTerms) matchScore = 48;
      else if (pinyinHit) matchScore = 38;

      const ageSeconds = Math.max(0, (nowMicros - issue.activityAt) / 1_000_000);
      const recencyScore = 30 / (1 + ageSeconds / RECENCY_HALF_LIFE_SECONDS);
      const statusBonus = statusBonusForCategory(issue.statusCategory);

      const isDirect = titleExact || numberExact || identifierExact;
      // Tier active matches ahead of completed (`done`) and cancelled issues
      // BEFORE TopK truncation so recent completed work never crowds out older
      // active tasks, while direct hits stay exempt at tier 0.
      const lifecycleRank = isDirect
        ? 0
        : issue.status === "cancelled" || issue.statusCategory === "closed"
          ? 2
          : issue.statusCategory === "done"
            ? 1
            : 0;

      top.offer({
        id: issue.id,
        entry: issue,
        matchSource: "title",
        snippetCommentId: null,
        cancelledRank: lifecycleRank,
        directRank,
        searchScore: matchScore + recencyScore + statusBonus,
        activityAt: issue.activityAt,
      });
    }

    return top
      .sorted()
      .slice(offset)
      .map((c) => c.entry);
  }

  /** Fast RAM-only title project search for inline `@` pickers (skips descriptions and IndexedDB). */
  searchProjectsLite(params: ProjectSearchParams): SearchProjectLite[] {
    return this.rankProjectEntries({ ...params, scope: "title" }).map(({ project, matchSource }) => ({
      id: project.id,
      title: project.rawTitle,
      icon: project.icon,
      status: project.status,
      archived_at: project.archivedAt,
      match_source: matchSource,
    }));
  }

  searchProjects(params: ProjectSearchParams): ProjectHit[] {
    return this.rankProjectEntries(params).map(({ project, matchSource }) => ({
      id: project.id,
      matchSource,
    }));
  }

  private rankProjectEntries(
    params: ProjectSearchParams,
  ): Array<{ project: ProjectEntry; matchSource: SearchProjectResult["match_source"] }> {
    const titleOnly = params.scope === "title";
    const phrase = (titleOnly ? params.q.trim() : params.q).toLowerCase();
    if (phrase === "") return [];
    const terms = splitSearchTerms(phrase);
    const multi = terms.length > 1;
    const escapedPhrase = escapeLike(phrase);
    const canMatchPinyin = titleOnly && isPinyinQuery(phrase);

    interface Candidate {
      project: ProjectEntry;
      matchSource: SearchProjectResult["match_source"];
      cancelledRank: number;
      relevance: number;
      updatedAt: number;
    }
    const candidates: Candidate[] = [];
    for (const project of this.projects.values()) {
      if (!params.include_closed && (project.status === "completed" || project.status === "cancelled")) continue;
      if (!params.include_archived && project.archived) continue;
      const { title, description } = project;
      const titlePhrase = title.includes(phrase);
      const titleAllTerms = multi && !titlePhrase && terms.every((term) => title.includes(term));
      const pinyinHit =
        canMatchPinyin &&
        project.pinyin !== null &&
        !titlePhrase &&
        !titleAllTerms &&
        matchesPinyinEntry(project.pinyin, phrase);
      const descriptionPhrase = !titleOnly && description.includes(phrase);
      const eligible =
        titlePhrase ||
        titleAllTerms ||
        pinyinHit ||
        descriptionPhrase ||
        (!titleOnly && multi && terms.every((term) => title.includes(term) || description.includes(term)));
      if (!eligible) continue;

      const titleExact = title === escapedPhrase;
      let relevance = 5;
      if (titleExact) relevance = 0;
      else if (title.startsWith(phrase)) relevance = 1;
      else if (titlePhrase) relevance = 2;
      else if (titleAllTerms) relevance = 3;
      else if (pinyinHit) relevance = 4;
      else if (descriptionPhrase) relevance = 4;

      // In title-only lite search, stratify active > completed > cancelled > archived
      // BEFORE applying the result limit so recent completed projects cannot crowd out
      // active projects (exact titles stay exempt at tier 0). Full-text Cmd+K search
      // keeps exact server parity (archived below cancelled, completed with live).
      const cancelledRank = titleExact
        ? 0
        : titleOnly
          ? project.archived
            ? 3
            : project.status === "cancelled"
              ? 2
              : project.status === "completed"
                ? 1
                : 0
          : project.archived
            ? 2
            : project.status === "cancelled"
              ? 1
              : 0;

      candidates.push({
        project,
        matchSource: titlePhrase || titleAllTerms || pinyinHit ? "title" : "description",
        cancelledRank,
        relevance,
        updatedAt: project.updatedAt,
      });
    }

    // The server has no final tie-breaker here; the id keeps local order stable.
    candidates.sort(
      (a, b) =>
        a.cancelledRank - b.cancelledRank ||
        a.relevance - b.relevance ||
        b.updatedAt - a.updatedAt ||
        (a.project.id < b.project.id ? -1 : a.project.id > b.project.id ? 1 : 0),
    );
    const { offset, limit } = page(params);
    return candidates.slice(offset, offset + limit).map((c) => ({
      project: c.project,
      matchSource: c.matchSource,
    }));
  }
}

interface TitleIssueCandidate extends IssueCandidate {
  entry: IssueEntry;
}

interface IssueCandidate extends IssueHit {
  cancelledRank: number;
  directRank: number;
  searchScore: number;
  activityAt: number;
}

function compareIssueCandidates(a: IssueCandidate, b: IssueCandidate): number {
  return (
    a.cancelledRank - b.cancelledRank ||
    a.directRank - b.directRank ||
    b.searchScore - a.searchScore ||
    b.activityAt - a.activityAt ||
    (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
  );
}

/** Keeps the `capacity` smallest items under `compare`, in order. */
class TopK<T> {
  private readonly items: T[] = [];

  constructor(
    private readonly capacity: number,
    private readonly compare: (a: T, b: T) => number,
  ) {}

  offer(item: T): void {
    const items = this.items;
    if (items.length === this.capacity && this.compare(item, items[items.length - 1]!) >= 0) return;
    let lo = 0;
    let hi = items.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (this.compare(items[mid]!, item) <= 0) lo = mid + 1;
      else hi = mid;
    }
    items.splice(lo, 0, item);
    if (items.length > this.capacity) items.pop();
  }

  sorted(): T[] {
    return this.items;
  }
}

function page(params: IssueSearchParams): { offset: number; limit: number } {
  const limit =
    params.limit !== undefined && params.limit > 0 ? Math.min(params.limit, MAX_SEARCH_LIMIT) : DEFAULT_SEARCH_LIMIT;
  const offset = params.offset !== undefined && params.offset > 0 ? params.offset : 0;
  return { offset, limit };
}

/**
 * Port of the server's extractSnippet: up to ~120 code points around the
 * first case-insensitive occurrence of the query (or, for several words, of the
 * earliest word).
 */
export function extractSnippet(content: string, query: string): string {
  const runes = Array.from(content);
  const lowerRunes = Array.from(content.toLowerCase());
  const queryRunes = Array.from(query.toLowerCase());

  let idx = findRunes(lowerRunes, queryRunes);
  let matchLen = queryRunes.length;
  if (idx < 0) {
    const terms = splitSearchTerms(query.toLowerCase());
    if (terms.length > 1) {
      let earliest = -1;
      let earliestLen = 0;
      for (const term of terms) {
        const termRunes = Array.from(term);
        const pos = findRunes(lowerRunes, termRunes);
        if (pos >= 0 && (earliest < 0 || pos < earliest)) {
          earliest = pos;
          earliestLen = termRunes.length;
        }
      }
      if (earliest >= 0) {
        idx = earliest;
        matchLen = earliestLen;
      }
    }
  }

  if (idx < 0) {
    return runes.length > 120 ? `${runes.slice(0, 120).join("")}...` : content;
  }
  const start = Math.max(idx - 40, 0);
  const end = Math.min(idx + matchLen + 80, runes.length);
  let snippet = runes.slice(start, end).join("");
  if (start > 0) snippet = `...${snippet}`;
  if (end < runes.length) snippet = `${snippet}...`;
  return snippet;
}

function findRunes(haystack: string[], needle: string[]): number {
  if (needle.length === 0 || haystack.length < needle.length) return -1;
  outer: for (let i = 0; i <= haystack.length - needle.length; i++) {
    for (let j = 0; j < needle.length; j++) {
      if (haystack[i + j] !== needle[j]) continue outer;
    }
    return i;
  }
  return -1;
}

/** Server `descriptionContains`: the phrase, or (for several words) every word. */
function descriptionContains(description: string, query: string, terms: string[]): boolean {
  if (description === "") return false;
  const lower = description.toLowerCase();
  if (lower.includes(query.toLowerCase())) return true;
  return terms.length > 1 && terms.every((term) => lower.includes(term.toLowerCase()));
}

/** Builds the response row the server would return for one hit. */
export function toSearchIssueResult(
  issue: SearchIndexIssue,
  hit: IssueHit,
  q: string,
  snippetComment: SearchIndexComment | null,
): SearchIssueResult {
  // The index keeps a precise timestamp for ranking; the result carries the
  // same fields as a server search row.
  const { search_updated_at: _searchUpdatedAt, ...rest } = issue;
  const result: SearchIssueResult = { ...rest, match_source: hit.matchSource };
  if (snippetComment && snippetComment.content !== "") {
    const snippet = extractSnippet(snippetComment.content, q);
    result.matched_comment_snippet = snippet;
    if (hit.matchSource === "comment") result.matched_snippet = snippet;
  }
  const description = issue.description ?? "";
  if (
    (hit.matchSource === "description" || descriptionContains(description, q, splitSearchTerms(q))) &&
    description !== ""
  ) {
    result.matched_description_snippet = extractSnippet(description, q);
  }
  return result;
}

export function toSearchProjectResult(
  project: SearchIndexProject,
  hit: ProjectHit,
  q: string,
): SearchProjectResult {
  const { search_updated_at: _searchUpdatedAt, ...rest } = project;
  const result: SearchProjectResult = { ...rest, match_source: hit.matchSource };
  const description = project.description ?? "";
  if (hit.matchSource === "description" && description !== "") {
    result.matched_snippet = extractSnippet(description, q);
  }
  return result;
}
