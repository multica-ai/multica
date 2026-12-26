"use client";

import { Fragment, type ReactNode } from "react";
import { ChevronRight, MoreHorizontal } from "@multica/ui/icons";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { PageHeader } from "./page-header";
import { AppLink } from "../navigation";

/**
 * One ancestor crumb. Always a clickable link to the segment's container — the
 * breadcrumb expresses a containment chain, so every segment must navigate
 * somewhere. Non-navigable chrome (skeletons, "unknown" states) does NOT belong
 * here; omit the segment instead.
 */
export interface BreadcrumbSegment {
  href: string;
  /** Plain text, or a composed node (e.g. icon + label). */
  label: ReactNode;
  /**
   * Overrides the default `shrink-0`. Pass `flex items-center gap-1 min-w-0
   * max-w-72` for a truncating segment (e.g. a long project title).
   */
  className?: string;
}

interface BreadcrumbHeaderProps {
  /** Ancestor links, rendered left-to-right with chevron separators. */
  segments: BreadcrumbSegment[];
  /** The current page — non-clickable leaf. Caller controls styling/adornments. */
  leaf: ReactNode;
  /** Right-side actions. Wrapped in a `shrink-0` flex row; omit for none. */
  actions?: ReactNode;
  /** Far-left slot; replaces the mobile sidebar trigger. See `PageHeader`. */
  leading?: ReactNode;
  /**
   * Maximum ancestor segments shown inline before collapsing intermediate
   * segments into an interactive `...` overflow menu. Defaults to 3.
   */
  maxVisibleSegments?: number;
  className?: string;
}

function BreadcrumbLink({ segment }: { segment: BreadcrumbSegment }) {
  return (
    <>
      <AppLink
        href={segment.href}
        newTabTitle={
          typeof segment.label === "string" ? segment.label : undefined
        }
        className={cn(
          "text-muted-foreground hover:text-foreground transition-colors",
          segment.className ?? "shrink-0",
        )}
      >
        {segment.label}
      </AppLink>
      <ChevronRight className="h-3 w-3 text-faint-foreground shrink-0" aria-hidden="true" />
    </>
  );
}

/**
 * Unified detail-page header: `{ancestor › ancestor › …} leaf  [actions]`.
 *
 * Replaces the per-page hand-rolled breadcrumbs that had drifted into four
 * different styles (workspace-name root, `/` separator, back-arrow, raw div).
 * The mental model is identical everywhere: the leading crumbs are the thing's
 * real containers and clicking one navigates up to it.
 *
 * When the ancestor chain exceeds `maxVisibleSegments`, intermediate segments
 * collapse into an interactive `...` menu between the root and immediate parent.
 */
export function BreadcrumbHeader({
  segments,
  leaf,
  actions,
  leading,
  maxVisibleSegments = 3,
  className,
}: BreadcrumbHeaderProps) {
  const { t } = useT("common");
  const shouldCollapse = maxVisibleSegments >= 2 && segments.length > maxVisibleSegments;
  const leadingSegment = shouldCollapse ? segments[0] : null;
  const collapsedSegments = shouldCollapse ? segments.slice(1, -1) : [];
  const trailingSegment = shouldCollapse ? segments[segments.length - 1] : null;

  return (
    <PageHeader leading={leading} className={cn("bg-background text-body", className)}>
      <div className="flex flex-1 items-center gap-1.5 min-w-0">
        {shouldCollapse && leadingSegment && trailingSegment ? (
          <>
            <BreadcrumbLink segment={leadingSegment} />
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <button
                    type="button"
                    data-slot="breadcrumb-ellipsis"
                    aria-label={t(($) => $.more_actions)}
                    className="inline-flex h-5 w-6 shrink-0 items-center justify-center rounded-sm text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-surface-selected data-popup-open:text-foreground"
                  >
                    <MoreHorizontal className="size-3.5" aria-hidden="true" />
                  </button>
                }
              />
              <DropdownMenuContent align="start" sideOffset={6} className="min-w-44">
                {collapsedSegments.map((segment, index) => (
                  <DropdownMenuItem
                    key={segment.href}
                    nativeButton={false}
                    render={
                      <AppLink
                        href={segment.href}
                        newTabTitle={
                          typeof segment.label === "string" ? segment.label : undefined
                        }
                      />
                    }
                    style={index > 0 ? { paddingInlineStart: `${0.5 + Math.min(index, 4) * 0.625}rem` } : undefined}
                  >
                    <span className="flex min-w-0 items-center gap-1.5 truncate">
                      {segment.label}
                    </span>
                  </DropdownMenuItem>
                ))}
              </DropdownMenuContent>
            </DropdownMenu>
            <ChevronRight className="h-3 w-3 text-faint-foreground shrink-0" aria-hidden="true" />
            <BreadcrumbLink segment={trailingSegment} />
          </>
        ) : (
          segments.map((segment) => (
            <Fragment key={segment.href}>
              <BreadcrumbLink segment={segment} />
            </Fragment>
          ))
        )}
        {leaf}
      </div>
      {actions ? <div className="flex items-center gap-1 shrink-0">{actions}</div> : null}
    </PageHeader>
  );
}
