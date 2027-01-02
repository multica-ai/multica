"use client";

import {
  forwardRef,
  Fragment,
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
} from "react";
import { useQuery, useQueries, type QueryClient } from "@tanstack/react-query";
import { getCurrentWsId } from "@multica/core/platform";
import {
  flattenIssueBuckets,
  issueKeys,
  issueTasksOptions,
} from "@multica/core/issues/queries";
import {
  selectRecentIssues,
  useRecentIssuesStore,
} from "@multica/core/issues/stores";
import { runtimeKeys, runtimeListOptions } from "@multica/core/runtimes/queries";
import { issueStatusCategory } from "@multica/core/issues";
import { isBuiltInIssueStatus } from "@multica/core/issue-statuses";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  agentListOptions,
  memberListOptions,
  squadListOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { docKeys, docTreeOptions } from "@multica/core/docs";
import { useAuthStore } from "@multica/core/auth";
import {
  agentEffectiveRuntimeId as agentListRuntimeId,
  isAgentRuntimeBound,
  resolveAgentRuntimeProvider,
  useAgentPresenceDetail,
} from "@multica/core/agents";
import { useCurrentWorkspace } from "@multica/core/paths";
import { canAssignAgentToIssue } from "@multica/core/permissions";
import { runtimeDisplayName } from "@multica/core/runtimes";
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
  Agent,
  AgentRuntime,
  AgentTask,
  DocSummary,
  DocTree,
  Issue,
  IssueStatus,
  IssueStatusCategory,
  ListIssuesCache,
  ListProjectsResponse,
  MemberRole,
  MemberWithUser,
  ProjectStatus,
  SearchIssueResult,
  Squad,
} from "@multica/core/types";
import { PROJECT_STATUS_CONFIG } from "@multica/core/projects/config";
import { STATUS_CONFIG } from "@multica/core/issues/config";
import { FileText, ListTodo, Lock, Users } from "@multica/ui/icons";
import { ActorAvatar } from "../../common/actor-avatar";
import { StatusIcon } from "../../issues/components/status-icon";
import { ProjectIcon } from "../../projects/components/project-icon";
import { ArchivedProjectTag } from "../../projects/components/project-archive";
import { runtimeOwnerDisplayName } from "../../runtimes/components/runtime-identity";
import { AgentRuntimeHoverCard } from "../../agents/components/agent-runtime-hover";
import { useT } from "../../i18n";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { AVATAR_SIZE_PX } from "@multica/ui/lib/avatar-size";
import { cn } from "@multica/ui/lib/utils";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import {
  getRecencyMap,
  recordMentionUsage,
  sortUserItemsByRecency,
} from "./mention-recency";
import { isPinyinQuery, matchesPinyinForObject } from "./pinyin-match";
import {
  isExactIssueQuery,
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
import {
  isRuntimeDefaultModelLabel,
  resolveRuntimeModelDisplayLabel,
} from "../../agents/runtime-model-label";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";
import { blockedReasonLabel } from "../../issues/blocked-trigger-copy";
import { stripMentionMarkdown } from "../../issues/utils/strip-mention-markdown";
import { scoreText } from "../../search/matching";
import {
  boostRecentlyVisitedIssues,
  getRecentDocIdSet,
  withRecentVisitBonus,
} from "../../search/recent-boost";
import {
  mentionCliFilterTokens,
  mentionCliFromProvider,
  mentionCliTagLabel,
  MentionCliTextTag,
  type MentionCli,
} from "./mention-cli-brand";
import {
  MentionAvatarBadge,
  mentionPresenceState,
  type MentionPresenceState,
} from "./mention-avatar-badge";

// Types

export interface MentionItem {
  id: string;
  label: string;
  type: "member" | "agent" | "squad" | "issue" | "project" | "doc" | "all";
  /** Optional grouping hint for injected context or issue runtime rows. */
  group?:
    | "current"
    | "recent"
    | "search"
    | "issue_runtime"
    | "requester_runtime";
  /** Runtime-aware agent section. Distinguishes duplicate rows for the same agent. */
  agentRuntimeGroup?: "issue" | "requester";
  /** The current-task run this row continues; sticky routing pins to it. */
  sourceTaskId?: string;
  /** Payload mode to send when this selected row should switch runtime ownership. */
  runtimeOriginatorMode?: "sticky" | "requester";
  /** Resolved runtime owner / execution member user ID for multi-user grouping. */
  runtimeOwnerUserId?: string;
  /** Runtime display data for smart runtime agent rows. */
  runtime?: AgentRuntime | null;
  runtimeId?: string;
  shareRuntime?: boolean;
  runtimeOwner?: MemberWithUser | null;
  /**
   * Owner display name resolved once at item-build time. Runtime rows set it
   * even when the run's machine is absent from the viewer's own runtime list,
   * where the runtime-object path in the renderer cannot produce a name.
   */
  ownerLabel?: string;
  runtimeModelLabel?: string;
  /** Optional label persisted into the mention node after selecting a row. */
  insertLabel?: string;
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
  /**
   * The viewer's own private doc. The picker shows its title, but anything
   * written into content must use a neutral label: the text around the link
   * may be read by people who cannot open the doc.
   */
  privateDoc?: boolean;
  /** Present when the target should remain discoverable but cannot be selected. */
  disabledReason?: "agent_runtime_required" | "agent_disabled";
  /**
   * Archived agents stay visible in the current-task bucket as history but
   * cannot be mentioned. Drives the disabled presence shape (hollow dot +
   * slash, dimmed row, "Archived" tag) regardless of what presence data says.
   */
  agentArchived?: boolean;
  /** Resolved CLI brand identity for agent rows (corner badge + side tag). */
  cli?: MentionCli;
  /** Raw runtime provider slug backing `cli` ("claude", "codex", "kimi", ...). */
  cliProvider?: string | null;
  /** Runtime host display name for the agent sub-line. */
  runtimeHost?: string;
  /** Workspace role of a member row. */
  memberRole?: MemberRole;
  /**
   * Single side tag a member row renders, resolved by priority:
   * initiator > owner > admin > none.
   */
  memberTag?: "trigger" | "owner" | "admin" | null;
  /** Squad size (member count) for the squad sub-line. */
  squadSize?: number | null;
}

interface MentionListProps {
  items: MentionItem[];
  query: string;
  command: (item: MentionItem) => void;
  /** Chat context picker: fewer server issues, all server matches under "Search". */
  contextSearch?: boolean;
  /**
   * The editor's contenteditable while the combobox pattern is stamped on it —
   * this list owns the highlight, so it keeps aria-activedescendant in sync.
   */
  editorDom?: HTMLElement | null;
  taskState?: {
    loading: boolean;
    error: boolean;
    retry: () => void;
  };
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
const RECENT_MENTION_LIMIT = 3;
const EMPTY_QUERY_AGENT_QUOTA = 4;
const RESERVED_AGENT_SLOTS = 4;
const RESERVED_MEMBER_SLOTS = 4;
const RESERVED_ISSUE_SLOTS = 5;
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

function isRecentMentionCandidate(item: MentionItem): boolean {
  return (
    !item.group &&
    !item.disabledReason &&
    (item.type === "member" || item.type === "agent" || item.type === "squad")
  );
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

function isExplicitAllQuery(item: MentionItem, q: string): boolean {
  return (
    q === "all" ||
    q === "all members" ||
    item.label.trim().toLowerCase() === q
  );
}

function mentionItemKey(item: MentionItem): string {
  if (item.type === "agent" && item.agentRuntimeGroup) {
    const scope =
      item.runtimeOwnerUserId ||
      item.runtimeId ||
      item.runtime?.id ||
      "";
    return scope
      ? `${item.type}:${item.id}:${item.agentRuntimeGroup}:${scope}`
      : `${item.type}:${item.id}:${item.agentRuntimeGroup}`;
  }
  return `${item.type}:${item.id}`;
}

function mentionItemScore(item: MentionItem, q: string): number {
  if (!q) return 0;
  if (item.type === "all") {
    // Explicit `@all` / `@all members` wins; non-explicit prefixes like `@a` or
    // `@al` score strictly below every specific collaborator match (substring 40,
    // pinyin 30, fuzzy 12-24) so pressing Enter never accidentally broadcasts.
    return isExplicitAllQuery(item, q) ? 100 : 1;
  }
  if (item.type === "issue") {
    if (isIssueDirectHit({ identifier: item.label, title: item.description }, q))
      return 100;
    const idLower = item.label.toLowerCase();
    const idScore = idLower.startsWith(q) ? 85 : idLower.includes(q) ? 70 : 0;
    return Math.max(
      idScore,
      scoreText(item.description ?? "", q),
      SERVER_ONLY_SCORE,
    );
  }
  if (item.type === "project") {
    return Math.max(scoreText(item.label, q), SERVER_ONLY_SCORE);
  }
  const baseScore = scoreText(item.label, q);
  if (item.type === "agent" && baseScore === 0) {
    const tokens = mentionCliFilterTokens(item.cli ?? "unknown", item.cliProvider);
    if (tokens.some((token) => token === q)) return 80;
    if (tokens.some((token) => token.startsWith(q))) return 60;
    if (tokens.some((token) => token.includes(q))) return 40;
  }
  return baseScore;
}

/**
 * Deduplicate agents by `(agent_id, runtime_id)` with priority:
 * current task (`issue_runtime`) -> my runtimes (`requester_runtime`) ->
 * standard workspace agents. Rows resolving to different runtimes stay
 * distinct so both the task's runtime and the caller's personal runtime
 * remain selectable (using `runtimeId` before `runtime?.id` so a foreign task
 * runtime absent from the viewer's list never collides with an unresolved row).
 */
function deduplicateRuntimeAgents(items: MentionItem[]): {
  issueRuntime: MentionItem[];
  requesterRuntime: MentionItem[];
  rest: MentionItem[];
} {
  const seenRuntimeKeys = new Set<string>();
  const claimAgent = (item: MentionItem): boolean => {
    if (item.type !== "agent") return true;
    const runtimeScope =
      item.runtimeId ||
      item.runtime?.id ||
      (item.runtimeOwnerUserId ? `owner:${item.runtimeOwnerUserId}` : "none");
    const key = `${item.id}:${runtimeScope}`;
    if (seenRuntimeKeys.has(key)) return false;
    seenRuntimeKeys.add(key);
    return true;
  };

  const issueRuntime: MentionItem[] = [];
  const requesterRuntime: MentionItem[] = [];
  const rest: MentionItem[] = [];

  for (const item of items) {
    if (item.type === "agent" && item.group === "issue_runtime") {
      if (claimAgent(item)) issueRuntime.push(item);
    }
  }
  for (const item of items) {
    if (item.type === "agent" && item.group === "requester_runtime") {
      if (claimAgent(item)) requesterRuntime.push(item);
    }
  }
  for (const item of items) {
    if (
      item.type === "agent" &&
      (item.group === "issue_runtime" || item.group === "requester_runtime")
    ) {
      continue;
    }
    if (item.type === "agent") {
      if (claimAgent(item)) rest.push(item);
    } else {
      rest.push(item);
    }
  }

  return { issueRuntime, requesterRuntime, rest };
}

/**
 * Lifecycle tier for ranking:
 * - 0: active / live items (plus direct hits, which are always exempt)
 * - 1: done issues and completed projects
 * - 2: cancelled issues/projects and archived projects
 */
function lifecycleTier(item: MentionItem, query: string): 0 | 1 | 2 {
  if (isPinnedAboveTruncation(item, query)) return 0;
  if (item.type === "issue") {
    if (item.statusCategory === "closed") return 2;
    if (item.statusCategory === "done") return 1;
    return 0;
  }
  if (item.type === "project") {
    if (item.projectStatus === "cancelled" || item.projectArchived) return 2;
    if (item.projectStatus === "completed") return 1;
    return 0;
  }
  return 0;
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
    return isExplicitAllQuery(item, q);
  }
  return false;
}

/**
 * Stable partition applied BEFORE MAX_ITEMS truncation (used by context mode):
 *   pinned (curated context + direct hits) -> active -> done -> cancelled
 */
function demoteByLifecycle(items: MentionItem[], query: string): MentionItem[] {
  const pinned: MentionItem[] = [];
  const active: MentionItem[] = [];
  const done: MentionItem[] = [];
  const cancelled: MentionItem[] = [];

  for (const item of items) {
    if (isPinnedAboveTruncation(item, query)) {
      pinned.push(item);
    } else {
      const tier = lifecycleTier(item, query);
      if (tier === 2) cancelled.push(item);
      else if (tier === 1) done.push(item);
      else active.push(item);
    }
  }

  return pinned.length > 0 || done.length > 0 || cancelled.length > 0
    ? [...pinned, ...active, ...done, ...cancelled]
    : items;
}

/**
 * Prepares the Option A empty-query collaborator list:
 * - Cross-type recent mentions (up to 3 runnable agents, squads, or members)
 *   stay at the top without section headers so `@` + Enter repeats the last
 *   collaborator you mentioned.
 * - Remaining AI actors (respecting EMPTY_QUERY_AGENT_QUOTA across total AI
 *   actors) appear next, separated from human members + `@all` by a 1px
 *   hairline divider.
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
  dividerBeforeIndexes: number[];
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
    return { items: kept, dividerBeforeIndexes: [], hasCollaborators: false };
  }

  // 1. Cross-type recency: most recently mentioned runnable collaborators first
  //    (never includes `@all` or runtime-unbound agents).
  const recentPicked = collaborators
    .filter(
      (item) =>
        isRecentMentionCandidate(item) && (recency[mentionItemKey(item)] ?? 0) > 0,
    )
    .sort(
      (a, b) =>
        (recency[mentionItemKey(b)] ?? 0) - (recency[mentionItemKey(a)] ?? 0),
    )
    .slice(0, RECENT_MENTION_LIMIT);
  const recentKeys = new Set(recentPicked.map(mentionItemKey));

  // 2. Remaining AI actors, keeping total AI count within EMPTY_QUERY_AGENT_QUOTA
  //    so large agent rosters never crowd out members.
  const recentAiCount = recentPicked.filter(isAiActor).length;
  const remainingAiQuota = Math.max(0, EMPTY_QUERY_AGENT_QUOTA - recentAiCount);
  const aiPool = sortUserItemsByRecency(
    collaborators.filter(
      (item) => isAiActor(item) && !recentKeys.has(mentionItemKey(item)),
    ),
    recency,
    { runnableFirst: true },
  );
  const runnableAi = aiPool.filter((item) => !item.disabledReason);
  const disabledAi = aiPool.filter((item) => Boolean(item.disabledReason));
  const pickedAi = [...runnableAi, ...disabledAi].slice(0, remainingAiQuota);

  // 3. Remaining human members + `@all` at the bottom.
  const memberPool = sortUserItemsByRecency(
    collaborators.filter(
      (item) => item.type === "member" && !recentKeys.has(mentionItemKey(item)),
    ),
    recency,
  );
  const allRows = collaborators.filter((item) => item.type === "all");
  const humanBudget = Math.max(0, MAX_ITEMS - recentPicked.length - pickedAi.length);
  const pickedHuman =
    memberPool.length + allRows.length <= humanBudget
      ? [...memberPool, ...allRows]
      : [
          ...memberPool.slice(0, Math.max(0, humanBudget - allRows.length)),
          ...allRows.slice(0, humanBudget),
        ];

  const ordered = [...recentPicked, ...pickedAi, ...pickedHuman];
  if (selectedKey && !ordered.some((item) => mentionItemKey(item) === selectedKey)) {
    const selected = collaborators.find(
      (item) => mentionItemKey(item) === selectedKey,
    );
    if (selected) {
      if (ordered.length >= MAX_ITEMS && ordered.length > 0) {
        ordered[ordered.length - 1] = selected;
      } else {
        ordered.push(selected);
      }
    }
  }

  const dividerBeforeIndexes: number[] = [];
  if (recentPicked.length > 0 && (pickedAi.length > 0 || pickedHuman.length > 0)) {
    dividerBeforeIndexes.push(recentPicked.length);
  }
  if (pickedAi.length > 0 && pickedHuman.length > 0) {
    dividerBeforeIndexes.push(recentPicked.length + pickedAi.length);
  }
  return { items: ordered, dividerBeforeIndexes, hasCollaborators: true };
}

/**
 * Cuts a ranked non-empty search list to MAX_ITEMS independently of `selectedKey`,
 * preserving direct hits first, allocating round-robin per-pool reservations
 * across active entity types (so no single large pool starves others), then
 * filling the remaining slots in ranked order. Only swaps out the single
 * lowest-priority row if a late async result would displace an already-highlighted
 * `selectedKey` (MUL-11155).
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
      items: items.filter(
        (item) => item.type === "issue" && lifecycleTier(item, query) === 0,
      ),
      cap: RESERVED_ISSUE_SLOTS,
      taken: 0,
      cursor: 0,
    },
    {
      items: items.filter(
        (item) => item.type === "project" && lifecycleTier(item, query) === 0,
      ),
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
      items: items.filter(
        (item) => !item.group && isAiActor(item) && !item.disabledReason,
      ),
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

function mergeTierFlatSearchItems(
  items: MentionItem[],
  query: string,
  rerankStaleResources: boolean,
): MentionItem[] {
  if (items.length <= 1) return items;
  const q = query.trim().toLowerCase();
  const aiPool: MentionItem[] = [];
  const memberPool: MentionItem[] = [];
  const docPool: MentionItem[] = [];
  const projectPool: MentionItem[] = [];
  const issuePool: MentionItem[] = [];
  const allPool: MentionItem[] = [];

  for (const item of items) {
    if (item.type === "all") allPool.push(item);
    else if (isAiActor(item)) aiPool.push(item);
    else if (item.type === "member") memberPool.push(item);
    else if (item.type === "doc") docPool.push(item);
    else if (item.type === "project") projectPool.push(item);
    else issuePool.push(item);
  }

  const sortPool = (pool: MentionItem[], runnableFirst: boolean) => {
    if (pool.length <= 1) return;
    pool.sort((a, b) => {
      const pinDiff =
        Number(isPinnedAboveTruncation(b, query)) -
        Number(isPinnedAboveTruncation(a, query));
      if (pinDiff !== 0) return pinDiff;
      const scoreDiff = mentionItemScore(b, q) - mentionItemScore(a, q);
      if (scoreDiff !== 0) return scoreDiff;
      if (runnableFirst) {
        const disabledDiff =
          Number(Boolean(a.disabledReason)) - Number(Boolean(b.disabledReason));
        if (disabledDiff !== 0) return disabledDiff;
      }
      return 0;
    });
  };

  sortPool(aiPool, true);
  sortPool(memberPool, false);

  // Within issue/project pools: always pin direct hits ahead of non-direct hits;
  // when remote results are stale from a prior query, re-score against the
  // current query so an exact identifier/prefix match moves ahead immediately.
  const sortResourcePool = (pool: MentionItem[]) => {
    if (pool.length <= 1) return;
    pool.sort((a, b) => {
      const pinDiff =
        Number(isPinnedAboveTruncation(b, query)) -
        Number(isPinnedAboveTruncation(a, query));
      if (pinDiff !== 0) return pinDiff;
      if (rerankStaleResources) {
        return mentionItemScore(b, q) - mentionItemScore(a, q);
      }
      return 0;
    });
  };
  sortResourcePool(docPool);
  sortResourcePool(issuePool);
  sortResourcePool(projectPool);

  // Specific collaborators always beat `@all` on non-explicit prefix ties;
  // explicit `@all` is pinned (`pinned = 1`, score `100`) so it still leads.
  const pools: Array<{ priority: number; items: MentionItem[]; cursor: number }> = [
    { priority: 0, items: aiPool, cursor: 0 },
    { priority: 1, items: memberPool, cursor: 0 },
    { priority: 2, items: docPool, cursor: 0 },
    { priority: 3, items: projectPool, cursor: 0 },
    { priority: 4, items: issuePool, cursor: 0 },
    { priority: 5, items: allPool, cursor: 0 },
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

  return merged;
}

/**
 * K-way relevance merge for Option A's flat non-empty search list.
 *
 * Partitions candidates into lifecycle tiers (`active/direct -> done -> cancelled`)
 * and merges across entity pools within each tier so the strongest active match
 * always ranks ahead of completed/cancelled work and ahead of weaker substring
 * hits from other types — applied BEFORE MAX_ITEMS truncation.
 */
function orderFlatSearchItems(
  items: MentionItem[],
  query: string,
  options?: { rerankStaleResources?: boolean },
): MentionItem[] {
  const tier0: MentionItem[] = [];
  const tier1: MentionItem[] = [];
  const tier2: MentionItem[] = [];

  for (const item of items) {
    const tier = lifecycleTier(item, query);
    if (tier === 0) tier0.push(item);
    else if (tier === 1) tier1.push(item);
    else tier2.push(item);
  }

  const rerank = options?.rerankStaleResources ?? false;
  return [
    ...mergeTierFlatSearchItems(tier0, query, rerank),
    ...mergeTierFlatSearchItems(tier1, query, rerank),
    ...mergeTierFlatSearchItems(tier2, query, rerank),
  ];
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
  if (combinedSearch.length > 0) {
    groups.push({ label: "Search", items: combinedSearch });
  }
  if (cancelled.length > 0) groups.push({ label: "Cancelled", items: cancelled });
  return groups;
}

// Tiptap calls items() on input, not when Query caches settle. Keep an open
// issue picker subscribed so cold loads and retries update without typing.
export const IssueMentionList = forwardRef<
  MentionListRef,
  MentionListProps & {
    client: QueryClient;
    issueId: string;
    buildItems: (query: string) => MentionItem[];
  }
>(function IssueMentionList({ client, issueId, buildItems, ...props }, ref) {
  const wsId = getCurrentWsId() ?? "";
  const taskQuery = useQuery(
    {
      ...issueTasksOptions(issueId),
      retry: false,
      notifyOnChangeProps: "all",
    },
    client,
  );
  useQueries(
    {
      queries: [
        runtimeListOptions(wsId),
        agentListOptions(wsId),
        memberListOptions(wsId),
        squadListOptions(wsId),
      ].map((options) => ({
        ...options,
        enabled: !!wsId,
        notifyOnChangeProps: "all" as const,
      })),
    },
    client,
  );
  return (
    <MentionList
      {...props}
      ref={ref}
      items={buildItems(props.query)}
      taskState={{
        loading: taskQuery.isPending || taskQuery.isFetching,
        error: taskQuery.isError,
        retry: () => {
          void taskQuery.refetch();
        },
      }}
    />
  );
});

// MentionList — the popup rendered inside the editor

export const MentionList = forwardRef<MentionListRef, MentionListProps>(
  function MentionList(
    { items, query, command, contextSearch = false, editorDom = null, taskState },
    ref,
  ) {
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
    const [remoteState, setRemoteState] = useState<{
      query: string;
      items: MentionItem[];
    }>({
      query: "",
      items: [],
    });
    const [isSearching, setIsSearching] = useState(false);
    const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);
    const scrollRef = useRef<HTMLDivElement>(null);
    const lastScrollHeightRef = useRef(0);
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
              limit: contextSearch
                ? SERVER_CONTEXT_SEARCH_LIMIT
                : SERVER_ISSUE_SEARCH_LIMIT,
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
              ...(issues.status === "fulfilled"
                ? issues.value.issues.map(issueToMention)
                : []),
              ...(projects.status === "fulfilled"
                ? projects.value.projects.map(projectToMention)
                : []),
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
        isLocalSearchReady() || isLikelyFullIdentifier(q)
          ? 0
          : SERVER_SEARCH_DEBOUNCE_MS;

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

    const isRefreshing =
      Boolean(normalizedQuery) &&
      (isSearching || remoteState.query !== normalizedQuery);
    const isStaleRemote =
      Boolean(normalizedQuery) && remoteState.query !== normalizedQuery;

    const {
      runtimeGroups,
      flatItems,
      orderedItems,
      contextGroups,
      emptyDividerIndexes,
      showEmptyObjectHint,
      staleDisabledKeys,
    } = useMemo(() => {
      const computeStaleDisabledKeys = (
        list: MentionItem[],
        freshKeys: ReadonlySet<string>,
      ): Set<string> => {
        const awaitingExactIssue = isRefreshing && isExactIssueQuery(normalizedQuery);
        if (!isStaleRemote && !awaitingExactIssue) return new Set<string>();
        const disabled = new Set<string>();
        for (const item of list) {
          const key = mentionItemKey(item);
          if (
            isStaleRemote &&
            !freshKeys.has(key) &&
            !isPinnedAboveTruncation(item, normalizedQuery)
          ) {
            disabled.add(key);
            continue;
          }
          // While a full-identifier / issue-number search is in flight, a cached
          // prefix row (e.g. MUL-120 for query MUL-12) must not accept Enter
          // until the exact target arrives or the search settles without it.
          if (
            awaitingExactIssue &&
            item.type === "issue" &&
            !isIssueDirectHit(
              { identifier: item.label, title: item.description },
              normalizedQuery,
            )
          ) {
            disabled.add(key);
          }
        }
        return disabled;
      };

      const buildRuntimeGroups = (
        issueRuntime: MentionItem[],
        requesterRuntime: MentionItem[],
      ): MentionGroup[] => {
        const next: MentionGroup[] = [];
        if (issueRuntime.length > 0) {
          next.push({ label: "Issue runtime agents", items: issueRuntime });
        }
        if (requesterRuntime.length > 0) {
          next.push({ label: "My runtime agents", items: requesterRuntime });
        }
        return next;
      };

      // Case A: Chat context empty `@` — keep only current/recent context.
      if (!normalizedQuery && hasContextGroups) {
        const demoted = demoteByLifecycle(items, "");
        const truncated = demoted.slice(0, MAX_ITEMS);
        const groups = groupContextItems(truncated, "");
        return {
          runtimeGroups: [] as MentionGroup[],
          flatItems: [] as MentionItem[],
          orderedItems: groups.flatMap((g) => g.items),
          contextGroups: groups,
          emptyDividerIndexes: new Set<number>(),
          showEmptyObjectHint: false,
          staleDisabledKeys: new Set<string>(),
        };
      }

      // Case B: Normal / Issue empty `@`.
      if (!normalizedQuery) {
        const { issueRuntime, requesterRuntime, rest } =
          deduplicateRuntimeAgents(items);
        const nextRuntimeGroups = buildRuntimeGroups(
          issueRuntime,
          requesterRuntime,
        );
        const recency = wsId ? getRecencyMap(wsId) : {};
        const demotedRest = demoteByLifecycle(rest, "");

        if (nextRuntimeGroups.length === 0) {
          const empty = buildEmptyQueryFlatItems(
            demotedRest,
            recency,
            selectedKey,
          );
          return {
            runtimeGroups: [] as MentionGroup[],
            flatItems: empty.items,
            orderedItems: empty.items,
            contextGroups: null,
            emptyDividerIndexes: new Set<number>(empty.dividerBeforeIndexes),
            showEmptyObjectHint: empty.hasCollaborators,
            staleDisabledKeys: new Set<string>(),
          };
        }

        // Issue scene with runtime rows: keep only remaining collaborators
        // below the runtime groups; never fall back to docs/projects/issues.
        const remainingCollaborators = demotedRest.filter(isCollaboratorItem);
        const restEmpty =
          remainingCollaborators.length > 0
            ? buildEmptyQueryFlatItems(
                remainingCollaborators,
                recency,
                selectedKey,
              )
            : { items: [] as MentionItem[], dividerBeforeIndexes: [] as number[] };
        return {
          runtimeGroups: nextRuntimeGroups,
          flatItems: restEmpty.items,
          orderedItems: [...issueRuntime, ...requesterRuntime, ...restEmpty.items],
          contextGroups: null,
          emptyDividerIndexes: new Set<number>(restEmpty.dividerBeforeIndexes),
          showEmptyObjectHint: true,
          staleDisabledKeys: new Set<string>(),
        };
      }

      const partitionItems = (source: MentionItem[]) => {
        const contextAndPeople: MentionItem[] = [];
        const syncDocs: MentionItem[] = [];
        const cachedResources: MentionItem[] = [];
        const freshKeys = new Set<string>();
        for (const item of source) {
          freshKeys.add(mentionItemKey(item));
          if (item.group === "current" || item.group === "recent") {
            contextAndPeople.push(item);
          } else if (item.type === "doc") {
            syncDocs.push(
              contextSearch ? { ...item, group: "search" as const } : item,
            );
          } else if (item.type === "issue" || item.type === "project") {
            cachedResources.push(item);
          } else {
            contextAndPeople.push(item);
          }
        }
        return { contextAndPeople, syncDocs, cachedResources, freshKeys };
      };

      const currentRemoteItems = !isStaleRemote
        ? remoteState.items
        : remoteState.items.filter((item) =>
            matchesMentionQuery(item, normalizedQuery),
          );

      // Case C: Chat context search.
      if (hasContextGroups) {
        const { contextAndPeople, syncDocs, cachedResources, freshKeys } =
          partitionItems(items);
        const merged = mergeMentionItems(
          contextAndPeople,
          syncDocs,
          currentRemoteItems,
          cachedResources,
        );
        if (merged.length === 0 && isRefreshing && remoteState.items.length > 0) {
          const staleFallback = remoteState.items.slice(0, MAX_ITEMS);
          const disabledKeys = new Set(staleFallback.map(mentionItemKey));
          const groups = groupContextItems(staleFallback, normalizedQuery);
          return {
            runtimeGroups: [] as MentionGroup[],
            flatItems: [] as MentionItem[],
            orderedItems: groups.flatMap((g) => g.items),
            contextGroups: groups,
            emptyDividerIndexes: new Set<number>(),
            showEmptyObjectHint: false,
            staleDisabledKeys: disabledKeys,
          };
        }
        const boosted = boostMentionIssueRows(
          merged,
          recentIssueIds,
          normalizedQuery,
        );
        const demoted = demoteByLifecycle(boosted, normalizedQuery);
        const truncated = truncateMentionItems(
          demoted,
          normalizedQuery,
          selectedKey,
        );
        const groups = groupContextItems(truncated, normalizedQuery);
        const flat = groups.flatMap((g) => g.items);
        return {
          runtimeGroups: [] as MentionGroup[],
          flatItems: [] as MentionItem[],
          orderedItems: flat,
          contextGroups: groups,
          emptyDividerIndexes: new Set<number>(),
          showEmptyObjectHint: false,
          staleDisabledKeys: computeStaleDisabledKeys(flat, freshKeys),
        };
      }

      // Case D: Normal / Issue search.
      const { issueRuntime, requesterRuntime, rest } =
        deduplicateRuntimeAgents(items);
      const nextRuntimeGroups = buildRuntimeGroups(
        issueRuntime,
        requesterRuntime,
      );
      const { contextAndPeople, syncDocs, cachedResources, freshKeys } =
        partitionItems(rest);
      const merged = mergeMentionItems(
        contextAndPeople,
        syncDocs,
        currentRemoteItems,
        cachedResources,
      );

      // Zero intersection with prior results while a new search is in flight:
      // keep previous remote rows visible in disabled state so list height stays
      // steady and never collapses/flashes back to "Searching...".
      if (
        nextRuntimeGroups.length === 0 &&
        merged.length === 0 &&
        isRefreshing &&
        remoteState.items.length > 0
      ) {
        const staleFallback = remoteState.items.slice(0, MAX_ITEMS);
        const disabledKeys = new Set(staleFallback.map(mentionItemKey));
        return {
          runtimeGroups: [] as MentionGroup[],
          flatItems: staleFallback,
          orderedItems: staleFallback,
          contextGroups: null,
          emptyDividerIndexes: new Set<number>(),
          showEmptyObjectHint: false,
          staleDisabledKeys: disabledKeys,
        };
      }

      const boosted = boostMentionIssueRows(
        merged,
        recentIssueIds,
        normalizedQuery,
      );
      // Rank BEFORE truncating so strong active matches across any entity type
      // (e.g. AI-prefixed issues) are never crowded out by weaker substring hits
      // (e.g. 20 OpenAI agents) or completed/cancelled rows.
      const ranked = orderFlatSearchItems(boosted, normalizedQuery, {
        rerankStaleResources: isStaleRemote,
      });
      const truncated = truncateMentionItems(
        ranked,
        normalizedQuery,
        selectedKey,
      );
      return {
        runtimeGroups: nextRuntimeGroups,
        flatItems: truncated,
        orderedItems: [...issueRuntime, ...requesterRuntime, ...truncated],
        contextGroups: null,
        emptyDividerIndexes: new Set<number>(),
        showEmptyObjectHint: false,
        staleDisabledKeys: computeStaleDisabledKeys(truncated, freshKeys),
      };
    }, [
      contextSearch,
      hasContextGroups,
      isRefreshing,
      isStaleRemote,
      items,
      normalizedQuery,
      recentIssueIds,
      remoteState,
      selectedKey,
      wsId,
    ]);

    useLayoutEffect(() => {
      if (!isRefreshing && scrollRef.current) {
        lastScrollHeightRef.current = scrollRef.current.offsetHeight;
      }
    }, [isRefreshing, orderedItems.length]);

    const isItemDisabled = useCallback(
      (item: MentionItem | undefined): boolean =>
        !item ||
        Boolean(item.disabledReason) ||
        staleDisabledKeys.has(mentionItemKey(item)),
      [staleDisabledKeys],
    );

    const selectedIndex = useMemo(() => {
      const firstSelectable = orderedItems.findIndex(
        (item) => !isItemDisabled(item),
      );
      if (selectedKey === null) return firstSelectable;
      const i = orderedItems.findIndex(
        (it) => mentionItemKey(it) === selectedKey,
      );
      return i === -1 || isItemDisabled(orderedItems[i]) ? firstSelectable : i;
    }, [isItemDisabled, orderedItems, selectedKey]);

    useEffect(() => {
      if (selectedIndex >= 0) {
        itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
      }
    }, [selectedIndex]);

    // Combobox pattern: keep aria-activedescendant pointed at the highlighted option.
    useEffect(() => {
      if (!editorDom) return;
      if (selectedIndex >= 0) {
        editorDom.setAttribute(
          "aria-activedescendant",
          `mention-option-${selectedIndex}`,
        );
      } else {
        editorDom.removeAttribute("aria-activedescendant");
      }
      return () => {
        editorDom.removeAttribute("aria-activedescendant");
      };
    }, [editorDom, selectedIndex]);

    const selectItem = useCallback(
      (item: MentionItem | undefined) => {
        if (!item || isItemDisabled(item)) return;
        const currentWsId = getCurrentWsId();
        if (currentWsId) recordMentionUsage(currentWsId, item);
        command(
          item.privateDoc
            ? { ...item, label: t(($) => $.mention.private_doc) }
            : item,
        );
      },
      [command, isItemDisabled, t],
    );

    useImperativeHandle(ref, () => ({
      onKeyDown: ({ event }) => {
        if (isImeComposing(event)) return false;
        const direction = pickerNavigationDirection(event);
        if (direction !== null) {
          if (orderedItems.length === 0) return false;
          const selectableIndexes = orderedItems.flatMap((item, index) =>
            isItemDisabled(item) ? [] : [index],
          );
          if (selectableIndexes.length === 0) return true;
          const current = selectableIndexes.indexOf(selectedIndex);
          const delta = direction === "next" ? 1 : selectableIndexes.length - 1;
          const next =
            selectableIndexes[
              ((current === -1 ? 0 : current) + delta) %
                selectableIndexes.length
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

    const hasTaskRows = runtimeGroups.some(
      (group) => group.label === "Issue runtime agents",
    );
    const showTaskState = Boolean(
      taskState?.error || (taskState?.loading && !hasTaskRows),
    );

    if (orderedItems.length === 0 && !showTaskState) {
      return (
        <div
          data-mc="editor-menu"
          data-kind="mention"
          className="rounded-menu border border-floating-border bg-popover px-3 py-2 text-caption text-muted-foreground shadow-menu"
        >
          {isRefreshing
            ? t(($) => $.mention.searching)
            : t(($) => $.mention.no_results)}
        </div>
      );
    }

    const groupLabel = (label: string): string => {
      if (label === "Issue runtime agents")
        return t(($) => $.mention.group_issue_runtime_agents);
      if (label === "My runtime agents")
        return t(($) => $.mention.group_my_runtime_agents);
      if (label === "Current") return t(($) => $.mention.group_current);
      if (label === "Recent") return t(($) => $.mention.group_recent);
      if (label === "Search") return t(($) => $.mention.group_search);
      if (label === "Cancelled") return t(($) => $.mention.group_cancelled);
      return label;
    };

    const renderRow = (
      item: MentionItem,
      idx: number,
      rowGroupLabel = "",
    ): ReactNode => {
      const staleDisabled = staleDisabledKeys.has(mentionItemKey(item));
      return (
        <MentionRow
          key={mentionItemKey(item)}
          item={item}
          optionId={`mention-option-${idx}`}
          query={normalizedQuery}
          groupLabel={rowGroupLabel}
          statusIcon={
            item.type === "issue" && item.status
              ? statusIconOf(item.status)
              : null
          }
          statusColor={
            item.type === "issue" && item.status
              ? statusColorOf(item.status)
              : null
          }
          selected={idx === selectedIndex}
          staleDisabled={staleDisabled}
          onHover={(event) => {
            handleRowMouseMove(event, () => {
              if (!isItemDisabled(item)) setSelectedKey(mentionItemKey(item));
            });
          }}
          onSelect={() => selectItem(item)}
          buttonRef={(el) => {
            itemRefs.current[idx] = el;
          }}
        />
      );
    };

    const preserveMinHeight =
      isRefreshing && lastScrollHeightRef.current > 0
        ? lastScrollHeightRef.current
        : undefined;

    let globalIndex = 0;

    return (
      <div
        data-mc="editor-menu"
        data-kind="mention"
        role="listbox"
        aria-label={t(($) => $.mention.listbox_label)}
        aria-activedescendant={
          selectedIndex >= 0 ? `mention-option-${selectedIndex}` : undefined
        }
        aria-busy={isRefreshing || undefined}
        className={cn(
          "flex flex-col overflow-hidden rounded-menu border border-floating-border bg-popover shadow-menu",
          "max-h-[min(420px,var(--suggestion-available-height,420px))] w-[420px] max-w-[calc(100vw-16px)] in-data-[sheet=true]:w-full in-data-[sheet=true]:max-w-none",
          hasContextGroups && "shadow-floating",
        )}
      >
        <div
          ref={scrollRef}
          style={preserveMinHeight ? { minHeight: preserveMinHeight } : undefined}
          className="min-h-0 flex-1 overflow-y-auto overscroll-contain p-1"
        >
          {showTaskState && (
            <div className="px-3 pb-2 pt-3 text-caption text-muted-foreground">
              <div className="mb-2 flex items-center gap-2 text-micro font-semibold">
                <span
                  aria-hidden
                  className="size-1.5 shrink-0 rounded-full bg-[#D97757]"
                />
                {t(($) => $.mention.group_issue_runtime_agents)}
              </div>
              {taskState?.error && !taskState.loading ? (
                <div role="alert" className="flex items-center gap-2">
                  <span>{t(($) => $.mention.task_load_failed)}</span>
                  <button
                    type="button"
                    className="text-brand hover:underline"
                    onMouseDown={(event) => event.preventDefault()}
                    onClick={taskState.retry}
                  >
                    {t(($) => $.mention.retry)}
                  </button>
                </div>
              ) : !hasTaskRows ? (
                <div
                  role="status"
                  aria-label={t(($) => $.mention.task_loading)}
                  className="space-y-2"
                >
                  {[0, 1, 2].map((row) => (
                    <Skeleton key={row} className="h-10 w-full" />
                  ))}
                </div>
              ) : null}
            </div>
          )}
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
                  {group.items.map((item) =>
                    renderRow(item, globalIndex++, groupLabel(group.label)),
                  )}
                </div>
              ))}
            </div>
          ) : (
            <div className="flex flex-col gap-px">
              {runtimeGroups.map((group) => (
                <div key={group.label}>
                  <div
                    aria-hidden
                    className="flex items-center gap-2 px-3 pb-1.5 pt-3 uppercase"
                  >
                    {group.label === "Issue runtime agents" && (
                      <span
                        aria-hidden
                        className="size-1.5 shrink-0 rounded-full bg-[#D97757]"
                      />
                    )}
                    <span className="shrink-0 text-micro font-semibold tracking-[0.08em] text-muted-foreground">
                      {groupLabel(group.label)}
                    </span>
                    <span className="shrink-0 text-micro tabular-nums text-muted-foreground">
                      {group.items.length}
                    </span>
                    <span className="h-px flex-1 bg-border/60" />
                  </div>
                  {group.items.map((item) =>
                    renderRow(item, globalIndex++, groupLabel(group.label)),
                  )}
                </div>
              ))}
              {(runtimeGroups.length > 0 || showTaskState) &&
                flatItems.length > 0 && (
                  <div role="separator" className="mx-1 my-1 h-px bg-border" />
                )}
              {flatItems.map((item, idx) => (
                <Fragment key={mentionItemKey(item)}>
                  {emptyDividerIndexes.has(idx) && (
                    <div role="separator" className="mx-1 my-1 h-px bg-border" />
                  )}
                  {renderRow(item, globalIndex++)}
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

// MentionRow — unified rich row templates on the dynamic-height shell

const ROW_HEIGHT_STYLE = { height: "var(--mention-row-h, 52px)" } as const;

function rowShellClass(
  selected: boolean,
  dimmed: boolean,
  staleDisabled = false,
): string {
  return cn(
    "relative flex w-full items-center gap-3 rounded-menu-item px-3 text-left transition-colors",
    selected
      ? "bg-menu-item-hover text-menu-item-hover-foreground"
      : staleDisabled
        ? ""
        : "hover:bg-menu-item-hover/60",
    selected &&
      "before:absolute before:bottom-1.5 before:left-0 before:top-1.5 before:w-[2.5px] before:rounded-r-full before:bg-[#D97757] before:content-['']",
    staleDisabled && "cursor-not-allowed opacity-45",
    !staleDisabled && dimmed && "opacity-55",
  );
}

function statusBadgeClassFor(
  category: IssueStatusCategory | undefined,
): string {
  if (!category) return "bg-muted text-muted-foreground";
  const cfg = STATUS_CONFIG[category];
  return `${cfg.hoverBg.replace("hover:", "")} ${cfg.iconColor}`;
}

function MentionRow({
  item,
  optionId,
  query,
  statusColor,
  statusIcon,
  selected,
  staleDisabled = false,
  onHover,
  onSelect,
  buttonRef,
  groupLabel = "",
}: {
  item: MentionItem;
  optionId: string;
  query: string;
  statusColor?: string | null;
  statusIcon?: string | null;
  selected: boolean;
  staleDisabled?: boolean;
  onHover: (event: ReactMouseEvent<HTMLButtonElement>) => void;
  onSelect: () => void;
  buttonRef: (el: HTMLButtonElement | null) => void;
  groupLabel?: string;
}) {
  const { t } = useT("editor");
  const { t: issuesT } = useT("issues");

  if (item.type === "issue") {
    const isDone = item.statusCategory === "done";
    const isCancelled = item.statusCategory === "closed";
    const statusCategory = item.statusCategory;
    const statusKey = item.status;
    const statusWord =
      statusKey && isBuiltInIssueStatus(statusKey)
        ? issuesT(($) => $.status[statusKey])
        : statusCategory
          ? issuesT(($) => $.status_category[statusCategory])
          : "";
    const statusBadgeClass = statusBadgeClassFor(item.statusCategory);
    const ariaLabel = [item.label, item.description, statusWord, groupLabel]
      .filter(Boolean)
      .join(", ");

    return (
      <button
        type="button"
        id={optionId}
        ref={buttonRef}
        role="option"
        aria-selected={selected}
        aria-disabled={staleDisabled || undefined}
        aria-label={ariaLabel}
        data-selected={selected || undefined}
        style={ROW_HEIGHT_STYLE}
        className={rowShellClass(selected, isDone || isCancelled, staleDisabled)}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-info/10">
          {item.status ? (
            <StatusIcon
              status={item.status}
              category={item.statusCategory}
              color={statusColor}
              icon={statusIcon}
              className="size-3.5"
            />
          ) : (
            <ListTodo className="size-4 text-info" />
          )}
        </span>
        <span className="min-w-0 flex-1">
          {item.description ? (
            <>
              <span
                className={cn(
                  "block truncate text-caption font-semibold text-foreground",
                  isCancelled && "line-through",
                )}
              >
                <MentionHighlight text={item.description} query={query} />
              </span>
              <span className="block truncate text-caption text-muted-foreground">
                <span
                  data-slot="mention-label"
                  className="font-mono text-micro tabular-nums text-info"
                >
                  <MentionHighlight text={item.label} query={query} />
                </span>
              </span>
            </>
          ) : (
            <span className="flex min-w-0 items-center gap-2">
              <span
                data-slot="mention-label"
                className="truncate font-mono text-micro font-medium tabular-nums text-info"
              >
                <MentionHighlight text={item.label} query={query} />
              </span>
            </span>
          )}
        </span>
        {statusWord && (
          <span
            className={cn(
              "shrink-0 rounded-sm px-1.5 py-0.5 text-micro font-medium",
              statusBadgeClass,
            )}
          >
            {statusWord}
          </span>
        )}
      </button>
    );
  }

  if (item.type === "project") {
    const isCompleted = item.projectStatus === "completed";
    const isCancelled = item.projectStatus === "cancelled";
    const projectStatusCfg = item.projectStatus
      ? PROJECT_STATUS_CONFIG[item.projectStatus]
      : null;
    return (
      <button
        type="button"
        id={optionId}
        ref={buttonRef}
        role="option"
        aria-selected={selected}
        aria-disabled={staleDisabled || undefined}
        aria-label={[item.label, item.description].filter(Boolean).join(", ")}
        data-selected={selected || undefined}
        style={ROW_HEIGHT_STYLE}
        className={rowShellClass(
          selected,
          isCompleted || isCancelled,
          staleDisabled,
        )}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-8 shrink-0 items-center justify-center">
          <ProjectIcon project={{ icon: item.icon ?? null }} size="sm" />
        </span>
        <span className="min-w-0 flex-1">
          <span
            data-slot="mention-label"
            className={cn(
              "block truncate text-caption font-semibold text-foreground",
              isCancelled && "line-through",
            )}
          >
            <MentionHighlight text={item.label} query={query} />
          </span>
          {item.description && (
            <span className="block truncate text-caption text-muted-foreground">
              {stripMentionMarkdown(item.description)}
            </span>
          )}
        </span>
        {item.projectArchived && <ArchivedProjectTag />}
        {projectStatusCfg && (
          <span
            className={`${projectStatusCfg.dotColor} size-2 shrink-0 rounded-full`}
          />
        )}
      </button>
    );
  }

  if (item.type === "doc") {
    return (
      <button
        type="button"
        id={optionId}
        ref={buttonRef}
        role="option"
        aria-selected={selected}
        aria-disabled={staleDisabled || undefined}
        data-selected={selected || undefined}
        style={ROW_HEIGHT_STYLE}
        className={rowShellClass(selected, false, staleDisabled)}
        onMouseDown={(e) => e.preventDefault()}
        onMouseMove={onHover}
        onClick={onSelect}
      >
        <span className="flex size-8 shrink-0 items-center justify-center">
          <FileText className="size-4 text-muted-foreground" />
        </span>
        <span
          data-slot="mention-label"
          className="min-w-0 flex-1 truncate text-caption font-semibold text-foreground"
        >
          <MentionHighlight text={item.label} query={query} />
        </span>
        <span className="ml-auto inline-flex shrink-0 items-center gap-1 text-micro text-muted-foreground">
          {item.privateDoc && (
            <Lock
              role="img"
              aria-label={t(($) => $.mention.private_doc)}
              className="size-3 shrink-0 text-faint-foreground"
            />
          )}
          {t(($) => $.mention.doc_badge)}
        </span>
      </button>
    );
  }

  if (item.type === "agent") {
    return (
      <AgentMentionRow
        item={item}
        optionId={optionId}
        query={query}
        selected={selected}
        staleDisabled={staleDisabled}
        onHover={onHover}
        onSelect={onSelect}
        buttonRef={buttonRef}
        groupLabel={groupLabel}
      />
    );
  }

  if (item.type === "squad") {
    return (
      <SquadMentionRow
        item={item}
        optionId={optionId}
        query={query}
        selected={selected}
        staleDisabled={staleDisabled}
        onHover={onHover}
        onSelect={onSelect}
        buttonRef={buttonRef}
        groupLabel={groupLabel}
      />
    );
  }

  // Member rows (including the synthetic "All members" row).
  const isAllRow = item.type === "all";
  const membersWord = t(($) => $.mention.group_members);
  const labelText = isAllRow ? t(($) => $.mention.all_members) : item.label;
  const ariaLabel = isAllRow
    ? t(($) => $.mention.all_members)
    : [
        item.label,
        membersWord,
        groupLabel && groupLabel !== membersWord ? groupLabel : "",
      ]
        .filter(Boolean)
        .join(", ");
  const memberTagWord =
    item.memberTag === "trigger"
      ? t(($) => $.mention.role_trigger)
      : item.memberTag === "owner"
        ? t(($) => $.mention.role_owner)
        : item.memberTag === "admin"
          ? t(($) => $.mention.role_admin)
          : "";
  return (
    <button
      type="button"
      id={optionId}
      ref={buttonRef}
      role="option"
      aria-selected={selected}
      aria-disabled={staleDisabled || undefined}
      aria-label={ariaLabel}
      data-selected={selected || undefined}
      style={ROW_HEIGHT_STYLE}
      className={rowShellClass(selected, false, staleDisabled)}
      onMouseDown={(e) => e.preventDefault()}
      onMouseMove={onHover}
      onClick={onSelect}
    >
      {isAllRow ? (
        <span className="flex size-8 shrink-0 items-center justify-center rounded-full border border-border bg-muted/40">
          <Users className="size-4 text-muted-foreground" />
        </span>
      ) : (
        <ActorAvatar
          actorType="member"
          actorId={item.id}
          size="lg"
          profileLink={false}
          className={cn("border border-border", selected && "bg-background")}
        />
      )}
      <span className="min-w-0 flex-1">
        <span
          data-slot="mention-label"
          className="block truncate text-caption font-semibold text-foreground"
        >
          <MentionHighlight text={labelText} query={query} />
        </span>
      </span>
      {memberTagWord && !isAllRow && (
        <span className="shrink-0 rounded-sm border border-border bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
          {memberTagWord}
        </span>
      )}
    </button>
  );
}

/**
 * Squad row with member count sub-line and unbound-leader disabled tooltip.
 */
function SquadMentionRow({
  item,
  optionId,
  query,
  selected,
  staleDisabled = false,
  onHover,
  onSelect,
  buttonRef,
  groupLabel = "",
}: {
  item: MentionItem;
  optionId: string;
  query: string;
  selected: boolean;
  staleDisabled?: boolean;
  onHover: (event: ReactMouseEvent<HTMLButtonElement>) => void;
  onSelect: () => void;
  buttonRef: (el: HTMLButtonElement | null) => void;
  groupLabel?: string;
}) {
  const { t } = useT("editor");
  const { t: issuesT } = useT("issues");
  const squadsWord = t(($) => $.mention.group_squads);
  const sizeLabel =
    item.squadSize != null
      ? t(($) => $.mention.squad_member_count, { count: item.squadSize })
      : "";
  const disabledMessage = item.disabledReason
    ? blockedReasonLabel(item.disabledReason, issuesT)
    : null;
  const rowDisabled = Boolean(disabledMessage) || staleDisabled;
  const ariaLabel = disabledMessage
    ? `${item.label}: ${disabledMessage}`
    : [
        item.label,
        squadsWord,
        sizeLabel,
        groupLabel && groupLabel !== squadsWord ? groupLabel : "",
      ]
        .filter(Boolean)
        .join(", ");

  const row = (
    <button
      type="button"
      id={optionId}
      ref={buttonRef}
      role="option"
      aria-selected={selected}
      aria-disabled={rowDisabled || undefined}
      aria-label={ariaLabel}
      style={ROW_HEIGHT_STYLE}
      className={cn(
        rowShellClass(selected, false, !disabledMessage && staleDisabled),
        disabledMessage && "cursor-not-allowed opacity-50",
      )}
      data-selected={selected || undefined}
      onMouseDown={(e) => e.preventDefault()}
      onMouseMove={(event) => {
        if (!rowDisabled) onHover(event);
      }}
      onClick={onSelect}
    >
      <ActorAvatar
        actorType="squad"
        actorId={item.id}
        size="lg"
        profileLink={false}
        className={cn(
          "rounded-lg border border-border",
          selected && "bg-background",
        )}
      />
      <span className="min-w-0 flex-1">
        <span
          data-slot="mention-label"
          className="block truncate text-caption font-semibold text-foreground"
        >
          <MentionHighlight text={item.label} query={query} />
        </span>
        {sizeLabel && (
          <span className="block truncate text-caption text-muted-foreground">
            {sizeLabel}
          </span>
        )}
      </span>
      <span className="shrink-0 rounded-sm border border-border bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
        {t(($) => $.mention.squad_tag)}
      </span>
    </button>
  );

  if (!disabledMessage) return row;

  return (
    <Tooltip>
      <TooltipTrigger render={row} />
      <TooltipContent side="top" className="max-w-72 text-caption">
        {disabledMessage}
      </TooltipContent>
    </Tooltip>
  );
}

/**
 * Agent row: 32px avatar with CLI brand corner badge and presence dot, name,
 * one muted sub-line (owner · model · host), CLI text tag on the right, and
 * the runtime identity hover card on runtime-grouped rows.
 */
function AgentMentionRow({
  item,
  optionId,
  query,
  selected,
  staleDisabled = false,
  onHover,
  onSelect,
  buttonRef,
  groupLabel = "",
}: {
  item: MentionItem;
  optionId: string;
  query: string;
  selected: boolean;
  staleDisabled?: boolean;
  onHover: (event: ReactMouseEvent<HTMLButtonElement>) => void;
  onSelect: () => void;
  buttonRef: (el: HTMLButtonElement | null) => void;
  groupLabel?: string;
}) {
  const { t } = useT("editor");
  const { t: issuesT } = useT("issues");
  const [tooltipOpen, setTooltipOpen] = useState(false);
  const tooltipAnchorRef = useRef<HTMLButtonElement | null>(null);

  useEffect(() => {
    const anchor = tooltipAnchorRef.current;
    if (!tooltipOpen || !anchor) return;
    const doc = anchor.ownerDocument;
    const opts: AddEventListenerOptions = { capture: true, passive: true };
    const dismissOnScroll = (event: Event) => {
      if (event.target instanceof Node && event.target.contains(anchor)) {
        setTooltipOpen(false);
      }
    };
    doc.addEventListener("scroll", dismissOnScroll, opts);
    return () => doc.removeEventListener("scroll", dismissOnScroll, opts);
  }, [tooltipOpen]);

  const workspace = useCurrentWorkspace();
  const detail = useAgentPresenceDetail(workspace?.id, item.id);
  const derivedPresence =
    detail === "loading" ? null : mentionPresenceState(detail.availability);
  const runtimePresence: MentionPresenceState | null =
    item.runtime?.status === "online"
      ? "online"
      : item.runtime?.status === "offline"
        ? "offline"
        : null;
  const presence: MentionPresenceState | null = item.agentArchived
    ? "disabled"
    : (runtimePresence ?? (item.agentRuntimeGroup === "issue" ? null : derivedPresence));

  const ownerFallbackLabels = {
    unknownOwner: t(($) => $.mention.runtime_owner_unknown),
    workspaceRuntime: t(($) => $.mention.runtime_owner_workspace),
  };
  const cli = item.cli ?? "unknown";
  const cliTagLabel = mentionCliTagLabel(cli, item.cliProvider);

  const runtimeOwnerName = item.ownerLabel?.trim()
    ? item.ownerLabel
    : item.runtime
      ? runtimeOwnerDisplayName(
          item.runtime,
          item.runtimeOwner ?? null,
          ownerFallbackLabels,
        )
      : "";
  const runtimeModelLabel = item.runtimeModelLabel?.trim() ?? "";
  const displayRuntimeModelLabel = resolveRuntimeModelDisplayLabel(
    runtimeModelLabel,
    t(($) => $.mention.runtime_default_model),
  );
  const hostText = item.runtimeHost?.trim() ?? "";

  const hasRuntime = item.runtime != null;
  const isRuntimeGroupRow = item.agentRuntimeGroup !== undefined;
  const subParts: string[] = [];
  if (runtimeOwnerName) subParts.push(runtimeOwnerName);
  if (runtimeModelLabel) {
    subParts.push(
      isRuntimeDefaultModelLabel(runtimeModelLabel)
        ? displayRuntimeModelLabel
        : runtimeModelLabel,
    );
  } else if (hasRuntime) {
    subParts.push(displayRuntimeModelLabel);
  }
  if (hostText) subParts.push(hostText);
  if (
    isRuntimeGroupRow &&
    !hasRuntime &&
    item.disabledReason === "agent_runtime_required"
  ) {
    subParts.push(t(($) => $.mention.runtime_unavailable));
  }

  const statusWord =
    presence === "online"
      ? t(($) => $.mention.runtime_online)
      : presence === "offline"
        ? t(($) => $.mention.runtime_offline)
        : presence === "disabled"
          ? t(($) => $.mention.disabled_tag)
          : "";
  const agentsWord = t(($) => $.mention.group_agents);
  const ariaLabel = [
    item.label,
    agentsWord,
    cliTagLabel,
    hostText ? `${t(($) => $.mention.aria_running_on)} ${hostText}` : "",
    statusWord,
    groupLabel && groupLabel !== agentsWord ? groupLabel : "",
  ]
    .filter(Boolean)
    .join(", ");

  const disabledMessage = item.disabledReason
    ? blockedReasonLabel(item.disabledReason, issuesT)
    : null;
  const rowDisabled = Boolean(disabledMessage) || staleDisabled;

  const row = (
    <button
      type="button"
      id={optionId}
      ref={(element) => {
        tooltipAnchorRef.current = element;
        buttonRef(element);
      }}
      role="option"
      aria-selected={selected}
      aria-disabled={rowDisabled || undefined}
      aria-label={
        disabledMessage ? `${item.label}: ${disabledMessage}` : ariaLabel
      }
      style={ROW_HEIGHT_STYLE}
      className={cn(
        rowShellClass(
          selected,
          presence === "disabled",
          !disabledMessage && staleDisabled,
        ),
        disabledMessage && "cursor-not-allowed opacity-50",
      )}
      data-selected={selected || undefined}
      onMouseDown={(e) => e.preventDefault()}
      onMouseMove={(event) => {
        if (!rowDisabled) onHover(event);
      }}
      onClick={onSelect}
    >
      <MentionAvatarBadge
        avatarPx={AVATAR_SIZE_PX.lg}
        cli={cli}
        provider={item.cliProvider}
        presence={presence ?? "offline"}
      >
        <ActorAvatar
          actorType="agent"
          actorId={item.id}
          size="lg"
          profileLink={false}
          className={cn("border border-border", selected && "bg-background")}
        />
      </MentionAvatarBadge>
      <span className="min-w-0 flex-1">
        <span className="flex min-w-0 items-center gap-1.5">
          <span
            data-slot="mention-label"
            className="truncate text-caption font-semibold text-foreground"
          >
            <MentionHighlight text={item.label} query={query} />
          </span>
          {presence === "disabled" && (
            <span className="shrink-0 rounded-sm border border-border bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">
              {t(($) => $.mention.disabled_tag)}
            </span>
          )}
        </span>
        <span
          className="block truncate text-caption text-muted-foreground"
          title={subParts.join(" · ")}
        >
          {subParts.length > 0 ? (
            subParts.join(" · ")
          ) : isRuntimeGroupRow &&
            item.disabledReason === "agent_runtime_required" ? (
            <span className="text-faint-foreground">
              {t(($) => $.mention.runtime_unavailable)}
            </span>
          ) : null}
        </span>
      </span>
      {cliTagLabel && <MentionCliTextTag cli={cli} provider={item.cliProvider} />}
    </button>
  );

  if (!disabledMessage && (!isRuntimeGroupRow || !item.runtimeId)) return row;

  return (
    <Tooltip open={tooltipOpen} onOpenChange={setTooltipOpen}>
      <TooltipTrigger render={row} />
      <TooltipContent side="top" className="max-w-72 text-caption">
        {disabledMessage ?? (
          <AgentRuntimeHoverCard
            agentId={item.id}
            agentName={item.label}
            runtimeName={
              item.runtime?.name ||
              hostText ||
              t(($) => $.mention.runtime_unavailable)
            }
            runtimeProvider={item.cliProvider ?? ""}
            ownerMember={item.runtimeOwner ?? null}
            ownerName={
              runtimeOwnerName || t(($) => $.mention.runtime_owner_unknown)
            }
            modelLabel={runtimeModelLabel}
            shareRuntime={item.shareRuntime}
            showAvailability={false}
            labels={{
              runtime: t(($) => $.mention.hover_runtime),
              owner: t(($) => $.mention.hover_owner),
              model: t(($) => $.mention.hover_model),
              defaultModel:
                item.agentRuntimeGroup === "issue"
                  ? ""
                  : t(($) => $.mention.runtime_default_model),
              online: t(($) => $.mention.runtime_online),
              offline: t(($) => $.mention.runtime_offline),
            }}
          />
        )}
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
  const boostBucket = (
    predicate: (item: MentionItem) => boolean,
    list: MentionItem[],
  ): MentionItem[] => {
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
    (item) =>
      item.type === "issue" && !item.group && !isDemotedCancelled(item, query),
    items,
  );
  out = boostBucket(
    (item) =>
      item.type === "issue" &&
      item.group === "search" &&
      !isDemotedCancelled(item, query),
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
 * recently updated docs before anything is typed. Untitled docs are skipped.
 * The tree only holds private docs the viewer owns; they are flagged so the
 * picker marks them and keeps their title out of the inserted link.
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
  const canMatchPinyin = isPinyinQuery(q);
  const titled = docs.filter((d) => d.title.trim() !== "");
  let picked: Pick<DocSummary, "id" | "title" | "updatedAt" | "visibility">[];
  if (q) {
    const scored: Array<{
      doc: Pick<DocSummary, "id" | "title" | "updatedAt" | "visibility">;
      score: number;
      mentionedAt: number;
    }> = [];
    for (const d of titled) {
      const substringMatch = d.title.toLowerCase().includes(q);
      const pinyinMatch =
        !substringMatch && canMatchPinyin && matchesPinyinForObject(d, d.title, q);
      if (!substringMatch && !pinyinMatch) continue;
      // Avoid calling scoreText() on pinyin-only hits so we never touch the
      // bounded string pinyin cache when scanning 5,000+ docs.
      const baseScore = pinyinMatch ? 30 : scoreText(d.title, q);
      scored.push({
        doc: d,
        score: withRecentVisitBonus(
          baseScore,
          options?.recentDocIds?.has(d.id) ?? false,
        ),
        mentionedAt: options?.recency?.[`doc:${d.id}`] ?? 0,
      });
    }
    scored.sort(
      (a, b) =>
        b.score - a.score ||
        b.mentionedAt - a.mentionedAt ||
        b.doc.updatedAt.localeCompare(a.doc.updatedAt),
    );
    picked = scored.slice(0, MATCHED_DOC_ITEMS).map((entry) => entry.doc);
  } else {
    picked = [...titled]
      .sort((a, b) => b.updatedAt.localeCompare(a.updatedAt))
      .slice(0, RECENT_DOC_ITEMS);
  }
  return picked.map((d) => ({
    id: d.id,
    label: d.title,
    type: "doc" as const,
    ...(d.visibility === "private" ? { privateDoc: true } : {}),
  }));
}

function isMentionBoundary(doc: ProseMirrorNode, pos: number): boolean {
  if (pos <= 0) return true;
  return isMentionBoundaryAfter(
    doc.textBetween(Math.max(0, pos - 2), pos, "\n", "\n"),
  );
}

function matchesMentionQuery(item: MentionItem, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  if (item.type === "issue") {
    return (
      item.label.toLowerCase().includes(q) ||
      item.description?.toLowerCase().includes(q) === true ||
      (item.description ? matchesPinyinForObject(item, item.description, q) : false)
    );
  }
  return (
    item.label.toLowerCase().includes(q) ||
    matchesPinyinForObject(item, item.label, q)
  );
}

interface MentionSuggestionOptions {
  mode?: "default" | "context";
  getContextItems?: () => MentionItem[];
  /** Leave guests out of the member list, where the mention leads somewhere they cannot open. */
  hideGuests?: boolean;
  /** Leave squads out, where a squad cannot be asked (doc discussions). */
  hideSquads?: boolean;
  /** Issue id whose smart runtime agent groups should be shown in @mention. */
  runtimeMentionIssueId?: string;
  onSelect?: (item: MentionItem) => void;
}

// Smart runtime agent grouping

function isSmartRuntimeAgent(agent: Agent): boolean {
  return agent.share_runtime === false;
}

function matchesAgentQuery(
  agent: Pick<Agent, "name">,
  query: string,
  cliTokens: string[] = [],
): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return (
    agent.name.toLowerCase().includes(q) ||
    cliTokens.some((token) => token.includes(q)) ||
    matchesPinyinForObject(agent, agent.name, q)
  );
}

function agentTaskSortTime(task: AgentTask): number {
  const timestamp =
    task.started_at ??
    task.dispatched_at ??
    task.completed_at ??
    task.created_at;
  return Date.parse(timestamp ?? "") || 0;
}

function resolveTaskRuntimeUserId(
  task: AgentTask,
  runtime: AgentRuntime | null,
): string {
  return (
    task.execution_member_user_id?.trim() ||
    runtime?.owner_id?.trim() ||
    task.runtime_owner_id?.trim() ||
    task.originator_user_id?.trim() ||
    task.attribution?.originator?.id?.trim() ||
    ""
  );
}

function latestIssueTasksByAgentAndUser(
  tasks: AgentTask[],
  runtimeById: ReadonlyMap<string, AgentRuntime>,
  agentById: ReadonlyMap<string, Agent>,
): AgentTask[] {
  const latest = new Map<string, AgentTask>();
  for (const task of tasks) {
    if (!task.agent_id) continue;
    const dirAgent = agentById.get(task.agent_id);
    const runtimeId = task.runtime_id?.trim() || "";
    const runtime = runtimeId ? (runtimeById.get(runtimeId) ?? null) : null;
    let groupKey: string;
    if (dirAgent?.share_runtime === true) {
      // Fixed-runtime agents share one machine regardless of who triggered them.
      groupKey = task.agent_id;
    } else {
      const userKey = resolveTaskRuntimeUserId(task, runtime);
      groupKey = userKey
        ? `${task.agent_id}:user:${userKey}`
        : `${task.agent_id}:runtime:${runtimeId || task.id}`;
    }
    const prev = latest.get(groupKey);
    if (!prev || agentTaskSortTime(task) > agentTaskSortTime(prev)) {
      latest.set(groupKey, task);
    }
  }
  return [...latest.values()];
}

function hasRequesterRuntimeResolution(agent: Agent): boolean {
  return agent.runtime_config_summary?.current !== undefined;
}

function taskRuntimeModelLabel(task: AgentTask | null | undefined): string {
  const hint = task?.runtime_config_hint;
  if (hint?.kind === "agent") {
    const fromHint = hint.model_label?.trim() || hint.model_name?.trim() || "";
    if (fromHint) return fromHint;
  }
  return task?.effective_model?.trim() || "";
}

function runtimeHostLabel(runtime: AgentRuntime): string {
  const custom = runtime.custom_name?.trim();
  if (custom) return custom;
  const match = runtime.name.match(/^[^(]*\(([^)]*)\)\s*$/);
  return match?.[1]?.trim() || runtimeDisplayName(runtime);
}

function hostInsideRuntimeName(name: string): string {
  const trimmed = name.trim();
  const match = trimmed.match(/^[^(]*\(([^)]*)\)\s*$/);
  return match?.[1]?.trim() || trimmed;
}

interface RecoveredRuntimeInfo {
  runtimeId?: string;
  hydrated?: boolean;
  ownerName?: string;
  originatorName?: string;
  hostName?: string;
  provider?: string | null;
}

function runtimeOwnerDisplayLabel(
  runtime: Pick<AgentRuntime, "owner_id">,
  runtimeOwner: MemberWithUser | null,
  originatorName: string | undefined,
): string {
  const memberName = runtimeOwner?.name.trim();
  if (memberName) return memberName;
  if (runtime.owner_id) {
    return originatorName?.trim() || "";
  }
  return "";
}

function createRuntimeAgentItem(
  agent: Agent,
  group: "issue" | "requester",
  runtime: AgentRuntime | null,
  runtimeOwner: MemberWithUser | null,
  runtimeModelLabel = "",
  recovered?: RecoveredRuntimeInfo,
  sourceTaskId?: string,
  options?: {
    runtimeId?: string;
    runtimeOwnerUserId?: string;
    runtimeOriginatorMode?: "sticky" | "requester";
  },
): MentionItem {
  const ownerLabel = runtime
    ? runtimeOwnerDisplayLabel(runtime, runtimeOwner, recovered?.originatorName)
    : recovered?.ownerName?.trim() || recovered?.originatorName?.trim() || "";
  const insertLabel = [agent.name, ownerLabel].filter(Boolean).join(" · ");
  const cliProvider =
    runtime?.provider?.trim() ||
    recovered?.provider?.trim() ||
    (group === "requester" ? agent.cli : null) ||
    null;
  const archived = agent.archived_at != null;
  const runtimeOriginatorMode =
    options?.runtimeOriginatorMode ??
    (group === "requester" ? "requester" : "sticky");
  const runtimeOwnerUserId = options?.runtimeOwnerUserId?.trim() || undefined;
  return {
    id: agent.id,
    label: agent.name,
    insertLabel,
    type: "agent",
    group: group === "issue" ? "issue_runtime" : "requester_runtime",
    agentRuntimeGroup: group,
    sourceTaskId:
      group === "issue" && runtimeOriginatorMode !== "requester"
        ? sourceTaskId
        : undefined,
    runtimeOriginatorMode,
    runtime,
    runtimeOwner,
    runtimeId:
      runtime?.id ?? options?.runtimeId?.trim() ?? recovered?.runtimeId,
    ...(runtimeOwnerUserId ? { runtimeOwnerUserId } : {}),
    shareRuntime: agent.share_runtime,
    ownerLabel,
    runtimeModelLabel,
    cli: mentionCliFromProvider(cliProvider),
    cliProvider,
    runtimeHost: runtime
      ? runtimeHostLabel(runtime)
      : recovered?.hostName?.trim() || undefined,
    agentArchived: archived,
    disabledReason: archived
      ? "agent_disabled"
      : group === "issue"
        ? runtime || recovered?.hydrated
          ? undefined
          : "agent_runtime_required"
        : isAgentRuntimeBound(agent)
          ? undefined
          : "agent_runtime_required",
  };
}

export function commandItemForMention(item: MentionItem): MentionItem {
  return item.insertLabel && item.insertLabel !== item.label
    ? { ...item, label: item.insertLabel }
    : item;
}

function buildRuntimeAgentMentions({
  qc,
  wsId,
  issueId,
  query,
  members,
  agents,
  userId,
  myRole,
  recency,
}: {
  qc: QueryClient;
  wsId: string;
  issueId?: string;
  query: string;
  members: MemberWithUser[];
  agents: Agent[];
  userId: string | null;
  myRole: MemberRole | null;
  recency: Record<string, number>;
}): { items: MentionItem[]; standardAgentIdsToHide: Set<string> } {
  if (!issueId) {
    return { items: [], standardAgentIdsToHide: new Set() };
  }

  const allSmartAgents = agents.filter((agent) => isSmartRuntimeAgent(agent));
  const activeSmartAgents = agents.filter(
    (agent) => !agent.archived_at && isSmartRuntimeAgent(agent),
  );
  const standardAgentIdsToHide = new Set(
    allSmartAgents.map((agent) => agent.id),
  );
  const invocableSmartAgents = activeSmartAgents.filter(
    (agent) => canAssignAgentToIssue(agent, { userId, role: myRole }).allowed,
  );

  const runtimeCache = qc.getQueryData<AgentRuntime[]>(runtimeKeys.list(wsId));
  const taskCache = qc.getQueryData<AgentTask[]>(issueKeys.tasks(issueId));
  const issueCache = qc.getQueryData<Issue>(issueKeys.detail(wsId, issueId));
  const issueDefaultRuntimeOwnerId =
    issueCache?.runtime_owner_user_id?.trim() ||
    (issueCache?.creator_type === "member"
      ? issueCache.creator_id?.trim()
      : "") ||
    null;
  const hasRuntimeCache = Array.isArray(runtimeCache);
  const hasTaskCache = Array.isArray(taskCache);
  const runtimes = runtimeCache ?? [];
  const tasks = taskCache ?? [];
  const runtimeById = new Map(runtimes.map((runtime) => [runtime.id, runtime]));
  const agentById = new Map(agents.map((agent) => [agent.id, agent]));
  const memberById = new Map(members.map((member) => [member.user_id, member]));
  const ownerFor = (runtime: AgentRuntime | null): MemberWithUser | null =>
    runtime?.owner_id ? (memberById.get(runtime.owner_id) ?? null) : null;

  const items: MentionItem[] = [];

  const taskRuntime = (
    task: AgentTask | null | undefined,
  ): AgentRuntime | null => {
    const runtimeId = task?.runtime_id?.trim();
    return runtimeId ? (runtimeById.get(runtimeId) ?? null) : null;
  };

  const recoveredRuntimeInfo = (
    task: AgentTask | null | undefined,
  ): RecoveredRuntimeInfo => {
    if (!task) return {};
    const ownerMemberId =
      task.execution_member_user_id?.trim() ||
      task.runtime_owner_id?.trim() ||
      "";
    const ownerMember = ownerMemberId ? memberById.get(ownerMemberId) : null;
    const originatorId =
      task.originator_user_id ?? task.attribution?.originator?.id;
    const originatorMember = originatorId ? memberById.get(originatorId) : null;
    const hint = task.runtime_config_hint;
    const provider = task.runtime_provider?.trim() || null;
    return {
      runtimeId: task.runtime_id?.trim() || undefined,
      hydrated: Boolean(task.runtime_id?.trim() && (ownerMemberId || provider)),
      ownerName: ownerMember?.name?.trim() || undefined,
      originatorName: originatorMember?.name?.trim() || undefined,
      hostName:
        hint?.kind === "agent" && hint.runtime_name?.trim()
          ? hostInsideRuntimeName(hint.runtime_name) || undefined
          : undefined,
      provider,
    };
  };

  const cliTokensFor = (
    agent: Agent,
    runtime: AgentRuntime | null,
    useCurrentCli = true,
    recoveredProvider: string | null = null,
  ): string[] => {
    const provider =
      runtime?.provider?.trim() ||
      recoveredProvider ||
      (useCurrentCli ? agent.cli : null) ||
      null;
    return mentionCliFilterTokens(mentionCliFromProvider(provider), provider);
  };

  if (hasTaskCache) {
    const latestTasks = latestIssueTasksByAgentAndUser(
      tasks,
      runtimeById,
      agentById,
    );
    for (const task of latestTasks) {
      standardAgentIdsToHide.add(task.agent_id);
    }
    const issueEntries = latestTasks
      .map((task) => ({ agent: agentById.get(task.agent_id) ?? null, task }))
      .filter(
        (entry): entry is { agent: Agent; task: AgentTask } =>
          entry.agent != null &&
          (entry.agent.archived_at != null ||
            canAssignAgentToIssue(entry.agent, { userId, role: myRole })
              .allowed),
      )
      .filter(({ agent, task }) => {
        const runtime = taskRuntime(task);
        return matchesAgentQuery(
          agent,
          query,
          cliTokensFor(agent, runtime, false, task.runtime_provider ?? null),
        );
      })
      .toSorted((a, b) => {
        const timeDiff = agentTaskSortTime(b.task) - agentTaskSortTime(a.task);
        if (timeDiff !== 0) return timeDiff;
        const aOwner = resolveTaskRuntimeUserId(a.task, taskRuntime(a.task));
        const bOwner = resolveTaskRuntimeUserId(b.task, taskRuntime(b.task));
        const aDefault =
          issueDefaultRuntimeOwnerId && aOwner === issueDefaultRuntimeOwnerId
            ? 1
            : 0;
        const bDefault =
          issueDefaultRuntimeOwnerId && bOwner === issueDefaultRuntimeOwnerId
            ? 1
            : 0;
        return bDefault - aDefault;
      });

    items.push(
      ...issueEntries.map(({ agent, task }) => {
        const runtime = taskRuntime(task);
        const ownerUserId = resolveTaskRuntimeUserId(task, runtime);
        const isFixed = agent.share_runtime === true;
        const taskOwner =
          (!isFixed && ownerUserId ? memberById.get(ownerUserId) : undefined) ??
          ownerFor(runtime);
        const isNonDefaultSelf =
          !isFixed &&
          Boolean(issueDefaultRuntimeOwnerId) &&
          Boolean(userId) &&
          ownerUserId === userId &&
          ownerUserId !== issueDefaultRuntimeOwnerId;
        const useRequesterFallback = isNonDefaultSelf && !task.dispatched_at;
        return createRuntimeAgentItem(
          agent,
          "issue",
          runtime,
          taskOwner,
          taskRuntimeModelLabel(task),
          recoveredRuntimeInfo(task),
          task.id,
          {
            runtimeId: runtime?.id || task.runtime_id?.trim() || undefined,
            runtimeOwnerUserId: isFixed ? undefined : ownerUserId || undefined,
            runtimeOriginatorMode: useRequesterFallback ? "requester" : "sticky",
          },
        );
      }),
    );
  }

  if (hasRuntimeCache) {
    const resolvedAgents = invocableSmartAgents.filter(
      hasRequesterRuntimeResolution,
    );
    const requesterItems = resolvedAgents
      .filter((agent) => {
        const runtimeId = agentListRuntimeId(agent) ?? "";
        const runtime = runtimeById.get(runtimeId) ?? null;
        return matchesAgentQuery(agent, query, cliTokensFor(agent, runtime));
      })
      .map((agent) => {
        const runtimeId = agentListRuntimeId(agent) ?? "";
        const runtime = runtimeById.get(runtimeId) ?? null;
        return createRuntimeAgentItem(
          agent,
          "requester",
          runtime,
          ownerFor(runtime),
          agent.runtime_config_summary?.current.model ?? "",
          undefined,
          undefined,
          {
            runtimeId: runtime?.id || runtimeId || undefined,
            runtimeOwnerUserId:
              runtime?.owner_id?.trim() || userId?.trim() || undefined,
            runtimeOriginatorMode: "requester",
          },
        );
      });

    items.push(
      ...sortUserItemsByRecency(requesterItems, recency, {
        runnableFirst: true,
      }),
    );
  }

  return {
    items,
    standardAgentIdsToHide,
  };
}

export function createMentionSuggestion(
  qc: QueryClient,
  options: MentionSuggestionOptions = {},
): Omit<SuggestionOptions<MentionItem>, "editor"> {
  const pluginKey = new PluginKey("mentionSuggestion");
  const issueId = options.runtimeMentionIssueId;
  const isLiveIssueMentions = Boolean(issueId);

  function isCurrentUserGuest(wsId: string): boolean {
    const members: MemberWithUser[] =
      qc.getQueryData(workspaceKeys.members(wsId)) ?? [];
    const userId = useAuthStore.getState().user?.id ?? null;
    const myRole = members.find((m) => m.user_id === userId)?.role ?? null;
    return myRole === "guest";
  }

  function buildSyncItems(query: string): MentionItem[] {
    const wsId = getCurrentWsId();
    if (!wsId) return [];

    const members: MemberWithUser[] =
      qc.getQueryData(workspaceKeys.members(wsId)) ?? [];
    const agents: Agent[] = qc.getQueryData(workspaceKeys.agents(wsId)) ?? [];
    const squads: Squad[] = qc.getQueryData(workspaceKeys.squads(wsId)) ?? [];
    const listQueries = qc.getQueriesData<ListIssuesCache>({
      queryKey: issueKeys.list(wsId),
    });
    const cachedResponse = listQueries[0]?.[1];
    const cachedIssues: Issue[] = cachedResponse
      ? flattenIssueBuckets(cachedResponse)
      : [];

    const userId = useAuthStore.getState().user?.id ?? null;
    const myRole = members.find((m) => m.user_id === userId)?.role ?? null;
    const guest = myRole === "guest";

    const q = query.toLowerCase();

    const allItem: MentionItem[] =
      !guest && ("all members".includes(q) || "all".includes(q))
        ? [{ id: "all", label: "All members", type: "all" as const }]
        : [];

    // Member tag priority: initiator > owner > admin > none.
    const tasks: AgentTask[] = issueId
      ? (qc.getQueryData<AgentTask[]>(issueKeys.tasks(issueId)) ?? [])
      : [];
    const initiatorUserId =
      [...tasks]
        .toSorted((a, b) => agentTaskSortTime(b) - agentTaskSortTime(a))
        .find(
          (task) => task.originator_user_id ?? task.attribution?.originator?.id,
        )?.originator_user_id ??
      [...tasks]
        .toSorted((a, b) => agentTaskSortTime(b) - agentTaskSortTime(a))
        .find((task) => task.attribution?.originator?.id)
        ?.attribution?.originator?.id ??
      null;
    const memberTagFor = (
      member: MemberWithUser,
    ): "trigger" | "owner" | "admin" | null => {
      if (initiatorUserId && member.user_id === initiatorUserId) {
        return "trigger";
      }
      if (member.role === "owner") return "owner";
      if (member.role === "admin") return "admin";
      return null;
    };

    const memberItems: MentionItem[] = members
      .filter((m) => !(options.hideGuests && m.role === "guest"))
      .filter(
        (m) =>
          m.name.toLowerCase().includes(q) ||
          matchesPinyinForObject(m, m.name, q),
      )
      .map((m) => ({
        id: m.user_id,
        label: m.name,
        type: "member" as const,
        memberRole: m.role,
        memberTag: memberTagFor(m),
      }));

    const recency = getRecencyMap(wsId);
    const runtimeMentions = buildRuntimeAgentMentions({
      qc,
      wsId,
      issueId,
      query,
      members,
      agents,
      userId,
      myRole,
      recency,
    });

    const runtimes: AgentRuntime[] =
      qc.getQueryData(runtimeKeys.list(wsId)) ?? [];
    const cliFor = (agent: Agent) => {
      const provider =
        resolveAgentRuntimeProvider(agent, runtimes) ?? agent.cli ?? null;
      const runtimeId = agentListRuntimeId(agent);
      const runtime = runtimeId
        ? (runtimes.find((candidate) => candidate.id === runtimeId) ?? null)
        : null;
      return {
        cli: mentionCliFromProvider(provider),
        cliProvider: provider,
        runtimeHost: runtime ? runtimeHostLabel(runtime) : undefined,
      };
    };

    const agentItems: MentionItem[] = agents
      .filter((a) => {
        if (guest || a.archived_at) return false;
        if (runtimeMentions.standardAgentIdsToHide.has(a.id)) return false;
        if (!canAssignAgentToIssue(a, { userId, role: myRole }).allowed) {
          return false;
        }
        const cliInfo = cliFor(a);
        return matchesAgentQuery(
          a,
          query,
          mentionCliFilterTokens(cliInfo.cli, cliInfo.cliProvider),
        );
      })
      .map((a) => ({
        id: a.id,
        label: a.name,
        type: "agent" as const,
        disabledReason: isAgentRuntimeBound(a)
          ? undefined
          : ("agent_runtime_required" as const),
        ...cliFor(a),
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
          (s.name.toLowerCase().includes(q) ||
            matchesPinyinForObject(s, s.name, q)),
      )
      .map((s) => ({
        id: s.id,
        label: s.name,
        type: "squad" as const,
        squadSize: s.member_count ?? s.member_preview?.length ?? null,
        disabledReason:
          activeAgentRuntimeBinding.get(s.leader_id) === false
            ? ("agent_runtime_required" as const)
            : undefined,
      }));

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
          matchesPinyinForObject(i, i.title, trimmedQ),
      )
      .map((issue) => {
        const direct = trimmedQ ? Number(isIssueDirectHit(issue, trimmedQ)) : 0;
        const titleHit =
          !trimmedQ || issue.title.toLowerCase().includes(trimmedQ);
        return {
          issue,
          direct,
          score: !trimmedQ ? 0 : titleHit ? scoreText(issue.title, trimmedQ) : 30,
          time: issue.last_activity_at ?? issue.updated_at ?? "",
        };
      })
      .sort((a, b) => {
        if (trimmedQ) {
          if (b.direct !== a.direct) return b.direct - a.direct;
          if (b.score !== a.score) return b.score - a.score;
        }
        return b.time.localeCompare(a.time);
      })
      .map((entry) => issueToMention(entry.issue));

    const cachedProjects =
      qc.getQueryData<ListProjectsResponse>(projectKeys.list(wsId))?.projects ??
      [];
    const projectItems: MentionItem[] = cachedProjects
      .filter(
        (p) =>
          !p.archived_at &&
          (p.title.toLowerCase().includes(q) ||
            matchesPinyinForObject(p, p.title, q)),
      )
      .map(projectToMention);

    // Guests cannot access /api/docs (MUL-9420): skip doc prefetch and listing for them.
    let docItems: MentionItem[] = [];
    if (!guest) {
      const docTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
      if (!docTree) void qc.prefetchQuery(docTreeOptions(wsId));
      const recentDocIds = getRecentDocIdSet(wsId);
      docItems = matchDocMentions(docTree?.docs ?? [], query, {
        recency,
        recentDocIds,
      });
    }

    return [
      ...runtimeMentions.items,
      ...rankedAiItems,
      ...rankedMemberItems,
      ...allItem,
      ...docItems,
      ...projectItems,
      ...issueItems,
    ];
  }

  function withCachedDocs(items: MentionItem[], query: string): MentionItem[] {
    const wsId = getCurrentWsId();
    if (!wsId || isCurrentUserGuest(wsId)) return items;
    const docTree = qc.getQueryData<DocTree>(docKeys.tree(wsId));
    if (!docTree) return items;
    const listed = new Set(
      items.filter((item) => item.type === "doc").map((item) => item.id),
    );
    const fresh = matchDocMentions(docTree.docs, query, {
      recency: getRecencyMap(wsId),
      recentDocIds: getRecentDocIdSet(wsId),
    }).filter((doc) => !listed.has(doc.id));
    return fresh.length > 0 ? [...items, ...fresh] : items;
  }

  function buildItems(query: string): MentionItem[] {
    if (options.mode === "context") {
      const normalizedQuery = query.trim();
      const contextItems = (options.getContextItems?.() ?? []).filter((item) =>
        matchesMentionQuery(item, query),
      );
      if (!normalizedQuery) return contextItems;
      return mergeMentionItems(contextItems, buildSyncItems(query));
    }
    return buildSyncItems(query);
  }

  const component =
    isLiveIssueMentions && issueId
      ? forwardRef<MentionListRef, MentionListProps>(
          function LiveIssueMentions(props, ref) {
            return (
              <IssueMentionList
                {...props}
                ref={ref}
                client={qc}
                issueId={issueId}
                buildItems={buildItems}
              />
            );
          },
        )
      : MentionList;

  return {
    pluginKey,
    allowSpaces: true,
    allowedPrefixes: null,
    shouldShow: ({ editor, range, transaction }) =>
      isTriggerArmedAt(editor, range.from) &&
      isMentionBoundary(transaction.doc, range.from),
    items: ({ query }) => buildItems(query),
    render: createSuggestionPopupRender<
      MentionItem,
      MentionItem,
      MentionListRef,
      MentionListProps
    >({
      pluginKey,
      component,
      maxHeightCap: 420,
      bottomSheetBelowPx: 768,
      combobox: true,
      subscribe: (refresh) => {
        const wsId = getCurrentWsId();
        const cache = qc.getQueryCache?.();
        if (!wsId || !cache) return () => {};
        const treeKey = JSON.stringify(docKeys.tree(wsId));
        return cache.subscribe((event) => {
          if (
            event.type === "updated" &&
            JSON.stringify(event.query.queryKey) === treeKey
          ) {
            refresh();
          }
        });
      },
      getProps: (props) => {
        const shouldAppendDocs =
          !isLiveIssueMentions &&
          (options.mode !== "context" || Boolean(props.query.trim()));
        return {
          items: shouldAppendDocs
            ? withCachedDocs(props.items, props.query)
            : props.items,
          query: props.query,
          editorDom: props.editor.view.dom,
          command: (item) => {
            options.onSelect?.(item);
            props.command(commandItemForMention(item));
          },
          contextSearch: options.mode === "context",
        };
      },
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}
