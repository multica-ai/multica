"use client";

import { useQuery } from "@tanstack/react-query";
import { autopilotListOptions } from "@multica/core/autopilots/queries";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { cn } from "@multica/ui/lib/utils";
import { isWakeupsTab, wakeupCountsOptions, wakeupsHref } from "../autopilots/components/wakeups-tab";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { useAppShell } from "./app-shell-context";
import { isPathWithin } from "./panel-nav";

interface TabItem {
  label: string;
  href: string;
  active: boolean;
  count?: number;
}

function SectionTabBar({
  label,
  items,
  className,
}: {
  label: string;
  items: readonly TabItem[];
  className?: string;
}) {
  return (
    <nav
      aria-label={label}
      data-slot="v1-section-tabs"
      className={cn("inline-flex h-7 shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5", className)}
    >
      {items.map((item) => (
        <AppLink
          key={item.href}
          href={item.href}
          aria-current={item.active ? "page" : undefined}
          className={cn(
            "inline-flex h-6 min-w-0 items-center gap-1.5 rounded-md px-2 text-caption font-medium whitespace-nowrap transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
            item.active
              ? "bg-background text-foreground shadow-surface"
              : "text-muted-foreground hover:text-foreground",
          )}
        >
          <span className="truncate">{item.label}</span>
          {item.count !== undefined ? (
            <span className="min-w-[2ch] shrink-0 text-center text-micro tabular-nums text-muted-foreground">{item.count > 0 ? item.count : null}</span>
          ) : null}
        </AppLink>
      ))}
    </nav>
  );
}

/**
 * Compact header switcher linking All (merged Squads + Agents), Agents, and
 * Squads inside Multica 1.0's unified Agents directory. Renders nothing while
 * `multica_v1` is off or outside the app shell.
 */
export function V1AgentsDirectoryTabs() {
  const shell = useAppShell();
  if (!shell?.v1Enabled) return null;
  return <V1AgentsDirectoryTabsInner />;
}

function V1AgentsDirectoryTabsInner() {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const { pathname } = useNavigation();
  const onAgentsRoute = isPathWithin(pathname, p.agents());
  const onSquadsRoute = isPathWithin(pathname, p.squads());

  const items: TabItem[] = [
    { label: t(($) => $.nav.agents), href: p.agents(), active: onAgentsRoute },
    { label: t(($) => $.nav.squads), href: p.squads(), active: onSquadsRoute },
  ];

  return <SectionTabBar label={t(($) => $.nav.agents)} items={items} />;
}

/**
 * Compact header switcher linking Autopilots and Workspace Wakeups under
 * Multica 1.0's single `Automation` workbench entry (restoring the Wakeups
 * entry that lived in the retired Autopilots panel).
 */
export function V1AutomationTabs() {
  const shell = useAppShell();
  if (!shell?.v1Enabled) return null;
  return <V1AutomationTabsInner />;
}

function V1AutomationTabsInner() {
  const { t } = useT("layout");
  const { t: tAutopilots } = useT("autopilots");
  const p = useWorkspacePaths();
  const wsId = useCurrentWorkspace()?.id ?? "";
  const { pathname, searchParams } = useNavigation();
  const { data: wakeups } = useQuery({
    ...wakeupCountsOptions(wsId),
    enabled: !!wsId,
  });
  const { data: chatWakeups = [] } = useQuery({
    ...myChatWakeupsOptions(wsId),
    enabled: !!wsId,
  });
  const { data: autopilots = [] } = useQuery({
    ...autopilotListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId,
  });

  const onAutopilots = pathname === p.autopilots();
  const onWakeups = onAutopilots && isWakeupsTab(searchParams);

  const activeAutopilots = autopilots.filter((a) => a.status === "active").length;
  const activeProjectCheckins = projects.filter(
    (proj) => !proj.archived_at && proj.checkin_enabled,
  ).length;
  const activeChatFollowups = chatWakeups.filter((w) => w.status === "active").length;
  const activeIssueFollowups = wakeups?.counts.active ?? 0;

  const items: TabItem[] = [
    {
      label: tAutopilots(($) => $.automation.tabs.routines),
      href: p.autopilots(),
      active: isPathWithin(pathname, p.autopilots()) && !onWakeups,
      count: activeAutopilots + activeProjectCheckins,
    },
    {
      label: tAutopilots(($) => $.automation.tabs.followups),
      href: wakeupsHref(p.autopilots()),
      active: onWakeups,
      count: activeChatFollowups + activeIssueFollowups,
    },
  ];

  // Long tab names shorten on a phone instead of pushing the header's actions off it.
  return <SectionTabBar label={t(($) => $.v1.automation)} items={items} className="min-w-0 shrink" />;
}
