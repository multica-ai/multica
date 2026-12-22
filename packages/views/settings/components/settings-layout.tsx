"use client";

import {
  createContext,
  useContext,
  useEffect,
  useId,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import {
  AlertCircle,
  Building2,
  Check,
  ChevronRight,
  Eye,
  Globe,
  Info,
  Laptop,
  Loader2,
  UserRound,
} from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { useReducedMotion } from "@multica/core/appearance";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { UI_INDICATOR_SPRING } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useCurrentWorkspace } from "@multica/core/paths";
import { memberListOptions } from "@multica/core/workspace/queries";
import { WorkspaceAvatar } from "../../workspace/workspace-avatar";
import { useT } from "../../i18n";

export type SettingsSaveStatus = "idle" | "saving" | "saved" | "error";

/**
 * Where a setting takes effect. Settings mix three storage scopes — the
 * account, the current workspace, and this device — and pages only surface a
 * badge when the boundary is not already obvious from the sidebar group.
 */
export type SettingsScope =
  | "account"
  | "all-workspaces"
  | "device"
  | "device-workspace"
  | "workspace"
  | "workspace-only";

/** Anchor attribute search results and legacy `?section=` links scroll to. */
export const SETTINGS_ANCHOR_ATTR = "data-settings-anchor";

const SCOPE_BADGE_CLASS =
  "inline-flex h-5 min-w-0 shrink-0 items-center gap-1 rounded-full bg-muted px-2 text-caption font-medium text-muted-foreground";

export function SettingsScopeBadge({ scope }: { scope: SettingsScope }) {
  const { t } = useT("settings");
  if (scope === "workspace" || scope === "workspace-only" || scope === "device-workspace") {
    return <WorkspaceScopeBadge scope={scope} />;
  }
  const Icon = scope === "account" ? UserRound : scope === "all-workspaces" ? Globe : Laptop;
  return (
    <span data-slot="settings-scope" className={SCOPE_BADGE_CLASS}>
      <Icon aria-hidden="true" className="size-3" />
      <span className="truncate">
        {scope === "account"
          ? t(($) => $.layout.scope.account)
          : scope === "all-workspaces"
            ? t(($) => $.layout.scope.all_workspaces)
            : t(($) => $.layout.scope.device)}
      </span>
    </span>
  );
}

function WorkspaceScopeBadge({
  scope,
}: {
  scope: "workspace" | "workspace-only" | "device-workspace";
}) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const name = workspace?.name ?? t(($) => $.page.workspace_fallback);
  const mark =
    scope === "device-workspace" ? (
      <Laptop aria-hidden="true" className="size-3" />
    ) : workspace?.avatar_url ? (
      <WorkspaceAvatar
        name={name}
        avatarUrl={workspace.avatar_url}
        radius="xs"
        className="size-3 border-0"
      />
    ) : (
      <Building2 aria-hidden="true" className="size-3" />
    );
  const label =
    scope === "workspace"
      ? t(($) => $.layout.scope.workspace, { name })
      : scope === "workspace-only"
        ? t(($) => $.layout.scope.workspace_only, { name })
        : t(($) => $.layout.scope.device_workspace, { name });
  return (
    <span data-slot="settings-scope" className={SCOPE_BADGE_CLASS}>
      {mark}
      <span className="truncate">{label}</span>
    </span>
  );
}

/**
 * Slots for the slim settings top chrome (used for drill-in breadcrumbs,
 * collapsed-nav triggers, and desktop window drag regions). Top-level settings
 * tabs render their display title cleanly inside the reading column itself.
 */
export interface SettingsHeaderSlots {
  trail: HTMLElement | null;
  meta: HTMLElement | null;
  actions: HTMLElement | null;
  /** Tells the page a detail is open, so the section name links back. */
  onDetailChange: (open: boolean) => void;
}

export const SettingsHeaderContext = createContext<SettingsHeaderSlots | null>(null);

