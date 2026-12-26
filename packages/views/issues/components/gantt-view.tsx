"use client";

import { memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import type { IssueStatusCatalog } from "@multica/core/issue-statuses/queries";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useViewStore, useViewStoreApi } from "@multica/core/issues/stores/view-store-context";
import type { GanttZoom } from "@multica/core/issues/stores/view-store";
import { projectListOptions } from "@multica/core/projects/queries";
import type { Issue, IssueStatusCategory, Project } from "@multica/core/types";
import { issueStatusCategory, statusColumnKeys } from "@multica/core/issues";
import { dateOnlyToUTCDate, todayDateOnly } from "@multica/core/issues/date";
import { cn } from "@multica/ui/lib/utils";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import { Button } from "@multica/ui/components/ui/button";
import { ChevronRight } from "@multica/ui/icons";
import { PanelDisclosure } from "../../layout/panel-nav";
import { ganttGroups, ganttRows, type GanttRow } from "./gantt-rows";
import { AppLink } from "../../navigation";
import {
  PEEK_TARGET_ATTR,
  useIsIssuePeeked,
  useIssuePeekActions,
  useIssuePeekLinkProps,
} from "../surface/peek-context";
import { ActorAvatar } from "../../common/actor-avatar";
import { ProjectIcon } from "../../projects/components/project-icon";
import { StatusIcon } from "./status-icon";
import { PriorityIcon } from "./priority-icon";
import { IssueActionsContextMenu } from "../actions";
import { sortIssues } from "../utils/sort";
import { useLocale, useT } from "../../i18n";
import { useRestoredScrollEntry, useRestoredScrollRef } from "../../platform";

// Date utilities — everything is UTC-day-aligned so a `due_date` ISO string
// produced anywhere maps to exactly one column on the axis.

const MS_PER_DAY = 24 * 60 * 60 * 1000;

function startOfDayUTC(d: Date): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()));
}

function addDays(d: Date, days: number): Date {
  return new Date(d.getTime() + days * MS_PER_DAY);
}

function daysBetween(a: Date, b: Date): number {
  return Math.round((b.getTime() - a.getTime()) / MS_PER_DAY);
}

// Issue dates arrive as date-only "YYYY-MM-DD" strings (calendar days). Anchor
// each to UTC midnight so the bar lands on exactly that day, independent of the
// viewer's timezone. See @multica/core/issues/date.
function parseDay(iso: string | null): Date | null {
  return dateOnlyToUTCDate(iso);
}

function isWeekendUTC(d: Date): boolean {
  const wd = d.getUTCDay();
  return wd === 0 || wd === 6;
}

function isMonthStartUTC(d: Date): boolean {
  return d.getUTCDate() === 1;
}

function isWeekStartUTC(d: Date): boolean {
  return d.getUTCDay() === 1; // Monday
}

// Geometry

const ROW_HEIGHT = 36;
const HEADER_HEIGHT = 56;
// Leave some timeline visible even when the project pane is narrow.
const LEFT_COL_WIDTH = "min(320px, 60cqw)";

const DAY_PX_BY_ZOOM: Record<GanttZoom, number> = {
  day: 36,
  week: 14,
  month: 6,
};

interface Range {
  start: Date;
  end: Date;
}

function computeRange(rows: GanttRow[], today: Date, zoom: GanttZoom): Range {
  const defaultPad: Record<GanttZoom, number> = {
    day: 21,
    week: 60,
    month: 180,
  };
  let minTs = today.getTime() - defaultPad[zoom] * MS_PER_DAY;
  let maxTs = today.getTime() + defaultPad[zoom] * MS_PER_DAY;
  for (const { issue } of rows) {
    const s = parseDay(issue.start_date);
    const e = parseDay(issue.due_date);
    if (s && s.getTime() < minTs) minTs = s.getTime();
    if (e && e.getTime() > maxTs) maxTs = e.getTime();
    if (s && s.getTime() > maxTs) maxTs = s.getTime();
    if (e && e.getTime() < minTs) minTs = e.getTime();
  }
  const pad = Math.max(2, Math.round(defaultPad[zoom] / 6));
  return {
    start: addDays(startOfDayUTC(new Date(minTs)), -pad),
    end: addDays(startOfDayUTC(new Date(maxTs)), pad + 1),
  };
}

// Top axis — sticky on vertical scroll. Renders month + day/week ticks.

