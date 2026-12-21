"use client";

import {
  forwardRef,
  Fragment,
  useCallback,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import type { QueryClient } from "@tanstack/react-query";
import { getCurrentWsId } from "@multica/core/platform";
import { flattenIssueBuckets, issueKeys } from "@multica/core/issues/queries";
import { selectRecentIssues, useRecentIssuesStore } from "@multica/core/issues/stores";
import { issueStatusCategory } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { docKeys, docTreeOptions } from "@multica/core/docs";
import { useAuthStore } from "@multica/core/auth";
import { canAssignAgentToIssue } from "@multica/core/permissions";
import { isAgentRuntimeBound } from "@multica/core/agents";
import {
  isLocalSearchReady,
  searchIssuesLite,
  searchProjectsLite,
} from "@multica/core/search-index";
import {
  isIssueDirectHit,
  isProjectDirectHit,
} from "@multica/core/search/cancelled-rank";
import { isImeComposing } from "@multica/core/utils";
import { isMentionBoundaryAfter } from "@multica/core/markdown";
import type {
  Issue,
  IssueStatus,
  IssueStatusCategory,
  ListIssuesCache,
  ListProjectsResponse,
  MemberWithUser,
  Agent,
  Squad,
  DocSummary,
  DocTree,
  ProjectStatus,
  SearchIssueResult,
} from "@multica/core/types";
import { FileText, ListTodo, Users } from "@multica/ui/icons";
import { ActorAvatar } from "../../common/actor-avatar";
import { StatusIcon } from "../../issues/components/status-icon";
import { ProjectIcon } from "../../projects/components/project-icon";
import { ArchivedProjectTag } from "../../projects/components/project-archive";
import { useT } from "../../i18n";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import {
  getRecencyMap,
  recordMentionUsage,
  sortUserItemsByRecency,
} from "./mention-recency";
import { matchesPinyin } from "./pinyin-match";
import {
  isLikelyFullIdentifier,
  MentionHighlight,
} from "./mention-highlight";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "./suggestion-popup";
import {
  isPickerAcceptKey,
  pickerNavigationDirection,
} from "../../common/picker-keys";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";
import { blockedReasonLabel } from "../../issues/blocked-trigger-copy";
import { scoreText } from "../../search/matching";
import {
  boostRecentlyVisitedIssues,
  getRecentDocIdSet,
  withRecentVisitBonus,
} from "../../search/recent-boost";

// Types

export interface MentionItem {
  id: string;
  label: string;
  type: "member" | "agent" | "squad" | "issue" | "project" | "doc" | "all";
  /** Optional grouping hint for injected context items. */
  group?: "current" | "recent" | "search";
  /** Secondary text shown beside the label (e.g. issue title) */
  description?: string;
  /** Issue status for StatusIcon rendering */
  status?: IssueStatus;
  /**
   * The category that status behaves as, carried from the issue payload so the
   * list never has to resolve a custom key itself. Both the glyph and the
   * "closed / demoted" rules read this — comparing the raw key left a custom
   * done status looking and ranking like active work. (MUL-6243)
   */
  statusCategory?: IssueStatusCategory;
  /** Project emoji/icon snapshot for ProjectIcon rendering */
  icon?: string | null;
  /** Project status snapshot for recent/current project rendering */
  projectStatus?: ProjectStatus;
  /** Archived projects stay mentionable; search ranks them last. */
  projectArchived?: boolean;
  /** Where server/local issue search matched, used for recent-visit boost guardrails. */
  matchSource?: SearchIssueResult["match_source"];
  /** Present when the target should remain discoverable but cannot be selected. */
  disabledReason?: "agent_runtime_required";
}

interface MentionListProps {
  items: MentionItem[];
  query: string;
  command: (item: MentionItem) => void;
  /** Chat context picker: fewer server issues, all server matches under "Search". */
  contextSearch?: boolean;
}

export interface MentionListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

interface MentionGroup {
  label: string;
  items: MentionItem[];
}

const SERVER_ONLY_SCORE = 10;
const MAX_ITEMS = 20;
const EMPTY_QUERY_AGENT_QUOTA = 4;
const RESERVED_AGENT_SLOTS = 4;
const RESERVED_MEMBER_SLOTS = 4;
const RESERVED_PROJECT_SLOTS = 5;
const RESERVED_DOC_SLOTS = 5;
/** Docs offered before anything is typed (used in context search & non-collaborator fallback). */
const RECENT_DOC_ITEMS = 5;
const MATCHED_DOC_ITEMS = 8;
const SERVER_ISSUE_SEARCH_LIMIT = 20;
const SERVER_CONTEXT_SEARCH_LIMIT = 8;
const SERVER_PROJECT_SEARCH_LIMIT = 8;
const SERVER_SEARCH_DEBOUNCE_MS = 150;

function isAiActor(item: MentionItem): boolean {
  return item.type === "agent" || item.type === "squad";
}

function isCollaboratorItem(item: MentionItem): boolean {
  return (
    !item.group &&
    (item.type === "member" ||
      item.type === "agent" ||
      item.type === "squad" ||
      item.type === "all")
  );
}

function mentionItemKey(item: MentionItem): string {
  return `${item.type}:${item.id}`;
}

function mentionItemScore(item: MentionItem, q: string): number {
  if (!q) return 0;
  if (item.type === "all") {
    if (q === "all" || q === "all members") return 100;
    if ("all".startsWith(q) || "all members".startsWith(q)) return 80;
    return scoreText(item.label, q);
  }
  if (item.type === "issue") {
    if (isIssueDirectHit({ identifier: item.label, title: item.description }, q)) return 100;
    const idLower = item.label.toLowerCase();
    const idScore = idLower.startsWith(q) ? 80 : idLower.includes(q) ? 70 : 0;
    return Math.max(idScore, scoreText(item.description ?? "", q), SERVER_ONLY_SCORE);
  }
  if (item.type === "project") {
    return Math.max(scoreText(item.label, q), SERVER_ONLY_SCORE);
  }
  return scoreText(item.label, q);
}

function mergeMentionItems(...itemGroups: MentionItem[][]): MentionItem[] {
  const seen = new Set<string>();
  const merged: MentionItem[] = [];

  for (const item of itemGroups.flat()) {
    const key = mentionItemKey(item);
    if (seen.has(key)) continue;
    seen.add(key);
    merged.push(item);
  }

  return merged;
}

/**
 * Cancelled work is abandoned work: keep it reachable, but never ahead of a
 * live match and never at the cost of a live match's slot.
 *
 * Exempt: direct hits (exact identifier, bare number, or exact title) and
 * curated `current` / `recent` context rows.
 */
function isDemotedCancelled(item: MentionItem, query: string): boolean {
  if (isPinnedAboveTruncation(item, query)) return false;
  if (item.type === "issue") return item.statusCategory === "closed";
  if (item.type === "project") return item.projectStatus === "cancelled";
  return false;
}

/**
 * Rows that must survive MAX_ITEMS truncation and stay pinned ahead of general
 * matches: curated context and direct/exact hits across every entity type.
 */
function isPinnedAboveTruncation(item: MentionItem, query: string): boolean {
  if (item.group === "current" || item.group === "recent") return true;
  const q = query.trim().toLowerCase();
  if (!q) return false;
  if (item.type === "issue") {
    return isIssueDirectHit(
      { identifier: item.label, title: item.description },
      query,
    );
  }
  if (item.type === "project") {
    return isProjectDirectHit({ title: item.label }, query);
  }
  if (
    item.type === "doc" ||
    item.type === "member" ||
    item.type === "agent" ||
    item.type === "squad"
  ) {
    return item.label.trim().toLowerCase() === q;
  }
  if (item.type === "all") {
    return q === "all" || q === "all members";
  }
  return false;
}

/**
 * Stable three-tier partition applied BEFORE MAX_ITEMS truncation:
 *   pinned (curated context + direct hits) -> live -> cancelled
 */
function demoteCancelledItems(items: MentionItem[], query: string): MentionItem[] {
  const pinned: MentionItem[] = [];
  const live: MentionItem[] = [];
  const cancelled: MentionItem[] = [];

  for (const item of items) {
    if (isPinnedAboveTruncation(item, query)) pinned.push(item);
    else if (isDemotedCancelled(item, query)) cancelled.push(item);
    else live.push(item);
  }

  return pinned.length > 0 || cancelled.length > 0
    ? [...pinned, ...live, ...cancelled]
    : items;
}

/**
 * Prepares the Option A empty-query collaborator list:
 * focuses on collaborators (runnable AI actors first capped at EMPTY_QUERY_AGENT_QUOTA,
 * followed by a hairline divider and human members + @all) so the popup opens
 * calm, compact, and immediately scannable without section headers or tabs.
 *
 * When a caller supplies only non-collaborator objects (no people/agents), falls
 * back to showing those objects instead of an empty box.
 */
function buildEmptyQueryFlatItems(
  items: MentionItem[],
  recency: Record<string, number>,
  selectedKey: string | null,
): {
  items: MentionItem[];
  dividerBeforeIndex: number | null;
  hasCollaborators: boolean;
} {
  const collaborators = items.filter(isCollaboratorItem);
  if (collaborators.length === 0) {
    const kept = items.slice(0, MAX_ITEMS);
    if (selectedKey && !kept.some((item) => mentionItemKey(item) === selectedKey)) {
      const selected = items.find((item) => mentionItemKey(item) === selectedKey);
      if (selected) {
        if (kept.length >= MAX_ITEMS) kept[kept.length - 1] = selected;
        else kept.push(selected);
      }
    }
    return { items: kept, dividerBeforeIndex: null, hasCollaborators: false };
  }

  const aiPool = sortUserItemsByRecency(
    collaborators.filter(isAiActor),
    recency,
    { runnableFirst: true },
  );
  const runnableAi = aiPool.filter((item) => !item.disabledReason);
  const disabledAi = aiPool.filter((item) => Boolean(item.disabledReason));
  const pickedAi = [...runnableAi, ...disabledAi].slice(0, EMPTY_QUERY_AGENT_QUOTA);

  const memberPool = sortUserItemsByRecency(
    collaborators.filter((item) => item.type === "member"),
    recency,
  );
  const allRows = collaborators.filter((item) => item.type === "all");
  const humanBudget = Math.max(0, MAX_ITEMS - pickedAi.length);
  const pickedHuman =
    memberPool.length + allRows.length <= humanBudget
      ? [...memberPool, ...allRows]
      : [
          ...memberPool.slice(0, Math.max(0, humanBudget - allRows.length)),
          ...allRows.slice(0, humanBudget),
        ];

  const ordered = [...pickedAi, ...pickedHuman];
  if (selectedKey && !ordered.some((item) => mentionItemKey(item) === selectedKey)) {
    const selected = collaborators.find((item) => mentionItemKey(item) === selectedKey);
    if (selected) {
      if (ordered.length >= MAX_ITEMS && ordered.length > 0) {
        ordered[ordered.length - 1] = selected;
      } else {
        ordered.push(selected);
      }
    }
  }

  const dividerBeforeIndex =
    pickedAi.length > 0 && pickedHuman.length > 0 ? pickedAi.length : null;
  return { items: ordered, dividerBeforeIndex, hasCollaborators: true };
}

/**
 * Cuts a non-empty search list to MAX_ITEMS independently of `selectedKey`,
 * preserving direct hits first, allocating round-robin per-pool reservations,
 * and swapping out only the single lowest-priority row if a late async result
 * would displace an already-highlighted `selectedKey` (MUL-11155).
 */
function truncateMentionItems(
  items: MentionItem[],
  query: string,
  selectedKey: string | null,
): MentionItem[] {
  if (items.length <= MAX_ITEMS) return items;

  const kept = new Set<MentionItem>();
  const keptOrder: MentionItem[] = [];
  const tryKeep = (item: MentionItem): boolean => {
    if (kept.has(item) || kept.size >= MAX_ITEMS) return false;
    kept.add(item);
    keptOrder.push(item);
    return true;
  };

  for (const item of items) {
    if (kept.size >= MAX_ITEMS) break;
    if (isPinnedAboveTruncation(item, query)) tryKeep(item);
  }

  const pools: Array<{
    items: MentionItem[];
    cap: number;
    taken: number;
    cursor: number;
  }> = [
    {
      items: items.filter((item) => item.type === "project" && !isDemotedCancelled(item, query)),
      cap: RESERVED_PROJECT_SLOTS,
      taken: 0,
      cursor: 0,
    },
    {
      items: items.filter((item) => item.type === "doc"),
      cap: RESERVED_DOC_SLOTS,
      taken: 0,
      cursor: 0,
    },
    {
      items: items.filter((item) => !item.group && isAiActor(item) && !item.disabledReason),
      cap: RESERVED_AGENT_SLOTS,
      taken: 0,
      cursor: 0,
    },
    {
      items: items.filter((item) => !item.group && item.type === "member"),
      cap: RESERVED_MEMBER_SLOTS,
      taken: 0,
      cursor: 0,
    },
  ];
  for (const pool of pools) {
    for (const item of pool.items) {
      if (kept.has(item)) pool.taken++;
    }
  }

  let progressed = true;
  while (kept.size < MAX_ITEMS && progressed) {
    progressed = false;
    for (const pool of pools) {
      if (kept.size >= MAX_ITEMS) break;
      if (pool.taken >= pool.cap) continue;
      while (pool.cursor < pool.items.length) {
        const candidate = pool.items[pool.cursor++]!;
        if (tryKeep(candidate)) {
          pool.taken++;
          progressed = true;
          break;
        }
      }
    }
  }

  for (const item of items) {
    if (kept.size >= MAX_ITEMS) break;
    tryKeep(item);
  }

  const selected = items.find((item) => mentionItemKey(item) === selectedKey);
  if (selected && !kept.has(selected)) {
    if (kept.size >= MAX_ITEMS && keptOrder.length > 0) {
      kept.delete(keptOrder.pop()!);
    }
    kept.add(selected);
  }

  return items.filter((item) => kept.has(item));
}

/**
 * K-way relevance merge for Option A's flat non-empty search list.
 *
 * Each entity pool keeps its own authoritative internal order (so server/local
 * issue and project ranking + recent-visit boost are NEVER reordered within a
 * type), while cross-type order cleanly puts the strongest match first
 * (`direct hit -> score DESC -> type tie-break`) and demoted cancelled rows last.
 */
function orderFlatSearchItems(items: MentionItem[], query: string): MentionItem[] {
  const q = query.trim().toLowerCase();
  const allPool: MentionItem[] = [];
  const aiPool: MentionItem[] = [];
  const memberPool: MentionItem[] = [];
  const docPool: MentionItem[] = [];
  const projectPool: MentionItem[] = [];
  const issuePool: MentionItem[] = [];
  const cancelled: MentionItem[] = [];

  for (const item of items) {
    if (isDemotedCancelled(item, query)) {
      cancelled.push(item);
    } else if (item.type === "all") {
      allPool.push(item);
    } else if (isAiActor(item)) {
      aiPool.push(item);
    } else if (item.type === "member") {
      memberPool.push(item);
    } else if (item.type === "doc") {
      docPool.push(item);
    } else if (item.type === "project") {
      projectPool.push(item);
    } else {
      issuePool.push(item);
    }
  }

  const sortActorPool = (pool: MentionItem[], runnableFirst: boolean) => {
    if (pool.length <= 1) return;
    pool.sort((a, b) => {
      const pinDiff = Number(isPinnedAboveTruncation(b, query)) - Number(isPinnedAboveTruncation(a, query));
      if (pinDiff !== 0) return pinDiff;
      const scoreDiff = mentionItemScore(b, q) - mentionItemScore(a, q);
      if (scoreDiff !== 0) return scoreDiff;
      if (runnableFirst) {
        const disabledDiff = Number(Boolean(a.disabledReason)) - Number(Boolean(b.disabledReason));
        if (disabledDiff !== 0) return disabledDiff;
      }
      return 0;
    });
  };

  sortActorPool(aiPool, true);
  sortActorPool(memberPool, false);

  // Tie-break order across pools when scores match.
  const pools: Array<{ priority: number; items: MentionItem[]; cursor: number }> = [
    { priority: 0, items: allPool, cursor: 0 },
    { priority: 1, items: aiPool, cursor: 0 },
    { priority: 2, items: memberPool, cursor: 0 },
    { priority: 3, items: docPool, cursor: 0 },
    { priority: 4, items: projectPool, cursor: 0 },
    { priority: 5, items: issuePool, cursor: 0 },
  ].filter((p) => p.items.length > 0);

  const merged: MentionItem[] = [];
  for (;;) {
    let bestPool: (typeof pools)[number] | null = null;
    let bestPinned = -1;
    let bestScore = -1;
    let bestRunnable = -1;

    for (const pool of pools) {
      if (pool.cursor >= pool.items.length) continue;
      const head = pool.items[pool.cursor]!;
      const pinned = isPinnedAboveTruncation(head, query) ? 1 : 0;
      const score = mentionItemScore(head, q);
      const runnable = head.disabledReason ? 0 : 1;

      if (
        !bestPool ||
        pinned > bestPinned ||
        (pinned === bestPinned && score > bestScore) ||
        (pinned === bestPinned && score === bestScore && runnable > bestRunnable) ||
        (pinned === bestPinned &&
          score === bestScore &&
          runnable === bestRunnable &&
          pool.priority < bestPool.priority)
      ) {
        bestPool = pool;
        bestPinned = pinned;
        bestScore = score;
        bestRunnable = runnable;
      }
    }

    if (!bestPool) break;
    merged.push(bestPool.items[bestPool.cursor++]!);
  }

  return cancelled.length > 0 ? [...merged, ...cancelled] : merged;
}

/**
 * Grouping for chat context mode (`mentionMode="context"`):
 * keeps Current page / Recently viewed / Search results clearly separated,
 * with any cancelled items always trailing at the bottom.
 */
function groupContextItems(items: MentionItem[], query: string): MentionGroup[] {
  const current: MentionItem[] = [];
  const recent: MentionItem[] = [];
  const search: MentionItem[] = [];
  const otherLive: MentionItem[] = [];
  const cancelled: MentionItem[] = [];

  for (const item of items) {
    if (isDemotedCancelled(item, query)) {
      cancelled.push(item);
    } else if (item.group === "current") {
      current.push(item);
    } else if (item.group === "recent") {
      recent.push(item);
    } else if (item.group === "search") {
      search.push(item);
    } else {
      otherLive.push(item);
    }
  }

  const groups: MentionGroup[] = [];
  if (current.length > 0) groups.push({ label: "Current", items: current });
  if (recent.length > 0) groups.push({ label: "Recent", items: recent });
  const combinedSearch =
    query.trim() && otherLive.length > 0
      ? [...search, ...orderFlatSearchItems(otherLive, query)]
      : [...search, ...otherLive];
  if (combinedSearch.length > 0) groups.push({ label: "Search", items: combinedSearch });
  if (cancelled.length > 0) groups.push({ label: "Cancelled", items: cancelled });
  return groups;
}

// MentionList — the popup rendered inside the editor

export const MentionList = forwardRef<MentionListRef, MentionListProps>(
  function MentionList({ items, query, command, contextSearch = false }, ref) {
    const { t } = useT("editor");
    const wsId = getCurrentWsId() ?? "";
    const { colorOf: statusColorOf, iconOf: statusIconOf } = useIssueStatuses(wsId);
    const recentIssues = useRecentIssuesStore(selectRecentIssues(wsId || null));
    const recentIssueIds = useMemo(
      () => new Set(recentIssues.map((entry) => entry.id)),
      [recentIssues],
    );
    // Keep previous remote results during consecutive keystrokes (stale-while-revalidate)
    // and filter them synchronously against the latest query so the popup never
    // blanks or collapses mid-typing (MUL-11685).
    const [remoteState, setRemoteState] = useState<{ query: string; items: MentionItem[] }>({
      query: "",
      items: [],
    });
    const [isSearching, setIsSearching] = useState(false);
    const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);
    const normalizedQuery = query.trim();
    const handleRowMouseMove = usePointerHoverGuard();
    // Selection is tracked by item identity within the current raw query scope
    // and resets synchronously whenever the query changes (MUL-3607, MUL-11660).
    const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);

    useEffect(() => {
      const q = normalizedQuery;

      if (!q) {
        setRemoteState({ query: "", items: [] });
        setIsSearching(false);
        return;
      }

      const currentWsId = getCurrentWsId();
      if (!currentWsId) {
        setRemoteState({ query: q, items: [] });
        setIsSearching(false);
        return;
      }

      let cancelled = false;
      const controller = new AbortController();
      setIsSearching(true);

      const runSearch = async () => {
        try {
          // One search failing must not discard the other's results.
          const [issues, projects] = await Promise.allSettled([
            searchIssuesLite({
              q,
              limit: contextSearch ? SERVER_CONTEXT_SEARCH_LIMIT : SERVER_ISSUE_SEARCH_LIMIT,
              include_closed: true,
              signal: controller.signal,
            }),
            searchProjectsLite({
              q,
              limit: SERVER_PROJECT_SEARCH_LIMIT,
              include_closed: true,
              include_archived: true,
              signal: controller.signal,
            }),
          ]);
          if (!cancelled && !controller.signal.aborted) {
            const results = [
              ...(issues.status === "fulfilled" ? issues.value.issues.map(issueToMention) : []),
              ...(projects.status === "fulfilled" ? projects.value.projects.map(projectToMention) : []),
            ];
            setRemoteState({
              query: q,
              items: contextSearch
                ? results.map((item) => ({ ...item, group: "search" as const }))
                : results,
            });
          }
        } catch {
          // Malformed response: drop stale remote items and keep synchronous cache results.
          if (!cancelled && !controller.signal.aborted) {
            setRemoteState({ query: q, items: [] });
          }
        } finally {
          if (!cancelled && !controller.signal.aborted) {
            setIsSearching(false);
          }
        }
      };

      // Local index answers from worker RAM in ~1-3ms and exact identifiers hit
      // a single indexed read on the server — search immediately with 0ms delay.
      const delay =
        isLocalSearchReady() || isLikelyFullIdentifier(q) ? 0 : SERVER_SEARCH_DEBOUNCE_MS;

      if (delay === 0) {
        void runSearch();
        return () => {
          cancelled = true;
          controller.abort();
        };
      }

      const timer = setTimeout(() => {
        void runSearch();
      }, delay);

      return () => {
        cancelled = true;
        clearTimeout(timer);
        controller.abort();
      };
    }, [contextSearch, normalizedQuery]);

    const hasContextGroups = useMemo(
      () =>
        contextSearch ||
        items.some((item) => item.group === "current" || item.group === "recent"),
      [contextSearch, items],
    );

    const {
      orderedItems,
      contextGroups,
      emptyDividerIndex,
      showEmptyObjectHint,
    } = useMemo(() => {
      const currentRemoteItems = !normalizedQuery
        ? []
        : remoteState.query === normalizedQuery
          ? remoteState.items
          : remoteState.items.filter((item) => matchesMentionQuery(item, normalizedQuery));

      if (!normalizedQuery) {
        const demoted = demoteCancelledItems(items, "");
        if (hasContextGroups) {
          const truncated = demoted.slice(0, MAX_ITEMS);
          const groups = groupContextItems(truncated, "");
          return {
            orderedItems: groups.flatMap((g) => g.items),
            contextGroups: groups,
            emptyDividerIndex: null,
            showEmptyObjectHint: false,
          };
        }

        const recency = wsId ? getRecencyMap(wsId) : {};
        const empty = buildEmptyQueryFlatItems(demoted, recency, selectedKey);
        return {
          orderedItems: empty.items,
          contextGroups: null,
          emptyDividerIndex: empty.dividerBeforeIndex,
          showEmptyObjectHint: empty.hasCollaborators,
        };
      }

      // Separate context/people/doc sync items from cached issue/project rows
      // so ranked searchIssuesLite / searchProjectsLite results always lead over
      // unranked list-cache fallbacks (MUL-11002).
      const contextAndPeople: MentionItem[] = [];
      const syncDocs: MentionItem[] = [];
      const cachedResources: MentionItem[] = [];
      for (const item of items) {
        if (item.group === "current" || item.group === "recent") {
          contextAndPeople.push(item);
        } else if (item.type === "doc") {
          syncDocs.push(contextSearch ? { ...item, group: "search" as const } : item);
        } else if (item.type === "issue" || item.type === "project") {
          cachedResources.push(item);
        } else {
          contextAndPeople.push(item);
        }
      }

      const merged = mergeMentionItems(
        contextAndPeople,
        syncDocs,
        currentRemoteItems,
        cachedResources,
      );

      const demoted = demoteCancelledItems(merged, normalizedQuery);
      const boosted = boostMentionIssueRows(demoted, recentIssueIds, normalizedQuery);
      const truncated = truncateMentionItems(boosted, normalizedQuery, selectedKey);

      if (hasContextGroups) {
        const groups = groupContextItems(truncated, normalizedQuery);
        return {
          orderedItems: groups.flatMap((g) => g.items),
          contextGroups: groups,
          emptyDividerIndex: null,
          showEmptyObjectHint: false,
        };
      }

      return {
        orderedItems: orderFlatSearchItems(truncated, normalizedQuery),
        contextGroups: null,
        emptyDividerIndex: null,
        showEmptyObjectHint: false,
      };
    }, [
      contextSearch,
      hasContextGroups,
      items,
      normalizedQuery,
      recentIssueIds,
      remoteState,
      selectedKey,
      wsId,
    ]);

    const selectedIndex = useMemo(() => {
      const firstSelectable = orderedItems.findIndex((item) => !item.disabledReason);
      if (selectedKey === null) return firstSelectable;
      const i = orderedItems.findIndex((it) => mentionItemKey(it) === selectedKey);
      return i === -1 || orderedItems[i]?.disabledReason ? firstSelectable : i;
    }, [orderedItems, selectedKey]);

    useEffect(() => {
      if (selectedIndex >= 0) {
        itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
      }
    }, [selectedIndex]);

    const selectItem = useCallback(
      (item: MentionItem | undefined) => {
        if (!item || item.disabledReason) return;
        const currentWsId = getCurrentWsId();
        if (currentWsId) recordMentionUsage(currentWsId, item);
        command(item);
      },
      [command],
    );

    useImperativeHandle(ref, () => ({
      onKeyDown: ({ event }) => {
        if (isImeComposing(event)) return false;
        const direction = pickerNavigationDirection(event);
        if (direction !== null) {
          if (orderedItems.length === 0) return false;
          const selectableIndexes = orderedItems.flatMap((item, index) =>
            item.disabledReason ? [] : [index],
          );
          if (selectableIndexes.length === 0) return true;
          const current = selectableIndexes.indexOf(selectedIndex);
          const delta = direction === "next" ? 1 : selectableIndexes.length - 1;
          const next =
            selectableIndexes[
              ((current === -1 ? 0 : current) + delta) % selectableIndexes.length
            ]!;
          setSelectedKey(mentionItemKey(orderedItems[next]!));
          return true;
        }
        if (isPickerAcceptKey(event)) {
          if (orderedItems.length === 0) return false;
          if (selectedIndex < 0) return true;
          selectItem(orderedItems[selectedIndex]);
          return true;
        }
        return false;
      },
    }));

    if (orderedItems.length === 0) {
      const isWaitingForServer =
        normalizedQuery !== "" &&
        (isSearching || remoteState.query !== normalizedQuery);

      return (
        <div
          data-mc="editor-menu"
          data-kind="mention"
          className="rounded-menu border border-floating-border bg-popover px-3 py-2 text-caption text-muted-foreground shadow-menu"
        >
          {isWaitingForServer
            ? t(($) => $.mention.searching)
            : t(($) => $.mention.no_results)}
        </div>
      );
    }

    const groupLabel = (label: string): string => {
      if (label === "Current") return t(($) => $.mention.group_current);
      if (label === "Recent") return t(($) => $.mention.group_recent);
      if (label === "Search") return t(($) => $.mention.group_search);
      if (label === "Cancelled") return t(($) => $.mention.group_cancelled);
      return label;
    };

    const renderRow = (item: MentionItem, idx: number): ReactNode => (
      <MentionRow
        key={`${item.type}-${item.id}`}
        item={item}
        query={normalizedQuery}
        statusIcon={item.type === "issue" && item.status ? statusIconOf(item.status) : null}
        statusColor={item.type === "issue" && item.status ? statusColorOf(item.status) : null}
        selected={idx === selectedIndex}
        onHover={(event) => {
          handleRowMouseMove(event, () => {
            if (!item.disabledReason) setSelectedKey(mentionItemKey(item));
          });
        }}
        onSelect={() => selectItem(item)}
        buttonRef={(el) => {
          itemRefs.current[idx] = el;
        }}
      />
    );

    const hasObjectRow = orderedItems.some(
      (item) => item.type === "issue" || item.type === "project" || item.type === "doc",
    );

    let globalIndex = 0;

    return (
      <div
        data-mc="editor-menu"
        data-kind="mention"
        className={cn(
          "flex flex-col overflow-hidden rounded-menu border border-floating-border bg-popover shadow-menu",
          hasContextGroups
            ? "max-h-[min(420px,var(--suggestion-available-height,420px))] w-96 max-w-[calc(100vw-16px)] shadow-floating"
            : cn(
                "max-h-[min(320px,var(--suggestion-available-height,320px))] max-w-[calc(100vw-16px)]",
                normalizedQuery || hasObjectRow ? "w-[360px]" : "w-80",
              ),
        )}
      >
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1">
          {contextGroups ? (
            <div className="flex flex-col gap-px">
              {contextGroups.map((group, groupIndex) => (
                <div key={group.label}>
                  {groupIndex > 0 && (
                    <div role="separator" className="mx-1 my-1 h-px bg-border" />
                  )}
                  <div
                    data-slot="mention-group-heading"
                    className="px-2 pb-0.5 pt-1 text-micro font-medium text-muted-foreground"
                  >
                    {groupLabel(group.label)}
                  </div>
                  {group.items.map((item) => renderRow(item, globalIndex++))}
                </div>
              ))}
            </div>
          ) : (
            <div className="flex flex-col gap-px">
              {orderedItems.map((item, idx) => (
                <Fragment key={`${item.type}-${item.id}`}>
                  {emptyDividerIndex === idx && (
                    <div role="separator" className="mx-1 my-1 h-px bg-border" />
                  )}
                  {renderRow(item, idx)}
                </Fragment>
              ))}
            </div>
          )}
        </div>
        {showEmptyObjectHint && (
          <div
            data-slot="mention-search-hint"
            className="shrink-0 border-t border-border px-2.5 py-1.5 text-micro text-muted-foreground"
          >
            {t(($) => $.mention.search_objects_hint)}
          </div>
        )}
      </div>
    );
  },
);