export function SettingsTab({
  title,
  description,
  scope,
  showScopeBadge = false,
  actions,
  breadcrumb,
  children,
}: {
  title: ReactNode;
  description?: ReactNode;
  scope?: SettingsScope;
  /** Explicitly show the scope pill beside the page title (e.g. workspace-only personal pages). */
  showScopeBadge?: boolean;
  /** Page-level actions, aligned to the right of the page title. */
  actions?: ReactNode;
  /**
   * Parent location for detail pages. Inside the settings page the slim top
   * chrome shows the trail; standalone, this renders above the title.
   */
  breadcrumb?: ReactNode;
  children: ReactNode;
}) {
  const header = useContext(SettingsHeaderContext);
  const detail = breadcrumb != null && breadcrumb !== false;
  const onDetailChange = header?.onDetailChange;
  useEffect(() => {
    if (!onDetailChange || !detail) return;
    onDetailChange(true);
    return () => onDetailChange(false);
  }, [onDetailChange, detail]);

  const scopePill =
    scope && (showScopeBadge || scope === "workspace-only") ? (
      <SettingsScopeBadge scope={scope} />
    ) : null;

  if (header && detail) {
    return (
      <div className="space-y-7">
        {header.trail
          ? createPortal(
              <>
                <ChevronRight aria-hidden="true" className="size-3 shrink-0 text-faint-foreground" />
                <span aria-current="page" className="min-w-0 truncate">
                  {title}
                </span>
              </>,
              header.trail,
            )
          : null}
        {header.meta && scope
          ? createPortal(<SettingsScopeBadge scope={scope} />, header.meta)
          : null}
        {header.actions && actions ? createPortal(actions, header.actions) : null}
        {description ? (
          <p className="max-w-2xl text-label leading-5 text-muted-foreground">
            {description}
          </p>
        ) : null}
        {children}
      </div>
    );
  }

  return (
    <div className="space-y-7">
      <div>
        {!header && breadcrumb ? <div className="mb-2">{breadcrumb}</div> : null}
        <div className="flex min-w-0 items-start justify-between gap-4">
          <div className="min-w-0 flex-1">
            <div className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
              <h2 className="font-heading text-display-sm font-medium tracking-tight text-foreground">
                {title}
              </h2>
              {scopePill}
            </div>
            {description ? (
              <p className="mt-1 max-w-2xl text-label leading-5 text-muted-foreground">
                {description}
              </p>
            ) : null}
          </div>
          {actions ? <div className="shrink-0 pt-0.5">{actions}</div> : null}
        </div>
      </div>
      {children}
    </div>
  );
}

export function SettingsSection({
  title,
  description,
  scope,
  action,
  anchor,
  children,
  className,
}: {
  title?: ReactNode;
  description?: ReactNode;
  scope?: SettingsScope;
  action?: ReactNode;
  /** Target for search results and deep links (`?section=<anchor>`). */
  anchor?: string;
  children: ReactNode;
  className?: string;
}) {
  const headingId = useId();
  return (
    <section
      className={cn("scroll-mt-6 space-y-2.5", className)}
      aria-labelledby={title ? headingId : undefined}
      {...(anchor ? { [SETTINGS_ANCHOR_ATTR]: anchor } : {})}
    >
      {title || description || action ? (
        <div className="flex min-w-0 items-end justify-between gap-4 px-0.5">
          <div className="min-w-0">
            {title ? (
              <div className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
                <h3 id={headingId} className="text-body font-semibold text-foreground">
                  {title}
                </h3>
                {scope ? <SettingsScopeBadge scope={scope} /> : null}
              </div>
            ) : null}
            {description ? (
              <p className="mt-0.5 text-caption leading-5 text-muted-foreground">
                {description}
              </p>
            ) : null}
          </div>
          {action ? <div className="shrink-0">{action}</div> : null}
        </div>
      ) : null}
      {children}
    </section>
  );
}

export function SettingsCard({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <Card className={cn("gap-0 py-0 shadow-surface", className)}>
      <CardContent className="divide-y divide-surface-border px-0">
        {children}
      </CardContent>
    </Card>
  );
}

