"use client";

import { useId, useMemo, type ReactNode } from "react";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { shouldOpenRowMenu, useRowMenu } from "../../common/point-menu";
import { CollectionRowContext } from "../../layout/collection-list/row-context";
import { PAGE_GUTTER } from "../../layout/page-header";
import { AppLink } from "../../navigation";

// Actions wait for the pointer or focus; touch has neither, so it always sees them.
const ROW_INTENT =
  "opacity-0 transition-opacity group-hover/row:opacity-100 group-focus-within/row:opacity-100 group-data-menu-open/row:opacity-100 [@media(hover:none)]:opacity-100";

// The section's caption sits over the time column, so both read these widths.
const TIME_COLUMN = "w-20 shrink-0 text-right @min-[560px]/automation:w-36";
const SWITCH_COLUMN = "w-8 shrink-0";

/** The scrolling, centred column both Automation tabs draw their rows in. */
export function AutomationList({ children }: { children: ReactNode }) {
  return (
    <div className="min-h-0 flex-1 overflow-y-auto">
      <div className={cn("@container/automation mx-auto w-full max-w-[1072px] pt-4 pb-16", PAGE_GUTTER)}>
        <div className="flex flex-col gap-8">{children}</div>
      </div>
    </div>
  );
}

export function AutomationSection({
  label,
  count,
  timeLabel,
  hasSwitch = false,
  children,
}: {
  label: string;
  count: number;
  /** Names the time column; leave out when the rows show no time. */
  timeLabel?: string;
  /** Rows end in a switch, so the caption leaves room for it. */
  hasSwitch?: boolean;
  children: ReactNode;
}) {
  const id = useId();
  return (
    <section aria-labelledby={id}>
      <div className="flex h-8 items-center gap-3 px-3 text-caption text-muted-foreground">
        <h2 id={id} className="min-w-0 flex-1 truncate">
          {label} <span className="tabular-nums">{count}</span>
        </h2>
        {timeLabel && <span className={cn(TIME_COLUMN, "whitespace-nowrap")}>{timeLabel}</span>}
        {hasSwitch && <span aria-hidden="true" className={SWITCH_COLUMN} />}
      </div>
      <ul>{children}</ul>
    </section>
  );
}

export function AutomationRow({
  leading,
  title,
  titlePrefix,
  chip,
  href,
  meta,
  metaTone = "default",
  actor,
  time,
  timeTone = "default",
  actions,
  control,
  toggle,
  muted = false,
}: {
  /** A dot or a 16px icon; every row reserves the same slot for it. */
  leading: ReactNode;
  title: string;
  /** Set apart before the title, such as an issue's identifier. */
  titlePrefix?: string;
  chip?: ReactNode;
  href: string;
  /** The second line, joined with dots; empty parts drop out. */
  meta: ReactNode[];
  metaTone?: "default" | "warning";
  actor?: { type: string; id: string; name?: string } | null;
  time: string;
  timeTone?: "default" | "active";
  /** Appear on hover and focus. */
  actions?: ReactNode;
  /** Always visible, in the actions' place. */
  control?: ReactNode;
  toggle?: ReactNode;
  muted?: boolean;
}) {
  const { menu, setMenu, openAtPointer } = useRowMenu();
  const rowContext = useMemo(() => ({ menu, setMenu }), [menu, setMenu]);
  const { getActorName } = useActorName();
  const parts = meta.filter(Boolean);
  return (
    <CollectionRowContext.Provider value={rowContext}>
      <li
        data-slot="automation-row"
        data-menu-open={menu.open || undefined}
        className="group/row relative flex min-h-[62px] items-center gap-3 rounded-lg px-3 py-2 transition-colors before:absolute before:inset-x-3 before:top-0 before:h-px before:bg-surface-border/70 first:before:hidden hover:bg-surface-hover data-menu-open:bg-surface-hover"
        onContextMenu={(event) => {
          if (actions && shouldOpenRowMenu(event)) openAtPointer(event);
        }}
      >
        <span className={cn("flex size-4 shrink-0 items-center justify-center", muted && "opacity-60")}>{leading}</span>
        <div className="min-w-0 flex-1">
          <div className="flex min-w-0 items-center gap-2">
            <TruncatedTooltip content={title}>
              {/* The link covers the row; its controls sit above it. */}
              <AppLink
                href={href}
                newTabTitle={title}
                className={cn(
                  "min-w-0 truncate text-body font-medium outline-none after:absolute after:inset-0 after:rounded-lg focus-visible:after:outline-2 focus-visible:after:outline-solid focus-visible:after:outline-ring",
                  muted && "text-muted-foreground",
                )}
              >
                {titlePrefix && (
                  <>
                    <span className="mr-1 font-mono text-caption font-normal text-muted-foreground">{titlePrefix}</span>{" "}
                  </>
                )}
                {title}
              </AppLink>
            </TruncatedTooltip>
            {chip}
          </div>
          <p
            className={cn(
              "mt-0.5 truncate text-caption tabular-nums",
              metaTone === "warning" ? "text-warning" : "text-muted-foreground",
            )}
          >
            {parts.map((part, index) => (
              <span key={index}>
                {index > 0 && <span aria-hidden="true" className="mx-1.5 text-faint-foreground">·</span>}
                {part}
              </span>
            ))}
          </p>
        </div>
        {actions && <div className={cn("relative z-10 flex shrink-0 items-center gap-1", ROW_INTENT)}>{actions}</div>}
        {control && <div className="relative z-10 flex shrink-0 items-center">{control}</div>}
        {actor && (
          <div className="hidden w-32 shrink-0 items-center gap-1.5 text-caption text-muted-foreground @min-[720px]/automation:flex">
            <span className={cn("flex shrink-0", muted && "opacity-60")}>
              <ActorAvatar actorType={actor.type} actorId={actor.id} name={actor.name} size="sm" profileLink={false} showStatusDot />
            </span>
            <span className="min-w-0 truncate">{actor.name ?? getActorName(actor.type, actor.id)}</span>
          </div>
        )}
        <span
          className={cn(
            TIME_COLUMN,
            "truncate text-caption tabular-nums",
            timeTone === "active" ? "text-info" : "text-muted-foreground",
            !muted && timeTone === "default" && "group-hover/row:text-foreground",
          )}
          title={time}
        >
          {time}
        </span>
        {toggle && <div className={cn("relative z-10 flex justify-end", SWITCH_COLUMN)}>{toggle}</div>}
      </li>
    </CollectionRowContext.Provider>
  );
}

/** Rows of the real height, so nothing moves when the list arrives. */
export function AutomationListSkeleton({ label }: { label: string }) {
  return (
    <AutomationList>
      <div role="status" aria-label={label}>
        <div className="flex h-8 items-center px-3">
          <Skeleton className="h-3 w-16" />
        </div>
        {["w-56", "w-40", "w-48"].map((width) => (
          <div key={width} className="flex min-h-[62px] items-center gap-3 px-3">
            <Skeleton className="size-4 shrink-0 rounded-full" />
            <div className="flex min-w-0 flex-1 flex-col gap-2">
              <Skeleton className={cn("h-3.5 max-w-full", width)} />
              <Skeleton className="h-3 w-28 max-w-full" />
            </div>
            <Skeleton className="h-3 w-20 shrink-0" />
          </div>
        ))}
      </div>
    </AutomationList>
  );
}