// MentionRow — Option A unified 32px single-line row

const ROW_BASE_CLASS =
  "flex h-8 w-full items-center gap-2 rounded-menu-item px-2 text-left text-label transition-colors";

function MentionRow({
  item,
  query,
  statusColor,
  statusIcon,
  selected,
  onHover,
  onSelect,
  buttonRef,
}: {
  item: MentionItem;
  query: string;
  statusColor?: string | null;
  statusIcon?: string | null;
  selected: boolean;
  onHover: (event: ReactMouseEvent<HTMLButtonElement>) => void;
  onSelect: () => void;
  buttonRef: (el: HTMLButtonElement | null) => void;
}) {
  const { t } = useT("editor");
  const { t: issuesT } = useT("issues");

  if (item.type === "issue") {
    const isDone = item.statusCategory === "done";
    const isCancelled = item.statusCategory === "closed";
    return (
      <button
        type="button"
        data-selected={selected || undefined}
        ref={buttonRef}
        className={cn(
          ROW_BASE_CLASS,
          selected ? "bg-menu-item-hover text-menu-item-hover-foreground" : "hover:bg-menu-item-hover/60",
          isDone && "opacity-60",
          isCancelled && "opacity-55",
        )}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-5 shrink-0 items-center justify-center">
          {item.status ? (
            <StatusIcon
              status={item.status}
              category={item.statusCategory}
              color={statusColor}
              icon={statusIcon}
              className="size-3.5"
            />
          ) : (
            <ListTodo className="size-3.5 text-muted-foreground" />
          )}
        </span>
        <span
          data-slot="mention-label"
          className="shrink-0 font-mono text-caption tabular-nums text-muted-foreground"
        >
          <MentionHighlight text={item.label} query={query} />
        </span>
        {item.description && (
          <span
            className={cn(
              "min-w-0 flex-1 truncate text-foreground",
              isCancelled && "line-through",
            )}
          >
            <MentionHighlight text={item.description} query={query} />
          </span>
        )}
      </button>
    );
  }

  if (item.type === "project") {
    const isCancelled = item.projectStatus === "cancelled";
    return (
      <button
        type="button"
        data-selected={selected || undefined}
        ref={buttonRef}
        className={cn(
          ROW_BASE_CLASS,
          selected ? "bg-menu-item-hover text-menu-item-hover-foreground" : "hover:bg-menu-item-hover/60",
          isCancelled && "opacity-55",
        )}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-5 shrink-0 items-center justify-center">
          <ProjectIcon project={{ icon: item.icon ?? null }} size="sm" />
        </span>
        <span
          data-slot="mention-label"
          className={cn(
            "min-w-0 flex-1 truncate font-medium text-foreground",
            isCancelled && "line-through",
          )}
        >
          <MentionHighlight text={item.label} query={query} />
        </span>
        {item.projectArchived && <ArchivedProjectTag />}
        <span className="ml-auto shrink-0 text-micro text-muted-foreground">
          {t(($) => $.mention.project_badge)}
        </span>
      </button>
    );
  }

  if (item.type === "doc") {
    return (
      <button
        type="button"
        data-selected={selected || undefined}
        ref={buttonRef}
        className={cn(
          ROW_BASE_CLASS,
          selected ? "bg-menu-item-hover text-menu-item-hover-foreground" : "hover:bg-menu-item-hover/60",
        )}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-5 shrink-0 items-center justify-center">
          <FileText className="size-3.5 text-muted-foreground" />
        </span>
        <span
          data-slot="mention-label"
          className="min-w-0 flex-1 truncate font-medium text-foreground"
        >
          <MentionHighlight text={item.label} query={query} />
        </span>
        <span className="ml-auto shrink-0 text-micro text-muted-foreground">
          {t(($) => $.mention.doc_badge)}
        </span>
      </button>
    );
  }

  const disabledMessage = item.disabledReason
    ? blockedReasonLabel(item.disabledReason, issuesT)
    : null;
  const labelText =
    item.type === "all" ? t(($) => $.mention.all_members) : item.label;
  const button = (
    <button
      type="button"
      data-selected={selected || undefined}
      ref={buttonRef}
      aria-disabled={disabledMessage ? true : undefined}
      aria-label={disabledMessage ? `${item.label}: ${disabledMessage}` : undefined}
      className={cn(
        ROW_BASE_CLASS,
        selected
          ? "bg-menu-item-hover text-menu-item-hover-foreground"
          : disabledMessage
            ? ""
            : "hover:bg-menu-item-hover/60",
        disabledMessage && "cursor-not-allowed opacity-50",
      )}
      onMouseDown={(e) => e.preventDefault()}
      onMouseMove={onHover}
      onClick={onSelect}
    >
      {item.type === "all" ? (
        <span className="flex size-5 shrink-0 items-center justify-center">
          <Users className="size-3.5 text-muted-foreground" />
        </span>
      ) : (
        <ActorAvatar
          actorType={item.type}
          actorId={item.id}
          size="sm"
          showStatusDot
          profileLink={false}
        />
      )}
      <span
        data-slot="mention-label"
        className="min-w-0 flex-1 truncate font-medium text-foreground"
      >
        <MentionHighlight text={labelText} query={query} />
      </span>
      {item.type === "agent" && (
        <span className="ml-auto shrink-0 text-micro text-muted-foreground">
          {t(($) => $.mention.agent_badge)}
        </span>
      )}
      {item.type === "squad" && (
        <span className="ml-auto shrink-0 text-micro text-muted-foreground">
          {t(($) => $.mention.squad_badge)}
        </span>
      )}
    </button>
  );

  if (!disabledMessage) return button;

  return (
    <Tooltip>
      <TooltipTrigger render={button} />
      <TooltipContent side="top" className="max-w-72 text-caption">
        {disabledMessage}
      </TooltipContent>
    </Tooltip>
  );
}

