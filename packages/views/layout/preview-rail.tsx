"use client";

import type { ReactNode } from "react";
import { Settings, Users, type IconComponent } from "@multica/ui/icons";
import type { NavPreviewStyle } from "@multica/core/navigation";
import {
  PREVIEW_RAIL_SPACES,
  useCurrentWorkspace,
  useWorkspacePaths,
  type AppSpaceId,
} from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { cn } from "@multica/ui/lib/utils";
import { useRowMenu } from "../common/point-menu";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { AccountMenu } from "./account-menu";
import {
  RailBadgeMark,
  RailSpaceMenu,
  useInboxReturnHref,
  usePeekHandlers,
  useRailBadges,
  type RailBadge,
} from "./app-rail";
import { useAppShell } from "./app-shell-context";
import { RailWorkspaces } from "./rail-workspaces";
import { routeIconForPath } from "./route-icon-components";

type PreviewSpace = (typeof PREVIEW_RAIL_SPACES)[number] | "settings";

const ITEM_CLASS =
  "group relative flex shrink-0 items-center justify-center rounded-rail-item text-rail-item transition-colors outline-none hover:bg-rail-item-hover hover:text-rail-item-active-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring aria-[current=page]:bg-rail-item-active aria-[current=page]:text-rail-item-active-foreground";

function PreviewRailLink({
  space,
  href,
  icon: Icon,
  label,
  fullLabel = label,
  badge,
  labelled,
}: {
  space: PreviewSpace;
  href: string;
  icon: IconComponent;
  label: string;
  /** The entry's whole name, where `label` is a short form that fits the rail. */
  fullLabel?: string;
  badge?: RailBadge;
  labelled: boolean;
}) {
  const shell = useAppShell();
  const active = shell?.space === space;
  // Settings has no standalone preview; it only floats its own list column.
  const peekHandlers = usePeekHandlers(space satisfies AppSpaceId, space !== "settings" || active);
  const { openInNewTab } = useNavigation();
  const rowMenu = useRowMenu();
  const hasMenu = space !== "settings" && !!openInNewTab;
  const link = (
    <AppLink
      href={href}
      data-space={space}
      newTabTitle={fullLabel}
      draggable={false}
      aria-label={labelled && label === fullLabel ? undefined : fullLabel}
      aria-current={active ? "page" : undefined}
      onContextMenu={hasMenu ? rowMenu.openAtPointer : undefined}
      {...peekHandlers}
      className={cn(ITEM_CLASS, labelled ? "h-12 w-full flex-col gap-0.5" : "size-9.5")}
    >
      <span className="relative flex">
        <Icon className="size-[19px]" />
        <RailBadgeMark badge={badge} compact />
      </span>
      {labelled && <span className="max-w-full truncate px-px text-micro">{label}</span>}
    </AppLink>
  );
  return (
    <>
      {labelled && label === fullLabel ? (
        link
      ) : (
        <TooltipHint label={fullLabel} side="right" delay={labelled ? undefined : 0}>
          {link}
        </TooltipHint>
      )}
      {space !== "settings" && rowMenu.menu.point && (
        <RailSpaceMenu space={space} href={href} title={fullLabel} state={rowMenu} reorderable={false} />
      )}
    </>
  );
}

/**
 * The primary navigation of the two styles under comparison (MUL-12800). Both
 * occupy the same 64px beside the content card, so switching never moves the
 * page: `g` draws bare icons on the shell, `b` a dark rounded slab with a small
 * label under each icon. Entries, badges and destinations are shared.
 */
export function PreviewRail({
  navStyle,
  topSlot,
  footerSlot,
  showLabels = false,
  className,
}: {
  navStyle: NavPreviewStyle;
  topSlot?: ReactNode;
  footerSlot?: ReactNode;
  /** Label the icon-only style too, where touch has no hover tooltips. */
  showLabels?: boolean;
  className?: string;
}) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const shell = useAppShell();
  const wsId = useCurrentWorkspace()?.id;
  const { role, isLoading } = useCurrentMember(wsId ?? "");
  const guest = role === "guest";
  const badges = useRailBadges(guest);
  const dark = navStyle === "b";
  const labelled = dark || showLabels;
  const inboxHref = useInboxReturnHref(shell?.spaceHref("inbox", p.inbox()) ?? p.inbox(), wsId);
  const hrefFor = (space: AppSpaceId, home: string) => shell?.spaceHref(space, home) ?? home;

  const items: Record<
    (typeof PREVIEW_RAIL_SPACES)[number],
    { href: string; icon: IconComponent; label: string; fullLabel?: string; badge?: RailBadge }
  > = {
    work: { href: hrefFor("work", p.issues()), icon: routeIconForPath(p.issues()), label: t(($) => $.rail.work) },
    inbox: { href: inboxHref, icon: routeIconForPath(p.inbox()), label: t(($) => $.nav.inbox), badge: badges.work },
    chat: {
      href: hrefFor("chat", p.chat()),
      icon: routeIconForPath(p.chat()),
      label: t(($) => $.rail.chat),
      badge: badges.chat,
    },
    docs: { href: hrefFor("docs", p.docs()), icon: routeIconForPath(p.docs()), label: t(($) => $.rail.docs) },
    team: { href: hrefFor("team", p.agents()), icon: Users, label: t(($) => $.rail.team), badge: badges.team },
    autopilots: {
      href: hrefFor("autopilots", p.autopilots()),
      icon: routeIconForPath(p.autopilots()),
      label: t(($) => $.rail.autopilots),
      fullLabel: t(($) => $.nav.autopilots),
    },
  };
  // A guest has only its Work and Inbox.
  const spaces = PREVIEW_RAIL_SPACES.filter((space) => !guest || space === "work" || space === "inbox");

  return (
    <div
      data-slot="preview-rail"
      data-nav-style={navStyle}
      className={cn("flex h-full w-16 shrink-0 flex-col px-1.5 py-2", className)}
    >
      {topSlot}
      <nav
        aria-label={t(($) => $.rail.label)}
        data-slot="app-rail"
        data-mc="app-rail"
        className={cn(
          "no-scrollbar flex min-h-0 flex-1 flex-col items-center overflow-x-hidden overflow-y-auto py-2",
          // The dark slab restates the dark tokens for its subtree, so its
          // items, badges and focus rings need no colours of their own.
          // In dark mode the shell is that same near-black, so the slab takes the
          // next surface up to keep its edge.
          dark &&
            "dark rounded-page bg-app-shell px-0.5 text-foreground ring-hairline ring-page-border dark:[--app-shell:var(--surface)]!",
        )}
      >
        <RailWorkspaces
          // Centres the 28px tile on the card's 48px header band.
          className="mt-0.5"
          avatarClassName={dark ? "border-transparent bg-foreground text-background" : undefined} />
        {!isLoading && (
          <ul className={cn("mt-4 flex w-full flex-col items-center", labelled ? "gap-1" : "gap-1.5")}>
            {spaces.map((space) => (
              <li key={space} className="flex w-full justify-center">
                <PreviewRailLink space={space} labelled={labelled} {...items[space]} />
              </li>
            ))}
          </ul>
        )}
        <div className="mt-auto flex w-full flex-col items-center gap-2 pt-2">
          {footerSlot}
          <PreviewRailLink
            space="settings"
            href={hrefFor("settings", p.settings())}
            icon={Settings}
            label={t(($) => $.nav.settings)}
            labelled={labelled}
          />
          <AccountMenu />
        </div>
      </nav>
    </div>
  );
}