function GanttAxis({
  range,
  dayPx,
  zoom,
  todayOffsetDays,
  width,
}: {
  range: Range;
  dayPx: number;
  zoom: GanttZoom;
  todayOffsetDays: number;
  width: number;
}) {
  const locale = useLocale();
  const totalDays = daysBetween(range.start, range.end);

  const monthBlocks = useMemo(() => {
    const out: { label: string; left: number; width: number }[] = [];
    let cursor = startOfDayUTC(range.start);
    while (cursor.getTime() < range.end.getTime()) {
      const monthEnd = new Date(
        Date.UTC(cursor.getUTCFullYear(), cursor.getUTCMonth() + 1, 1),
      );
      const blockEnd = monthEnd.getTime() > range.end.getTime() ? range.end : monthEnd;
      const startDays = daysBetween(range.start, cursor);
      const widthDays = daysBetween(cursor, blockEnd);
      out.push({
        label: cursor.toLocaleDateString(locale, {
          month: "short",
          year: "numeric",
          timeZone: "UTC",
        }),
        left: startDays * dayPx,
        width: widthDays * dayPx,
      });
      cursor = monthEnd;
    }
    return out;
  }, [range, dayPx, locale]);

  return (
    <div
      className="relative shrink-0 border-b bg-background"
      style={{ height: HEADER_HEIGHT, width }}
    >
      {/* Month row */}
      <div className="relative h-7 border-b">
        {monthBlocks.map((b, i) => (
          <div
            key={i}
            className="absolute top-0 bottom-0 flex items-center px-2 text-caption font-medium text-foreground"
            style={{ left: b.left, width: b.width }}
          >
            {b.width > 40 && <span className="truncate">{b.label}</span>}
          </div>
        ))}
      </div>
      {/* Day / week ticks */}
      <div className="relative h-7">
        {Array.from({ length: totalDays }, (_, i) => {
          const date = addDays(range.start, i);
          const isMonth = isMonthStartUTC(date);
          const isWeek = isWeekStartUTC(date);
          const showLabel =
            zoom === "day" ||
            (zoom === "week" && isWeek) ||
            (zoom === "month" && isMonth);
          return (
            <div
              key={i}
              className={cn(
                "absolute top-0 bottom-0 flex items-center justify-center text-micro text-muted-foreground border-l",
                isMonth
                  ? "border-foreground/15"
                  : isWeek
                  ? "border-foreground/10"
                  : "border-foreground/5",
              )}
              style={{ left: i * dayPx, width: dayPx }}
            >
              {showLabel && (
                <div className="flex flex-col items-center leading-tight">
                  {zoom === "day" && (
                    <>
                      <span className="tabular-nums">{date.getUTCDate()}</span>
                      <span className="text-micro">
                        {date.toLocaleDateString(locale, {
                          weekday: "short",
                          timeZone: "UTC",
                        })}
                      </span>
                    </>
                  )}
                  {zoom === "week" && (
                    <span className="tabular-nums">{date.getUTCDate()}</span>
                  )}
                  {zoom === "month" && (
                    <span className="tabular-nums whitespace-nowrap">
                      {date.toLocaleDateString(locale, {
                        month: "short",
                        day: "numeric",
                        timeZone: "UTC",
                      })}
                    </span>
                  )}
                </div>
              )}
            </div>
          );
        })}
        {todayOffsetDays >= 0 && todayOffsetDays <= totalDays && (
          <div
            className="absolute top-0 bottom-0 w-px bg-brand"
            style={{ left: todayOffsetDays * dayPx }}
          />
        )}
      </div>
    </div>
  );
}

// Background layer — weekend shading, week/month gridlines, today line.
// Rendered once across the full timeline track height behind all bars.

