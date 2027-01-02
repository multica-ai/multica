"use client";

import { useState, type ReactNode, type RefObject } from "react";
import { Filter, RotateCcw, Search, type IconComponent } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuCheckboxItem,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { stopMenuSearchKeys } from "../issues/components/advanced-filter-panel";
import { FilterOperator } from "../issues/components/filter-chips-bar";
import { matchesFilterQuery } from "../issues/components/filter-field-options";
import { useT } from "../i18n";
import { FILTER_ITEM_CLASS, HoverCheck } from "./hover-check";

/** Opens the filter from another control, such as an item of a section's ⋯ menu. */
export interface FilterMenuOpener {
  /** Open from this control; opening from the menu's own trigger leaves it false. */
  open: boolean;
  onClose: () => void;
  /** The control the menu hangs from and hands focus back to while opened from it. */
  anchor: RefObject<HTMLElement | null>;
}

export interface FilterMenuDimension<K extends string> {
  key: K;
  icon: IconComponent;
  label: string;
  activeSummary?: { value: string; negated?: boolean };
  flushContent?: boolean;
  renderSubmenu: () => ReactNode;
}

export interface FilterMenuGroup<K extends string> {
  title: string;
  keys: readonly K[];
}

export interface FilterMenuValueHit<K extends string> {
  key: K;
  value: string;
  label: string;
  icon?: ReactNode;
  checked: boolean;
  negated?: boolean;
  onToggle: () => void;
}

export interface FilterMenuState<K extends string> {
  open: boolean;
  fromOpener: boolean;
  bodyMounted: boolean;
  search: string;
  setSearch: (search: string) => void;
  query: string;
  activeAtOpen: ReadonlySet<K> | null;
  onOpenChange: (next: boolean) => void;
  onOpenChangeComplete: (next: boolean) => void;
}

/** A value row: hover checkbox, optional icon, label, and optional trailing metadata. */
export function FilterMenuValueItem({
  checked,
  onToggle,
  icon,
  label,
  trailing,
}: {
  checked: boolean;
  onToggle: () => void;
  icon?: ReactNode;
  label: string;
  trailing?: ReactNode;
}) {
  return (
    <DropdownMenuCheckboxItem
      checked={checked}
      closeOnClick={false}
      onCheckedChange={onToggle}
      className={FILTER_ITEM_CLASS}
    >
      <HoverCheck checked={checked} />
      {icon}
      <span className="min-w-0 flex-1 truncate">{label}</span>
      {trailing}
    </DropdownMenuCheckboxItem>
  );
}

/**
 * Manages menu open state, deferred body mounting across exit transitions,
 * search query reset, and the open-time active-dimension snapshot so rows
 * never jump under the pointer when toggled.
 */
export function useFilterMenuState<K extends string>(
  activeKeysNow: readonly K[],
  opener?: FilterMenuOpener,
): FilterMenuState<K> {
  const [ownOpen, setOwnOpen] = useState(false);
  const open = ownOpen || (opener?.open ?? false);
  // Kept from the moment the menu opens: the opener closes first, the menu's
  // close and focus return after.
  const [fromOpener, setFromOpener] = useState(false);
  // The body is built only while the menu is open or closing: a trigger in an
  // always-mounted sidebar section would otherwise rebuild on every render.
  const [bodyMounted, setBodyMounted] = useState(false);
  const [search, setSearch] = useState("");
  const [activeAtOpen, setActiveAtOpen] = useState<ReadonlySet<K> | null>(null);
  const [wasOpen, setWasOpen] = useState(false);
  const query = search.trim().toLowerCase();

  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) setBodyMounted(true);
    if (open) setFromOpener(!ownOpen);
    setActiveAtOpen(open ? new Set(activeKeysNow) : null);
    if (!open) setSearch("");
  }

  return {
    open,
    fromOpener,
    bodyMounted,
    search,
    setSearch,
    query,
    activeAtOpen,
    onOpenChange: (next) => {
      setOwnOpen(next);
      if (!next) opener?.onClose();
    },
    onOpenChangeComplete: (next) => {
      if (!next) setBodyMounted(false);
    },
  };
}

/**
 * Shared filter dropdown shell: trigger button (page icon or section trigger),
 * top search bar (matching fields and one-click values), open-pinned Active
 * group, categorized dimension submenus, and bottom "Reset all filters" item.
 */
