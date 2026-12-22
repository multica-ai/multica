"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  BarChart3,
  BookOpenText,
  ChevronLeft,
  Lock,
  Monitor,
  PanelLeftClose,
  Plug,
  Search,
  X,
} from "@multica/ui/icons";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { useAuthStore } from "@multica/core/auth";
import { appsOverviewOptions } from "@multica/core/connected-apps";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { memberListOptions, skillListOptions } from "@multica/core/workspace/queries";
import { cn } from "@multica/ui/lib/utils";
import { buildAppDirectory } from "../apps/lib/directory";
import { ActionShortcutKeycaps } from "../common/shortcut-keycaps";
import { useComposioAvailable } from "../common/use-composio-available";
import { useViewerAppsOverview } from "../common/use-viewer-apps-overview";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { buildRuntimeMachines } from "../runtimes/components/runtime-machines";
import { resolveSettingsLocation, settingsHref } from "../settings/components/settings-navigation";
import { useVisibleSettingsTabs } from "../settings/components/use-settings-tabs";
import { isPathWithin } from "./panel-nav";
import { useTeamAgentStatus } from "./panels/team-status";
import { useV1SidebarStore } from "@multica/core/navigation";

interface SettingsNavRow {
  id: string;
  label: string;
  href: string;
  icon: React.ComponentType<{ className?: string }>;
  active: boolean;
  adminOnly?: boolean;
  count?: number;
  alertCount?: number;
}

interface SettingsNavGroup {
  id: string;
  label: string;
  items: SettingsNavRow[];
}

/**
 * In-place Settings navigation rendered inside the single V1 sidebar whenever
 * the user opens Settings or any consolidated infrastructure/admin page
 * (Runtimes, Skills, Apps, Usage/Analytics). Eliminates nested double sidebars.
 */