function BackgroundLayer({
  range,
  dayPx,
  todayOffsetDays,
}: {
  range: Range;
  dayPx: number;
  todayOffsetDays: number;
}) {
  const totalDays = daysBetween(range.start, range.end);
  return (
    <div
      className="pointer-events-none absolute inset-0"
      style={{ width: totalDays * dayPx }}
    >
      {Array.from({ length: totalDays }, (_, i) => {
        const date = addDays(range.start, i);
        const weekend = isWeekendUTC(date);
        const isMonth = isMonthStartUTC(date);
        const isWeek = isWeekStartUTC(date);
        return (
          <div
            key={i}
            className="absolute top-0 bottom-0"
            style={{ left: i * dayPx, width: dayPx }}
          >
            {weekend && <div className="absolute inset-0 bg-muted/40" />}
            {(isMonth || isWeek) && (
              <div
                className={cn(
                  "absolute top-0 bottom-0 left-0 w-px",
                  isMonth ? "bg-foreground/10" : "bg-foreground/5",
                )}
              />
            )}
          </div>
        );
      })}
      {todayOffsetDays >= 0 && todayOffsetDays <= totalDays && (
        <div
          className="absolute top-0 bottom-0 w-px bg-brand/70"
          style={{ left: todayOffsetDays * dayPx }}
        />
      )}
    </div>
  );
}

// Bar color by status (uses semantic Tailwind tokens, not hardcoded colors).

// Keyed by CATEGORY, not by status key: an issue on a custom status draws in
// the color of the category it behaves as. Keying this by IssueStatus made the
// lookup `undefined` for every custom key, so the bar lost its color entirely.
// (MUL-6243)
const STATUS_BAR_BG: Record<IssueStatusCategory, string> = {
  unstarted: "bg-muted-foreground/70",
  started: "bg-warning",
  done: "bg-info",
  closed: "bg-muted-foreground/40",
};

// One row — left label cell + right timeline track with absolute bar.

