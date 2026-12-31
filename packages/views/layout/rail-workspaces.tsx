"use client";

import { useState, type MouseEvent } from "react";
import { useQuery } from "@tanstack/react-query";
import { PinToggleIcon } from "@multica/ui/components/common/toggle-icons";
import { AppWindow, Check, ChevronDown, Link2, Mail, Pin, Plus, Settings, SlidersHorizontal, UserPlus } from "@multica/ui/icons";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { useCanCreateWorkspace } from "../platform-admin/workspace-assignment";
import {
  inboxUnreadSummaryEnabled,
  inboxUnreadSummaryOptions,
} from "@multica/core/inbox/queries";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import type { InboxWorkspaceUnread, Invitation, Workspace } from "@multica/core/types";
import { useAuthStore } from "@multica/core/auth";
import {
  memberListOptions,
  myInvitationListOptions,
  workspaceListOptions,
} from "@multica/core/workspace/queries";
import { useSetWorkspacePinned } from "@multica/core/workspace/mutations";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { CappedNumberFlow } from "@multica/ui/components/ui/number-flow";
import { Kbd, KbdGlyph } from "@multica/ui/components/ui/kbd";
import { cn } from "@multica/ui/lib/utils";
import { useRowMenu } from "../common/point-menu";
import { useLocale, useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { WorkspaceAvatar } from "../workspace/workspace-avatar";
import { V1_UNREAD_BADGE_CLASS } from "./rail-styles";

// Stable empty defaults: an inline `= []` is a new array every render.
const EMPTY_WORKSPACES: Workspace[] = [];
const EMPTY_INVITATIONS: Invitation[] = [];
const EMPTY_SLUGS: ReadonlySet<string> = new Set();

function selectUnreadCounts(summary: InboxWorkspaceUnread[]) {
  const counts = new Map<string, number>();
  for (const { workspace_id, count } of summary) {
    if (count > 0) counts.set(workspace_id, count);
  }
  return counts;
}

function UnreadDot({ className }: { className?: string }) {
  return <span aria-hidden className={cn("size-2 shrink-0 rounded-full bg-brand", className)} />;
}

// Shift alone, the browser's "open in new window" gesture. Cmd/Ctrl+Shift
// stays the foreground-tab gesture AppLink already handles.
function isNewWindowClick(event: MouseEvent) {
  return event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey;
}

/**
 * Trailing row button that opens the workspace in a new window. It sits
 * inside the row link, so its click cancels the link's navigation and still
 * reaches the menu item, which closes the menu.
 */
function NewWindowButton({ onOpen }: { onOpen: () => void }) {
  const { t } = useT("layout");
  const label = t(($) => $.rail.open_in_new_window);
  return (
    <TooltipHint
      label={label}
      side="right"
      shortcut={
        <Kbd>
          <KbdGlyph name="shift" />
          <span>{t(($) => $.rail.open_in_new_window_click)}</span>
        </Kbd>
      }
    >
      <button
        type="button"
        tabIndex={-1}
        aria-label={label}
        className="-my-1 -mr-1 inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground opacity-0 transition-[opacity,background-color,color] duration-150 motion-reduce:transition-none group-hover/workspace:opacity-100 group-data-highlighted/workspace:opacity-100 hover:bg-surface-selected hover:text-foreground"
        onClick={(event) => {
          event.preventDefault();
          onOpen();
        }}
      >
        <AppWindow />
      </button>
    </TooltipHint>
  );
}

/**
 * Pin toggle that takes the trailing status slot on hover/highlight. Its tone
 * follows the row's unread state, so pinning never hides the unread signal.
 */
function PinButton({ pinned, unread, onToggle }: { pinned: boolean; unread: boolean; onToggle: () => void }) {
  const { t } = useT("layout");
  const label = pinned ? t(($) => $.rail.unpin_workspace) : t(($) => $.rail.pin_workspace);
  return (
    <TooltipHint label={label} side="right">
      <button type="button" aria-label={label} tabIndex={0}
        className={cn("absolute inset-0 flex items-center justify-center rounded-md opacity-0 transition-[opacity,background-color,color] duration-150 motion-reduce:transition-none group-hover/workspace:opacity-100 group-data-highlighted/workspace:opacity-100 focus-visible:opacity-100 hover:bg-surface-selected", unread ? "text-brand" : "text-muted-foreground")}
        onClick={(event) => { event.preventDefault(); event.stopPropagation(); onToggle(); }}
        onKeyDown={(event) => { if (event.key === "Enter" || event.key === " ") event.stopPropagation(); }}
      >
        <PinToggleIcon pinned={pinned} className="size-4" />
      </button>
    </TooltipHint>
  );
}

// A text tag rather than a window glyph, so it never reads as the row
// button that opens a new window.
function OtherWindowMarker() {
  const { t } = useT("layout");
  return (
    <TooltipHint label={t(($) => $.rail.open_in_other_window)} side="right">
      <span className="shrink-0 text-caption text-muted-foreground">
        {t(($) => $.rail.in_other_window)}
      </span>
    </TooltipHint>
  );
}

/**
 * The workspace switcher at the top of the rail: one tile for the current
 * workspace, whatever the workspace count, so the spaces below never move.
 * Its menu lists every workspace, an entry to the invitations page while
 * any are pending, and workspace creation. The menu shows every workspace's
 * unread count. Only other workspaces and invitations light the trigger.
 */
export function RailWorkspaces({
  variant = "tile",
  className,
  onCustomizeSidebar,
}: {
  variant?: "tile" | "row";
  className?: string;
  onCustomizeSidebar?: () => void;
} = {}) {
  const { t } = useT("layout");
  const locale = useLocale();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id;
  const workspaceCreationDisabled = !useCanCreateWorkspace();
  const platformAdmin = useAuthStore((s) => s.user?.platform_admin === true);
  const { t: tWorkspace } = useT("workspace");
  const { data: workspaces = EMPTY_WORKSPACES } = useQuery(workspaceListOptions());
  const { data: invitations = EMPTY_INVITATIONS } = useQuery(myInvitationListOptions());
  // One cross-workspace cache entry; gated on an active workspace since the
  // endpoint resolves through the workspace-member middleware.
  const summary = useQuery({
    ...inboxUnreadSummaryOptions(),
    enabled: inboxUnreadSummaryEnabled(wsId),
    select: selectUnreadCounts,
  });
  const unreadCounts = summary.data;
  const setPinned = useSetWorkspacePinned();
  const { openWorkspaceInNewWindow, workspacesInOtherWindows } = useNavigation();
  // Read when the menu opens: other windows switch workspaces independently.
  const [inOtherWindows, setInOtherWindows] = useState(EMPTY_SLUGS);

  // Right-click on the tile opens a menu for the current workspace itself.
  const tileMenu = useRowMenu();

  const current = workspaces.find((ws) => ws.id === wsId) ?? workspace;
  if (!current) return null;
  const otherUnread = workspaces.some((ws) => ws.id !== wsId && unreadCounts?.has(ws.id));
  const label = t(($) => $.rail.switch_workspace);
  const unreadLabel = `${t(($) => $.nav.inbox)} · ${t(($) => $.panels.work.inbox_show_count)}`;

  return (
    <>
      {tileMenu.menu.point && (
        <WorkspaceTileMenu
          workspace={current}
          state={tileMenu}
          onCustomizeSidebar={onCustomizeSidebar}
        />
      )}
      <DropdownMenu
        onOpenChange={(open) => {
          if (open && workspacesInOtherWindows) {
            setInOtherWindows(new Set(workspacesInOtherWindows()));
          }
        }}
      >
        {variant === "row" ? (
          <DropdownMenuTrigger
            aria-label={label}
            title={current.name}
            onContextMenu={tileMenu.openAtPointer}
            className={cn(
              "relative flex h-7 min-w-0 max-w-full cursor-pointer items-center gap-1.5 rounded-nav-item px-1.5 text-left outline-none transition-colors hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent",
              className,
            )}
          >
            <span className="relative inline-flex shrink-0">
              <WorkspaceAvatar
                name={current.name}
                avatarUrl={current.avatar_url}
                size="sm"
                radius="md"
                className="border-surface-border bg-surface-raised text-foreground"
              />
              {(otherUnread || invitations.length > 0) && (
                <UnreadDot className="absolute -top-0.5 -right-0.5 ring-2 ring-app-shell" />
              )}
            </span>
            <span className="min-w-0 truncate text-body font-medium text-foreground">
              {current.name}
            </span>
            <ChevronDown aria-hidden="true" className="size-3 shrink-0 text-faint-foreground" />
          </DropdownMenuTrigger>
        ) : (
          <TooltipHint label={current.name} side="right">
            <DropdownMenuTrigger
              aria-label={label}
              onContextMenu={tileMenu.openAtPointer}
              className={cn(
                "relative inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-[var(--avatar-radius,var(--radius-md))] outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring",
                className,
              )}
            >
              <WorkspaceAvatar
                name={current.name}
                avatarUrl={current.avatar_url}
                size="md"
                radius="md"
                className="border-surface-border bg-surface-raised text-foreground"
              />
              {(otherUnread || invitations.length > 0) && (
                <UnreadDot className="absolute -top-0.5 -right-0.5 ring-2 ring-app-shell" />
              )}
            </DropdownMenuTrigger>
          </TooltipHint>
        )}
        <DropdownMenuContent
          side={variant === "row" ? "bottom" : "right"}
          align="start"
          sideOffset={variant === "row" ? 6 : 10}
          className="w-auto min-w-[min(16rem,var(--available-width))] max-w-[min(24rem,var(--available-width))]"
        >
          <DropdownMenuGroup className="max-h-80 overflow-y-auto">
            <DropdownMenuLabel className="text-caption text-muted-foreground">
              {t(($) => $.sidebar.workspaces_label)}
            </DropdownMenuLabel>
            {workspaces.map((ws) => {
              const isCurrent = ws.id === wsId;
              const unread = unreadCounts?.get(ws.id) ?? 0;
              const highlightPin = !isCurrent && unread > 0;
              // A workspace shown by another window is focused there by a
              // plain click, so it offers no new window of its own.
              const inOtherWindow = !isCurrent && inOtherWindows.has(ws.slug);
              const openInNewWindow =
                openWorkspaceInNewWindow && !isCurrent && !inOtherWindow
                  ? () => openWorkspaceInNewWindow(ws.slug)
                  : null;
              return (
                <DropdownMenuItem
                  key={ws.id}
                  aria-current={isCurrent ? "page" : undefined}
                  className="group/workspace"
                  onClick={
                    openInNewWindow
                      ? (event: MouseEvent) => {
                          if (event.defaultPrevented || !isNewWindowClick(event)) return;
                          event.preventDefault();
                          openInNewWindow();
                        }
                      : undefined
                  }
                  render={<AppLink href={paths.workspace(ws.slug).issues()} />}
                >
                  <WorkspaceAvatar name={ws.name} avatarUrl={ws.avatar_url} size="sm" />
                  <span className="min-w-0 flex-1 truncate">{ws.name}</span>
                  {isCurrent && <Check />}
                  {unread > 0 && (
                    <CappedNumberFlow
                      value={unread}
                      locales={locale}
                      aria-label={`${unreadLabel} ${unread.toLocaleString(locale)}`}
                      className={V1_UNREAD_BADGE_CLASS}
                    />
                  )}
                  <span className="relative flex size-5 shrink-0 items-center justify-center">
                    {ws.pinned_at && (
                      <Pin className={cn(
                        "size-4 fill-current transition-opacity duration-150 motion-reduce:transition-none group-hover/workspace:opacity-0 group-data-highlighted/workspace:opacity-0",
                        highlightPin ? "text-brand" : "text-muted-foreground",
                      )} />
                    )}
                    <PinButton
                      pinned={!!ws.pinned_at}
                      unread={highlightPin}
                      onToggle={() => setPinned.mutate({ workspaceId: ws.id, pinned: !ws.pinned_at })}
                    />
                  </span>
                  {inOtherWindow && <OtherWindowMarker />}
                  {openInNewWindow && <NewWindowButton onOpen={openInNewWindow} />}
                </DropdownMenuItem>
              );
            })}
          </DropdownMenuGroup>
          {onCustomizeSidebar && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem onClick={onCustomizeSidebar}>
                  <SlidersHorizontal />
                  {t(($) => $.v1.customize_sidebar)}
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </>
          )}
          {invitations.length > 0 && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem render={<AppLink href={paths.invitations()} />}>
                  <Mail />
                  <span className="min-w-0 flex-1 truncate">
                    {t(($) => $.sidebar.pending_invitations_label)}
                  </span>
                  <span className="text-caption text-muted-foreground tabular-nums">
                    {invitations.length}
                  </span>
                  <span className="flex size-5 shrink-0 items-center justify-center">
                    <UnreadDot />
                  </span>
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </>
          )}
          {platformAdmin && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem render={<AppLink href={paths.admin()} />}>
                <Settings />
                {tWorkspace(($) => $.platform_admin.title)}
              </DropdownMenuItem>
            </>
          )}
          {!workspaceCreationDisabled && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuGroup>
                <DropdownMenuItem render={<AppLink href={paths.newWorkspace()} />}>
                  <Plus />
                  {t(($) => $.sidebar.create_workspace)}
                </DropdownMenuItem>
              </DropdownMenuGroup>
            </>
          )}
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}

