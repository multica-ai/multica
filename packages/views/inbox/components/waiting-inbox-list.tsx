"use client";

import { useCallback, useEffect, useRef } from "react";
import { Bell, Clock3, Hourglass } from "@multica/ui/icons";
import { useViewingTimezone } from "../../common/use-viewing-timezone";
import { useLocale, useT } from "../../i18n";
import { formatWakeupTime, useWakeupText } from "../../issues/components/wakeup-presentation";
import { InboxIssueRow } from "./inbox-issue-row";
import { handleListArrowKey, scrollRowIntoView } from "./inbox-row-navigation";
import type { V1InboxWaitingEntry } from "./v1-inbox-sections";

/**
 * The Waiting tab: each issue an agent will pick back up on its own, and what
 * it waits for. Opening one leaves the wait running.
 */
export function WaitingInboxList({
  wsId,
  entries,
  selectedKey,
  onSelect,
}: {
  wsId: string;
  /** The user's own first, then the rest of the workspace's. */
  entries: readonly V1InboxWaitingEntry[];
  selectedKey: string;
  onSelect: (issueId: string) => void;
}) {
  const { t } = useT("inbox");
  const waitReason = useWaitReason(wsId);
  const listRef = useRef<HTMLDivElement>(null);
  const focusList = useCallback(() => listRef.current?.focus({ preventScroll: true }), []);
  // Arrow keys and J/K can select a row that is scrolled out of sight.
  useEffect(() => {
    if (selectedKey) scrollRowIntoView(listRef.current, listRef.current?.querySelector<HTMLElement>('[aria-current="true"]'));
  }, [selectedKey]);
  if (entries.length === 0) {
    return (
      <div className="flex flex-1 flex-col items-center justify-center px-6 py-16 text-center text-muted-foreground">
        <Hourglass className="mb-3 h-8 w-8 text-faint-foreground" />
        <p className="text-body">{t(($) => $.waiting.view_empty)}</p>
        <p className="mt-1 text-caption">{t(($) => $.waiting.view_empty_description)}</p>
      </div>
    );
  }
  const mineCount = entries.filter((entry) => entry.scope === "mine").length;
  const rows = (listed: readonly V1InboxWaitingEntry[]) =>
    listed.map((entry) => (
      <li key={entry.issue_id}>
        <InboxIssueRow
          wsId={wsId}
          issueId={entry.issue_id}
          title={entry.issue_title}
          identifier={entry.issue_identifier}
          status={entry.issue_status}
          item={entry.item}
          icon={entry.kind === "event" ? Bell : Clock3}
          reason={waitReason(entry)}
          selected={entry.issue_id === selectedKey}
          onSelect={() => onSelect(entry.issue_id)}
        />
      </li>
    ));
  return (
    <div
      ref={listRef}
      data-slot="v1-inbox-waiting"
      tabIndex={-1}
      onKeyDown={(event) =>
        handleListArrowKey(event, {
          keys: entries.map((entry) => entry.issue_id),
          selectedKey,
          focusList,
          onStep: (index) => onSelect(entries[index]!.issue_id),
        })
      }
      className="flex-1 min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel py-2 outline-none"
    >
      <ul className="space-y-px">{rows(entries.slice(0, mineCount))}</ul>
      {mineCount < entries.length && (
        <section className={mineCount > 0 ? "mt-2" : undefined}>
          <h2 className="flex h-6 items-center gap-1.5 px-2 text-micro font-medium tabular-nums text-muted-foreground">
            {t(($) => $.list.working_workspace_others)} · {entries.length - mineCount}
            <span aria-hidden="true" className="h-px flex-1 bg-border/70" />
          </h2>
          <ul className="space-y-px">{rows(entries.slice(mineCount))}</ul>
        </section>
      )}
    </div>
  );
}

/** What an issue waits for, in a few words. */
function useWaitReason(wsId: string) {
  const { t } = useT("inbox");
  const { t: tIssues } = useT("issues");
  const locale = useLocale();
  const timezone = useViewingTimezone();
  const wakeupText = useWakeupText(wsId);
  return (wait: V1InboxWaitingEntry) => {
    if (wait.waiting_source === "blockers_done") return tIssues(($) => $.wakeups.wait.blockers_done);
    if (wait.condition) return wakeupText.waiting(wait);
    if (wait.waiting_source === "child_done") return tIssues(($) => $.wakeups.wait.children_all);
    // A set time names the agent it wakes elsewhere; here only the time matters.
    if (wait.kind === "at" && wait.next_fire_at) {
      return t(($) => $.waiting.resumes_at, { time: formatWakeupTime(wait.next_fire_at, locale, timezone) });
    }
    return wait.kind === "at" ? wakeupText.trigger(wait, true) : wakeupText.waiting(wait);
  };
}
