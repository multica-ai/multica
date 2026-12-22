"use client";

import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  BarChart3,
  BookOpenText,
  ChevronLeft,
  Lock,
  Monitor,
  Plug,
  Search,
  X,
} from "@multica/ui/icons";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { SidebarTrigger } from "@multica/ui/components/ui/sidebar";
import { useAuthStore } from "@multica/core/auth";
import { appsOverviewOptions } from "@multica/core/connected-apps";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { isImeComposing } from "@multica/core/utils";
import { memberListOptions, skillListOptions } from "@multica/core/workspace/queries";
import { cn } from "@multica/ui/lib/utils";
import { buildAppDirectory } from "../apps/lib/directory";
import { ActionShortcutKeycaps } from "../common/shortcut-keycaps";
import { useComposioAvailable } from "../common/use-composio-available";
import { useAppShell } from "./app-shell-context";
import { useViewerAppsOverview } from "../common/use-viewer-apps-overview";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { buildRuntimeMachines } from "../runtimes/components/runtime-machines";
import { HighlightText } from "../search/highlight-text";
import { resolveSettingsLocation, settingsHref } from "../settings/components/settings-navigation";
import { searchSettings, type SettingsSearchEntry } from "../settings/components/settings-search";
import { useSettingsSearchIndex } from "../settings/components/use-settings-search-index";
import { useVisibleSettingsTabs } from "../settings/components/use-settings-tabs";
import { WorkspaceAvatar } from "../workspace/workspace-avatar";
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

interface SettingsNavSubgroup {
  key: string;
  label: string;
  isWorkspaceHead?: boolean;
  isSubgroupLabel?: boolean;
  items: SettingsNavRow[];
}

interface SettingsNavScope {
  key: string;
  subgroups: SettingsNavSubgroup[];
}

interface ConsolidatedRouteSearchMeta {
  tab: string;
  href: string;
  title: string;
  scopeLabel: string;
  keywords: readonly string[];
}

/**
 * In-place Settings navigation rendered inside the single V1 sidebar whenever
 * the user opens Settings or any consolidated infrastructure/admin page
 * (Runtimes, Skills, Apps, Usage/Analytics). Eliminates nested double sidebars
 * while mirroring the main Settings sidebar's visual hierarchy and deep search.
 */
