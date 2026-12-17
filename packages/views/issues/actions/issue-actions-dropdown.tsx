"use client";

import { useState, type MouseEvent, type ReactElement, type ReactNode } from "react";
import type { Issue } from "@multica/core/types";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import { PageWidthMenuControl } from "../../common/page-width-menu-control";
import { shouldOpenRowMenu, useRowMenu } from "../../common/point-menu";
import { isDesktopShell } from "../../platform/local-directory";
import { useIssueActions } from "./use-issue-actions";
import {
  IssueActionsMenuItems,
  dropdownPrimitives,
} from "./issue-actions-menu-items";

interface IssueActionsDropdownProps {
  issue: Issue;
  /** A single React element cloned by Base UI as the trigger (via `render` prop). */
  trigger: ReactElement;
  align?: "start" | "end" | "center";
  /** If set, leave the page after the issue is deleted — back to wherever the
   *  user came from, or to this path when there is no in-app history. */
  onDeletedFallbackPath?: string;
  /** The reader's archived inbox notification for this issue; adds "Restore to inbox". */
  archivedInboxItemId?: string;
  /** Adds "Show in sidebar". */
  onShowInSidebar?: () => void;
  /** Open state shared with a right-click surface, which opens this same
   *  menu at the cursor via `openAtPointer`. */
  rowMenu?: ReturnType<typeof useRowMenu>;
  /** Optional items prepended above the issue actions (e.g. Inbox notification actions). */
  leadingItems?: ReactNode;
  /** Show the device-wide page reading width switcher (issue detail `⋯` menu only). */
  showPageWidth?: boolean;
}

/**
 * Opens an issue page's ⋯ menu at the cursor on a right-click in the page
 * body. Desktop only for now: web keeps the browser's own menu there.
 * Content with a menu of its own — comments, rows, links, fields, selected
 * text — keeps it.
 */
export function useIssuePageMenu() {
  const rowMenu = useRowMenu();
  const onContextMenu = (event: MouseEvent) => {
    if (!isDesktopShell() || !shouldOpenRowMenu(event, { deferToContent: true })) return;
    rowMenu.openAtPointer(event);
  };
  return { rowMenu, onContextMenu };
}

export function IssueActionsDropdown({
  issue,
  trigger,
  align = "end",
  onDeletedFallbackPath,
  archivedInboxItemId,
  onShowInSidebar,
  rowMenu,
  leadingItems,
  showPageWidth = false,
}: IssueActionsDropdownProps) {
  const actions = useIssueActions(issue);
  const [ownOpen, setOwnOpen] = useState(false);
  const open = rowMenu ? rowMenu.menu.open : ownOpen;
  const atPoint = !!rowMenu?.menu.point;
  const close = () => {
    if (rowMenu) rowMenu.setMenu((menu) => ({ ...menu, open: false }));
    else setOwnOpen(false);
  };

  return (
    <DropdownMenu open={open} onOpenChange={rowMenu ? rowMenu.onOpenChange : setOwnOpen}>
      <DropdownMenuTrigger render={trigger} />
      <DropdownMenuContent
        align={atPoint ? "start" : align}
        anchor={rowMenu?.anchor}
        className="w-auto min-w-56 max-w-80"
      >
        {showPageWidth && (
          <>
            <PageWidthMenuControl />
            <DropdownMenuSeparator />
          </>
        )}
        {leadingItems}
        <IssueActionsMenuItems
          issue={issue}
          actions={actions}
          primitives={dropdownPrimitives}
          onClose={close}
          onDeletedFallbackPath={onDeletedFallbackPath}
          archivedInboxItemId={archivedInboxItemId}
          onShowInSidebar={onShowInSidebar}
        />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