/**
 * Quiet inset block nested inside a SettingsCard for secondary or conditional
 * settings (for example, the default agent selector beneath Floating Chat).
 */
export function SettingsInsetBlock({
  children,
  className,
}: {
  children: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "mx-3 mb-3 flex items-center justify-between gap-4 rounded-lg bg-muted/55 px-3.5 py-2.5",
        className,
      )}
    >
      {children}
    </div>
  );
}

/**
 * Quiet full-width informational bar for cross-surface pointers or notices.
 */
export function SettingsInfoNote({
  icon,
  children,
  action,
  className,
}: {
  icon?: ReactNode;
  children: ReactNode;
  action?: ReactNode;
  className?: string;
}) {
  return (
    <div
      role="note"
      className={cn(
        "flex items-center justify-between gap-4 rounded-card border border-surface-border bg-muted/45 px-3.5 py-2.5 text-caption text-muted-foreground",
        className,
      )}
    >
      <div className="flex min-w-0 items-center gap-2">
        {icon ?? <Info aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />}
        <div className="min-w-0">{children}</div>
      </div>
      {action ? <div className="shrink-0">{action}</div> : null}
    </div>
  );
}

/**
 * Compact checkable card tile for a small group of related boolean toggles
 * (rendered in a 3-column grid on desktop, stacking cleanly on narrow widths).
 */
export function SettingsOptionTile({
  icon: Icon,
  label,
  description,
  checked,
  onCheckedChange,
  anchor,
  disabled,
}: {
  icon: React.ComponentType<{ className?: string }>;
  label: string;
  description?: string;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  anchor?: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={checked}
      disabled={disabled}
      onClick={() => onCheckedChange(!checked)}
      {...(anchor ? { [SETTINGS_ANCHOR_ATTR]: anchor } : {})}
      className={cn(
        "group flex scroll-mt-6 flex-col rounded-card border border-surface-border bg-surface px-3.5 pb-3.5 pt-3 text-left shadow-surface transition-[border-color,box-shadow,background-color] duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring motion-reduce:transition-none [@media(hover:hover)]:hover:border-foreground/15 data-[flash=true]:bg-surface-selected disabled:cursor-not-allowed disabled:opacity-50",
        checked && "border-foreground/15",
      )}
    >
      <span className="mb-2.5 flex items-center justify-between">
        <Icon
          aria-hidden="true"
          className={cn(
            "size-4 transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
            checked ? "text-foreground" : "text-muted-foreground",
          )}
        />
        <span
          aria-hidden="true"
          className={cn(
            "flex size-4 items-center justify-center rounded-sm transition-colors duration-150 ease-ui-out motion-reduce:transition-none",
            checked
              ? "bg-primary text-primary-foreground"
              : "border border-input bg-background",
          )}
        >
          {checked ? <Check className="size-2.5" /> : null}
        </span>
      </span>
      <span className="text-label font-medium leading-5 text-foreground">{label}</span>
      {description ? (
        <span className="mt-0.5 text-caption leading-4 text-muted-foreground">
          {description}
        </span>
      ) : null}
    </button>
  );
}

/**
 * Width tiers for the control column. Within a card, every text-entry
 * control shares the `text` tier so their edges align; a row may only
 * drop to a smaller tier when the field is deliberately short (a code,
 * an enum select) — the difference must read as intentional.
 */
const SETTINGS_CONTROL_WIDTHS = {
  /** Text inputs and compact textareas — aligned 260px column. */
  text: "sm:w-64",
  /** Selects/pickers with long option labels (timezone, model). */
  "select-wide": "sm:w-72",
  /** Compact enum selects (theme, language). */
  select: "sm:w-44",
  /** Short fixed-format codes (issue prefix). */
  code: "sm:w-36",
  /** Unconstrained — non-input content like avatar uploads. */
  none: "sm:max-w-none",
} as const;

export type SettingsControlSize = keyof typeof SETTINGS_CONTROL_WIDTHS;