// Suggestion config factory

function issueToMention(
  i: Pick<Issue, "id" | "identifier" | "title" | "status"> &
    Partial<Pick<Issue, "status_category">> &
    Partial<Pick<SearchIssueResult, "match_source">>,
): MentionItem {
  return {
    id: i.id,
    label: i.identifier,
    type: "issue" as const,
    description: i.title,
    status: i.status as IssueStatus,
    statusCategory: issueStatusCategory(i) ?? undefined,
    matchSource: i.match_source,
  };
}

function boostMentionIssueRows(
  items: MentionItem[],
  recentIssueIds: ReadonlySet<string>,
  query: string,
): MentionItem[] {
  if (recentIssueIds.size === 0 || !query) return items;
  const boostBucket = (predicate: (item: MentionItem) => boolean, list: MentionItem[]): MentionItem[] => {
    const indexes: number[] = [];
    const subset: MentionItem[] = [];
    list.forEach((item, index) => {
      if (predicate(item)) {
        indexes.push(index);
        subset.push(item);
      }
    });
    if (subset.length <= 1) return list;
    const boosted = boostRecentlyVisitedIssues(subset, recentIssueIds, query);
    if (boosted === subset) return list;
    const next = [...list];
    indexes.forEach((slot, i) => {
      next[slot] = boosted[i]!;
    });
    return next;
  };
  let out = boostBucket(
    (item) => item.type === "issue" && !item.group && !isDemotedCancelled(item, query),
    items,
  );
  out = boostBucket(
    (item) => item.type === "issue" && item.group === "search" && !isDemotedCancelled(item, query),
    out,
  );
  return out;
}

