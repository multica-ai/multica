"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useState, useEffect, useCallback, useLayoutEffect, useMemo, useRef } from "react";
import type { Issue } from "@multica/core/types";
import {
  isLocalSearchReady,
  resolveSearchIssue,
  searchIssuesLite,
  type SearchIssueLite,
} from "@multica/core/search-index";
import { isIssueDirectHit } from "@multica/core/search/cancelled-rank";
import { matchesPinyinForObject } from "@multica/core/search/pinyin";
import { isLikelyFullIdentifier } from "../editor/extensions/mention-highlight";
import { scoreText } from "../search/matching";
import {
  Command,
  CommandDialog,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
} from "@multica/ui/components/ui/command";
import { Button } from "@multica/ui/components/ui/button";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { cn } from "@multica/ui/lib/utils";
import { StatusIcon } from "../issues/components/status-icon";
import { useT } from "../i18n";

/** Minimal issue fields available on both RAM search candidates and full suggestions. */
export type IssuePickerCandidate = Pick<Issue, "id" | "identifier" | "title" | "status"> & {
  status_category?: Issue["status_category"];
  project_id?: Issue["project_id"];
  parent_issue_id?: Issue["parent_issue_id"];
  duplicate_of?: Issue["duplicate_of"];
};

/** Issues offered before the user types, under a heading. */
export interface IssuePickerSuggestionGroup {
  key: string;
  heading: string;
  issues: Issue[];
}

interface IssuePickerModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onOpenChangeComplete?: (open: boolean) => void;
  title: string;
  description: string;
  excludeIds: string[];
  onSelect: (issue: Issue) => void;
  closeOnSelect?: boolean;
  error?: string;
  pending?: boolean;
  /** Shown while the query is empty; groups without issues are skipped. */
  suggestions?: IssuePickerSuggestionGroup[];
  /** Drops issues from results and suggestions alike; excludeIds always applies. */
  isSelectable?: (issue: IssuePickerCandidate) => boolean;
}

const MAX_PICKER_RESULTS = 20;

function pickerLifecycleTier(issue: IssuePickerCandidate, query: string): 0 | 1 | 2 {
  if (isIssueDirectHit(issue, query)) return 0;
  const cat = issueStatusCategory(issue);
  if (cat === "closed") return 2;
  if (cat === "done") return 1;
  return 0;
}

function pickerStaleScore(issue: IssuePickerCandidate, qLower: string): number {
  if (isIssueDirectHit(issue, qLower)) return 100;
  const idLower = issue.identifier.toLowerCase();
  const idScore = idLower.startsWith(qLower) ? 85 : idLower.includes(qLower) ? 70 : 0;
  return Math.max(idScore, scoreText(issue.title, qLower));
}

function matchesPickerQuery(issue: IssuePickerCandidate, trimmedQuery: string): boolean {
  const qLower = trimmedQuery.toLowerCase();
  return (
    issue.identifier.toLowerCase().includes(qLower) ||
    issue.title.toLowerCase().includes(qLower) ||
    matchesPinyinForObject(issue, issue.title, qLower)
  );
}

export function IssuePickerModal({
  title,
  description,
  onOpenChangeComplete,
  ...props
}: IssuePickerModalProps) {
  return (
    <CommandDialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      onOpenChangeComplete={onOpenChangeComplete}
      title={title}
      description={description}
    >
      <IssuePickerCommand {...props} />
    </CommandDialog>
  );
}

