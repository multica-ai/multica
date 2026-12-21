"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useState, useEffect, useCallback, useRef } from "react";
import type { Issue } from "@multica/core/types";
import { isLocalSearchReady, searchIssues } from "@multica/core/search-index";
import { matchesPinyin } from "@multica/core/search/pinyin";
import { isLikelyFullIdentifier } from "../editor/extensions/mention-highlight";
import {
  Command,
  CommandDialog,
  CommandInput,
  CommandList,
  CommandEmpty,
  CommandGroup,
  CommandItem,
} from "@multica/ui/components/ui/command";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { StatusIcon } from "../issues/components/status-icon";
import { useT } from "../i18n";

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
  isSelectable?: (issue: Issue) => boolean;
}

export function IssuePickerModal({
  open,
  onOpenChange,
  onOpenChangeComplete,
  title,
  description,
  excludeIds,
  onSelect,
  suggestions,
  closeOnSelect = true,
  error,
  pending = false,
  isSelectable,
}: IssuePickerModalProps) {
  const { t } = useT("modals");
  const { colorOf, iconOf } = useIssueStatuses(useWorkspaceId());
  const [query, setQuery] = useState("");
  const [resultsState, setResultsState] = useState<{ query: string; issues: Issue[] }>({
    query: "",
    issues: [],
  });
  const [isLoading, setIsLoading] = useState(false);
  // The row whose write is in flight, so a picker that stays open on select
  // shows where the click landed until the caller closes it.
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const debounceRef = useRef<ReturnType<typeof setTimeout>>(undefined);
  const abortRef = useRef<AbortController>(undefined);
  const selectable = useCallback(
    (issue: Issue) => !excludeIds.includes(issue.id) && (isSelectable?.(issue) ?? true),
    [excludeIds, isSelectable],
  );
  const suggestionGroups = (suggestions ?? [])
    .map((group) => ({ ...group, issues: group.issues.filter(selectable) }))
    .filter((group) => group.issues.length > 0);

  useEffect(() => {
    if (!open) {
      if (debounceRef.current) clearTimeout(debounceRef.current);
      if (abortRef.current) abortRef.current.abort();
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
          const res = await searchIssues({
            q: trimmed,
            limit: 20,
            include_closed: true,
            scope: "title",
            signal: controller.signal,
          });
          if (!controller.signal.aborted) {
            setResultsState({ query: trimmed, issues: res.issues.filter(selectable) });
            setIsLoading(false);
          }
        } catch {
          if (!controller.signal.aborted) {
            setResultsState({ query: trimmed, issues: [] });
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
  const visibleResults = !trimmedQuery
    ? []
    : resultsState.query === trimmedQuery
      ? resultsState.issues
      : resultsState.issues.filter((issue) => {
          const qLower = trimmedQuery.toLowerCase();
          return (
            issue.identifier.toLowerCase().includes(qLower) ||
            issue.title.toLowerCase().includes(qLower) ||
            matchesPinyin(issue.title, qLower)
          );
        });

  const row = (issue: Issue) => (
    <CommandItem
      key={issue.id}
      value={issue.id}
      onSelect={() => {
        if (pending) return;
        setSelectedId(issue.id);
        onSelect(issue);
        if (closeOnSelect) onOpenChange(false);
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
      <span className="truncate">{issue.title}</span>
      {pending && selectedId === issue.id && <Spinner className="ml-auto size-3.5 shrink-0 text-muted-foreground" />}
    </CommandItem>
  );

  return (
    <CommandDialog
      open={open}
      onOpenChange={onOpenChange}
      onOpenChangeComplete={(nextOpen) => {
        if (!nextOpen) {
          setQuery("");
          setResultsState({ query: "", issues: [] });
          setIsLoading(false);
          setSelectedId(null);
        }
        onOpenChangeComplete?.(nextOpen);
      }}
      title={title}
      description={description}
    >
      <Command shouldFilter={false}>
        <CommandInput
          placeholder={t(($) => $.issue_picker.search_placeholder)}
          value={query}
          onValueChange={(v) => {
            setQuery(v);
            search(v);
          }}
        />
        {error && <p role="alert" className="px-3 py-2 text-caption text-destructive">{error}</p>}
        <CommandList aria-busy={pending || undefined}>
          {isLoading && visibleResults.length === 0 && (
            <div className="py-6 text-center text-body text-muted-foreground">
              {t(($) => $.issue_picker.searching)}
            </div>
          )}
          {!isLoading && trimmedQuery && visibleResults.length === 0 && (
            <CommandEmpty>{t(($) => $.issue_picker.no_results)}</CommandEmpty>
          )}
          {!isLoading && !trimmedQuery && suggestionGroups.length === 0 && (
            <div className="py-6 text-center text-body text-muted-foreground">
              {t(($) => $.issue_picker.prompt_to_search)}
            </div>
          )}
          {!isLoading && !trimmedQuery &&
            suggestionGroups.map((group) => (
              <CommandGroup key={group.key} heading={group.heading}>
                {group.issues.map(row)}
              </CommandGroup>
            ))}
          {visibleResults.length > 0 && <CommandGroup>{visibleResults.map(row)}</CommandGroup>}
        </CommandList>
      </Command>
    </CommandDialog>
  );
}
