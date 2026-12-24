"use client";

import {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from "react";
import { Extension } from "@tiptap/core";
import Suggestion from "@tiptap/suggestion";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import { hashKey, type QueryClient } from "@tanstack/react-query";
import { getCurrentWsId } from "@multica/core/platform";
import { flattenIssueBuckets, issueKeys, issueListOptions } from "@multica/core/issues/queries";
import { selectRecentIssues, useRecentIssuesStore } from "@multica/core/issues/stores";
import { issueStatusCategory } from "@multica/core/issues";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { isLocalSearchReady, searchIssuesLite } from "@multica/core/search-index";
import { isIssueDirectHit } from "@multica/core/search/cancelled-rank";
import { isImeComposing } from "@multica/core/utils";
import { isMentionBoundaryAfter } from "@multica/core/markdown";
import type {
  Issue,
  IssueStatus,
  IssueStatusCategory,
  ListIssuesCache,
  SearchIssueResult,
} from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { StatusIcon } from "../../issues/components/status-icon";
import {
  isPickerAcceptKey,
  pickerNavigationDirection,
} from "../../common/picker-keys";
import { useT } from "../../i18n";
import { scoreText } from "../../search/matching";
import { boostRecentlyVisitedIssues } from "../../search/recent-boost";
import {
  isExactIssueQuery,
  isLikelyFullIdentifier,
  MentionHighlight,
} from "./mention-highlight";
import { matchesPinyinForObject } from "./pinyin-match";
import {
  createSuggestionPopupRender,
  usePointerHoverGuard,
  useScopedSelectionKey,
} from "./suggestion-popup";
import { isTriggerArmedAt } from "./suggestion-trigger-arming";

export interface IssueHashItem {
  id: string;
  identifier: string;
  title: string;
  status: IssueStatus;
  statusCategory?: IssueStatusCategory;
  matchSource?: SearchIssueResult["match_source"];
}

interface IssueHashListProps {
  items: IssueHashItem[];
  query: string;
  command: (item: IssueHashItem) => void;
}

export interface IssueHashListRef {
  onKeyDown: (props: { event: KeyboardEvent }) => boolean;
}

const MAX_RESULTS = 10;
const HASH_SEARCH_DEBOUNCE_MS = 120;

function toHashItem(
  issue: Pick<Issue, "id" | "identifier" | "title" | "status"> &
    Partial<Pick<Issue, "status_category">> &
    Partial<Pick<SearchIssueResult, "match_source">>,
): IssueHashItem {
  return {
    id: issue.id,
    identifier: issue.identifier,
    title: issue.title,
    status: issue.status,
    statusCategory: issueStatusCategory(issue) ?? undefined,
    matchSource: issue.match_source,
  };
}

function isHashBoundary(doc: ProseMirrorNode, from: number): boolean {
  const $pos = doc.resolve(from);
  const textBefore = $pos.parent.textBetween(0, $pos.parentOffset, "\uFFFC", "\uFFFC");
  // Never trigger on consecutive `#` (`##`, `###` Markdown headings).
  if (textBefore.endsWith("#")) return false;
  return isMentionBoundaryAfter(textBefore);
}

function matchesIssueQuery(item: IssueHashItem, query: string): boolean {
  const q = query.trim().toLowerCase();
  if (!q) return true;
  return (
    item.identifier.toLowerCase().includes(q) ||
    item.title.toLowerCase().includes(q) ||
    matchesPinyinForObject(item, item.title, q)
  );
}

function hashLifecycleTier(item: IssueHashItem, query: string): 0 | 1 | 2 {
  if (query && isIssueDirectHit({ identifier: item.identifier, title: item.title }, query)) {
    return 0;
  }
  if (item.statusCategory === "closed") return 2;
  if (item.statusCategory === "done") return 1;
  return 0;
}

function hashItemScore(item: IssueHashItem, qLower: string): number {
  if (!qLower) return 0;
  if (isIssueDirectHit({ identifier: item.identifier, title: item.title }, qLower)) return 100;
  const idLower = item.identifier.toLowerCase();
  const idScore = idLower.startsWith(qLower) ? 85 : idLower.includes(qLower) ? 70 : 0;
  return Math.max(idScore, scoreText(item.title, qLower));
}

function sortIssueItems(
  items: IssueHashItem[],
  query: string,
  selectedKey: string | null,
  options?: { rerankByQuery?: boolean; freshIds?: ReadonlySet<string> },
): IssueHashItem[] {
  const q = query.trim().toLowerCase();
  const ordered = [...items].sort((a, b) => {
    if (q) {
      const directDiff =
        Number(isIssueDirectHit({ identifier: b.identifier, title: b.title }, q)) -
        Number(isIssueDirectHit({ identifier: a.identifier, title: a.title }, q));
      if (directDiff !== 0) return directDiff;
    }
    const tierDiff = hashLifecycleTier(a, q) - hashLifecycleTier(b, q);
    if (tierDiff !== 0) return tierDiff;
    if (options?.rerankByQuery && q) {
      const scoreDiff = hashItemScore(b, q) - hashItemScore(a, q);
      if (scoreDiff !== 0) return scoreDiff;
      if (options.freshIds) {
        const freshDiff =
          Number(options.freshIds.has(b.id)) - Number(options.freshIds.has(a.id));
        if (freshDiff !== 0) return freshDiff;
      }
    }
    return 0;
  });

  const sliced = ordered.slice(0, MAX_RESULTS);
  // Preserve an explicit selection on the same query even when async remote
  // results would push it past MAX_RESULTS, without reordering items that are
  // already inside the window.
  if (selectedKey && !sliced.some((item) => item.id === selectedKey)) {
    const selected = ordered.find((item) => item.id === selectedKey);
    if (selected) {
      if (sliced.length >= MAX_RESULTS) {
        sliced[sliced.length - 1] = selected;
      } else {
        sliced.push(selected);
      }
    }
  }
  return sliced;
}

export const IssueHashList = forwardRef<IssueHashListRef, IssueHashListProps>(
  function IssueHashList({ items, query, command }, ref) {
    const { t } = useT("editor");
    const wsId = getCurrentWsId() ?? "";
    const { colorOf: statusColorOf, iconOf: statusIconOf } = useIssueStatuses(wsId);
    const recentIssues = useRecentIssuesStore(selectRecentIssues(wsId || null));
    const recentIssueIds = useMemo(
      () => new Set(recentIssues.map((entry) => entry.id)),
      [recentIssues],
    );
    const [remoteState, setRemoteState] = useState<{ query: string; items: IssueHashItem[] }>({
      query: "",
      items: [],
    });
    const [isSearching, setIsSearching] = useState(false);
    const trimmedQuery = query.trim();
    const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
    const handleRowMouseMove = usePointerHoverGuard();
    const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);
    const listRef = useRef<HTMLDivElement>(null);
    const lastListHeightRef = useRef(0);

    useEffect(() => {
      if (!trimmedQuery) {
        setRemoteState({ query: "", items: [] });
        setIsSearching(false);
        return;
      }
      if (!getCurrentWsId()) {
        setRemoteState({ query: trimmedQuery, items: [] });
        setIsSearching(false);
        return;
      }
      let cancelled = false;
      const controller = new AbortController();
      setIsSearching(true);

      const runSearch = () => {
        void searchIssuesLite({
          q: trimmedQuery,
          limit: MAX_RESULTS,
          include_closed: true,
          signal: controller.signal,
        })
          .then((found) => {
            if (!cancelled && !controller.signal.aborted) {
              setRemoteState({ query: trimmedQuery, items: found.issues.map(toHashItem) });
              setIsSearching(false);
            }
          })
          .catch(() => {
            // Drop stale remote results and keep instant local cache results on transient errors.
            if (!cancelled && !controller.signal.aborted) {
              setRemoteState({ query: trimmedQuery, items: [] });
              setIsSearching(false);
            }
          });
      };

      const delay =
        isLocalSearchReady() || isLikelyFullIdentifier(trimmedQuery)
          ? 0
          : HASH_SEARCH_DEBOUNCE_MS;

      if (delay === 0) {
        runSearch();
        return () => {
          cancelled = true;
          controller.abort();
        };
      }

      const timer = setTimeout(runSearch, delay);
      return () => {
        cancelled = true;
        clearTimeout(timer);
        controller.abort();
      };
    }, [trimmedQuery]);

    const isRefreshing =
      Boolean(trimmedQuery) && (isSearching || remoteState.query !== trimmedQuery);

    const rendered = useMemo<Array<{ item: IssueHashItem; staleDisabled: boolean }>>(() => {
      if (!trimmedQuery) {
        return sortIssueItems(items, "", selectedKey).map((item) => ({
          item,
          staleDisabled: false,
        }));
      }

      const isFreshRemote = remoteState.query === trimmedQuery;
      const awaitingExactIssue = isRefreshing && isExactIssueQuery(trimmedQuery);
      if (isFreshRemote) {
        // Ranked searchIssuesLite results lead over unranked list-cache fallbacks (MUL-11002).
        const source =
          remoteState.items.length > 0
            ? [...remoteState.items, ...items]
            : [...items];
        const seen = new Set<string>();
        const merged: IssueHashItem[] = [];
        for (const item of source) {
          if (seen.has(item.id)) continue;
          seen.add(item.id);
          merged.push(item);
        }
        const boosted = boostRecentlyVisitedIssues(merged, recentIssueIds, trimmedQuery);
        return sortIssueItems(boosted, trimmedQuery, selectedKey).map((item) => ({
          item,
          staleDisabled:
            awaitingExactIssue &&
            !isIssueDirectHit({ identifier: item.identifier, title: item.title }, trimmedQuery),
        }));
      }

      // Stale remote results while the refined query is in flight:
      // re-rank matching candidates against the current query (exact identifier
      // first) and disable non-direct stale-only rows (and cached prefix rows
      // during an exact-identifier query) so Enter never submits the wrong target.
      const freshIds = new Set(items.map((item) => item.id));
      const matchingStale = remoteState.items.filter((item) =>
        matchesIssueQuery(item, trimmedQuery),
      );
      const seen = new Set<string>();
      const merged: IssueHashItem[] = [];
      for (const item of [...items, ...matchingStale]) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        merged.push(item);
      }

      if (merged.length > 0) {
        const sorted = sortIssueItems(merged, trimmedQuery, selectedKey, {
          rerankByQuery: true,
          freshIds,
        });
        return sorted.map((item) => {
          const direct = isIssueDirectHit(
            { identifier: item.identifier, title: item.title },
            trimmedQuery,
          );
          return {
            item,
            staleDisabled:
              (!freshIds.has(item.id) && !direct) || (awaitingExactIssue && !direct),
          };
        });
      }

      // Zero intersection with prior rows while refreshing: keep previous rows
      // visible in disabled state so the popup never disappears mid-typing.
      if (isRefreshing && remoteState.items.length > 0) {
        return remoteState.items.slice(0, MAX_RESULTS).map((item) => ({
          item,
          staleDisabled: true,
        }));
      }

      return [];
    }, [isRefreshing, items, recentIssueIds, remoteState, selectedKey, trimmedQuery]);

    useLayoutEffect(() => {
      if (!isRefreshing && listRef.current) {
        lastListHeightRef.current = listRef.current.offsetHeight;
      }
    }, [isRefreshing, rendered.length]);

    const selectedIndex = useMemo(() => {
      const firstSelectable = rendered.findIndex((entry) => !entry.staleDisabled);
      if (firstSelectable === -1) return -1;
      if (selectedKey === null) return firstSelectable;
      const idx = rendered.findIndex(
        (entry) => entry.item.id === selectedKey && !entry.staleDisabled,
      );
      return idx === -1 ? firstSelectable : idx;
    }, [rendered, selectedKey]);

    useEffect(() => {
      if (selectedIndex >= 0) {
        itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
      }
    }, [selectedIndex]);

    useImperativeHandle(ref, () => ({
      onKeyDown: ({ event }) => {
        if (isImeComposing(event)) return false;
        if (rendered.length === 0) return false;
        const direction = pickerNavigationDirection(event);
        if (direction !== null) {
          const selectableIndexes = rendered.flatMap((entry, index) =>
            entry.staleDisabled ? [] : [index],
          );
          if (selectableIndexes.length === 0) return true;
          const current = selectableIndexes.indexOf(selectedIndex);
          const delta = direction === "next" ? 1 : selectableIndexes.length - 1;
          const next =
            selectableIndexes[
              ((current === -1 ? 0 : current) + delta) % selectableIndexes.length
            ]!;
          setSelectedKey(rendered[next]!.item.id);
          return true;
        }
        if (isPickerAcceptKey(event)) {
          if (selectedIndex < 0) return true;
          const entry = rendered[selectedIndex];
          if (entry && !entry.staleDisabled) command(entry.item);
          return true;
        }
        return false;
      },
    }));

    if (rendered.length === 0) return null;

    const preserveMinHeight =
      isRefreshing && lastListHeightRef.current > 0
        ? lastListHeightRef.current
        : undefined;

    return (
      <div
        ref={listRef}
        data-mc="editor-menu"
        data-kind="issue-hash-mention"
        role="listbox"
        aria-label={t(($) => $.mention.group_issues)}
        aria-busy={isRefreshing || undefined}
        style={preserveMinHeight ? { minHeight: preserveMinHeight } : undefined}
        className="w-[360px] max-w-[calc(100vw-16px)] max-h-[min(300px,var(--suggestion-available-height,300px))] overflow-y-auto rounded-menu border border-floating-border bg-popover p-1 shadow-menu"
      >
        <div className="flex flex-col gap-px">
          {rendered.map(({ item, staleDisabled }, index) => {
            const active = index === selectedIndex;
            const isDone = item.statusCategory === "done";
            const isCancelled = item.statusCategory === "closed";
            return (
              <button
                key={item.id}
                ref={(el) => {
                  itemRefs.current[index] = el;
                }}
                type="button"
                role="option"
                aria-selected={active}
                aria-disabled={staleDisabled || undefined}
                className={cn(
                  "flex h-8 w-full items-center gap-2 rounded-menu-item px-2 text-left text-label transition-colors",
                  active
                    ? "bg-menu-item-hover text-menu-item-hover-foreground"
                    : staleDisabled
                      ? ""
                      : "hover:bg-menu-item-hover/60",
                  staleDisabled && "cursor-not-allowed opacity-45",
                  !staleDisabled && isDone && "opacity-60",
                  !staleDisabled && isCancelled && "opacity-55",
                )}
                onMouseMove={(event) =>
                  handleRowMouseMove(event, () => {
                    if (!staleDisabled) setSelectedKey(item.id);
                  })
                }
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => {
                  if (!staleDisabled) command(item);
                }}
              >
                <span className="flex size-5 shrink-0 items-center justify-center">
                  <StatusIcon
                    status={item.status}
                    color={statusColorOf(item.status)}
                    icon={statusIconOf(item.status)}
                    category={item.statusCategory}
                    className="size-3.5"
                  />
                </span>
                <span className="shrink-0 font-mono text-caption tabular-nums text-muted-foreground">
                  <MentionHighlight text={item.identifier} query={trimmedQuery} />
                </span>
                <span
                  className={cn(
                    "min-w-0 flex-1 truncate text-foreground",
                    isCancelled && "line-through",
                  )}
                >
                  <MentionHighlight text={item.title} query={trimmedQuery} />
                </span>
              </button>
            );
          })}
        </div>
      </div>
    );
  },
);