function projectToMention(p: {
  id: string;
  title: string;
  description?: string | null;
  icon?: string | null;
  status?: ProjectStatus;
  archived_at?: string | null;
}): MentionItem {
  return {
    id: p.id,
    label: p.title,
    type: "project" as const,
    description: p.description ?? undefined,
    icon: p.icon ?? null,
    projectStatus: p.status,
    projectArchived: !!p.archived_at,
  };
}

/**
 * Docs a mention query offers: title matches (substring or pinyin), or the most
 * recently updated docs before anything is typed. Untitled docs and private
 * docs are skipped — private drafts should not be suggested into shared
 * issues or team docs.
 */
export function matchDocMentions(
  docs: readonly Pick<DocSummary, "id" | "title" | "updatedAt" | "visibility">[],
  query: string,
  options?: {
    recency?: Record<string, number>;
    recentDocIds?: ReadonlySet<string>;
  },
): MentionItem[] {
  const q = query.trim().toLowerCase();
  const titled = docs.filter(
    (d) => d.title.trim() !== "" && d.visibility !== "private",
  );
  const picked = q
    ? titled
        .filter((d) => d.title.toLowerCase().includes(q) || matchesPinyin(d.title, q))
        .map((d) => ({
          doc: d,
          score: withRecentVisitBonus(
            scoreText(d.title, q),
            options?.recentDocIds?.has(d.id) ?? false,
          ),
          mentionedAt: options?.recency?.[`doc:${d.id}`] ?? 0,
        }))
        .sort(
          (a, b) =>
            b.score - a.score ||
            b.mentionedAt - a.mentionedAt ||
            b.doc.updatedAt.localeCompare(a.doc.updatedAt),
        )
        .slice(0, MATCHED_DOC_ITEMS)
        .map((entry) => entry.doc)
    : [...titled]
        .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
        .slice(0, RECENT_DOC_ITEMS);
  return picked.map((d) => ({ id: d.id, label: d.title, type: "doc" as const }));
}

