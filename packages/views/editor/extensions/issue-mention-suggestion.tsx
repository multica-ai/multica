"use client";

import {
  forwardRef,
  useEffect,
  useImperativeHandle,
  useMemo,
  useRef,
  useState,
} from "react";
import { Extension } from "@tiptap/core";
import Suggestion from "@tiptap/suggestion";
import type { SuggestionOptions } from "@tiptap/suggestion";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import { PluginKey } from "@tiptap/pm/state";
import type { QueryClient } from "@tanstack/react-query";
import { getCurrentWsId } from "@multica/core/platform";
import { flattenIssueBuckets, issueKeys } from "@multica/core/issues/queries";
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
import { isLikelyFullIdentifier, MentionHighlight } from "./mention-highlight";
import { matchesPinyin } from "./pinyin-match";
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
    matchesPinyin(item.title, q)
  );
}

function sortIssueItems(
  items: IssueHashItem[],
  query: string,
  selectedKey: string | null,
): IssueHashItem[] {
  const q = query.trim().toLowerCase();
  const active: IssueHashItem[] = [];
  const cancelled: IssueHashItem[] = [];

  for (const item of items) {
    const closed = item.statusCategory === "closed";
    if (closed && !isIssueDirectHit({ identifier: item.identifier, title: item.title }, q)) {
      cancelled.push(item);
    } else {
      active.push(item);
    }
  }
  const ordered = [...active, ...cancelled];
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
    const trimmedQuery = query.trim();
    const [selectedKey, setSelectedKey] = useScopedSelectionKey(query);
    const handleRowMouseMove = usePointerHoverGuard();
    const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

    useEffect(() => {
      if (!trimmedQuery) {
        setRemoteState({ query: "", items: [] });
        return;
      }
      if (!getCurrentWsId()) return;
      let cancelled = false;
      const controller = new AbortController();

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
            }
          })
          .catch(() => {
            // Drop stale remote results and keep instant local cache results on transient errors.
            if (!cancelled && !controller.signal.aborted) {
              setRemoteState({ query: trimmedQuery, items: [] });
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

    const visible = useMemo(() => {
      const currentRemote = !trimmedQuery
        ? []
        : remoteState.query === trimmedQuery
          ? remoteState.items
          : remoteState.items.filter((item) => matchesIssueQuery(item, trimmedQuery));
      // Ranked searchIssuesLite results lead over unranked list-cache fallbacks (MUL-11002).
      const source = trimmedQuery && currentRemote.length > 0
        ? [...currentRemote, ...items]
        : [...items, ...currentRemote];
      const seen = new Set<string>();
      const merged: IssueHashItem[] = [];
      for (const item of source) {
        if (seen.has(item.id)) continue;
        seen.add(item.id);
        merged.push(item);
      }
      const boosted = boostRecentlyVisitedIssues(merged, recentIssueIds, trimmedQuery);
      return sortIssueItems(boosted, query, selectedKey);
    }, [items, query, recentIssueIds, remoteState, selectedKey, trimmedQuery]);

    const selectedIndex = useMemo(() => {
      if (visible.length === 0) return -1;
      if (selectedKey === null) return 0;
      const idx = visible.findIndex((item) => item.id === selectedKey);
      return idx === -1 ? 0 : idx;
    }, [visible, selectedKey]);

    useEffect(() => {
      if (selectedIndex >= 0) {
        itemRefs.current[selectedIndex]?.scrollIntoView({ block: "nearest" });
      }
    }, [selectedIndex]);

    useImperativeHandle(ref, () => ({
      onKeyDown: ({ event }) => {
        if (isImeComposing(event)) return false;
        if (visible.length === 0) return false;
        const direction = pickerNavigationDirection(event);
        if (direction !== null) {
          const delta = direction === "next" ? 1 : visible.length - 1;
          const next = ((selectedIndex < 0 ? 0 : selectedIndex) + delta) % visible.length;
          setSelectedKey(visible[next]!.id);
          return true;
        }
        if (isPickerAcceptKey(event)) {
          const item = visible[selectedIndex];
          if (item) command(item);
          return true;
        }
        return false;
      },
    }));

    if (visible.length === 0) return null;

    return (
      <div
        data-mc="editor-menu"
        data-kind="issue-hash-mention"
        role="listbox"
        aria-label={t(($) => $.mention.group_issues)}
        className="w-[360px] max-w-[calc(100vw-16px)] max-h-[min(300px,var(--suggestion-available-height,300px))] overflow-y-auto rounded-menu border border-floating-border bg-popover p-1 shadow-menu"
      >
        <div className="flex flex-col gap-px">
          {visible.map((item, index) => {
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
                className={cn(
                  "flex h-8 w-full items-center gap-2 rounded-menu-item px-2 text-left text-label transition-colors",
                  active
                    ? "bg-menu-item-hover text-menu-item-hover-foreground"
                    : "hover:bg-menu-item-hover/60",
                  isDone && "opacity-60",
                  isCancelled && "opacity-55",
                )}
                onMouseMove={(event) => handleRowMouseMove(event, () => setSelectedKey(item.id))}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => command(item)}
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
      const listQueries = qc.getQueriesData<ListIssuesCache>({
        queryKey: issueKeys.list(wsId),
      });
      const cachedResponse = listQueries[0]?.[1];
      const cached = cachedResponse ? flattenIssueBuckets(cachedResponse) : [];
      const q = query.trim().toLowerCase();
      return cached
        .filter((issue) => matchesIssueQuery(toHashItem(issue), query))
        .map((issue) => ({
          issue,
          direct: q ? Number(isIssueDirectHit(issue, q)) : 0,
          score: q ? scoreText(issue.title, q) : 0,
          time: issue.last_activity_at ?? issue.updated_at ?? "",
        }))
        .sort((a, b) => {
          if (q) {
            if (b.direct !== a.direct) return b.direct - a.direct;
            if (b.score !== a.score) return b.score - a.score;
          }
          return b.time.localeCompare(a.time);
        })
        .map((entry) => toHashItem(entry.issue));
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
      getProps: (props) => ({
        items: props.items,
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
