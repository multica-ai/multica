"use client";

import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { useAppShell } from "./app-shell-context";
import { isPathWithin } from "./panel-nav";

interface TabItem {
  label: string;
  href: string;
  active: boolean;
}

function SectionTabBar({ label, items }: { label: string; items: readonly TabItem[] }) {
  return (
    <nav
      aria-label={label}
      data-slot="v1-section-tabs"
      className="inline-flex h-7 shrink-0 items-center gap-0.5 rounded-lg bg-muted p-0.5"
    >
      {items.map((item) => (
        <AppLink
          key={item.href}
          href={item.href}
          aria-current={item.active ? "page" : undefined}
          className={cn(
            "inline-flex h-6 items-center rounded-md px-2 text-caption font-medium whitespace-nowrap transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
            item.active
              ? "bg-background text-foreground shadow-surface"
              : "text-muted-foreground hover:text-foreground",
          )}
        >
          {item.label}
        </AppLink>
      ))}
    </nav>
  );
}

/**
 * Compact header switcher linking All issues, My issues, and Saved views
 * under Multica 1.0's single `Issues` base entry. Renders nothing while
 * `multica_v1` is off or outside the app shell.
 */
export function V1IssuesTabs({ withDivider = false }: { withDivider?: boolean } = {}) {
  const shell = useAppShell();
  if (!shell?.v1Enabled) return null;
  return <V1IssuesTabsInner withDivider={withDivider} />;
}

function V1IssuesTabsInner({ withDivider }: { withDivider: boolean }) {
  const { t } = useT("layout");
  const p = useWorkspacePaths();
  const { pathname } = useNavigation();
  const guest = useIsGuest(useCurrentWorkspace()?.id);

  const items: TabItem[] = [
    { label: t(($) => $.v1.issues_all), href: p.issues(), active: isPathWithin(pathname, p.issues()) },
    { label: t(($) => $.v1.issues_mine), href: p.myIssues(), active: isPathWithin(pathname, p.myIssues()) },
    ...(!guest
      ? [{ label: t(($) => $.v1.issues_views), href: p.views(), active: isPathWithin(pathname, p.views()) }]
      : []),
  ];

  return (
    <>
      <SectionTabBar label={t(($) => $.nav.issues)} items={items} />
      {withDivider ? <span aria-hidden="true" className="mx-1 h-4 w-px shrink-0 bg-border" /> : null}
    </>
  );
}

/**
 * Compact header switcher linking Agents and Squads inside Multica 1.0's
 * merged Agents directory. Renders nothing while `multica_v1` is off or
 * outside the app shell.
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

  const items: TabItem[] = [
    { label: t(($) => $.nav.agents), href: p.agents(), active: isPathWithin(pathname, p.agents()) },
    { label: t(($) => $.nav.squads), href: p.squads(), active: isPathWithin(pathname, p.squads()) },
  ];

  return <SectionTabBar label={t(($) => $.nav.agents)} items={items} />;
}
