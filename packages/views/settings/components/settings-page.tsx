"use client";

import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { motion } from "motion/react";
import { Lock, Search, X } from "@multica/ui/icons";
import { prefersReducedMotion, useReducedMotion } from "@multica/core/appearance";
import { MULTICA_V1_FLAG } from "@multica/core/feature-flags";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { isImeComposing } from "@multica/core/utils";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { movedAppsHref, resolveSettingsLocation, settingsHref } from "./settings-navigation";
import { AppLink, useNavigation } from "../../navigation";
import { useRestoredScrollRef } from "../../platform/scroll-restoration";
import { AccountTab } from "./account-tab";
import { PreferencesTab } from "./preferences-tab";
import { AppearanceTab } from "./appearance-tab";
import { TokensTab } from "./tokens-tab";
import { WorkspaceTab } from "./workspace-tab";
import { MembersTab } from "./members-tab";
import { CodeTab } from "./code-tab";
import { ChannelsTab } from "./channels-tab";
import { NotificationsTab } from "./notifications-tab";
import { LabelsTab } from "./labels-tab";
import { WorkflowsTab } from "../../workflows/workflows-tab";
import { PropertiesTab } from "./properties-tab";
import { QuickActionsTab } from "./quick-actions-tab";
import { KeyboardShortcutsTab } from "./keyboard-shortcuts-tab";
import { VoiceInputTab } from "./voice-input-tab";
import { PluginsTab } from "./plugins-tab";
import { McpTab } from "./mcp-tab";
import { MulticaMcpTab } from "./multica-mcp-tab";
import { BillingTab } from "./billing-tab";
import {
  SETTINGS_ANCHOR_ATTR,
  SettingsHeaderContext,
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
import { useListColumnCollapsed } from "../../layout/app-shell-context";
import { ListColumn } from "../../layout/list-column";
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

/**
 * The header's title and actions sit on the body's centred column
 * (`--settings-column`, padded `md:px-10`), not on the page gutter: on a
 * window wider than the column they would otherwise not share an edge.
 *
 * `50%` is half the header's content box, which is the page minus
 * `PAGE_GUTTER` on each side, so `50% - column / 2` is the column's offset
 * inside it. The title's `h2` adds `px-2`, so `+ 2rem` lands its icon on the
 * body's 40px inset. A collapsed-nav trigger before the rail takes 36px of
 * that offset. Below `md` the page stacks and the header keeps the gutter.
 */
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
    case "voice-input":
      return <VoiceInputTab />;
    case "tokens":
      return <TokensTab />;
    case "workspace":
      return <WorkspaceTab />;
    case "members":
      return <MembersTab />;
    case "billing":
      return <BillingTab />;
    case "workflows":
      return <WorkflowsTab />;
    case "labels":
      return <LabelsTab />;
    case "properties":
      return <PropertiesTab />;
    case "quick-actions":
      return <QuickActionsTab />;
    case "code":
      return <CodeTab />;
    case "channels":
      return <ChannelsTab />;
    case "mcp":
      return <McpTab />;
    case "multica-mcp":
      return <MulticaMcpTab />;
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
  const reduceMotion = useReducedMotion();
  const workspace = useCurrentWorkspace();
  const { role, isLoading: roleLoading } = useCurrentMember(workspace?.id ?? "");
  const isMember = role === "member";
  // A guest (MUL-9420) has personal settings only.
  const isGuest = role === "guest";
  const navigation = useNavigation();
  const paths = useWorkspacePaths();
  const v1Enabled = workspace?.feature_flags?.[MULTICA_V1_FLAG] === true;
  const sidebar = useSidebarSafe();
  const hideInnerListColumn = v1Enabled && !sidebar?.isCompact;
  const listCollapsed = useListColumnCollapsed();
  const { groups, tabs, tabByValue } = useVisibleSettingsTabs({
    isGuest,
    extraDeviceTabs,
  });
  const location = resolveSettingsLocation(navigation.searchParams);
  // Wakeup defaults moved to the issue wakeups list; old links land there.
  const wakeupsMoved = location.tab === "wakeups";
  const wakeupsTarget = wakeupsHref(paths.autopilots());
  // The workspace's apps and accounts moved to their own page.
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

  // --- header ---------------------------------------------------------------
  const [headerTrail, setHeaderTrail] = useState<HTMLElement | null>(null);
  const [headerMeta, setHeaderMeta] = useState<HTMLElement | null>(null);
  const [headerActions, setHeaderActions] = useState<HTMLElement | null>(null);
  const [detailOpen, setDetailOpen] = useState(false);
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

  // --- anchors --------------------------------------------------------------
  // Search results and legacy `?section=` links name an anchor inside the
  // page. Tab content can still be loading on the first frame, so wait briefly
  // for the anchor before scrolling it into view and flashing it.
  const contentRef = useRef<HTMLDivElement>(null);
  // Every settings page shares the route, so each restores its own offset.
  const contentKey = `${active.value}:${location.integration ?? ""}`;
  const restoreScrollRef = useRestoredScrollRef(`settings:${contentKey}`);
  const attachContent = useCallback(
    (el: HTMLDivElement | null) => {
      contentRef.current = el;
      restoreScrollRef(el);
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

  const navItem = (item: SettingsTabMeta) => (
    <li key={item.value}>
      <AppLink
        href={href(item.value)}
        data-mc="nav-item"
        data-active={active.value === item.value ? "true" : "false"}
        aria-current={active.value === item.value ? "page" : undefined}
        className={cn(
          "flex min-h-8 items-center gap-2.5 rounded-nav-item px-3 py-1.5 text-body transition-colors focus-visible:outline-2 focus-visible:outline-ring",
          active.value === item.value
            ? "bg-nav-item-active text-nav-item-active-foreground hover:bg-nav-item-active"
            : "text-nav-item hover:bg-nav-item-hover hover:text-nav-item-hover-foreground",
        )}
      >
        <item.icon className="size-4 shrink-0" aria-hidden="true" />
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
                  "w-full rounded-lg px-3 py-2 text-left transition-colors focus-visible:outline-2 focus-visible:outline-ring",
                  position === activeResult
                    ? "bg-surface-selected text-surface-selected-foreground"
                    : "hover:bg-surface-hover",
                )}
              >
                <span className="block truncate text-body">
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
            className="h-10 w-full rounded-lg border border-input bg-background px-3 text-body text-foreground focus-visible:outline-2 focus-visible:outline-ring"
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
        {/* Same insets as a nav row: the border on the row highlight's edge,
            the glyph on the icon column, the text on the label column. */}
        <div className="relative mx-2 mb-3 hidden shrink-0 md:block">
          <Search
            aria-hidden="true"
            className="pointer-events-none absolute left-3 top-1/2 size-4 -translate-y-1/2 text-muted-foreground"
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
            className="h-8 w-full rounded-lg border border-input bg-transparent pl-[37px] pr-8 text-body outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring dark:bg-input/30 [&::-webkit-search-cancel-button]:hidden"
          />
          {query ? (
            <TooltipHint label={t(($) => $.page.search_clear)}>
              <button
                type="button"
                onClick={() => setQuery("")}
                aria-label={t(($) => $.page.search_clear)}
                className="absolute right-1.5 top-1/2 flex size-6 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-surface-hover hover:text-foreground"
              >
                <X className="size-3.5" aria-hidden="true" />
              </button>
            </TooltipHint>
          ) : null}
        </div>
        <nav
          aria-label={t(($) => $.page.title)}
          className="hidden min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel pb-6 md:block"
        >
          {query ? (
            searchResults
          ) : (
            // One level of headings: each page names its own scope in a badge,
            // so the nav only groups. Same section rhythm as the space panels.
            groups.flatMap((group) =>
              group.subgroups.map((subgroup) => {
                const id = `settings-group-${group.key}-${subgroup.key}`;
                return (
                  <section key={id} aria-labelledby={id} className="mt-5 first:mt-0">
                    <h2
                      id={id}
                      className="flex h-7 min-w-0 items-center px-3 text-caption font-medium text-muted-foreground"
                    >
                      <span className="truncate">
                        {subgroup.label ?? group.navLabel ?? group.label}
                      </span>
                    </h2>
                    <ul className="space-y-px">{subgroup.entries.map(navItem)}</ul>
                  </section>
                );
              }),
            )
          )}
        </nav>
        </ListColumn>
      )}
      <div
        className="flex min-h-0 min-w-0 flex-1 flex-col"
        style={{ "--settings-column": active.wide ? "64rem" : "56rem" } as React.CSSProperties}
      >
        <PageHeader
          className="group/settings-header"
          leading={v1Enabled || listCollapsed ? <CollapsedNavTrigger /> : false}
        >
          <div className={SETTINGS_HEADER_RAIL}>
            <div className="flex min-w-0 flex-1 items-center gap-2">
              <h2 className="flex min-w-0 items-center gap-2 px-2 text-body font-medium">
                <ActiveIcon className="size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
                {detailOpen ? (
                  <AppLink
                    href={href(active.value)}
                    className="shrink-0 text-muted-foreground transition-colors hover:text-foreground"
                  >
                    {active.label}
                  </AppLink>
                ) : (
                  <span className="truncate">{active.label}</span>
                )}
                <span ref={setHeaderTrail} className="contents" />
              </h2>
              <span ref={setHeaderMeta} className="contents" />
            </div>
            <div ref={setHeaderActions} className="flex shrink-0 items-center gap-2 empty:hidden" />
          </div>
        </PageHeader>
        <SettingsHeaderContext.Provider value={headerSlots}>
          {/* scrollbar-gutter both-edges: keeps the centered column's width and
              horizontal centre steady when content toggles between overflowing
              and fitting (e.g. Storage All vs Cleanable), and keeps it aligned
              with SETTINGS_HEADER_RAIL on wide windows under classic scrollbars;
              overlay scrollbars reserve nothing and render unchanged. */}
          <div
            ref={attachContent}
            key={contentKey}
            data-tab-scroll-root={`settings:${contentKey}`}
            className="min-h-0 min-w-0 flex-1 overflow-y-auto overscroll-contain [scrollbar-gutter:stable_both-edges]"
          >
            <motion.div
              initial={reduceMotion ? false : { opacity: 0, y: 3 }}
              animate={{ opacity: 1, y: 0 }}
              transition={
                reduceMotion
                  ? { duration: 0 }
                  : { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
              }
              className="mx-auto w-full max-w-(--settings-column) px-4 py-6 sm:px-6 md:px-10 md:py-8"
            >
              {roleLoading && active.scopeKey === "workspace"
                ? null
                : renderTabContent(active.value, extraDeviceTabs)}
            </motion.div>
          </div>
        </SettingsHeaderContext.Provider>
      </div>
    </div>
  );
}
