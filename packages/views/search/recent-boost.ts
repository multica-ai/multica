import { isIssueDirectHit } from "@multica/core/search/cancelled-rank";
import { selectRecentVisits, useRecentVisitsStore } from "@multica/core/command-bar";
import { selectRecentIssues, useRecentIssuesStore } from "@multica/core/issues/stores";
import { scoreText } from "./matching";

/**
 * Lightweight client-only bonus for recently visited issues and docs (MUL-11002).
 * Kept strictly smaller than the smallest gap between match tiers (10 points
 * between substring 40 and pinyin 30; 20 points between higher tiers) so a
 * visited weak match never jumps above an unvisited stronger match tier.
 */
export const RECENT_VISIT_BONUS = 8;

/** Snapshot of recently visited issue IDs for imperative (non-React) callers. */
export function getRecentIssueIdSet(wsId: string | null): Set<string> {
  if (!wsId) return new Set();
  const entries = selectRecentIssues(wsId)(useRecentIssuesStore.getState());
  return new Set(entries.map((entry) => entry.id));
}

/** Snapshot of recently visited doc IDs for imperative (non-React) callers. */
export function getRecentDocIdSet(wsId: string | null): Set<string> {
  if (!wsId) return new Set();
  const entries = selectRecentVisits(wsId)(useRecentVisitsStore.getState());
  return new Set(entries.filter((entry) => entry.type === "doc").map((entry) => entry.id));
}

/**
 * Adds RECENT_VISIT_BONUS without crossing into a stronger match tier
 * (fuzzy < 25 < pinyin 30 < substring 40 < word-prefix 60 < prefix 80 < exact 100).
 */
export function withRecentVisitBonus(baseScore: number, visited: boolean): number {
  if (!visited || baseScore <= 0) return baseScore;
  if (baseScore < 25) return Math.min(24.9, baseScore + RECENT_VISIT_BONUS);
  return baseScore + RECENT_VISIT_BONUS;
}

export interface BoostableIssueRow {
  id: string;
  identifier?: string;
  label?: string;
  title?: string;
  description?: string | null;
  status?: string;
  status_category?: string | null;
  statusCategory?: string;
  match_source?: "title" | "description" | "comment";
  matchSource?: "title" | "description" | "comment";
}

const MATCH_SOURCE_WEIGHT: Record<"title" | "description" | "comment", number> = {
  title: 3,
  description: 2,
  comment: 1,
};

function resolveMatchSource(item: BoostableIssueRow): "title" | "description" | "comment" {
  return item.match_source ?? item.matchSource ?? "title";
}

function resolveTitle(item: BoostableIssueRow): string {
  // MentionItem stores identifier in `label` and title in `description`;
  // SearchIssueResult / IssueHashItem store title in `title`.
  return item.title ?? item.description ?? "";
}

function isClosedRow(item: BoostableIssueRow): boolean {
  const category = item.statusCategory ?? item.status_category;
  return category === "closed" || item.status === "cancelled";
}

/**
 * Promotes recently visited live issues ahead of unvisited peers without
 * displacing direct hits, breaking backend/local recency order among unvisited
 * rows, or letting a weak match jump over a stronger match tier.
 */
export function boostRecentlyVisitedIssues<T extends BoostableIssueRow>(
  items: readonly T[],
  recentIssueIds: ReadonlySet<string>,
  query: string,
): T[] {
  const q = query.trim().toLowerCase();
  if (!q || recentIssueIds.size === 0 || items.length <= 1) {
    return items as T[];
  }

  let hasVisited = false;
  for (const item of items) {
    if (recentIssueIds.has(item.id)) {
      hasVisited = true;
      break;
    }
  }
  if (!hasVisited) return items as T[];

  const result = [...items];
  const directFlags = result.map((item) =>
    isIssueDirectHit(
      { identifier: item.identifier ?? item.label, title: resolveTitle(item) },
      q,
    ),
  );
  const closedFlags = result.map((item) => isClosedRow(item));
  const visitedFlags = result.map(
    (item, index) => !directFlags[index] && !closedFlags[index] && recentIssueIds.has(item.id),
  );
  const sourceWeights = result.map((item) => MATCH_SOURCE_WEIGHT[resolveMatchSource(item)]);
  const titleScores = result.map((item) => scoreText(resolveTitle(item), q));

  for (let i = 1; i < result.length; i++) {
    if (!visitedFlags[i]) continue;
    let pos = i;
    while (pos > 0) {
      const prev = pos - 1;
      if (directFlags[prev] || visitedFlags[prev] || closedFlags[prev]) break;
      // Never promote a weaker match_source (e.g. comment/description) above a stronger one (title).
      if (sourceWeights[prev]! > sourceWeights[pos]!) break;
      // Within the same match_source, respect stronger title tiers (prefix 80 > word-prefix 60 > substring 40).
      if (
        sourceWeights[prev] === sourceWeights[pos] &&
        titleScores[prev]! - titleScores[pos]! > RECENT_VISIT_BONUS
      ) {
        break;
      }
      // Swap pos with prev across parallel arrays.
      [result[prev], result[pos]] = [result[pos]!, result[prev]!];
      [directFlags[prev], directFlags[pos]] = [directFlags[pos]!, directFlags[prev]!];
      [closedFlags[prev], closedFlags[pos]] = [closedFlags[pos]!, closedFlags[prev]!];
      [visitedFlags[prev], visitedFlags[pos]] = [visitedFlags[pos]!, visitedFlags[prev]!];
      [sourceWeights[prev], sourceWeights[pos]] = [sourceWeights[pos]!, sourceWeights[prev]!];
      [titleScores[prev], titleScores[pos]] = [titleScores[pos]!, titleScores[prev]!];
      pos = prev;
    }
  }

  return result;
}