function WorkspaceTileMenu({
  workspace,
  state,
  onCustomizeSidebar,
}: {
  workspace: Workspace;
  state: ReturnType<typeof useRowMenu>;
  onCustomizeSidebar?: () => void;
}) {
  const { t } = useT("layout");
  const { push, getShareableUrl } = useNavigation();
  const userId = useAuthStore((s) => s.user?.id);
  const { data: members = [] } = useQuery(memberListOptions(workspace.id));
  const role = members.find((member) => member.user_id === userId)?.role;
  const isAdmin = role === "owner" || role === "admin";
  const setPinned = useSetWorkspacePinned();
  const settings = paths.workspace(workspace.slug).settings();
  const pinned = !!workspace.pinned_at;
  const copyLink = async () => {
    if (await copyText(getShareableUrl(paths.workspace(workspace.slug).issues()))) {
      toast.success(t(($) => $.rail.link_copied));
    }
  };

  return (
    <DropdownMenu open={state.menu.open} onOpenChange={state.onOpenChange}>
      <DropdownMenuContent align="start" anchor={state.anchor} className="w-auto min-w-48">
        <div className="flex items-center gap-2 px-2 pt-1 pb-1.5">
          <WorkspaceAvatar name={workspace.name} avatarUrl={workspace.avatar_url} size="sm" />
          <div className="min-w-0">
            <div className="truncate text-body font-medium">{workspace.name}</div>
            <div className="truncate text-caption text-muted-foreground">
              {members.length > 0
                ? t(($) => $.rail.workspace_meta, { slug: workspace.slug, count: members.length })
                : workspace.slug}
            </div>
          </div>
        </div>
        <DropdownMenuSeparator />
        <DropdownMenuItem onClick={() => setPinned.mutate({ workspaceId: workspace.id, pinned: !pinned })}>
          <PinToggleIcon pinned={pinned} className="size-4" />
          {pinned ? t(($) => $.rail.unpin_workspace) : t(($) => $.rail.pin_workspace)}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem onClick={() => void copyLink()}>
          <Link2 />
          {t(($) => $.rail.copy_workspace_link)}
        </DropdownMenuItem>
        <DropdownMenuItem onClick={() => push(settings)}>
          <Settings />
          {t(($) => $.rail.workspace_settings)}
        </DropdownMenuItem>
        {onCustomizeSidebar && (
          <DropdownMenuItem onClick={onCustomizeSidebar}>
            <SlidersHorizontal />
            {t(($) => $.v1.customize_sidebar)}
          </DropdownMenuItem>
        )}
        {isAdmin && (
          <DropdownMenuItem onClick={() => push(`${settings}?tab=members&invite=1`)}>
            <UserPlus />
            {t(($) => $.panels.team.invite_member)}
          </DropdownMenuItem>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