export function FilterMenu<K extends string>({
  state,
  activeCount,
  triggerLabel,
  dimensions,
  groups,
  valueHits,
  onReset,
  headerNotice,
  sectionTrigger,
  opener,
}: {
  state: FilterMenuState<K>;
  activeCount: number;
  triggerLabel: string;
  dimensions: readonly FilterMenuDimension<K>[];
  groups: readonly FilterMenuGroup<K>[];
  valueHits: readonly FilterMenuValueHit<K>[];
  onReset: () => void;
  headerNotice?: ReactNode;
  /**
   * In a panel section's header instead of a page header: a plain row button
   * styled by the section, its menu opening to the right.
   */
  sectionTrigger?: { className: string; activeClassName: string };
  /**
   * Opens the menu from elsewhere. The trigger then shows only while filters
   * are set, so a filtered list still says so at a glance.
   */
  opener?: FilterMenuOpener;
}) {
  const { t: tIssues } = useT("issues");
  const dimensionByKey = new Map(dimensions.map((dim) => [dim.key, dim]));

  const renderDimensionSub = (dim: FilterMenuDimension<K>) => {
    const Icon = dim.icon;
    return (
      <DropdownMenuSub key={dim.key}>
        <DropdownMenuSubTrigger>
          <Icon className="size-3.5" />
          <span className="flex-1">{dim.label}</span>
          {dim.activeSummary && (
            <span className="ml-3 flex min-w-0 items-center gap-1 text-caption">
              <FilterOperator negated={dim.activeSummary.negated} />
              <span className="max-w-40 truncate font-medium text-primary">
                {dim.activeSummary.value}
              </span>
            </span>
          )}
        </DropdownMenuSubTrigger>
        <DropdownMenuSubContent
          className={cn(
            "w-auto min-w-52 max-w-72",
            dim.flushContent && "flex flex-col overflow-hidden p-0",
          )}
        >
          {dim.renderSubmenu()}
        </DropdownMenuSubContent>
      </DropdownMenuSub>
    );
  };

  // The dimensions in use when the menu opened go first; membership is
  // taken at open, so a row never jumps out from under the pointer.
  const activeKeys =
    state.activeAtOpen ??
    new Set(dimensions.filter((d) => d.activeSummary).map((d) => d.key));
  const pinnedDimensions = dimensions.filter((d) => activeKeys.has(d.key));

  const fieldHits = state.query
    ? dimensions.filter((dim) => matchesFilterQuery(dim.label, state.query))
    : [];
  const matchedValues = state.query
    ? valueHits
        .filter((hit) => matchesFilterQuery(hit.label, state.query))
        .slice(0, 50)
    : [];

  const menuBody = !state.bodyMounted ? null : state.query ? (
    <>
      {fieldHits.length > 0 && (
        <DropdownMenuGroup>
          <DropdownMenuLabel>
            {tIssues(($) => $.filters.search_fields)}
          </DropdownMenuLabel>
          {fieldHits.map(renderDimensionSub)}
        </DropdownMenuGroup>
      )}
      {fieldHits.length > 0 && matchedValues.length > 0 && (
        <DropdownMenuSeparator />
      )}
      {matchedValues.length > 0 && (
        <DropdownMenuGroup>
          <DropdownMenuLabel>
            {tIssues(($) => $.filters.search_values)}
          </DropdownMenuLabel>
          {matchedValues.map((hit) => {
            const dim = dimensionByKey.get(hit.key);
            const FieldIcon = dim?.icon;
            return (
              <DropdownMenuCheckboxItem
                key={`${hit.key}:${hit.value}`}
                checked={hit.checked}
                closeOnClick={false}
                onCheckedChange={hit.onToggle}
                className={FILTER_ITEM_CLASS}
              >
                <HoverCheck checked={hit.checked} />
                {FieldIcon && (
                  <FieldIcon className="size-3.5 text-muted-foreground" />
                )}
                {dim && (
                  <span className="shrink-0 text-muted-foreground">
                    {dim.label}
                  </span>
                )}
                <FilterOperator negated={hit.negated} />
                {hit.icon}
                <span className="truncate">{hit.label}</span>
              </DropdownMenuCheckboxItem>
            );
          })}
        </DropdownMenuGroup>
      )}
      {fieldHits.length === 0 && matchedValues.length === 0 && (
        <div className="px-2 py-3 text-center text-body text-muted-foreground">
          {tIssues(($) => $.filters.no_results)}
        </div>
      )}
    </>
  ) : (
    <>
      {pinnedDimensions.length > 0 && (
        <>
          <DropdownMenuGroup>
            <DropdownMenuLabel>
              {tIssues(($) => $.filters.active_section)}
            </DropdownMenuLabel>
            {pinnedDimensions.map(renderDimensionSub)}
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
        </>
      )}
      {groups.map((group) => {
        const shown = group.keys
          .map((key) => dimensionByKey.get(key))
          .filter(
            (dim): dim is FilterMenuDimension<K> =>
              dim !== undefined && !activeKeys.has(dim.key),
          );
        if (shown.length === 0) return null;
        return (
          <DropdownMenuGroup key={group.title}>
            <DropdownMenuLabel>{group.title}</DropdownMenuLabel>
            {shown.map(renderDimensionSub)}
          </DropdownMenuGroup>
        );
      })}
      {activeCount > 0 && (
        <>
          <DropdownMenuSeparator />
          <DropdownMenuItem onClick={onReset}>
            <RotateCcw className="size-3.5" />
            {tIssues(($) => $.filters.reset)}
          </DropdownMenuItem>
        </>
      )}
    </>
  );

  return (
    <DropdownMenu
      open={state.open}
      onOpenChangeComplete={state.onOpenChangeComplete}
      onOpenChange={state.onOpenChange}
    >
      {sectionTrigger ? (
        // Hidden rather than unmounted: without a mounted trigger, opening a
        // submenu closes the whole menu.
        <DropdownMenuTrigger
          render={
            <button
              type="button"
              aria-label={triggerLabel}
              className={cn(
                sectionTrigger.className,
                "data-popup-open:bg-surface-selected data-popup-open:opacity-100",
                activeCount > 0
                  ? sectionTrigger.activeClassName
                  : "data-popup-open:text-foreground",
              )}
              // Kept while the menu is open, so clearing the last filter
              // inside it does not pull the trigger out from under it.
              hidden={
                !!opener &&
                activeCount === 0 &&
                !(
                  state.open &&
                  state.activeAtOpen !== null &&
                  state.activeAtOpen.size > 0
                )
              }
            />
          }
        >
          <Filter className="size-3.5" />
          {activeCount > 0 && (
            <span className="text-caption tabular-nums">{activeCount}</span>
          )}
        </DropdownMenuTrigger>
      ) : (
        <DropdownMenuTrigger
          render={
            <IconButton
              variant={activeCount > 0 ? "default" : "ghost"}
              size="icon-sm"
              label={triggerLabel}
              tooltipSide="bottom"
              className={cn(
                "text-muted-foreground",
                activeCount > 0 &&
                  "w-auto gap-1 bg-brand px-2 text-brand-foreground hover:bg-brand/90",
              )}
            />
          }
        >
          <Filter className="size-4" />
          {activeCount > 0 && (
            <span className="text-caption tabular-nums">{activeCount}</span>
          )}
        </DropdownMenuTrigger>
      )}
      <DropdownMenuContent
        side={sectionTrigger ? "right" : undefined}
        align={sectionTrigger ? "start" : "end"}
        sideOffset={sectionTrigger ? 8 : undefined}
        anchor={state.fromOpener ? opener?.anchor : undefined}
        // Back to the opener, also when the trigger hides as the last filter clears.
        finalFocus={
          state.fromOpener || activeCount === 0 ? opener?.anchor : undefined
        }
        className="flex w-auto min-w-64 flex-col overflow-hidden p-0"
      >
        <div
          data-filter-search
          className="flex shrink-0 items-center gap-1.5 border-b border-foreground/5 px-2.5 py-2"
        >
          <Search className="size-3.5 shrink-0 text-muted-foreground" />
          <input
            type="text"
            value={state.search}
            onChange={(event) => state.setSearch(event.target.value)}
            onKeyDown={stopMenuSearchKeys}
            placeholder={tIssues(($) => $.filters.search_placeholder)}
            aria-label={tIssues(($) => $.filters.search_placeholder)}
            className="w-full bg-transparent text-body outline-none placeholder:text-muted-foreground"
            autoFocus
          />
        </div>
        <div className="min-h-0 max-h-[min(70vh,36rem)] overflow-x-hidden overflow-y-auto p-1.5">
          {headerNotice}
          {menuBody}
        </div>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