export function createIssueHashMentionSuggestion(
  qc: QueryClient,
): Omit<SuggestionOptions<IssueHashItem>, "editor"> {
  const pluginKey = new PluginKey("issueHashMentionSuggestion");

  const cachedList = (wsId: string) =>
    qc.getQueriesData<ListIssuesCache>({ queryKey: issueKeys.list(wsId) })[0]?.[1];

  function cachedItems(wsId: string, query: string): IssueHashItem[] {
    const cachedResponse = cachedList(wsId);
    const cached = cachedResponse ? flattenIssueBuckets(cachedResponse) : [];
    const q = query.trim().toLowerCase();
    return cached
      .filter(
        (issue) =>
          !q ||
          issue.identifier.toLowerCase().includes(q) ||
          issue.title.toLowerCase().includes(q) ||
          matchesPinyinForObject(issue, issue.title, q),
      )
      .map((issue) => {
        const direct = q ? Number(isIssueDirectHit(issue, q)) : 0;
        const titleHit = !q || issue.title.toLowerCase().includes(q);
        return {
          issue,
          direct,
          score: !q ? 0 : titleHit ? scoreText(issue.title, q) : 30,
          time: issue.last_activity_at ?? issue.updated_at ?? "",
        };
      })
      .sort((a, b) => {
        if (q) {
          if (b.direct !== a.direct) return b.direct - a.direct;
          if (b.score !== a.score) return b.score - a.score;
        }
        return b.time.localeCompare(a.time);
      })
      .map((entry) => toHashItem(entry.issue));
  }

  return {
    char: "#",
    pluginKey,
    // Disallowing spaces guarantees `# ` at line start immediately hands off
    // to Tiptap's Heading 1 input rule instead of keeping the picker open.
    allowSpaces: false,
    allowedPrefixes: null,
    allow: ({ state, range }) => {
      const $from = state.doc.resolve(range.from);
      const mentionType = state.schema.nodes.mention;
      if (!mentionType || !$from.parent.type.contentMatch.matchType(mentionType)) {
        return false;
      }
      const codeMark = state.schema.marks.code;
      if (codeMark && $from.marks().some((mark) => mark.type === codeMark)) {
        return false;
      }
      return true;
    },
    shouldShow: ({ editor, range, transaction }) => {
      if (!isTriggerArmedAt(editor, range.from)) return false;
      if (!isHashBoundary(transaction.doc, range.from)) return false;
      // Typing `##` for H2 / H3 dismisses the picker immediately.
      const typed = transaction.doc.textBetween(range.from + 1, range.to);
      if (typed.startsWith("#")) return false;
      return true;
    },
    items: ({ query }) => {
      const wsId = getCurrentWsId();
      if (!wsId) return [];
      // An empty query has no search behind it: this list is its only source.
      if (!query.trim() && !cachedList(wsId)) void qc.prefetchQuery(issueListOptions(wsId));
      return cachedItems(wsId, query);
    },
    command: ({ editor, range, props }) => {
      editor
        .chain()
        .focus()
        .insertContentAt(range, [
          {
            type: "mention",
            attrs: {
              id: props.id,
              label: props.identifier,
              type: "issue",
            },
          },
          { type: "text", text: " " },
        ])
        .run();
    },
    render: createSuggestionPopupRender<
      IssueHashItem,
      IssueHashItem,
      IssueHashListRef,
      IssueHashListProps
    >({
      pluginKey,
      component: IssueHashList,
      placement: "bottom-start",
      // The list may land after the keystroke that asked for it.
      subscribe: (refresh) => {
        const wsId = getCurrentWsId();
        if (!wsId) return () => {};
        const listHash = hashKey(issueListOptions(wsId).queryKey);
        return qc.getQueryCache().subscribe((event) => {
          if (event.type === "updated" && event.query.queryHash === listHash) refresh();
        });
      },
      getProps: (props) => ({
        items: props.items.length > 0 ? props.items : cachedItems(getCurrentWsId() ?? "", props.query),
        query: props.query,
        command: props.command,
      }),
      onKeyDown: (ref, props) => ref?.onKeyDown(props) ?? false,
    }),
  };
}

export function createIssueHashMentionExtension(qc: QueryClient) {
  return Extension.create({
    name: "issueHashMention",
    // Match @tiptap/extension-mention (101) so an open `#` issue picker gets
    // first refusal on Enter before submitShortcut (100) and base editor keymaps.
    priority: 101,
    addProseMirrorPlugins() {
      return [
        Suggestion({
          editor: this.editor,
          ...createIssueHashMentionSuggestion(qc),
        }),
      ];
    },
  });
}