export function SettingsRow({
  label,
  description,
  children,
  className,
  size,
  align = "center",
  anchor,
}: {
  label: ReactNode;
  description?: ReactNode;
  children: ReactNode;
  className?: string;
  /** Control column width tier; omit for content-hugging controls (buttons, switches). */
  size?: SettingsControlSize;
  align?: "center" | "start";
  /** Target for search results and deep links (`?section=<anchor>`). */
  anchor?: string;
}) {
  return (
    <div
      {...(anchor ? { [SETTINGS_ANCHOR_ATTR]: anchor } : {})}
      className={cn(
        "flex min-h-14 scroll-mt-6 gap-4 px-4 py-2.5 transition-colors duration-200 ease-ui-out motion-reduce:transition-none data-[flash=true]:bg-surface-selected sm:justify-between sm:gap-6",
        size ? "flex-col sm:flex-row" : "flex-row justify-between",
        align === "center"
          ? size
            ? "sm:items-center"
            : "items-center"
          : size
            ? "sm:items-start"
            : "items-start",
        className,
      )}
    >
      <div className="min-w-0 flex-1">
        <div className="text-label font-medium leading-5 text-foreground">{label}</div>
        {description ? (
          <div className="mt-0.5 text-caption leading-4 text-muted-foreground">
            {description}
          </div>
        ) : null}
      </div>
      <div
        className={cn(
          "shrink-0 sm:w-auto sm:max-w-[56%]",
          size ? "w-full" : "w-auto max-w-[56%]",
          size ? SETTINGS_CONTROL_WIDTHS[size] : undefined,
        )}
      >
        {children}
      </div>
    </div>
  );
}

/* ---------- Zero-layout-shift loading skeletons ---------- */

/**
 * Settings card placeholder that matches the loaded card's exact geometry.
 * Static labels stay readable while controls render as exact-height skeletons,
 * preventing layout shift when async data arrives.
 */
export function SettingsSkeleton({
  label,
  className,
  children,
}: {
  label?: string;
  className?: string;
  children: ReactNode;
}) {
  return (
    <div
      role="status"
      aria-busy="true"
      aria-label={label}
      className="pointer-events-none select-none"
    >
      <SettingsCard className={className}>{children}</SettingsCard>
    </div>
  );
}

export function SettingsSkeletonRow({
  title,
  description,
  control,
  className,
}: {
  title: ReactNode;
  description?: ReactNode;
  control?: ReactNode;
  className?: string;
}) {
  return (
    <div
      className={cn(
        "flex min-h-14 items-center justify-between gap-6 px-4 py-2.5",
        className,
      )}
    >
      <div className="min-w-0 flex-1 space-y-1">
        <div className="text-label font-medium leading-5 text-foreground">{title}</div>
        {description ? (
          <div className="text-caption leading-4 text-muted-foreground">{description}</div>
        ) : null}
      </div>
      {control ? <div className="shrink-0">{control}</div> : null}
    </div>
  );
}

export function SettingsSkeletonControl({
  kind = "field",
  className,
}: {
  kind?: "field" | "select" | "button" | "switch";
  className?: string;
}) {
  return (
    <Skeleton
      className={cn(
        kind === "switch" && "h-5 w-8 rounded-full",
        kind === "button" && "h-7 w-20 rounded-md",
        kind === "select" && "h-8 w-44 rounded-lg",
        kind === "field" && "h-8 w-64 rounded-lg",
        className,
      )}
    />
  );
}

export function SettingsSkeletonTextArea({
  lines = ["w-11/12", "w-2/3"],
  className,
}: {
  lines?: readonly string[];
  className?: string;
}) {
  return (
    <div
      role="status"
      aria-busy="true"
      className={cn(
        "min-h-24 space-y-2.5 rounded-lg border border-surface-border bg-surface p-3 shadow-surface",
        className,
      )}
    >
      {lines.map((widthClass, index) => (
        <Skeleton key={index} className={cn("h-2.5 rounded-full", widthClass)} />
      ))}
    </div>
  );
}