const ScheduledRow = memo(function ScheduledRow({
  row: { issue, depth, childCount },
  expanded,
  onToggle,
  project,
  statusCatalog,
  range,
  dayPx,
  totalDays,
}: {
  row: GanttRow;
  expanded: boolean;
  onToggle: (id: string) => void;
  project?: Project;
  statusCatalog: IssueStatusCatalog;
  range: Range;
  dayPx: number;
  totalDays: number;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  const p = useWorkspacePaths();
  const { colorOf, iconOf } = statusCatalog;
  const peeked = useIsIssuePeeked(issue.id);
  const peekLinkProps = useIssuePeekLinkProps(issue);

  const start = parseDay(issue.start_date);
  const due = parseDay(issue.due_date);

  // start > due is a data anomaly (backend only validates RFC3339, not order).
  // Normalize to min/max so the row still draws something, and flag it so the
  // user notices instead of seeing a silently empty row.
  const inverted =
    start !== null && due !== null && start.getTime() > due.getTime();
  const rangeStart = start && due ? (inverted ? due : start) : (start ?? due);
  const rangeEnd = start && due ? (inverted ? start : due) : (start ?? due);

  let bar: { left: number; width: number; isMarker: boolean } | null = null;
  if (rangeStart && rangeEnd) {
    const s = Math.max(daysBetween(range.start, rangeStart), 0);
    const e = Math.min(daysBetween(range.start, rangeEnd) + 1, totalDays);
    if (e > s) {
      const isSingle = !start || !due;
      if (isSingle) {
        bar = { left: s * dayPx, width: Math.max(dayPx, 12), isMarker: true };
      } else {
        bar = { left: s * dayPx, width: (e - s) * dayPx, isMarker: false };
      }
    }
  }

  const fmt = (d: Date) =>
    d.toLocaleDateString(locale, {
      month: "short",
      day: "numeric",
      year: "numeric",
      timeZone: "UTC",
    });

  return (
    <IssueActionsContextMenu issue={issue}>
      <div
        {...{ [PEEK_TARGET_ATTR]: issue.id }}
        data-peeked={peeked ? "" : undefined}
        className={cn(
          "group/gantt-row flex border-b border-foreground/5 transition-colors hover:bg-accent/30",
          peeked && "bg-brand/8 hover:bg-brand/11",
        )}
        style={{ height: ROW_HEIGHT }}
      >
        {/* Sticky label cell — carries the opaque peeked brand tint so scrolled
            timeline bars never show through, without a leading inset bar. */}
        <div
          className={cn(
            "sticky left-0 z-1 flex shrink-0 items-center border-r bg-background pr-3",
            peeked &&
              "bg-[color-mix(in_oklab,var(--brand)_8%,var(--background))] group-hover/gantt-row:bg-[color-mix(in_oklab,var(--brand)_11%,var(--background))]",
          )}
          style={{ width: LEFT_COL_WIDTH, paddingLeft: 4 + Math.min(depth, 3) * 14 }}
        >
          {childCount > 0 ? (
            <Button
              variant="ghost"
              size="icon-xs"
              className="size-6 shrink-0 text-muted-foreground"
              aria-expanded={expanded}
              aria-label={expanded
                ? t(($) => $.detail.task_tree_collapse, { identifier: issue.identifier, count: childCount })
                : t(($) => $.detail.task_tree_expand, { identifier: issue.identifier, count: childCount })}
              onClick={() => onToggle(issue.id)}
            >
              <ChevronRight
                aria-hidden
                className={cn(
                  "size-3.5 transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                  expanded && "rotate-90",
                )}
              />
            </Button>
          ) : (
            <span className="w-6 shrink-0" />
          )}
          <AppLink
            href={p.issueDetail(issueRouteRef(issue))}
            newTabTitle={issue.identifier}
            className="flex h-full min-w-0 flex-1 items-center gap-2 text-body @max-[420px]:gap-1"
            {...peekLinkProps}
          >
            <StatusIcon
              status={issue.status}
              color={colorOf(issue.status)}
              icon={iconOf(issue.status)}
              category={issueStatusCategory(issue) ?? undefined}
              className="h-3.5 w-3.5"
            />
            <PriorityIcon priority={issue.priority} className="@max-[520px]:hidden" />
            <span className="w-14 shrink-0 text-caption text-muted-foreground tabular-nums truncate">
              {issue.identifier}
            </span>
            <span className="truncate flex-1">{issue.title}</span>
            {project && <ProjectIcon project={project} size="sm" className="@max-[520px]:hidden" />}
            {issue.assignee_type && issue.assignee_id && (
              <ActorAvatar
                className="@max-[420px]:hidden"
                actorType={issue.assignee_type}
                actorId={issue.assignee_id}
                size="sm"
                enableHoverCard
              />
            )}
          </AppLink>
        </div>
        {/* Timeline track */}
        <div
          className="relative shrink-0"
          style={{ width: totalDays * dayPx }}
        >
          {bar && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <AppLink
                    href={p.issueDetail(issueRouteRef(issue))}
                    newTabTitle={issue.identifier}
                    aria-label={`${issue.identifier} ${issue.title}`}
                    {...peekLinkProps}
                    className={cn(
                      "absolute top-1/2 -translate-y-1/2 transition-opacity hover:opacity-90",
                      bar.isMarker
                        ? "h-3 w-3 rotate-45 rounded-[2px]"
                        : "h-5 rounded-md",
                      STATUS_BAR_BG[issueStatusCategory(issue) ?? "unstarted"],
                      inverted && "ring-2 ring-destructive ring-offset-1 ring-offset-background",
                    )}
                    style={{ left: bar.left, width: bar.width }}
                  >
                    {!bar.isMarker && bar.width > 60 && (
                      <span className="block truncate px-2 py-[2px] text-micro leading-4 text-white">
                        {issue.title}
                      </span>
                    )}
                  </AppLink>
                }
              />
              <TooltipContent side="top">
                <div className="flex flex-col gap-0.5 text-caption">
                  <span className="font-medium">{issue.title}</span>
                  <span className="text-muted-foreground">
                    {start ? fmt(start) : "—"} → {due ? fmt(due) : "—"}
                  </span>
                  {inverted && (
                    <span className="text-destructive">
                      {t(($) => $.gantt.inverted_dates_warning)}
                    </span>
                  )}
                </div>
              </TooltipContent>
            </Tooltip>
          )}
        </div>
      </div>
    </IssueActionsContextMenu>
  );
});

// GanttView — public component

// Issue dates live on a UTC-aligned axis, but the viewer's calendar
// determines which column means today. Recheck on return from sleep.
function useGanttToday() {
  const [day, setDay] = useState(todayDateOnly);
  useEffect(() => {
    let timer: number;
    function refresh() {
      window.clearTimeout(timer);
      const now = new Date();
      setDay(todayDateOnly());
      const midnight = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1);
      timer = window.setTimeout(refresh, midnight.getTime() - now.getTime());
    }
    refresh();
    document.addEventListener("visibilitychange", refresh);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, []);
  return useMemo(() => dateOnlyToUTCDate(day)!, [day]);
}

const GANTT_SCROLL_KEY = "gantt";

