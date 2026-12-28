"use client";

import {
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useRef,
  useState,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { AnimatePresence } from "motion/react";
import { Virtuoso, type ListRange, type VirtuosoHandle } from "react-virtuoso";
import type { InboxItem } from "@multica/core/types";
import type { InboxView } from "./inbox-view";
import { InboxListItem } from "./inbox-list-item";
import { handleListArrowKey, scrollRowIntoView } from "./inbox-row-navigation";
import {
  V1AnimatedInboxRow,
  V1RowArrivalHighlight,
  V1_INBOX_PLAIN_MOTION_THRESHOLD,
  type V1RowArrivalMark,
} from "./v1-inbox-motion";
import { VirtuosoSeed, VIRTUOSO_SEED_COUNT } from "../../common/virtuoso-seed";
import { useRestoredScrollRef } from "../../platform";
import { useT } from "../../i18n";

export interface InboxListLiveMotion {
  allowExitRef: RefObject<boolean>;
  enterKeys: ReadonlySet<string>;
  arrivals: ReadonlyMap<string, V1RowArrivalMark>;
}

/** A heading shown above the row at index `at`, dividing the list in two. */
export interface InboxListSection {
  at: number;
  header: ReactNode;
  onBelowChange?: (below: boolean) => void;
}

export interface InboxListHandle {
  revealRow: (index: number, bottomInset?: number) => void;
  scrollToSection: (behavior: "auto" | "smooth") => void;
}

/** Kept-in-place state for the open row after it leaves the live Inbox list. */
export interface InboxListKeptRow {
  itemId: string;
  label: string;
  settled: boolean;
}

// Sizing only (like the board's card estimate): the seed's trailing spacer
// and Virtuoso's defaultItemHeight share this value so the scroller's height
// is truthful from the first frame and a restored offset sticks. A row is
// two text lines (body + caption) plus py-2.
const INBOX_ROW_ESTIMATED_HEIGHT = 58;

/**
 * Scrollable, virtualized inbox notification list.
 *
 * Owns the scroll container so both the mobile and desktop layouts render an
 * identical scroller. Rows are virtualized via react-virtuoso so only the
 * visible window (plus a small overscan) is mounted — the notification list
 * can grow long and every row otherwise carries an avatar + hover card, so
 * mounting all of them inflates the tab-switch commit (MUL-4474).
 *
 * Virtualization changes exactly one thing: whether an off-screen row is in
 * the DOM. Selection, hover, archive, and scroll semantics are unchanged —
 * the row component and the callbacks are the same as the non-virtualized
 * list. `customScrollParent` keeps Virtuoso reading/writing the existing
 * `overflow-y-auto` element (same pattern as the issue-detail timeline), so
 * scroll position behaves exactly as before.
 *
 * Known virtualization tradeoff: keyboard Tab only reaches currently-mounted
 * rows; a keyboard-only user must scroll to bring off-screen rows into the
 * tab order. Arrow-key navigation (below) covers off-screen rows, because it
 * walks the data rather than the DOM.
 */
export function InboxList({
  items,
  compact = false,
  section,
  view,
  selectedKey,
  keptRow,
  openQuestions,
  onLoadMore,
  loadingMore = false,
  loadMoreError = false,
  onSelect,
  onAction,
  emptyLabel,
  emptyAction,
  emptyContent,
  liveMotion,
  scrollRestoration = true,
  disableArrowKeys = false,
  listRef,
}: {
  items: InboxItem[];
  compact?: boolean;
  section?: InboxListSection;
  view: InboxView;
  selectedKey: string;
  /** Open row kept in place after auto-archive/snooze/filter drop (`keepOpenInboxRow`). */
  keptRow?: InboxListKeptRow | null;
  /** Open questions to mark a row with, by notification id (`v1OpenQuestionMarks`). */
  openQuestions?: ReadonlyMap<string, number>;
  onLoadMore?: () => void;
  loadingMore?: boolean;
  loadMoreError?: boolean;
  onSelect: (item: InboxItem) => void;
  onAction: (id: string) => void;
  emptyLabel?: string;
  emptyAction?: ReactNode;
  /** Optional custom empty state (e.g. centered caught-up state above a bottom-docked Working shelf). */
  emptyContent?: ReactNode;
  /**
   * Enables smooth plain-DOM row enter/exit & arrival highlight motion when
   * the list is at or below `V1_INBOX_PLAIN_MOTION_THRESHOLD` items.
   */
  liveMotion?: InboxListLiveMotion;
  /**
   * Off for a preview rendered over another route, which must neither read
   * nor be captured as that route's `list` scroll offset.
   */
  scrollRestoration?: boolean;
  /**
   * Delegate Up/Down arrow navigation to an enclosing split list that spans
   * multiple sections (e.g. Multica 1.0 `Needs me` + `Working`).
   */
  disableArrowKeys?: boolean;
  listRef?: RefObject<InboxListHandle | null>;
}) {
  const { t } = useT("inbox");
  // Virtuoso's `customScrollParent` wants the actual HTMLElement, not a ref.
  // A callback ref into state hands the element over once it mounts and
  // triggers the re-render that lets Virtuoso attach to it.
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  // Pull-based scroll restoration (MUL-4741): assign the saved offset at
  // ref-attach (the seed's estimate spacer gives the container a truthful
  // height on the first commit, so the assignment sticks pre-paint). The
  // Virtuoso reads its first range from that scroll position; see
  // board-column.tsx for why it gets no `initialScrollTop`.
  const restoreScrollRef = useRestoredScrollRef("list");
  const attachScrollEl = useCallback(
    (el: HTMLDivElement | null) => {
      setScrollEl(el);
      if (scrollRestoration) restoreScrollRef(el);
    },
    [restoreScrollRef, scrollRestoration],
  );
  const virtuosoRef = useRef<VirtuosoHandle>(null);
  const plainRowRefs = useRef(new Map<string, HTMLDivElement>());
  const isArchivedView = view === "archived";
  const estimatedHeight = compact ? 36 : INBOX_ROW_ESTIMATED_HEIGHT;
  const usePlainMotion =
    Boolean(liveMotion) &&
    !isArchivedView &&
    items.length <= V1_INBOX_PLAIN_MOTION_THRESHOLD;

  // Virtuoso overscans in both directions. Its range tells us which side an
  // unmounted heading is on, but only its actual position says when it arrives.
  const [heading, setHeading] = useState<HTMLDivElement | null>(null);
  const sectionIndex = section?.at;
  const onBelowChange = section?.onBelowChange;
  const renderedEnd = useRef<number | null>(null);
  const onRangeChange = useCallback(({ startIndex, endIndex }: ListRange) => {
    renderedEnd.current = endIndex;
    if (sectionIndex !== undefined && (sectionIndex < startIndex || sectionIndex > endIndex)) {
      onBelowChange?.(sectionIndex > endIndex);
    }
  }, [sectionIndex, onBelowChange]);

  useLayoutEffect(() => {
    if (!onBelowChange || !scrollEl || sectionIndex === undefined) return;
    if (!heading) {
      if (!usePlainMotion && renderedEnd.current !== null) {
        onBelowChange(sectionIndex > renderedEnd.current);
      }
      return;
    }
    const measure = () => onBelowChange(
      heading.getBoundingClientRect().bottom > scrollEl.getBoundingClientRect().bottom,
    );
    measure();
    const resize = new ResizeObserver(measure);
    resize.observe(scrollEl);
    // The list can shrink as rows above the heading finish exiting.
    if (scrollEl.firstElementChild) resize.observe(scrollEl.firstElementChild);
    scrollEl.addEventListener("scroll", measure);
    return () => {
      resize.disconnect();
      scrollEl.removeEventListener("scroll", measure);
    };
  }, [heading, scrollEl, onBelowChange, sectionIndex, usePlainMotion]);

  // The jump button overlays the list so that removing it never changes the
  // scroll destination. Arrow navigation must still clear its bottom edge.
  const revealRow = useCallback(
    (index: number, bottomInset = 0) => {
      if (!usePlainMotion) {
        if (!bottomInset) {
          virtuosoRef.current?.scrollIntoView({ index });
          return;
        }
        virtuosoRef.current?.scrollIntoView({
          index,
          calculateViewLocation: ({ itemTop, itemBottom, viewportTop, viewportBottom }) => {
            if (itemTop < viewportTop) return { index, align: "start" };
            if (itemBottom > viewportBottom - bottomInset) {
              return { index, align: "end", offset: bottomInset };
            }
            return null;
          },
        });
        return;
      }
      const targetItem = items[index];
      if (!targetItem || !scrollEl) return;
      const rowKey = targetItem.issue_id ?? targetItem.id;
      scrollRowIntoView(scrollEl, plainRowRefs.current.get(rowKey), bottomInset);
    },
    [items, scrollEl, usePlainMotion],
  );

  useImperativeHandle(listRef, () => ({
    revealRow,
    scrollToSection(behavior) {
      if (!usePlainMotion && sectionIndex !== undefined) {
        virtuosoRef.current?.scrollToIndex({ index: sectionIndex, align: "start", behavior });
      } else if (heading && scrollEl) {
        const top = heading.getBoundingClientRect().top - scrollEl.getBoundingClientRect().top;
        scrollEl.scrollBy({ top, behavior });
      }
    },
  }), [revealRow, usePlainMotion, heading, scrollEl, sectionIndex]);

  // Keyboard focus for the list lives on the scroll container, not on a row:
  // virtualization unmounts the row the user clicked as soon as it scrolls
  // out, and focus falling back to <body> would silently stop the next arrow
  // key from reaching this handler. `preventScroll` because focusing a box
  // scrolls every scrollable ancestor to reveal it, which on desktop shoves
  // the shell around (#3929).
  const focusList = useCallback(() => {
    scrollEl?.focus({ preventScroll: true });
  }, [scrollEl]);

  const selectItem = useCallback(
    (item: InboxItem) => {
      // Safari does not focus a clicked row control, so the container has to
      // be focused explicitly or the arrow keys would stay dead after a click.
      focusList();
      onSelect(item);
    },
    [focusList, onSelect],
  );

  const handleKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    if (disableArrowKeys) return;
    handleListArrowKey(event, {
      keys: items.map((item) => item.issue_id ?? item.id),
      selectedKey,
      focusList,
      onStep: (index) => {
        revealRow(index);
        onSelect(items[index]!);
      },
    });
  };

  const loadMore = useCallback(() => {
    if (!loadingMore && !loadMoreError) onLoadMore?.();
  }, [loadingMore, loadMoreError, onLoadMore]);
  useEffect(() => {
    if (items.length === 0) loadMore();
  }, [items.length, loadMore]);
  // Virtuoso remounts `components.Footer` whenever its identity changes, so
  // it is memoized to keep the load-more button's focus across renders.
  const Footer = useCallback(() => <>
    {isArchivedView && onLoadMore && (
      <div className="flex flex-col items-center gap-2 py-3">
        {loadMoreError && <p role="alert" className="text-caption text-destructive">{t(($) => $.errors.archived_load_failed)}</p>}
        <button type="button" disabled={loadingMore} onClick={onLoadMore}
          className="rounded-md px-3 py-2 text-caption text-muted-foreground hover:bg-accent/50 focus-visible:ring-1 focus-visible:ring-ring disabled:opacity-50">
          {loadingMore ? t(($) => $.list.loading_more) : loadMoreError ? t(($) => $.list.retry) : t(($) => $.list.load_more)}
        </button>
      </div>
    )}
  </>, [isArchivedView, onLoadMore, loadingMore, loadMoreError, t]);

  const sectionHeader = section && (
    <div key="section-header" ref={setHeading}>{section.header}</div>
  );
  if (usePlainMotion && liveMotion) {
    return (
      <div
        ref={attachScrollEl}
        data-tab-scroll-root={scrollRestoration ? "list" : undefined}
        tabIndex={-1}
        onKeyDown={handleKeyDown}
        className="flex flex-1 min-h-0 flex-col overflow-x-hidden overflow-y-auto scrollbar-gutter-panel outline-none"
      >
        <div className={items.length > 0 ? "py-1" : undefined}>
          <AnimatePresence initial={false}>
            {items.flatMap((item, index) => {
              const rowKey = item.issue_id ?? item.id;
              const row = (
                <V1AnimatedInboxRow
                  key={rowKey}
                  enterAnimated={liveMotion.enterKeys.has(rowKey)}
                  allowExitRef={liveMotion.allowExitRef}
                  enterSlideY={4}
                  exitSlideY={4}
                  rowRef={(el) => {
                    if (el) plainRowRefs.current.set(rowKey, el);
                    else plainRowRefs.current.delete(rowKey);
                  }}
                >
                  <InboxListItem
                    compact={compact}
                    item={item}
                    view={view}
                    isSelected={rowKey === selectedKey}
                    kept={keptRow?.itemId === item.id ? keptRow.label : null}
                    settled={keptRow?.itemId === item.id && keptRow.settled}
                    openQuestions={openQuestions?.get(item.id)}
                    onClick={() => selectItem(item)}
                    onAction={() => onAction(item.id)}
                  />
                  <V1RowArrivalHighlight
                    arrival={liveMotion.arrivals.get(rowKey)}
                    tone="brand"
                  />
                </V1AnimatedInboxRow>
              );
              return index === section?.at ? [sectionHeader, row] : [row];
            })}
          </AnimatePresence>
        </div>
        {items.length === 0 && (
          emptyContent ? (
            <div className="flex flex-1 min-h-0 flex-col">{emptyContent}</div>
          ) : !onLoadMore ? (
            <div className="px-5 pt-3 pb-1.5 text-caption text-muted-foreground">
              <p>{emptyLabel ?? t(($) => $.list.empty)}</p>
              {emptyAction && <div className="mt-3">{emptyAction}</div>}
            </div>
          ) : null
        )}
      </div>
    );
  }

  if (items.length === 0) {
    if (emptyContent) {
      return (
        <div className="flex flex-1 min-h-0 flex-col overflow-x-hidden overflow-y-auto [scrollbar-gutter:stable]">
          {emptyContent}
        </div>
      );
    }
    return (
      <div className="flex-1 min-h-0 overflow-x-hidden overflow-y-auto [scrollbar-gutter:stable]">
        {/* On the column title's edge, like Chat's empty list. The detail
            pane beside it carries the large empty state. */}
        {!onLoadMore && <div className="px-5 pt-3 pb-1.5 text-caption text-muted-foreground">
          <p>
            {emptyLabel ??
              (isArchivedView
                ? t(($) => $.list.archived_empty)
                : t(($) => $.list.empty))}
          </p>
          {emptyAction && <div className="mt-3">{emptyAction}</div>}
        </div>}
        <div className="px-2"><Footer /></div>
      </div>
    );
  }

  const computeItemKey = (_index: number, item: InboxItem) => item.id;
  const itemContent = (index: number, item: InboxItem) => {
    const rowKey = item.issue_id ?? item.id;
    const row = (
      <div className="relative">
        <InboxListItem
          compact={compact}
          item={item}
          view={view}
          isSelected={rowKey === selectedKey}
          kept={keptRow?.itemId === item.id ? keptRow.label : null}
          settled={keptRow?.itemId === item.id && keptRow.settled}
          openQuestions={openQuestions?.get(item.id)}
          onClick={() => selectItem(item)}
          onAction={() => onAction(item.id)}
        />
        {liveMotion && (
          <V1RowArrivalHighlight
            arrival={liveMotion.arrivals.get(rowKey)}
            tone="brand"
          />
        )}
      </div>
    );
    return index === section?.at ? <>{sectionHeader}{row}</> : row;
  };

  // While the callback ref hasn't handed the scroll element over yet (the first
  // render after a remount), seed a bounded slice of real rows so the list
  // never paints blank; once it's set, mount the Virtuoso with a matching
  // `initialItemCount` so the measurement frame keeps those rows (MUL-4750).
  return (
    <div
      ref={attachScrollEl}
      data-tab-scroll-root={scrollRestoration ? "list" : undefined}
      // Programmatically focusable only: the rows already carry their own tab
      // stops, so a tabbable container would just add a redundant one.
      tabIndex={-1}
      onKeyDown={handleKeyDown}
      className="flex-1 min-h-0 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel outline-none"
    >
      <div className="py-1">
        {scrollEl ? (
          <Virtuoso
            ref={virtuosoRef}
            customScrollParent={scrollEl}
            data={items}
            rangeChanged={listRef ? onRangeChange : undefined}
            endReached={loadMore}
            computeItemKey={computeItemKey}
            initialItemCount={Math.min(items.length, VIRTUOSO_SEED_COUNT)}
            defaultItemHeight={estimatedHeight}
            increaseViewportBy={{ top: 400, bottom: 400 }}
            itemContent={itemContent}
            components={{ Footer }}
          />
        ) : (
          <VirtuosoSeed
            data={items}
            itemContent={itemContent}
            computeItemKey={computeItemKey}
            estimatedItemHeight={estimatedHeight}
          />
        )}
      </div>
    </div>
  );
}
