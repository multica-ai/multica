"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AlertCircle, Lock, Search, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { prefersReducedMotion } from "@multica/core/appearance";
import { useV1LayoutOverride } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { isImeComposing } from "@multica/core/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { movedAppsHref, resolveSettingsLocation, settingsHref } from "./settings-navigation";
import { AppLink, useNavigation } from "../../navigation";
import { useRestoredScrollRef } from "../../platform/scroll-restoration";
import { AccountTab } from "./account-tab";
import { PreferencesTab } from "./preferences-tab";
import { AppearanceTab } from "./appearance-tab";
import { DeveloperAccessTab } from "./developer-access-tab";
import { WorkspaceTab } from "./workspace-tab";
import { MembersTab } from "./members-tab";
import { CodeTab } from "./code-tab";
import { ChannelsTab } from "./channels-tab";
import { NotificationsTab } from "./notifications-tab";
import { TaxonomyTab } from "./taxonomy-tab";
import { WorkflowsTab } from "../../workflows/workflows-tab";
import { QuickActionsTab } from "./quick-actions-tab";
import { KeyboardShortcutsTab } from "./keyboard-shortcuts-tab";
import { VoiceInputTab } from "./voice-input-tab";
import { PluginsTab } from "./plugins-tab";
import { McpTab } from "./mcp-tab";
import { BillingTab } from "./billing-tab";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsCard,
  SettingsHeaderContext,
  SettingsTab,
  type SettingsHeaderSlots,
} from "./settings-layout";
import { searchSettings } from "./settings-search";
import { HighlightText } from "../../search/highlight-text";
import { useSettingsSearchIndex } from "./use-settings-search-index";
import {
  useVisibleSettingsTabs,
  type SettingsTabMeta,
} from "./use-settings-tabs";
import { wakeupsHref } from "../../autopilots/components/wakeups-tab";
import { CollapsedNavTrigger, PageHeader } from "../../layout/page-header";
import { PanelHeader } from "../../layout/panel-nav";
import { useAppShell, useListColumnCollapsed } from "../../layout/app-shell-context";
import { ListColumn } from "../../layout/list-column";
import { WorkspaceAvatar } from "../../workspace/workspace-avatar";
import { useT } from "../../i18n";
import { getSecretScanningExtension } from "../../extensions";

export interface ExtraSettingsTab {
  value: string;
  label: string;
  icon: React.ComponentType<{ className?: string }>;
  content: React.ReactNode;
}

interface SettingsPageProps {
  /** Device settings supplied by the desktop platform. */
  extraDeviceTabs?: ExtraSettingsTab[];
}

const SETTINGS_HEADER_RAIL = cn(
  "flex min-w-0 flex-1 items-center gap-2",
  "md:pl-[max(1rem,calc(50%-var(--settings-column)/2+2rem))]",
  "md:group-has-[[data-sidebar=trigger]]/settings-header:pl-[max(0px,calc(50%-var(--settings-column)/2-0.25rem))]",
  "md:pr-[max(1.5rem,calc(50%-var(--settings-column)/2+2.5rem))]",
);

const FLASH_MS = 1600;
const ANCHOR_WAIT_MS = 1500;

const EMPTY_EXTRA_DEVICE_TABS: ExtraSettingsTab[] = [];

function renderTabContent(
  tabValue: string,
  extraDeviceTabs: readonly ExtraSettingsTab[],
): React.ReactNode {
  switch (tabValue) {
    case "profile":
      return <AccountTab />;
    case "preferences":
      return <PreferencesTab />;
    case "appearance":
      return <AppearanceTab />;
    case "notifications":
      return <NotificationsTab />;
    case "shortcuts":
      return <KeyboardShortcutsTab />;
    case "access":
      return <DeveloperAccessTab />;
    case "voice-input":
      return <VoiceInputTab />;
    case "workspace":
      return <WorkspaceTab />;
    case "members":
      return <MembersTab />;
    case "billing":
      return <BillingTab />;
    case "workflows":
      return <WorkflowsTab />;
    case "taxonomy":
      return <TaxonomyTab />;
    case "quick-actions":
      return <QuickActionsTab />;
    case "code":
      return <CodeTab />;
    case "channels":
      return <ChannelsTab />;
    case "mcp":
      return <McpTab />;
    case "plugins":
      return <PluginsTab />;
    default: {
      const secretScanning = getSecretScanningExtension()?.settings;
      if (secretScanning && tabValue === secretScanning.value) {
        return <secretScanning.Content />;
      }
      return extraDeviceTabs.find((tab) => tab.value === tabValue)?.content ?? null;
    }
  }
}

