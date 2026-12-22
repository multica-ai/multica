"use client";

import type { ReactNode } from "react";
import { ChevronRight } from "@multica/ui/icons";
import {
  DEFAULT_V1_SIDEBAR_PREFS,
  useV1SidebarStore,
} from "@multica/core/navigation";
import type { InboxItem } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";
import { InboxList } from "./inbox-list";
import { InboxListItem } from "./inbox-list-item";

/**
 * Multica 1.0 Attention Center Inbox list: renders `Needs me` on top and a
 * collapsible `Working` shelf below whenever any visible inbox issue has an
 * active agent run. Both sections reuse the exact same `InboxListItem` row
 * semantics and open the standard issue detail view on click.
 */
export function V1InboxSplitList({
  wsId,
  needsMeItems,
  workingItems,
  selectedKey,
  onSelect,
  onAction,
  emptyLabel,
  emptyAction,
  workingOnlyFilter = false,
}: {
  wsId: string;
  needsMeItems: InboxItem[];
  workingItems: InboxItem[];
  selectedKey: string;
  onSelect: (item: InboxItem) => void;
  onAction: (id: string) => void;
  emptyLabel?: string;
  emptyAction?: ReactNode;
  /** True when the user explicitly filtered the Inbox to agent=working. */
  workingOnlyFilter?: boolean;
}) {
  const { t } = useT("inbox");
  const persistedCollapsed = useV1SidebarStore(
    (s) => (s.byWorkspace[wsId] ?? DEFAULT_V1_SIDEBAR_PREFS).inboxWorkingCollapsed,
  );
  const setInboxWorkingCollapsed = useV1SidebarStore((s) => s.setInboxWorkingCollapsed);

  // When nothing is actively running, delegate directly to the standard list
  // so empty states and virtualization behave identically to legacy Inbox.
  if (workingItems.length === 0) {
    return (
      <InboxList
        items={needsMeItems}
        view="inbox"
        selectedKey={selectedKey}
        onSelect={onSelect}
        onAction={onAction}
        emptyLabel={emptyLabel}
        emptyAction={emptyAction}
      />
    );
  }

  const selectionInWorking =
    Boolean(selectedKey) &&
    workingItems.some((item) => (item.issue_id ?? item.id) === selectedKey);
  const workingOpen = workingOnlyFilter || selectionInWorking || !persistedCollapsed;
  const hideNeedsMePane = workingOnlyFilter && needsMeItems.length === 0;

  return (
    <div
      data-slot="v1-inbox-split-list"
      className="flex min-h-0 flex-1 flex-col overflow-hidden"
    >
      {!hideNeedsMePane && (
        <div
          data-slot="v1-inbox-needs-me"
          className={cn(
            "flex min-h-0 flex-col overflow-hidden",
            needsMeItems.length > 0 ? "flex-1" : "shrink-0",
          )}
        >
          {needsMeItems.length > 0 ? (
            <InboxList
              items={needsMeItems}
              view="inbox"
              selectedKey={selectedKey}
              onSelect={onSelect}
              onAction={onAction}
              emptyLabel={emptyLabel}
              emptyAction={emptyAction}
            />
          ) : (
            <div className="px-4 py-3 text-caption text-muted-foreground">
              {t(($) => $.list.needs_me_caught_up)}
            </div>
          )}
        </div>
      )}

      <section
        data-slot="v1-inbox-working"
        aria-label={t(($) => $.list.working_title)}
        className={cn(
          "flex min-h-0 flex-col bg-sidebar",
          !hideNeedsMePane && "border-t border-border",
          hideNeedsMePane || needsMeItems.length === 0
            ? "flex-1"
            : workingOpen
              ? "max-h-[45%] shrink-0"
              : "shrink-0",
        )}
      >
        <button
          type="button"
          data-slot="v1-inbox-working-toggle"
          aria-expanded={workingOpen}
          onClick={() => setInboxWorkingCollapsed(wsId, workingOpen)}
          className="flex h-8 shrink-0 items-center justify-between px-3 text-micro font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
        >
          <span className="inline-flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="size-1.5 shrink-0 rounded-full bg-info"
            />
            <span className="text-info">{t(($) => $.list.working_title)}</span>
            <span className="tabular-nums text-faint-foreground">
              {workingItems.length}
            </span>
          </span>
          <ChevronRight
            aria-hidden="true"
            className={cn(
              "size-3 text-faint-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
              workingOpen && "rotate-90",
            )}
          />
        </button>

        {workingOpen && (
          <div className="min-h-0 flex-1 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel pb-1.5">
            {workingItems.map((item) => (
              <InboxListItem
                key={item.id}
                item={item}
                view="inbox"
                isSelected={(item.issue_id ?? item.id) === selectedKey}
                onClick={() => onSelect(item)}
                onAction={() => onAction(item.id)}
              />
            ))}
          </div>
        )}
      </section>
    </div>
  );
}