// Both shells unmount the command after their exit transition, resetting the
// search without emptying the list while the surface is still visible.
export function IssuePickerCommand({
  open,
  onOpenChange,
  inlineLabel,
  excludeIds,
  onSelect,
  suggestions,
  closeOnSelect = true,
  error,
  pending = false,
  isSelectable,
}: Omit<IssuePickerModalProps, "title" | "description" | "onOpenChangeComplete"> & {
  inlineLabel?: string;
}) {
  const { t: searchText } = useT("search");
  const { t: layoutText } = useT("layout");
  const inputRef = useRef<HTMLInputElement>(null);
  const { t } = useT("modals");
  const { colorOf, iconOf } = useIssueStatuses(useWorkspaceId());
  const [query, setQuery] = useState("");
  const [resultsState, setResultsState] = useState<{
    query: string;
    issues: SearchIssueLite[];
    failed?: boolean;
  }>({ query: "", issues: [] });
  const [isLoading, setIsLoading] = useState(false);
  // The row whose write or on-demand hydration is in flight, so a picker that
  // stays open on select shows where the click landed until the caller closes it.
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [resolvingId, setResolvingId] = useState<string | null>(null);
  const [activeSelection, setActiveSelection] = useState<{ query: string; value: string }>({
    query: "",
    value: "",
  });
  const debounceRef = useRef<ReturnType<typeof setTimeout>>(undefined);
  const abortRef = useRef<AbortController>(undefined);
  const mountedRef = useRef(true);
  const selectSeqRef = useRef(0);
  const listRef = useRef<HTMLDivElement>(null);
  const lastListHeightRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      selectSeqRef.current += 1;
    };
  }, []);

  const selectable = useCallback(
    (issue: IssuePickerCandidate) => !excludeIds.includes(issue.id) && (isSelectable?.(issue) ?? true),
    [excludeIds, isSelectable],
  );
  const selectableRef = useRef(selectable);
  selectableRef.current = selectable;
  const onSelectRef = useRef(onSelect);
  onSelectRef.current = onSelect;
  const closeOnSelectRef = useRef(closeOnSelect);
  closeOnSelectRef.current = closeOnSelect;
  const onOpenChangeRef = useRef(onOpenChange);
  onOpenChangeRef.current = onOpenChange;

  const suggestionGroups = useMemo(
    () =>
      (suggestions ?? [])
        .map((group) => ({ ...group, issues: group.issues.filter(selectable) }))
        .filter((group) => group.issues.length > 0),
    [suggestions, selectable],
  );

  useEffect(() => {
    if (!open) {
      if (debounceRef.current) clearTimeout(debounceRef.current);
      if (abortRef.current) abortRef.current.abort();
      selectSeqRef.current += 1;
      setResolvingId(null);
    }
    return () => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
      if (abortRef.current) abortRef.current.abort();
    };
  }, [open]);

  const search = useCallback(
    (q: string) => {
      if (debounceRef.current) clearTimeout(debounceRef.current);
      if (abortRef.current) abortRef.current.abort();

      const trimmed = q.trim();
      if (!trimmed) {
        setResultsState({ query: "", issues: [] });
        setIsLoading(false);
        return;
      }

      setIsLoading(true);
      const run = async () => {
        const controller = new AbortController();
        abortRef.current = controller;
        try {
          const res = await searchIssuesLite({
            q: trimmed,
            limit: MAX_PICKER_RESULTS,
            include_closed: true,
            signal: controller.signal,
          });
          if (!controller.signal.aborted) {
            setResultsState({ query: trimmed, issues: res.issues.filter(selectable) });
            setIsLoading(false);
          }
        } catch {
          if (!controller.signal.aborted) {
            setResultsState({ query: trimmed, issues: [], failed: true });
            setIsLoading(false);
          }
        }
      };

      const delay = isLocalSearchReady() || isLikelyFullIdentifier(trimmed) ? 0 : 300;
      if (delay === 0) {
        void run();
      } else {
        debounceRef.current = setTimeout(() => {
          void run();
        }, delay);
      }
    },
    [selectable],
  );

  const trimmedQuery = query.trim();
  const isRefreshing = Boolean(trimmedQuery) && (isLoading || resultsState.query !== trimmedQuery);

  const renderedResults = useMemo<Array<{ issue: SearchIssueLite; staleDisabled: boolean }>>(() => {
    if (!trimmedQuery) return [];
    if (resultsState.query === trimmedQuery) {
      // Fresh response for current query: keep exact direct hits first and demote
      // done/cancelled behind active rows while preserving engine order within tiers.
      const sorted = [...resultsState.issues].sort((a, b) => {
        const directDiff =
          Number(isIssueDirectHit(b, trimmedQuery)) - Number(isIssueDirectHit(a, trimmedQuery));
        if (directDiff !== 0) return directDiff;
        return pickerLifecycleTier(a, trimmedQuery) - pickerLifecycleTier(b, trimmedQuery);
      });
      return sorted.slice(0, MAX_PICKER_RESULTS).map((issue) => ({ issue, staleDisabled: false }));
    }

    // Stale response from an earlier query while the refined query is in flight:
    // re-rank matching rows against the current query (exact identifier first)
    // and disable non-direct stale rows so Enter never submits the wrong issue.
    const qLower = trimmedQuery.toLowerCase();
    const matched = resultsState.issues
      .filter((issue) => matchesPickerQuery(issue, trimmedQuery))
      .sort((a, b) => {
        const directDiff =
          Number(isIssueDirectHit(b, trimmedQuery)) - Number(isIssueDirectHit(a, trimmedQuery));
        if (directDiff !== 0) return directDiff;
        const tierDiff = pickerLifecycleTier(a, trimmedQuery) - pickerLifecycleTier(b, trimmedQuery);
        if (tierDiff !== 0) return tierDiff;
        return pickerStaleScore(b, qLower) - pickerStaleScore(a, qLower);
      })
      .slice(0, MAX_PICKER_RESULTS);

    if (matched.length > 0) {
      return matched.map((issue) => ({
        issue,
        staleDisabled: !isIssueDirectHit(issue, trimmedQuery),
      }));
    }

    // Zero intersection with prior rows while refreshing: keep previous rows
    // visible in disabled state so list height stays steady without flashing "Searching...".
    if (isRefreshing && resultsState.issues.length > 0) {
      return resultsState.issues
        .slice(0, MAX_PICKER_RESULTS)
        .map((issue) => ({ issue, staleDisabled: true }));
    }

    return [];
  }, [isRefreshing, resultsState, trimmedQuery]);

  const selectableIds = useMemo(() => {
    if (trimmedQuery) {
      return renderedResults.filter((r) => !r.staleDisabled).map((r) => r.issue.id);
    }
    return suggestionGroups.flatMap((g) => g.issues.map((i) => i.id));
  }, [renderedResults, suggestionGroups, trimmedQuery]);

  const activeValue = useMemo(() => {
    if (
      activeSelection.query === trimmedQuery &&
      activeSelection.value &&
      selectableIds.includes(activeSelection.value)
    ) {
      return activeSelection.value;
    }
    return selectableIds[0] ?? "";
  }, [activeSelection, selectableIds, trimmedQuery]);

  // Capture settled list height so narrowing/refreshing keeps layout steady.
  useLayoutEffect(() => {
    if (!isRefreshing && listRef.current) {
      lastListHeightRef.current = listRef.current.offsetHeight;
    }
  }, [isRefreshing, renderedResults.length, suggestionGroups.length]);

  const handleSelectSuggestion = (issue: Issue) => {
    if (pending || resolvingId) return;
    if (!selectableRef.current(issue)) return;
    selectSeqRef.current += 1;
    setSelectedId(issue.id);
    onSelect(issue);
    if (closeOnSelect) onOpenChange(false);
  };

  const handleSelectLite = (candidate: SearchIssueLite, staleDisabled: boolean) => {
    if (pending || resolvingId || staleDisabled) return;
    const seq = ++selectSeqRef.current;
    setSelectedId(candidate.id);
    setResolvingId(candidate.id);
    void resolveSearchIssue(candidate).then((full) => {
      // Ignore stale completions after close, reopen, unmount, or a newer pick.
      if (!mountedRef.current || selectSeqRef.current !== seq) return;
      setResolvingId(null);
      if (!full) return;
      // Re-validate the hydrated full record against the latest caller rules
      // (e.g. if it became a duplicate or moved projects since indexing).
      if (!selectableRef.current(full)) return;
      onSelectRef.current(full);
      if (closeOnSelectRef.current) onOpenChangeRef.current(false);
    });
  };

  const busy = pending || resolvingId !== null;

  const renderRow = (
    issue: IssuePickerCandidate,
    onPick: () => void,
    staleDisabled = false,
  ) => (
    <CommandItem
      key={issue.id}
      value={issue.id}
      disabled={staleDisabled}
      aria-disabled={staleDisabled || undefined}
      className={cn(staleDisabled && "pointer-events-none opacity-45")}
      onSelect={() => {
        if (staleDisabled) return;
        onPick();
      }}
    >
      <StatusIcon
        status={issue.status}
        color={colorOf(issue.status)}
        icon={iconOf(issue.status)}
        category={issueStatusCategory(issue) ?? undefined}
        className="h-3.5 w-3.5 shrink-0"
      />
      <span className="text-muted-foreground shrink-0">{issue.identifier}</span>
      <span className={inlineLabel ? "line-clamp-2 min-w-0 wrap-anywhere" : "truncate"}>
        {issue.title}
      </span>
      {busy && selectedId === issue.id && (
        <Spinner className="ml-auto size-3.5 shrink-0 text-muted-foreground" />
      )}
    </CommandItem>
  );

  const preserveMinHeight =
    isRefreshing && renderedResults.length > 0 && lastListHeightRef.current > 0
      ? lastListHeightRef.current
      : undefined;

  return (
    <Command
      label={inlineLabel}
      shouldFilter={false}
      value={activeValue}
      onValueChange={(v) => setActiveSelection({ query: trimmedQuery, value: v })}
    >
      <CommandInput
        ref={inputRef}
        placeholder={inlineLabel ?? t(($) => $.issue_picker.search_placeholder)}
        value={query}
        onValueChange={(v) => {
          setQuery(v);
          search(v);
        }}
      />
      {error && <p role="alert" className="px-3 py-2 text-caption text-destructive">{error}</p>}
      <CommandList
        ref={listRef}
        aria-busy={busy || isRefreshing || undefined}
        style={preserveMinHeight ? { minHeight: preserveMinHeight } : undefined}
      >
        {isRefreshing && renderedResults.length === 0 && (
          <div className="py-6 text-center text-body text-muted-foreground">
            {t(($) => $.issue_picker.searching)}
          </div>
        )}
        {!isRefreshing && trimmedQuery && renderedResults.length === 0 && (
          <CommandEmpty>
            {inlineLabel ? (
              <div role="status" className="flex items-center justify-center gap-2">
                {resultsState.failed
                  ? searchText(($) => $.search_status.failed)
                  : t(($) => $.issue_picker.no_results)}
                <Button
                  type="button"
                  size="xs"
                  variant="outline"
                  onKeyDown={(event) => {
                    // Let the button handle Enter before cmdk consumes it.
                    if (event.key === "Enter") event.stopPropagation();
                  }}
                  onClick={() => {
                    inputRef.current?.focus();
                    const next = resultsState.failed ? query : "";
                    setQuery(next);
                    search(next);
                  }}
                >
                  {resultsState.failed
                    ? searchText(($) => $.search_status.retry)
                    : layoutText(($) => $.collection.clear_search)}
                </Button>
              </div>
            ) : t(($) => $.issue_picker.no_results)}
          </CommandEmpty>
        )}
        {!isRefreshing && !trimmedQuery && suggestionGroups.length === 0 && (
          <div className="py-6 text-center text-body text-muted-foreground">
            {t(($) => $.issue_picker.prompt_to_search)}
          </div>
        )}
        {!isRefreshing && !trimmedQuery &&
          suggestionGroups.map((group) => (
            <CommandGroup key={group.key} heading={group.heading}>
              {group.issues.map((issue) =>
                renderRow(issue, () => handleSelectSuggestion(issue)),
              )}
            </CommandGroup>
          ))}
        {renderedResults.length > 0 && (
          <CommandGroup>
            {renderedResults.map(({ issue, staleDisabled }) =>
              renderRow(issue, () => handleSelectLite(issue, staleDisabled), staleDisabled),
            )}
          </CommandGroup>
        )}
      </CommandList>
    </Command>
  );
}