/** Segmented switch between the lists one settings page manages. */
export function SettingsViewTabs<T extends string>({
  label,
  items,
  value,
  onChange,
}: {
  /** Accessible name of the tab list. */
  label: string;
  items: readonly { value: T; label: ReactNode; count?: number }[];
  value: T;
  onChange: (value: T) => void;
}) {
  const indicatorId = useId();
  const prefersReducedMotion = useReducedMotion();
  const transition = prefersReducedMotion ? { duration: 0 } : UI_INDICATOR_SPRING;

  return (
    <div
      role="tablist"
      aria-label={label}
      className="inline-flex w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-lg bg-muted p-0.5"
    >
      {items.map((item) => {
        const active = value === item.value;
        return (
          <button
            key={item.value}
            type="button"
            role="tab"
            aria-selected={active}
            onClick={() => onChange(item.value)}
            className={cn(
              "relative inline-flex h-7 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md px-2.5 text-label font-medium transition-colors duration-150 ease-ui-out outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring motion-reduce:transition-none",
              active
                ? "text-foreground"
                : "text-muted-foreground hover:text-foreground",
            )}
          >
            {active && (
              <motion.span
                layoutId={indicatorId}
                transition={transition}
                aria-hidden="true"
                data-slot="settings-view-tabs-indicator"
                className="pointer-events-none absolute inset-0 rounded-md bg-surface shadow-surface"
              />
            )}
            <span className="relative z-10 inline-flex items-center gap-1.5">
              {item.label}
              {item.count !== undefined ? (
                <>
                  {" "}
                  <span className="text-caption font-normal tabular-nums text-muted-foreground">
                    {item.count}
                  </span>
                </>
              ) : null}
            </span>
          </button>
        );
      })}
    </div>
  );
}

/**
 * The one read-only explanation for workspace pages a member can see but not
 * change. Only rendered for non-admin members.
 */
export function SettingsReadOnlyNotice({ wsId }: { wsId: string }) {
  const { t } = useT("settings");
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });
  const managers = members
    .filter((member) => member.role === "owner" || member.role === "admin")
    .map((member) => member.name)
    .filter(Boolean)
    .slice(0, 3);
  return (
    <SettingsInfoNote
      icon={<Eye aria-hidden="true" className="size-3.5 shrink-0 text-muted-foreground" />}
    >
      <span className="font-medium text-foreground">{t(($) => $.layout.read_only.title)}</span>
      <span className="mx-1.5 text-faint-foreground">·</span>
      <span>
        {managers.length > 0
          ? t(($) => $.layout.read_only.contact, {
              names: managers.join(t(($) => $.layout.read_only.separator)),
            })
          : t(($) => $.layout.read_only.description)}
      </span>
    </SettingsInfoNote>
  );
}

export function SettingsSaveState({
  status,
  savingLabel,
  savedLabel,
  errorLabel,
}: {
  status: SettingsSaveStatus;
  savingLabel: string;
  savedLabel: string;
  errorLabel: string;
}) {
  const reduceMotion = useReducedMotion();

  const content =
    status === "saving" ? (
      <>
        <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
        {savingLabel}
      </>
    ) : status === "saved" ? (
      <>
        <Check className="size-3 text-success" />
        {savedLabel}
      </>
    ) : status === "error" ? (
      <>
        <AlertCircle className="size-3 text-destructive" />
        {errorLabel}
      </>
    ) : null;

  return (
    <AnimatePresence mode="wait" initial={false}>
      {status !== "idle" && (
        <motion.span
          key={status}
          role="status"
          initial={reduceMotion ? false : { opacity: 0, y: 2 }}
          animate={{
            opacity: 1,
            y: 0,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
          }}
          exit={{
            opacity: 0,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
          }}
          className={cn(
            "inline-flex items-center gap-1.5 text-caption text-muted-foreground",
            status === "error" && "text-destructive",
          )}
        >
          {content}
        </motion.span>
      )}
    </AnimatePresence>
  );
}