export function SettingsPage({
  extraDeviceTabs = EMPTY_EXTRA_DEVICE_TABS,
}: SettingsPageProps = {}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const {
    role,
    isLoading: roleLoading,
    isError: roleLoadError = false,
    isFetching: roleFetching = false,
    refetch: refetchRole,
  } = useCurrentMember(workspace?.id ?? "");
  const [roleRetrying, setRoleRetrying] = useState(false);
  const isMember = role === "member";
  const isGuest = role === "guest";
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const shell = useAppShell();
  const { v1LayoutEnabled } = useV1LayoutOverride(workspace);
  const v1Enabled = shell ? shell.v1Enabled : v1LayoutEnabled;
  const sidebar = useSidebarSafe();
  const hideInnerListColumn = v1Enabled && !sidebar?.isCompact;
  const listCollapsed = useListColumnCollapsed();
  const { groups, tabs, tabByValue } = useVisibleSettingsTabs({
    isGuest,
    extraDeviceTabs,
  });
  const location = resolveSettingsLocation(navigation.searchParams);
  const wakeupsMoved = location.tab === "wakeups";
  const wakeupsTarget = wakeupsHref(paths.autopilots());
  const appsMoved = location.tab === "apps";
  const appsTarget = movedAppsHref(paths.apps(), navigation.searchParams, location.section);
  const { replace } = navigation;
  useEffect(() => {
    if (wakeupsMoved) replace(wakeupsTarget);
    else if (appsMoved) replace(appsTarget);
  }, [wakeupsMoved, wakeupsTarget, appsMoved, appsTarget, replace]);
  const candidate =
    location.tab === "billing" && !tabByValue.has("billing")
      ? "workspace"
      : location.tab;
  const active = tabByValue.get(candidate) ?? tabs[0]!;
  const href = (value: string) =>
    settingsHref(navigation.pathname, navigation.searchParams, value);

  // --- header & sticky mini-title on scroll ---------------------------------
  const [headerTrail, setHeaderTrail] = useState<HTMLElement | null>(null);
  const [headerMeta, setHeaderMeta] = useState<HTMLElement | null>(null);
  const [headerActions, setHeaderActions] = useState<HTMLElement | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
  const [scrolled, setScrolled] = useState(false);
  const headerSlots = useMemo<SettingsHeaderSlots>(
    () => ({
      trail: headerTrail,
      meta: headerMeta,
      actions: headerActions,
      onDetailChange: setDetailOpen,
    }),
    [headerTrail, headerMeta, headerActions],
  );
  const ActiveIcon = active.icon;

  // --- search ---------------------------------------------------------------
  const [query, setQuery] = useState("");
  const [activeResult, setActiveResult] = useState(0);
  const index = useSettingsSearchIndex(tabs, { role });
  const results = useMemo(() => searchSettings(index, query), [index, query]);
  const openResult = (position: number) => {
    const result = results[position];
    if (!result) return;
    setActiveResult(position);
    navigation.push(
      settingsHref(navigation.pathname, navigation.searchParams, result.tab, {
        section: result.anchor,
        integration: result.integration,
      }),
    );
  };

  // --- anchors & scroll restoration ----------------------------------------
  const contentRef = useRef<HTMLDivElement>(null);
  const contentKey = `${active.value}:${location.integration ?? ""}`;
  const restoreScrollRef = useRestoredScrollRef(`settings:${contentKey}`);
  const attachContent = useCallback(
    (el: HTMLDivElement | null) => {
      contentRef.current = el;
      restoreScrollRef(el);
      setScrolled((el?.scrollTop ?? 0) > 28);
    },
    [restoreScrollRef],
  );
  useEffect(() => {
    const anchor = location.section;
    if (!anchor) return;
    let cancelled = false;
    let flashTimer: ReturnType<typeof setTimeout> | undefined;
    const startedAt = Date.now();
    const find = () => {
      if (cancelled) return;
      const target = contentRef.current?.querySelector<HTMLElement>(
        `[${SETTINGS_ANCHOR_ATTR}="${CSS.escape(anchor)}"]`,
      );
      if (!target) {
        if (Date.now() - startedAt < ANCHOR_WAIT_MS) {
          requestAnimationFrame(find);
        }
        return;
      }
      target.scrollIntoView?.({
        block: "center",
        behavior: prefersReducedMotion() ? "auto" : "smooth",
      });
      target.setAttribute("data-flash", "true");
      flashTimer = setTimeout(() => target.removeAttribute("data-flash"), FLASH_MS);
    };
    requestAnimationFrame(find);
    return () => {
      cancelled = true;
      if (flashTimer) clearTimeout(flashTimer);
    };
  }, [active.value, location.section]);

  const navItem = (item: SettingsTabMeta) => {
    const isActive = active.value === item.value;
    return (
      <li key={item.value}>
        <AppLink
          href={href(item.value)}
          data-mc="nav-item"
          data-active={isActive ? "true" : "false"}
          aria-current={isActive ? "page" : undefined}
          className={cn(
            "flex min-h-7 items-center gap-2 rounded-nav-item px-2.5 py-1 text-label transition-[background-color,color,box-shadow] duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
            isActive
              ? "bg-surface font-medium text-foreground shadow-surface ring-1 ring-surface-border"
              : "text-nav-item hover:bg-nav-item-hover hover:text-nav-item-hover-foreground",
          )}
        >
          <item.icon
            className={cn(
              "size-4 shrink-0",
              isActive ? "text-foreground" : "text-muted-foreground",
            )}
            aria-hidden="true"
          />
          <span className="min-w-0 flex-1 truncate">{item.label}</span>
          {isMember && item.adminOnly ? (
            <Lock
              className="size-3 shrink-0 text-faint-foreground"
              aria-label={t(($) => $.page.admin_only)}
            />
          ) : null}
        </AppLink>
      </li>
    );
  };

  const searchResults = (
    <div className="space-y-1">
      <p className="px-3 pb-1 text-caption text-muted-foreground" role="status">
        {results.length > 0
          ? t(($) => $.page.search_results, { count: results.length })
          : t(($) => $.page.search_empty)}
      </p>
      <ul id="settings-search-results" role="listbox" aria-label={t(($) => $.page.search)}>
        {results.map((result, position) => {
          const page = tabByValue.get(result.tab);
          const path = [page?.scopeLabel, result.anchor || result.integration ? page?.label : null]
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
                  "w-full rounded-lg px-3 py-2 text-left transition-colors duration-100 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
                  position === activeResult
                    ? "bg-surface-selected text-surface-selected-foreground"
                    : "hover:bg-surface-hover",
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
                <span className="mt-0.5 block truncate text-caption text-muted-foreground">
                  {path}
                </span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );

  const showTopChromeTitle = detailOpen || scrolled;

  return (
    <div data-mc="settings-page" className="flex min-h-0 flex-1 flex-col overflow-hidden bg-background md:flex-row">
      {!hideInnerListColumn && (
        <ListColumn
          collapsed={listCollapsed}
          // Below md the navigation stacks above the content as a select.
          // Under Multica 1.0 the single outer V1Sidebar transforms in place into
          // the Settings sidebar on wide screens (>= 901px), so unmount this
          // inner ListColumn and its resize handle there; keep the compact
          // mobile select available below md.
          className={cn("max-md:h-auto max-md:w-full", v1Enabled && "md:hidden")}
          innerClassName="border-surface-border max-md:h-auto max-md:w-full max-md:border-r-0 max-md:border-b"
        >
        <PanelHeader as="h1" title={t(($) => $.page.title)} leading={<CollapsedNavTrigger />} />
        <div className="px-4 pb-4 md:hidden">
          <label className="sr-only" htmlFor="settings-navigation">
            {t(($) => $.page.navigate)}
          </label>
          <select
            id="settings-navigation"
            className="h-10 w-full rounded-lg border border-input bg-background px-3 text-body text-foreground outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
            value={active.value}
            onChange={(event) => navigation.push(href(event.target.value))}
          >
            {groups.flatMap((group) =>
              group.subgroups.map((subgroup) => (
                <optgroup
                  key={`${group.key}:${subgroup.key}`}
                  label={subgroup.label ? `${group.label} · ${subgroup.label}` : group.label}
                >
                  {subgroup.entries.map((item) => (
                    <option key={item.value} value={item.value}>
                      {item.label}
                    </option>
                  ))}
                </optgroup>
              )),
            )}
          </select>
        </div>
        <div className="relative mx-2 mb-3 hidden shrink-0 md:block">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-2.5 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground"
          />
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
            placeholder={t(($) => $.page.search)}
            aria-label={t(($) => $.page.search)}
            aria-controls={query ? "settings-search-results" : undefined}
            className="h-8 w-full rounded-lg border border-transparent bg-muted/65 pl-8 pr-7 text-label outline-none transition-[background-color,border-color] duration-150 ease-ui-out placeholder:text-muted-foreground hover:bg-muted/85 focus-visible:border-ring focus-visible:bg-surface focus-visible:ring-1 focus-visible:ring-ring motion-reduce:transition-none [&::-webkit-search-cancel-button]:hidden"
          />
          {query ? (
            <TooltipHint label={t(($) => $.page.search_clear)}>
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label={t(($) => $.page.search_clear)}
                className="absolute right-1.5 top-1/2 flex size-5 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground"
              >
                <X className="size-3.5" aria-hidden="true" />
              </button>
            </TooltipHint>
          ) : null}
        </div>
        <nav
          aria-label={t(($) => $.page.title)}
          className="hidden min-h-0 overflow-x-hidden overflow-y-auto px-2 scrollbar-gutter-panel pb-6 md:block"
        >
          {query ? (
            searchResults
          ) : (
            groups.map((group, groupIndex) => (
              <div
                key={group.key}
                className={cn(
                  groupIndex > 0 && "mt-4 border-t border-surface-border pt-4",
                )}
              >
                {group.subgroups.map((subgroup, subgroupIndex) => {
                  const id = `settings-group-${group.key}-${subgroup.key}`;
                  const isWorkspaceHead =
                    group.key === "workspace" && subgroupIndex === 0;
                  const headingLabel = isWorkspaceHead
                    ? group.label
                    : subgroup.label ?? group.navLabel ?? group.label;
                  return (
                    <section
                      key={id}
                      aria-labelledby={id}
                      className={cn(subgroupIndex > 0 && "mt-3")}
                    >
                      <div
                        className={cn(
                          "mb-1 flex h-5 min-w-0 items-center px-2.5",
                          isWorkspaceHead ? "gap-2" : "gap-1.5",
                        )}
                      >
                        {isWorkspaceHead ? (
                          <span
                            aria-hidden="true"
                            className="inline-flex size-4 shrink-0 items-center justify-center"
                          >
                            <WorkspaceAvatar
                              name={group.label}
                              avatarUrl={workspace?.avatar_url}
                              radius="xs"
                              className="size-4 border-0 text-micro leading-none"
                            />
                          </span>
                        ) : null}
                        <h2
                          id={id}
                          className={cn(
                            "min-w-0 truncate font-sans text-caption leading-4",
                            isWorkspaceHead
                              ? "font-semibold text-foreground"
                              : subgroup.label
                                ? "font-medium text-faint-foreground"
                                : "font-medium text-muted-foreground",
                          )}
                        >
                          {headingLabel}
                        </h2>
                      </div>
                      <ul className="space-y-px">{subgroup.entries.map(navItem)}</ul>
                    </section>
                  );
                })}
              </div>
            ))
          )}
        </nav>
        </ListColumn>
      )}
      <div
        className="flex min-h-0 min-w-0 flex-1 flex-col bg-page-canvas"
        style={{ "--settings-column": active.wide ? "60rem" : "47.5rem" } as React.CSSProperties}
      >
        {/* Slim top chrome: keeps Desktop frameless drag region, collapsed-nav
            trigger, drill-in breadcrumb trails, and a quiet sticky title once
            scrolled past the in-page display heading. */}
        <PageHeader
          className={cn(
            "group/settings-header transition-[border-color] duration-150 ease-ui-out motion-reduce:transition-none",
            showTopChromeTitle ? "border-surface-border" : "border-transparent",
          )}
          leading={
            (v1Enabled ? Boolean(sidebar?.isCompact) : listCollapsed) ? (
              <CollapsedNavTrigger />
            ) : (
              false
            )
          }
        >
          <div className={SETTINGS_HEADER_RAIL}>
            <div
              className={cn(
                "flex min-w-0 flex-1 items-center gap-2 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
                showTopChromeTitle ? "opacity-100" : "pointer-events-none opacity-0",
              )}
              aria-hidden={!showTopChromeTitle || undefined}
            >
              {detailOpen ? (
                <h2 className="flex min-w-0 items-center gap-2 px-2 text-body font-medium">
                  <ActiveIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <AppLink
                    href={href(active.value)}
                    className="shrink-0 text-muted-foreground transition-colors duration-100 ease-ui-out hover:text-foreground motion-reduce:transition-none"
                  >
                    {active.label}
                  </AppLink>
                  <span ref={setHeaderTrail} className="contents" />
                </h2>
              ) : (
                <div className="flex min-w-0 items-center gap-2 px-2 text-body font-medium">
                  <ActiveIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                  <span className="truncate">{active.label}</span>
                  <span ref={setHeaderTrail} className="contents" />
                </div>
              )}
              <span ref={setHeaderMeta} className="contents" />
            </div>
            <div ref={setHeaderActions} className="flex shrink-0 items-center gap-2 empty:hidden" />
          </div>
        </PageHeader>
        <SettingsHeaderContext.Provider value={headerSlots}>
          <div
            ref={attachContent}
            key={contentKey}
            data-tab-scroll-root={`settings:${contentKey}`}
            onScroll={(event) => {
              const nextScrolled = event.currentTarget.scrollTop > 28;
              if (nextScrolled !== scrolled) setScrolled(nextScrolled);
            }}
            className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain [scrollbar-gutter:stable_both-edges]"
          >
            <div className="mx-auto w-full max-w-(--settings-column) px-4 pb-12 pt-3 sm:px-6 md:px-10 md:pb-14 md:pt-4">
              {active.scopeKey === "workspace" && (roleLoadError || roleRetrying) ? (
                <SettingsTab title={active.label} scope="workspace">
                  <SettingsCard>
                    <div
                      role="alert"
                      className="flex items-center justify-between gap-3 px-4 py-3"
                    >
                      <div className="flex min-w-0 items-center gap-2.5 text-label text-foreground">
                        <AlertCircle
                          className="size-4 shrink-0 text-destructive"
                          aria-hidden="true"
                        />
                        <span className="min-w-0 text-pretty">
                          {t(($) => $.members.members_load_failed)}
                        </span>
                      </div>
                      <Button
                        type="button"
                        variant="outline"
                        size="sm"
                        className="shrink-0"
                        disabled={roleFetching || roleRetrying}
                        onClick={() => {
                          if (!refetchRole) return;
                          setRoleRetrying(true);
                          void refetchRole().finally(() => setRoleRetrying(false));
                        }}
                      >
                        {t(($) => $.members.retry)}
                      </Button>
                    </div>
                  </SettingsCard>
                </SettingsTab>
              ) : roleLoading && active.scopeKey === "workspace" ? null : (
                renderTabContent(active.value, extraDeviceTabs)
              )}
            </div>
          </div>
        </SettingsHeaderContext.Provider>
      </div>
    </div>
  );
}