export function GanttView({ issues }: { issues: Issue[] }) {
  const { t } = useT("issues");
  const zoom = useViewStore((s) => s.ganttZoom);
  const showCompleted = useViewStore((s) => s.ganttShowCompleted);
  const sortBy = useViewStore((s) => s.sortBy);
  const sortDirection = useViewStore((s) => s.sortDirection);
  const act = useViewStoreApi().getState();
  const wsId = useWorkspaceId();
  const statusCatalog = useIssueStatuses(wsId);
  const { data: projects } = useQuery({
    ...projectListOptions(wsId),
    enabled: issues.some((issue) => !!issue.project_id),
  });
  const projectsById = useMemo(() => new Map(projects?.map((p) => [p.id, p])), [projects]);
  // Include archived statuses so they keep their board rank (MUL-7379).
  const statusOrder = useMemo(() => statusColumnKeys(statusCatalog, true), [statusCatalog]);

  const today = useGanttToday();
  const dayPx = DAY_PX_BY_ZOOM[zoom];

  // `issues` is already the canvas set: the surface applies the shared
  // filters, drops undated rows, and honours `ganttShowCompleted` before
  // handing it over (see `ganttCanvasRows` in use-issue-surface-data.ts).
  // Those rules used to live here, which meant the header chip could count
  // rows this canvas would never draw (MUL-4884). Keep this view a renderer:
  // it orders rows, it does not decide which ones exist.
  const rows = useMemo(() => {
    // "position" makes no sense on a gantt — default to start_date asc when
    // the user hasn't picked a more specific sort.
    const sortField = sortBy === "position" ? "start_date" : sortBy;
    return ganttRows(sortIssues(issues, sortField, sortDirection, statusOrder));
  }, [issues, sortBy, sortDirection, statusOrder]);

  const [collapsed, setCollapsed] = useState(() => new Set<string>());
  const toggle = useCallback((id: string) => {
    setCollapsed((prev) => {
      const next = new Set(prev);
      if (!next.delete(id)) next.add(id);
      return next;
    });
  }, []);
  const groups = useMemo(() => ganttGroups(rows, collapsed), [rows, collapsed]);

  // Side peek steps through the rows top to bottom.
  const peek = useIssuePeekActions();
  useEffect(() => {
    peek?.publishColumns([
      groups.flatMap((group) => group.hidden ? [] : group.rows.map((row) => row.issue.id)),
    ]);
  }, [peek, groups]);
  useEffect(() => () => peek?.publishColumns(null), [peek]);

  // Folding a branch must not move the dates under the pointer.
  const range = useMemo(
    () => computeRange(rows, today, zoom),
    [rows, today, zoom],
  );
  const totalDays = daysBetween(range.start, range.end);
  const timelineWidth = totalDays * dayPx;
  const todayOffsetDays = daysBetween(range.start, today);

  const headerRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement | null>(null);
  // Pull-based scroll restoration (MUL-4741) for the two-axis scroller. A
  // restored horizontal offset replaces the jump to today on mount.
  const restoreScrollRef = useRestoredScrollRef(GANTT_SCROLL_KEY);
  const restoredLeft = useRestoredScrollEntry(GANTT_SCROLL_KEY)?.left ?? 0;
  const previousAxis = useRef<{ el: HTMLDivElement; start: Date; dayPx: number } | null>(null);
  // The offset the scroller was last left at. A shorter axis commits before
  // any effect runs and the browser clamps scrollLeft right away, so reading
  // it back would lose the dates that were in view.
  const lastLeft = useRef(0);
  const keepRestoredLeft = useRef(restoredLeft > 0);
  const attachScroller = useCallback(
    (el: HTMLDivElement | null) => {
      scrollRef.current = el;
      restoreScrollRef(el);
      if (el && el !== previousAxis.current?.el) lastLeft.current = el.scrollLeft;
    },
    [restoreScrollRef],
  );
  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    // The empty state unmounts the scroller; a new one starts fresh.
    const prev = previousAxis.current?.el === el ? previousAxis.current : null;
    previousAxis.current = { el, start: range.start, dayPx };
    if (!prev && keepRestoredLeft.current) {
      keepRestoredLeft.current = false;
      lastLeft.current = el.scrollLeft;
      return;
    }
    keepRestoredLeft.current = false;
    if (prev && prev.dayPx === dayPx) {
      const shift = daysBetween(range.start, prev.start) * dayPx;
      if (shift === 0) return;
      // Keep the same dates in view when midnight or the issue set shifts
      // the range.
      el.scrollLeft = Math.max(0, lastLeft.current + shift);
    } else {
      const visibleWidth = Math.max(0, el.clientWidth - (headerRef.current?.offsetWidth ?? 0));
      el.scrollLeft = Math.max(0, todayOffsetDays * dayPx - Math.min(240, visibleWidth / 2));
    }
    lastLeft.current = el.scrollLeft;
  }, [range.start, dayPx, todayOffsetDays]);

  if (rows.length === 0) {
    return (
      <div className="flex-1 min-h-0 flex items-center justify-center text-body text-muted-foreground">
        {t(($) => $.gantt.empty)}
      </div>
    );
  }

  return (
    <div className="flex flex-col flex-1 min-h-0">
      {/* Toolbar */}
      <div className="flex h-9 shrink-0 items-center gap-2 border-b px-3">
        <div className="inline-flex items-center rounded-md border border-foreground/10 p-0.5">
          {([
            { value: "day", label: t(($) => $.gantt.zoom_day) },
            { value: "week", label: t(($) => $.gantt.zoom_week) },
            { value: "month", label: t(($) => $.gantt.zoom_month) },
          ] as const).map((opt) => (
            <Button
              key={opt.value}
              size="sm"
              variant={zoom === opt.value ? "secondary" : "ghost"}
              className={cn(
                "h-6 px-2 text-caption",
                zoom !== opt.value && "text-muted-foreground",
              )}
              onClick={() => act.setGanttZoom(opt.value)}
            >
              {opt.label}
            </Button>
          ))}
        </div>
        <div className="flex-1" />
        <Button
          size="sm"
          variant={showCompleted ? "secondary" : "outline"}
          className={cn(
            "h-7 text-caption",
            !showCompleted && "text-muted-foreground",
          )}
          onClick={act.toggleGanttShowCompleted}
        >
          {t(($) => $.gantt.show_completed)}
        </Button>
      </div>

      {/* Body — single scroll container drives both vertical + horizontal */}
      <div
        ref={attachScroller}
        onScroll={(e) => {
          lastLeft.current = e.currentTarget.scrollLeft;
        }}
        data-tab-scroll-root={GANTT_SCROLL_KEY}
        className="@container flex-1 min-h-0 overflow-auto"
      >
        <div style={{ minWidth: `calc(${LEFT_COL_WIDTH} + ${timelineWidth}px)` }}>
          {/* Sticky header row */}
          <div className="sticky top-0 z-20 flex">
            <div
              ref={headerRef}
              className="sticky left-0 z-30 shrink-0 border-b border-r bg-background"
              style={{ width: LEFT_COL_WIDTH, height: HEADER_HEIGHT }}
            >
              <div className="flex h-full items-end px-3 pb-1.5 text-micro font-medium text-muted-foreground">
                {t(($) => $.gantt.header_issue)}
              </div>
            </div>
            <GanttAxis
              range={range}
              dayPx={dayPx}
              zoom={zoom}
              todayOffsetDays={todayOffsetDays}
              width={timelineWidth}
            />
          </div>

          {/* Scheduled rows + background overlay */}
          <div className="relative">
            {/* Background gridlines + today line spanning all rows. Positioned
                starting after the left label column. */}
            <div
              className="pointer-events-none absolute inset-y-0"
              style={{ left: LEFT_COL_WIDTH, width: timelineWidth }}
            >
              <BackgroundLayer
                range={range}
                dayPx={dayPx}
                todayOffsetDays={todayOffsetDays}
              />
            </div>
            {groups.map((group) => {
              const content = !group.hidden && group.rows.map((row) => (
                <ScheduledRow
                  key={row.issue.id}
                  row={row}
                  expanded={!collapsed.has(row.issue.id)}
                  onToggle={toggle}
                  project={row.issue.project_id ? projectsById.get(row.issue.project_id) : undefined}
                  statusCatalog={statusCatalog}
                  range={range}
                  dayPx={dayPx}
                  totalDays={totalDays}
                />
              ));
              // overflow:clip keeps sticky labels attached to the scroller
              // even while the disclosure is changing height.
              return group.depth === 0 ? content : (
                <PanelDisclosure
                  key={group.rows[0]!.issue.id}
                  open={!group.hidden}
                  className="[&.overflow-hidden]:overflow-clip"
                >
                  {content}
                </PanelDisclosure>
              );
            })}
          </div>
        </div>
      </div>
    </div>
  );
}
