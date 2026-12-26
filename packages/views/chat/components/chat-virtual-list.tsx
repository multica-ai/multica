"use client";

import {
  useCallback,
  useEffect,
  useImperativeHandle,
  useLayoutEffect,
  useMemo,
  useRef,
  type ReactNode,
  type Ref,
} from "react";
import { elementScroll, measureElement, useVirtualizer } from "@tanstack/react-virtual";
import type { ChatSessionScrollState } from "./chat-view-memory";

interface Row {
  key: string;
  kind: "message" | "live";
  message?: { role: string };
}

type ReadingAnchor = NonNullable<ChatSessionScrollState["anchor"]>;

export interface ChatListHandle {
  scrollToEnd(): void;
  scrollToIndex(target: { index: number; align: "start" | "center"; behavior?: "auto" | "smooth" }): void;
  readingAnchor(): ReadingAnchor | undefined;
}

interface Props<T extends Row> {
  ref: Ref<ChatListHandle>;
  scroller: HTMLElement;
  data: T[];
  header?: ReactNode;
  footer: ReactNode;
  initialPosition?: ChatSessionScrollState;
  following: boolean;
  canJump: () => boolean;
  onHeightChange: () => void;
  startReached?: () => void;
  itemContent: (index: number, item: T) => ReactNode;
}

const INSET = 16;

// Only content above the reader can displace their text. A settled reply
// can also acquire a collapsed work log above its already visible answer.
// Never count a growing live tail as a change above the reader.
export function shiftsReadingPosition(
  row: { start: number; end: number },
  top: number,
  viewport: number,
  hasNewPrefix: boolean,
) {
  return row.end <= top || (hasNewPrefix && row.start < top + viewport / 2);
}

export function ChatVirtualList<T extends Row>({
  ref, scroller, data, header, footer, following, canJump, initialPosition,
  onHeightChange, startReached, itemContent,
}: Props<T>) {
  const first = header ? 1 : 0;
  const count = data.length + first + 1;
  const getItemKey = useCallback((index: number) =>
    data[index - first]?.key ?? (index === 0 && first ? "header" : "footer"), [data, first]);
  const anchor = initialPosition?.anchor;
  const estimateSize = (index: number) => {
    const item = data[index - first];
    if (!item) return index < first ? 80 : INSET;
    return item.message?.role === "user" ? 55 : 180;
  };

  // Only the first asynchronous insertion of history is a prefix change.
  // Expanding an existing work log or loading an image below it must not
  // re-apply that correction. Unmounted rows are released automatically.
  const pendingHistory = useMemo(() => new WeakSet<Element>(), []);
  const reportedHeight = useRef<number | undefined>(undefined);
  const reportHeight = (height: number) => {
    if (height === reportedHeight.current) return;
    reportedHeight.current = height;
    onHeightChange();
  };
  const list = useVirtualizer({
    // A resized row, the rows below it and the scroll extent must be painted
    // together. A React render would land a frame later, with rows overlapping
    // and the scroll position clamped to the old extent in between.
    directDomUpdates: true,
    directDomUpdatesMode: "position",
    onChange: (instance) => reportHeight(instance.getTotalSize()),
    count,
    getItemKey,
    getScrollElement: () => scroller,
    estimateSize,
    paddingStart: INSET,
    // Allow three adjacent exchanges to start measuring before they enter.
    overscan: 6,
    measureElement: (element, entry, instance) => {
      if (element.querySelector("[data-chat-awaiting-history]")) pendingHistory.add(element);
      return measureElement(element, entry, instance);
    },
    // Keep the same key and intra-row offset on prepend. The chat follow
    // latch alone decides when to pin, even during selection or a touch.
    anchorTo: "end",
    scrollEndThreshold: -1,
    // Restore the same geometry on both sides of the reading line. Otherwise
    // remeasuring several tall replies above it can clamp the initial scroll.
    initialMeasurementsCache: anchor?.rows,
    initialOffset: () => {
      if (anchor) {
        const sizes = new Map(anchor.rows.map(({ key, size }) => [key, size]));
        let offset = INSET;
        for (let i = 0; i < count; i++) {
          const key = getItemKey(i);
          if (key === anchor.key) return offset + anchor.offset;
          offset += sizes.get(key) ?? estimateSize(i);
        }
      }
      return initialPosition?.scrollTop ?? 0;
    },
    scrollToFn: (offset, options, instance) => {
      // Index jumps can reconcile for several frames. New input cancels
      // those retries, but never a measurement or prepend adjustment.
      if (options.behavior && !canJump()) return;
      elementScroll(offset, options, instance);
    },
  });
  list.shouldAdjustScrollPositionOnItemSizeChange = (row, delta, instance) => {
    const item = data[row.index - first];
    if (item?.kind === "live" || row.index === count - 1) return false;
    const element = instance.elementsCache.get(row.key);
    const hasNewPrefix = !!element && pendingHistory.has(element) &&
      !!element.querySelector('[data-slot="chat-thinking-stream"]');
    if (hasNewPrefix) pendingHistory.delete(element);
    return shiftsReadingPosition(row, scroller.scrollTop, scroller.clientHeight, hasNewPrefix && delta > 0);
  };

  useImperativeHandle(ref, () => ({
    scrollToEnd: () => scroller.scrollTo({ top: scroller.scrollHeight, behavior: "auto" }),
    scrollToIndex: ({ index, ...options }) => list.scrollToIndex(index + first, options),
    readingAnchor: () => {
      const row = list.getVirtualItemForOffset(scroller.scrollTop);
      if (!row || typeof row.key !== "string") return;
      // getVirtualItems reuses the current window. Never scan or copy the
      // entire transcript on a scroll frame.
      return { key: row.key, offset: scroller.scrollTop - row.start, rows: list.getVirtualItems() };
    },
  }), [scroller, first, list]);

  const rows = list.getVirtualItems();
  const height = list.getTotalSize();
  useLayoutEffect(() => reportHeight(list.getTotalSize()));
  const nearStart = rows.length > 0 && (list.scrollOffset ?? Infinity) < 300 &&
    (!following || height <= (list.scrollRect?.height ?? 0));
  const firstKey = data[0]?.key;
  const requestedBefore = useRef<string | undefined>(undefined);
  useEffect(() => {
    // A failed page must not start a request loop while the reader stays
    // at the top. Re-entering the area or receiving an older page rearms it.
    if (!nearStart) {
      requestedBefore.current = undefined;
    } else if (startReached && firstKey !== requestedBefore.current) {
      requestedBefore.current = firstKey;
      startReached();
    }
  }, [nearStart, firstKey, startReached]);

  return (
    <div ref={list.containerRef} className="relative">
      {rows.map((row) => {
        const index = row.index - first;
        const item = data[index];
        return (
          <div
            key={row.key}
            ref={list.measureElement}
            data-index={row.index}
            className="absolute inset-x-0"
          >
            {item ? itemContent(index, item) : index < 0 ? header : footer}
          </div>
        );
      })}
    </div>
  );
}