function isMentionBoundary(doc: ProseMirrorNode, pos: number): boolean {
  if (pos <= 0) return true;
  return isMentionBoundaryAfter(doc.textBetween(Math.max(0, pos - 2), pos, "\n", "\n"));
}

function matchesMentionQuery(item: MentionItem, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  if (item.type === "issue") {
    return (
      item.label.toLowerCase().includes(q) ||
      item.description?.toLowerCase().includes(q) === true ||
      (item.description ? matchesPinyin(item.description, q) : false)
    );
  }
  return (
    item.label.toLowerCase().includes(q) ||
    matchesPinyin(item.label, q)
  );
}

interface MentionSuggestionOptions {
  mode?: "default" | "context";
  getContextItems?: () => MentionItem[];
  /** Leave guests out of the member list, where the mention leads somewhere they cannot open. */
  hideGuests?: boolean;
  /** Leave squads out, where a squad cannot be asked (doc discussions). */
  hideSquads?: boolean;
}

export function createMentionSuggestion(
  qc: QueryClient,
  options: MentionSuggestionOptions = {},
): Omit<SuggestionOptions<MentionItem>, "editor"> {
  const pluginKey = new PluginKey("mentionSuggestion");

  function isCurrentUserGuest(wsId: string): boolean {
    const members: MemberWithUser[] = qc.getQueryData(workspaceKeys.members(wsId)) ?? [];
    const userId = useAuthStore.getState().user?.id ?? null;
    const myRole = members.find((m) => m.user_id === userId)?.role ?? null;
    return myRole === "guest";
  }

  function buildSyncItems(query: string): MentionItem[] {
    const wsId = getCurrentWsId();
    if (!wsId) return [];

    const members: MemberWithUser[] = qc.getQueryData(workspaceKeys.members(wsId)) ?? [];
    const agents: Agent[] = qc.getQueryData(workspaceKeys.agents(wsId)) ?? [];
    const squads: Squad[] = qc.getQueryData(workspaceKeys.squads(wsId)) ?? [];
    const listQueries = qc.getQueriesData<ListIssuesCache>({ queryKey: issueKeys.list(wsId) });
    const cachedResponse = listQueries[0]?.[1];
    const cachedIssues: Issue[] = cachedResponse ? flattenIssueBuckets(cachedResponse) : [];

    const userId = useAuthStore.getState().user?.id ?? null;
    const myRole = members.find((m) => m.user_id === userId)?.role ?? null;
    const guest = myRole === "guest";

    const q = query.toLowerCase();

    const allItem: MentionItem[] =
      !guest && ("all members".includes(q) || "all".includes(q))
        ? [{ id: "all", label: "All members", type: "all" as const }]
        : [];

    const memberItems: MentionItem[] = members
      .filter((m) => !(options.hideGuests && m.role === "guest"))
      .filter((m) => m.name.toLowerCase().includes(q) || matchesPinyin(m.name, q))
      .map((m) => ({
        id: m.user_id,
        label: m.name,
        type: "member" as const,
      }));

    const agentItems: MentionItem[] = agents
      .filter(
        (a) =>
          !guest &&
          !a.archived_at &&
          (a.name.toLowerCase().includes(q) || matchesPinyin(a.name, q)) &&
          canAssignAgentToIssue(a, { userId, role: myRole }).allowed,
      )
      .map((a) => ({
        id: a.id,
        label: a.name,
        type: "agent" as const,
        disabledReason: isAgentRuntimeBound(a)
          ? undefined
          : ("agent_runtime_required" as const),
      }));
    const activeAgentRuntimeBinding = new Map(
      agents
        .filter((agent) => !agent.archived_at)
        .map((agent) => [agent.id, isAgentRuntimeBound(agent)]),
    );

    const squadItems: MentionItem[] = squads
      .filter(
        (s) =>
          !guest &&
          !options.hideSquads &&
          !s.archived_at &&
          (s.name.toLowerCase().includes(q) || matchesPinyin(s.name, q)),
      )
      .map((s) => ({
        id: s.id,
        label: s.name,
        type: "squad" as const,
        disabledReason:
          activeAgentRuntimeBinding.get(s.leader_id) === false
            ? ("agent_runtime_required" as const)
            : undefined,
      }));

    const recency = getRecencyMap(wsId);
    const rankedAiItems = sortUserItemsByRecency(
      [...agentItems, ...squadItems],
      recency,
      { runnableFirst: true },
    );
    const rankedMemberItems = sortUserItemsByRecency(memberItems, recency);

    const trimmedQ = q.trim();
    const issueItems: MentionItem[] = cachedIssues
      .filter(
        (i) =>
          !trimmedQ ||
          i.identifier.toLowerCase().includes(trimmedQ) ||
          i.title.toLowerCase().includes(trimmedQ) ||
          matchesPinyin(i.title, trimmedQ),
      )
      .map((issue) => ({
        issue,
        direct: trimmedQ ? Number(isIssueDirectHit(issue, trimmedQ)) : 0,
        score: trimmedQ ? scoreText(issue.title, trimmedQ) : 0,
        time: issue.last_activity_at ?? issue.updated_at ?? "",
      }))
      .sort((a, b) => {
        if (trimmedQ) {
          if (b.direct !== a.direct) return b.direct - a.direct;
          if (b.score !== a.score) return b.score - a.score;
        }
        return b.time.localeCompare(a.time);
      })
      .map((entry) => issueToMention(entry.issue));

    const cachedProjects =
      qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId))?.projects ?? [];
    const projectItems: MentionItem[] = cachedProjects
      .filter(
        (p) =>
          !p.archived_at &&
          (p.title.toLowerCase().includes(q) || matchesPinyin(p.title, q)),
      )
      .map(projectToMention);

    // Guests cannot access /api/docs (MUL-9420): skip doc prefetch and listing for them.
    let docItems: MentionItem[] = [];
    if (!guest) {
      const docTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      if (!docTree) void qc.prefetchQuery(docTreeOptions(wsId));
      const recentDocIds = getRecentDocIdSet(wsId);
      docItems = matchDocMentions(docTree?.docs ?? [], query, { recency, recentDocIds });
    }

    return [...allItem, ...rankedAiItems, ...rankedMemberItems, ...docItems, ...projectItems, ...issueItems];
  }

  function withCachedDocs(items: MentionItem[], query: string): MentionItem[] {
    const wsId = getCurrentWsId();
    if (!wsId || isCurrentUserGuest(wsId)) return items;
    const docTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
    if (!docTree) return items;
    const listed = new Set(items.filter((item) => item.type === "doc").map((item) => item.id));
    const fresh = matchDocMentions(docTree.docs, query, {
      recency: getRecencyMap(wsId),
      recentDocIds: getRecentDocIdSet(wsId),
    }).filter((doc) => !listed.has(doc.id));
    return fresh.length > 0 ? [...items, ...fresh] : items;
  }

  return {
    pluginKey,
    allowSpaces: true,
    allowedPrefixes: null,
    shouldShow: ({ editor, range, transaction }) =>
      isTriggerArmedAt(editor, range.from) &&
      isMentionBoundary(transaction.doc, range.from),
    items: ({ query }) => {
      if (options.mode === "context") {
        const normalizedQuery = query.trim();
        const contextItems = (options.getContextItems?.() ?? []).filter((item) =>
          matchesMentionQuery(item, query),
        );
        if (!normalizedQuery) return contextItems;
        return mergeMentionItems(contextItems, buildSyncItems(query));
      }
      return buildSyncItems(query);
    },

    render: createSuggestionPopupRender<MentionItem, MentionItem, MentionListRef, MentionListProps>({
      pluginKey,
      component: MentionList,
      subscribe: (refresh) => {
        const wsId = getCurrentWsId();
        const cache = qc.getQueryCache?.();
        if (!wsId || !cache) return () => {};
        const treeKey = JSON.stringify(docKeys.tree(wsId));
        return cache.subscribe((event) => {
          if (event.type === "updated" && JSON.stringify(event.query.queryKey) === treeKey) refresh();
        });
      },
      getProps: (props) => ({
        items: withCachedDocs(props.items, props.query),
        query: props.query,
        command: props.command,
        contextSearch: options.mode === "context",
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}