export function V1SettingsSidebar({
  showCollapseButton = true,
}: {
  showCollapseButton?: boolean;
} = {}) {
  const { t } = useT("layout");
  const { t: tSettings } = useT("settings");
  const shell = useAppShell();
  const p = useWorkspacePaths();
  const navigation = useNavigation();
  const { pathname, searchParams } = navigation;
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const viewerId = useAuthStore((s) => s.user?.id ?? null);
  const { role } = useCurrentMember(wsId);
  const isGuest = role === "guest";
  const isMember = role === "member";
  const memberWsId = !isGuest && wsId ? wsId : undefined;

  const {
    groups: visibleGroups,
    tabs: visibleTabs = [],
    tabByValue = new Map(),
  } = useVisibleSettingsTabs({ isGuest });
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

  const [query, setQuery] = useState("");
  const [activeResult, setActiveResult] = useState(0);

  const onSettingsRoute = isPathWithin(pathname, p.settings());
  const settingsLocation = onSettingsRoute ? resolveSettingsLocation(searchParams) : null;
  const activeSettingsTab = settingsLocation?.tab ?? null;

  const tabHref = (tab: string) =>
    onSettingsRoute
      ? settingsHref(p.settings(), searchParams, tab)
      : `${p.settings()}?tab=${encodeURIComponent(tab)}`;

  const navScopes = useMemo<SettingsNavScope[]>(() => {
    const result: SettingsNavScope[] = [];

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
        if (items.length > 0) {
          result.push({
            key: "personal",
            subgroups: [
              {
                key: "personal",
                label: scopeGroup.navLabel ?? scopeGroup.label,
                items,
              },
            ],
          });
        }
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

        const subgroups: SettingsNavSubgroup[] = [
          {
            key: "workspace",
            label: scopeGroup.label,
            isWorkspaceHead: true,
            items: workspaceRows,
          },
        ];

        if (issuesSubgroup && issuesSubgroup.entries.length > 0) {
          subgroups.push({
            key: "issues",
            label: issuesSubgroup.label ?? scopeGroup.navLabel ?? scopeGroup.label,
            isSubgroupLabel: Boolean(issuesSubgroup.label),
            items: issuesSubgroup.entries.map((entry) => ({
              id: `settings:${entry.value}`,
              label: entry.label,
              href: tabHref(entry.value),
              icon: entry.icon,
              active: onSettingsRoute && activeSettingsTab === entry.value,
              adminOnly: entry.adminOnly,
            })),
          });
        }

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
        ];
        subgroups.push({
          key: "capabilities",
          label: t(($) => $.v1.settings_capabilities),
          isSubgroupLabel: true,
          items: capabilityRows,
        });

        if (connectionsSubgroup && connectionsSubgroup.entries.length > 0) {
          subgroups.push({
            key: "connections",
            label: connectionsSubgroup.label ?? scopeGroup.navLabel ?? scopeGroup.label,
            isSubgroupLabel: Boolean(connectionsSubgroup.label),
            items: connectionsSubgroup.entries.map((entry) => ({
              id: `settings:${entry.value}`,
              label: entry.label,
              href: tabHref(entry.value),
              icon: entry.icon,
              active: onSettingsRoute && activeSettingsTab === entry.value,
              adminOnly: entry.adminOnly,
            })),
          });
        }

        result.push({
          key: "workspace",
          subgroups,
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
        if (items.length > 0) {
          result.push({
            key: "device",
            subgroups: [
              {
                key: "device",
                label: scopeGroup.navLabel ?? scopeGroup.label,
                items,
              },
            ],
          });
        }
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

  const workspaceScopeLabel = workspace?.name || tSettings(($) => $.page.groups.workspace);
  const consolidatedRoutes = useMemo<ConsolidatedRouteSearchMeta[]>(() => {
    if (isGuest) return [];
    const capabilitiesScope = `${workspaceScopeLabel} › ${t(($) => $.v1.settings_capabilities)}`;
    return [
      {
        tab: "v1-route:usage",
        href: p.usage(),
        title: t(($) => $.nav.usage),
        scopeLabel: workspaceScopeLabel,
        keywords: ["Analytics", "Usage", "用量", "统计"],
      },
      {
        tab: "v1-route:runtimes",
        href: p.runtimes(),
        title: t(($) => $.nav.runtimes),
        scopeLabel: capabilitiesScope,
        keywords: ["Runtimes", "Machines", "Daemon", "运行环境"],
      },
      {
        tab: "v1-route:skills",
        href: p.skills(),
        title: t(($) => $.nav.skills),
        scopeLabel: capabilitiesScope,
        keywords: ["Skills", "技能"],
      },
      ...(appsAvailable
        ? [
            {
              tab: "v1-route:apps",
              href: p.apps(),
              title: t(($) => $.nav.apps),
              scopeLabel: capabilitiesScope,
              keywords: ["Apps", "Connected apps", "应用"],
            },
          ]
        : []),
    ];
  }, [appsAvailable, isGuest, p, t, workspaceScopeLabel]);

  const consolidatedByTab = useMemo(
    () => new Map(consolidatedRoutes.map((route) => [route.tab, route])),
    [consolidatedRoutes],
  );

  const settingsIndex = useSettingsSearchIndex(visibleTabs, { role });
  const combinedSearchIndex = useMemo<SettingsSearchEntry[]>(() => {
    const routeEntries: SettingsSearchEntry[] = consolidatedRoutes.map((route) => ({
      tab: route.tab,
      title: route.title,
      keywords: route.keywords,
    }));
    return [...settingsIndex, ...routeEntries];
  }, [consolidatedRoutes, settingsIndex]);

  const results = useMemo(
    () => searchSettings(combinedSearchIndex, query),
    [combinedSearchIndex, query],
  );

  const openResult = (position: number) => {
    const result = results[position];
    if (!result) return;
    setActiveResult(position);
    const route = consolidatedByTab.get(result.tab);
    if (route) {
      navigation.push(route.href);
      return;
    }
    navigation.push(
      settingsHref(
        p.settings(),
        onSettingsRoute ? searchParams : new URLSearchParams(),
        result.tab,
        {
          section: result.anchor,
          integration: result.integration,
        },
      ),
    );
  };

  return (
    <div data-slot="v1-settings-sidebar" className="flex min-h-0 flex-1 flex-col">
      <div className="px-2.5 pt-1 pb-2.5">
        <div className="mb-2 flex h-8 items-center gap-1">
          <AppLink
            href={backHref}
            data-slot="v1-settings-back"
            className="flex h-8 min-w-0 flex-1 items-center gap-2 rounded-nav-item px-2 text-body font-medium text-foreground transition-colors outline-none hover:bg-sidebar-accent/70 focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
          >
            <ChevronLeft aria-hidden="true" className="size-4 shrink-0 text-muted-foreground" />
            <span className="truncate">{t(($) => $.v1.back_to_workspace)}</span>
          </AppLink>
          {showCollapseButton ? (
            <SidebarTrigger
              className="size-6 shrink-0 text-muted-foreground hover:bg-sidebar-accent/70 hover:text-foreground"
              shortcut={<ActionShortcutKeycaps action="toggleSidebar" />}
              onClick={
                shell
                  ? (event) => {
                      event.preventDefault();
                      shell.toggleNav();
                    }
                  : undefined
              }
            />
          ) : null}
        </div>

        <div className="relative">
          <span className="pointer-events-none absolute top-1/2 left-2 flex size-4 -translate-y-1/2 items-center justify-center text-muted-foreground">
            <Search aria-hidden="true" className="size-3.5" />
          </span>
          <input
            type="search"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveResult(0);
            }}
            onKeyDown={(event) => {
              if (isImeComposing(event)) return;
              if (event.key === "ArrowDown") {
                event.preventDefault();
                setActiveResult((current) =>
                  Math.min(current + 1, Math.max(results.length - 1, 0)),
                );
              } else if (event.key === "ArrowUp") {
                event.preventDefault();
                setActiveResult((current) => Math.max(current - 1, 0));
              } else if (event.key === "Enter") {
                event.preventDefault();
                openResult(activeResult);
              } else if (event.key === "Escape" && query) {
                event.preventDefault();
                setQuery("");
              }
            }}
            placeholder={tSettings(($) => $.page.search)}
            aria-label={tSettings(($) => $.page.search)}
            aria-controls={query ? "v1-settings-search-results" : undefined}
            className="h-8 w-full rounded-lg border border-transparent bg-muted/65 pr-7 pl-8 text-label outline-none transition-[background-color,border-color] duration-150 ease-ui-out placeholder:text-muted-foreground hover:bg-muted/85 focus-visible:border-ring focus-visible:bg-surface focus-visible:ring-1 focus-visible:ring-ring motion-reduce:transition-none [&::-webkit-search-cancel-button]:hidden"
          />
          {query ? (
            <TooltipHint label={tSettings(($) => $.page.search_clear)}>
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label={tSettings(($) => $.page.search_clear)}
                className="absolute top-1/2 right-1.5 flex size-5 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground"
              >
                <X className="size-3.5" aria-hidden="true" />
              </button>
            </TooltipHint>
          ) : null}
        </div>
      </div>

      <nav
        aria-label={tSettings(($) => $.page.title)}
        className="no-scrollbar min-h-0 flex-1 overflow-x-hidden overflow-y-auto px-2.5 pt-0.5 pb-6"
      >
        {query ? (
          <div className="space-y-1">
            <p className="px-2 pb-1 text-caption text-muted-foreground" role="status">
              {results.length > 0
                ? tSettings(($) => $.page.search_results, { count: results.length })
                : tSettings(($) => $.page.search_empty)}
            </p>
            <ul
              id="v1-settings-search-results"
              role="listbox"
              aria-label={tSettings(($) => $.page.search)}
            >
              {results.map((result, position) => {
                const route = consolidatedByTab.get(result.tab);
                const page = route ? undefined : tabByValue.get(result.tab);
                const path = route
                  ? route.scopeLabel
                  : [page?.scopeLabel, result.anchor || result.integration ? page?.label : null]
                      .filter(Boolean)
                      .join(" › ");
                return (
                  <li key={`${result.tab}#${result.anchor ?? ""}#${result.integration ?? ""}`}>
                    <button
                      type="button"
                      role="option"
                      aria-selected={position === activeResult}
                      onClick={() => openResult(position)}
                      onMouseMove={() => setActiveResult(position)}
                      className={cn(
                        "w-full rounded-nav-item px-2 py-2 text-left transition-colors duration-100 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
                        position === activeResult
                          ? "bg-sidebar-accent text-sidebar-accent-foreground"
                          : "hover:bg-sidebar-accent/60",
                      )}
                    >
                      <span className="block truncate text-label font-medium text-foreground">
                        <HighlightText text={result.title} query={query} />
                      </span>
                      {result.snippet ? (
                        <span className="mt-0.5 block truncate text-caption text-muted-foreground">
                          <HighlightText text={result.snippet} query={query} />
                        </span>
                      ) : null}
                      {path ? (
                        <span className="mt-0.5 block truncate text-caption text-muted-foreground">
                          {path}
                        </span>
                      ) : null}
                    </button>
                  </li>
                );
              })}
            </ul>
          </div>
        ) : (
          navScopes.map((scope, scopeIndex) => (
            <div
              key={scope.key}
              className={cn(scopeIndex > 0 && "mt-4 border-t border-surface-border pt-4")}
            >
              {scope.subgroups.map((subgroup, subgroupIndex) => {
                const headingId = `v1-settings-group-${scope.key}-${subgroup.key}`;
                return (
                  <section
                    key={headingId}
                    aria-labelledby={headingId}
                    className={cn(subgroupIndex > 0 && "mt-3.5")}
                  >
                    <div
                      className={cn(
                        "mb-1 flex h-5 min-w-0 items-center px-2",
                        subgroup.isWorkspaceHead ? "gap-2" : "gap-1.5",
                      )}
                    >
                      {subgroup.isWorkspaceHead ? (
                        <span
                          aria-hidden="true"
                          className="inline-flex size-4 shrink-0 items-center justify-center"
                        >
                          <WorkspaceAvatar
                            name={subgroup.label}
                            avatarUrl={workspace?.avatar_url}
                            radius="xs"
                            className="size-4 border-0 text-micro leading-none"
                          />
                        </span>
                      ) : null}
                      <h2
                        id={headingId}
                        className={cn(
                          "min-w-0 truncate font-sans text-caption leading-4",
                          subgroup.isWorkspaceHead
                            ? "font-semibold text-foreground"
                            : subgroup.isSubgroupLabel
                              ? "font-medium text-faint-foreground"
                              : "font-medium text-muted-foreground",
                        )}
                      >
                        {subgroup.label}
                      </h2>
                    </div>
                    <ul className="space-y-px">
                      {subgroup.items.map((item) => {
                        const Icon = item.icon;
                        return (
                          <li key={item.id}>
                            <AppLink
                              href={item.href}
                              data-mc="nav-item"
                              data-active={item.active ? "true" : "false"}
                              aria-current={item.active ? "page" : undefined}
                              className={cn(
                                "flex h-7 items-center gap-2 rounded-nav-item px-2 text-label transition-colors duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
                                item.active
                                  ? "bg-sidebar-accent font-medium text-sidebar-accent-foreground"
                                  : "text-sidebar-foreground hover:bg-sidebar-accent/60 hover:text-foreground",
                              )}
                            >
                              <span className="flex size-4 shrink-0 items-center justify-center">
                                <Icon
                                  aria-hidden="true"
                                  className={cn(
                                    "size-[15px] shrink-0",
                                    item.active
                                      ? "text-sidebar-accent-foreground"
                                      : "text-muted-foreground",
                                  )}
                                />
                              </span>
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
                );
              })}
            </div>
          ))
        )}
      </nav>
    </div>
  );
}