export function V1SettingsSidebar({
  showWebCollapseButton = false,
}: {
  showWebCollapseButton?: boolean;
} = {}) {
  const { t } = useT("layout");
  const { t: tSettings } = useT("settings");
  const { toggleSidebar } = useSidebar();
  const p = useWorkspacePaths();
  const { pathname, searchParams } = useNavigation();
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const viewerId = useAuthStore((s) => s.user?.id ?? null);
  const { role } = useCurrentMember(wsId);
  const isGuest = role === "guest";
  const isMember = role === "member";
  const memberWsId = !isGuest && wsId ? wsId : undefined;

  const { groups: visibleGroups } = useVisibleSettingsTabs({ isGuest });
  const lastWorkspacePath = useV1SidebarStore((s) => (wsId ? s.lastWorkspacePath[wsId] : undefined));
  const backHref = lastWorkspacePath || p.issues();

  const { data: members = [] } = useQuery({
    ...memberListOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: skills = [] } = useQuery({
    ...skillListOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const { data: runtimes = [] } = useQuery({
    ...runtimeListOptions(memberWsId ?? ""),
    enabled: !!memberWsId,
  });
  const appsAvailable = useComposioAvailable();
  const { data: appsRaw } = useQuery({
    ...appsOverviewOptions(memberWsId ?? ""),
    enabled: !!memberWsId && appsAvailable,
  });
  const appsOverview = useViewerAppsOverview(memberWsId ?? "", appsRaw);
  const appsAttention = useMemo(() => {
    if (!appsOverview) return 0;
    return buildAppDirectory({ overview: appsOverview, catalog: [], viewerId }).attention.length;
  }, [appsOverview, viewerId]);

  const { stuck } = useTeamAgentStatus(memberWsId);
  const offlineMachineCount = useMemo(() => {
    const machines = buildRuntimeMachines(runtimes, { now: Date.now() }).filter(
      (machine) => !machine.runtimes.every((runtime) => runtime.provider === "qoder_cloud"),
    );
    return machines.filter((machine) => machine.onlineCount === 0).length;
  }, [runtimes]);
  const runtimeAlertCount = stuck.length > 0 ? Math.max(offlineMachineCount, stuck.length) : 0;

  const [filter, setFilter] = useState("");
  const query = filter.trim().toLowerCase();

  const onSettingsRoute = isPathWithin(pathname, p.settings());
  const settingsLocation = onSettingsRoute ? resolveSettingsLocation(searchParams) : null;
  const activeSettingsTab = settingsLocation?.tab ?? null;

  const tabHref = (tab: string) =>
    onSettingsRoute
      ? settingsHref(p.settings(), searchParams, tab)
      : `${p.settings()}?tab=${encodeURIComponent(tab)}`;

  const navGroups = useMemo<SettingsNavGroup[]>(() => {
    const result: SettingsNavGroup[] = [];

    for (const scopeGroup of visibleGroups) {
      if (scopeGroup.key === "personal") {
        const items: SettingsNavRow[] = scopeGroup.subgroups.flatMap((sg) =>
          sg.entries.map((entry) => ({
            id: `settings:${entry.value}`,
            label: entry.label,
            href: tabHref(entry.value),
            icon: entry.icon,
            active: onSettingsRoute && activeSettingsTab === entry.value,
          })),
        );
        result.push({
          id: "personal",
          label: scopeGroup.navLabel ?? scopeGroup.label,
          items,
        });
      } else if (scopeGroup.key === "workspace") {
        const workspaceSubgroup = scopeGroup.subgroups.find((sg) => sg.key === "workspace");
        const issuesSubgroup = scopeGroup.subgroups.find((sg) => sg.key === "issues");
        const connectionsSubgroup = scopeGroup.subgroups.find((sg) => sg.key === "connections");

        const workspaceRows: SettingsNavRow[] = [];
        for (const entry of workspaceSubgroup?.entries ?? []) {
          workspaceRows.push({
            id: `settings:${entry.value}`,
            label: entry.label,
            href: tabHref(entry.value),
            icon: entry.icon,
            active: onSettingsRoute && activeSettingsTab === entry.value,
            adminOnly: entry.adminOnly,
            count: entry.value === "members" && members.length > 0 ? members.length : undefined,
          });
          if (entry.value === "members") {
            workspaceRows.push({
              id: "route:usage",
              label: t(($) => $.nav.usage),
              href: p.usage(),
              icon: BarChart3,
              active: isPathWithin(pathname, p.usage()),
            });
          }
        }
        for (const entry of issuesSubgroup?.entries ?? []) {
          workspaceRows.push({
            id: `settings:${entry.value}`,
            label: entry.label,
            href: tabHref(entry.value),
            icon: entry.icon,
            active: onSettingsRoute && activeSettingsTab === entry.value,
            adminOnly: entry.adminOnly,
          });
        }
        result.push({
          id: "workspace",
          label: scopeGroup.navLabel ?? scopeGroup.label,
          items: workspaceRows,
        });

        const capabilityRows: SettingsNavRow[] = [
          {
            id: "route:runtimes",
            label: t(($) => $.nav.runtimes),
            href: p.runtimes(),
            icon: Monitor,
            active: isPathWithin(pathname, p.runtimes()),
            alertCount: runtimeAlertCount > 0 ? runtimeAlertCount : undefined,
          },
          {
            id: "route:skills",
            label: t(($) => $.nav.skills),
            href: p.skills(),
            icon: BookOpenText,
            active: isPathWithin(pathname, p.skills()),
            count: skills.length > 0 ? skills.length : undefined,
          },
          ...(appsAvailable
            ? [
                {
                  id: "route:apps",
                  label: t(($) => $.nav.apps),
                  href: p.apps(),
                  icon: Plug,
                  active: isPathWithin(pathname, p.apps()),
                  alertCount: appsAttention > 0 ? appsAttention : undefined,
                },
              ]
            : []),
          ...(connectionsSubgroup?.entries ?? []).map((entry) => ({
            id: `settings:${entry.value}`,
            label: entry.label,
            href: tabHref(entry.value),
            icon: entry.icon,
            active: onSettingsRoute && activeSettingsTab === entry.value,
            adminOnly: entry.adminOnly,
          })),
        ];
        result.push({
          id: "capabilities",
          label: t(($) => $.v1.settings_capabilities),
          items: capabilityRows,
        });
      } else if (scopeGroup.key === "device") {
        const items: SettingsNavRow[] = scopeGroup.subgroups.flatMap((sg) =>
          sg.entries.map((entry) => ({
            id: `settings:${entry.value}`,
            label: entry.label,
            href: tabHref(entry.value),
            icon: entry.icon,
            active: onSettingsRoute && activeSettingsTab === entry.value,
          })),
        );
        result.push({
          id: "device",
          label: scopeGroup.navLabel ?? scopeGroup.label,
          items,
        });
      }
    }

    return result;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- tabHref derives from p/onSettingsRoute/searchParams
  }, [
    visibleGroups,
    onSettingsRoute,
    activeSettingsTab,
    pathname,
    searchParams,
    p,
    members.length,
    skills.length,
    appsAvailable,
    appsAttention,
    runtimeAlertCount,
    t,
  ]);

  const filteredGroups = useMemo(() => {
    if (!query) return navGroups;
    return navGroups
      .map((group) => ({
        ...group,
        items: group.items.filter(
          (item) =>
            item.label.toLowerCase().includes(query) || group.label.toLowerCase().includes(query),
        ),
      }))
      .filter((group) => group.items.length > 0);
  }, [navGroups, query]);

  return (
    <div data-slot="v1-settings-sidebar" className="flex min-h-0 flex-1 flex-col">
      <div className="px-2.5 pt-1 pb-2">
        <div className="mb-2 flex h-8 items-center gap-1">
          <AppLink
            href={backHref}
            data-slot="v1-settings-back"
            className="flex h-8 min-w-0 flex-1 items-center gap-1.5 rounded-nav-item px-2 text-body font-medium text-foreground transition-colors outline-none hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
          >
            <ChevronLeft aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.v1.back_to_workspace)}</span>
          </AppLink>
          {showWebCollapseButton ? (
            <TooltipHint
              label={t(($) => $.v1.collapse_sidebar)}
              shortcut={<ActionShortcutKeycaps action="toggleSidebar" />}
              side="bottom"
            >
              <button
                type="button"
                aria-label={t(($) => $.v1.collapse_sidebar)}
                onClick={toggleSidebar}
                className="inline-flex size-7 shrink-0 cursor-pointer items-center justify-center rounded-md text-muted-foreground transition-colors outline-none hover:bg-sidebar-accent/70 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
              >
                <PanelLeftClose className="size-3.5" aria-hidden="true" />
              </button>
            </TooltipHint>
          ) : null}
        </div>

        <div className="relative">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-faint-foreground"
          />
          <input
            type="search"
            value={filter}
            onChange={(event) => setFilter(event.target.value)}
            placeholder={tSettings(($) => $.page.search)}
            aria-label={tSettings(($) => $.page.search)}
            className="h-8 w-full rounded-lg bg-surface pr-7 pl-8 text-caption text-foreground shadow-surface ring-1 ring-surface-border outline-none placeholder:text-muted-foreground focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-search-cancel-button]:hidden"
          />
          {filter ? (
            <button
              type="button"
              onClick={() => setFilter("")}
              aria-label={tSettings(($) => $.page.search_clear)}
              className="absolute top-1/2 right-1.5 flex size-5 -translate-y-1/2 items-center justify-center rounded-sm text-muted-foreground hover:bg-surface-hover hover:text-foreground"
            >
              <X className="size-3" aria-hidden="true" />
            </button>
          ) : null}
        </div>
      </div>

      <nav
        aria-label={tSettings(($) => $.page.title)}
        className="no-scrollbar min-h-0 flex-1 space-y-4 overflow-x-hidden overflow-y-auto px-2.5 pt-1 pb-4"
      >
        {filteredGroups.map((group) => (
          <section key={group.id} aria-labelledby={`v1-settings-group-${group.id}`}>
            <h2
              id={`v1-settings-group-${group.id}`}
              className="px-2 pb-1 text-micro font-medium text-faint-foreground"
            >
              {group.label}
            </h2>
            <ul className="space-y-0.5">
              {group.items.map((item) => {
                const Icon = item.icon;
                return (
                  <li key={item.id}>
                    <AppLink
                      href={item.href}
                      data-mc="nav-item"
                      aria-current={item.active ? "page" : undefined}
                      className={cn(
                        "flex h-8 items-center gap-2 rounded-nav-item px-2 text-label transition-colors outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring",
                        item.active
                          ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                          : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                      )}
                    >
                      <Icon
                        aria-hidden="true"
                        className={cn(
                          "size-[15px] shrink-0",
                          item.active ? "text-foreground" : "text-muted-foreground",
                        )}
                      />
                      <span className="min-w-0 flex-1 truncate">{item.label}</span>
                      {isMember && item.adminOnly ? (
                        <Lock
                          className="size-3 shrink-0 text-faint-foreground"
                          aria-label={tSettings(($) => $.page.admin_only)}
                        />
                      ) : null}
                      {item.alertCount !== undefined ? (
                        <span className="inline-flex h-[17px] min-w-[17px] shrink-0 items-center justify-center rounded-full bg-warning-soft px-1 text-micro font-semibold tabular-nums text-warning">
                          {item.alertCount}
                        </span>
                      ) : item.count !== undefined ? (
                        <span className="shrink-0 text-micro tabular-nums text-faint-foreground">
                          {item.count}
                        </span>
                      ) : null}
                    </AppLink>
                  </li>
                );
              })}
            </ul>
          </section>
        ))}
      </nav>
    </div>
  );
}
