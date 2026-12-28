"use client";

import { RefreshCw } from "@multica/ui/icons";
import { Command as CommandPrimitive } from "cmdk";
import { useT } from "../i18n";
import { ROW_CLASS, ROW_ICON_CLASS } from "./rows";
import type { ServerSearch } from "./use-server-search";

/**
 * What the rows below do not say about the search behind them: that nothing
 * matched, that comments were not fully searched, or that it failed. The last
 * two must never look like the first (MUL-12195).
 *
 * `empty` is whether the page has no rows for the current query. Plain divs,
 * not cmdk's Empty: rows such as hand-to-agent keep cmdk from ever considering
 * the list empty.
 */
export function ServerSearchStatus({ search, empty }: { search: ServerSearch; empty: boolean }) {
  const { t } = useT("search");
  const { results, isLoading, retry } = search;

  // An empty list that is still loading shows its own spinner, and a retry
  // replaces the failure it answers.
  if (isLoading && (empty || results.failed)) return null;
  const messageClass = empty
    ? "px-4 py-10 text-center text-body text-pretty text-muted-foreground"
    : "px-4 py-1.5 text-caption text-pretty text-muted-foreground";

  if (results.failed) {
    return (
      <>
        <div role="status" className={messageClass}>
          {t(($) => $.search_status.failed)}
        </div>
        <div className="px-1.5 py-0.5">
          <CommandPrimitive.Item
            data-mc="palette-item"
            data-type="command"
            // Never the default selection: Enter right after a failure must
            // not land on it in place of the top result.
            data-no-auto-select="true"
            value="retry-search"
            // Keeps the caret in the search input.
            onMouseDown={(e) => e.preventDefault()}
            onSelect={retry}
            className={ROW_CLASS}
          >
            <RefreshCw className={ROW_ICON_CLASS} />
            <span className="min-w-0 flex-1 truncate">{t(($) => $.search_status.retry)}</span>
          </CommandPrimitive.Item>
        </div>
      </>
    );
  }
  if (results.commentsIncomplete) {
    return (
      <div role="status" className={messageClass}>
        {empty ? t(($) => $.search_status.no_title_matches) : t(($) => $.search_status.comments_incomplete)}
      </div>
    );
  }
  return empty ? <div className={messageClass}>{t(($) => $.empty.no_results)}</div> : null;
}
