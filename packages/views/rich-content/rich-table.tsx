"use client";

/**
 * Markdown tables: column resizing, an expanded view and copy. One frame
 * serves both renderers — RichContent's readonly tables and the editor's
 * table node view, whose rows ProseMirror owns — so everything it adds sits
 * outside the rows: the toolbar, a layer of resize handles over the column
 * edges, and the column widths on the `<table>` itself.
 *
 * The table keeps the browser's automatic layout while its columns fit (see
 * `fitTables` for when they do not). A viewer's first drag pins every
 * column at the width it renders at and switches to fixed layout, so only the
 * dragged column moves. Those widths are the viewer's own (see
 * `writeColumnWidths`) and never touch the content.
 */

import {
  createContext,
  memo,
  useCallback,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentPropsWithoutRef,
  type FocusEvent as ReactFocusEvent,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
} from "react";
import { createPortal, flushSync } from "react-dom";
import type { ExtraProps } from "react-markdown";
import { Maximize2, RotateCcw } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { DeferredTooltip } from "../common/deferred-tooltip";
import { RichTableDialog } from "./rich-table-dialog";
import {
  columnWidthKey,
  readColumnWidths,
  readTableModel,
  tableMarkdownFromSource,
  writeColumnWidths,
  type RichTableModel,
} from "./rich-table-model";

export interface RichTableSource {
  /** The content as written. */
  source: string;
  /** The preprocessed copy RichContent rendered, which node offsets index into. */
  rendered: string;
}

export const RichTableSourceContext = createContext<RichTableSource>({ source: "", rendered: "" });

/** Marks the frame's own controls, which the editor must leave to the browser. */
export const RICH_TABLE_CHROME_ATTRIBUTE = "data-rich-table-chrome";
/**
 * Dispatched on a table frame, with a cell of its table as `detail`, to move
 * keyboard focus to that cell's row handle. Cancelled when the frame did.
 */
export const RICH_TABLE_FOCUS_ACTIONS_EVENT = "rich-table:focus-actions";

const RESIZE_DRAG_THRESHOLD = 4;
const MIN_COLUMN_WIDTH = 64;
const MAX_COLUMN_WIDTH = 1200;
// A double-click fits the content, but a paragraph-long cell would otherwise
// claim its full single-line width.
const MAX_AUTO_FIT_WIDTH = 480;
const KEYBOARD_STEP = 8;
const KEYBOARD_STEP_LARGE = 32;
const HANDLE_WIDTH = 8;
const SCROLL_SHADOW = "color-mix(in oklab, var(--foreground) 8%, transparent)";

function clampWidth(width: number, max = MAX_COLUMN_WIDTH): number {
  return Math.min(max, Math.max(MIN_COLUMN_WIDTH, Math.round(width)));
}

function sum(widths: number[]): number {
  return widths.reduce((total, width) => total + width, 0);
}

function sameWidths(a: number[] | null, b: number[] | null): boolean {
  return a === b || (!!a && !!b && a.length === b.length && a.every((w, i) => w === b[i]));
}

// DOMRects and pointer events use viewport pixels. Keep column widths,
// scroll offsets and absolutely positioned handles in layout pixels.
function previewZoom(table: HTMLTableElement): number {
  const zoom = Number(getComputedStyle(table).getPropertyValue("--preview-doc-zoom"));
  return Number.isFinite(zoom) && zoom > 0 ? zoom : 1;
}

// The editor keeps its header row in <tbody>, so the first row stands for the
// columns in both renderers.
function headerCells(table: HTMLTableElement): HTMLTableCellElement[] {
  return Array.from(table.rows[0]?.cells ?? []);
}

type ContentSize = "min-content" | "max-content";

// Lays the table out at `size` with its own sizing lifted, and returns what
// puts the sizing back. Only the <table> and its <col>s are touched: in the
// editor, a style written to a cell would reach ProseMirror as an edit.
function liftSizing(table: HTMLTableElement, size: ContentSize): () => void {
  const { style } = table;
  const saved = { layout: style.tableLayout, width: style.width, minWidth: style.minWidth };
  const fixed = table.hasAttribute("data-column-widths");
  const cols = Array.from(table.querySelectorAll<HTMLElement>("colgroup > col"));
  const colWidths = cols.map((col) => col.style.width);

  if (fixed) table.removeAttribute("data-column-widths");
  for (const col of cols) col.style.width = "";
  style.tableLayout = "auto";
  style.minWidth = "0";
  style.width = size;
  return () => {
    style.tableLayout = saved.layout;
    style.width = saved.width;
    style.minWidth = saved.minWidth;
    cols.forEach((col, i) => {
      col.style.width = colWidths[i] ?? "";
    });
    if (fixed) table.setAttribute("data-column-widths", "");
  };
}

// Each table's column widths at `size`. Every table is lifted before any is
// read and restored once all are read, within the same task: one forced layout
// however many tables, and the browser paints only the restored layout.
function measureColumns(tables: HTMLTableElement[], size: ContentSize): number[][] {
  const restores = tables.map((table) => liftSizing(table, size));
  const widths = tables.map((table) => {
    const zoom = previewZoom(table);
    return headerCells(table).map((cell) => Math.ceil(cell.getBoundingClientRect().width / zoom));
  });
  for (const restore of restores) restore();
  return widths;
}

// The browser's automatic layout reads well while the columns' minimums fit.
// Once they do not, it shrinks every column to its minimum, which leaves a
// prose column a few characters wide beside a column of unbreakable paths.
// Past that point each column gets its content width, capped so one long cell
// cannot claim the table, and the table scrolls.
const PREFERRED_MAX_COLUMN_WIDTH = 320;

interface TableFit {
  wrapper: HTMLElement;
  table: HTMLTableElement;
  apply: (widths: number[] | null) => void;
  /** The cells' font and padding the widths below were measured with. */
  basis: string | null;
  min: number[] | null;
  max: number[] | null;
  fittedAt: number;
}

// Besides the content, what a column's content width depends on: the cells'
// font and padding, which the appearance settings change.
function measureBasis(table: HTMLTableElement): string {
  return [table.rows[0]?.cells[0], table.rows[1]?.cells[0]]
    .map((cell) => {
      if (!cell) return "";
      const style = getComputedStyle(cell);
      return [style.fontFamily, style.fontSize, style.fontWeight, style.paddingLeft, style.paddingRight].join(" ");
    })
    .join("|");
}

// A column's min- and max-content widths come from its content, not from the
// space around the table, so they are kept between fits (max only once the
// columns overflow) and a change of width only compares numbers. A width
// change reaches every table in a document in the same frame, so the tables
// are fitted together: every width and basis is read first, and the tables
// that need measuring are measured in one pass.
function fitTables(fits: Iterable<TableFit>) {
  const due: [TableFit, number][] = [];
  for (const fit of fits) {
    pendingInitialFits.delete(fit);
    if (!fit.wrapper.isConnected || fit.table.rows.length === 0) continue;
    const available = fit.wrapper.clientWidth;
    // A hidden table has no layout to measure; it fits once it shows.
    if (available === 0) continue;
    const basis = measureBasis(fit.table);
    if (basis !== fit.basis) {
      fit.basis = basis;
      fit.min = fit.max = null;
    } else if (available === fit.fittedAt) {
      continue;
    }
    due.push([fit, available]);
  }
  if (due.length === 0) return;
  const measure = (pending: [TableFit, number][], size: ContentSize, keep: (fit: TableFit, widths: number[]) => void) => {
    if (pending.length === 0) return;
    measureColumns(
      pending.map(([fit]) => fit.table),
      size,
    ).forEach((widths, i) => keep(pending[i]![0], widths));
  };
  // Rows the editor has yet to hand over leave nothing to keep.
  measure(
    due.filter(([fit]) => !fit.min?.length),
    "min-content",
    (fit, widths) => (fit.min = widths),
  );
  const overflows = ([fit, available]: [TableFit, number]) => !!fit.min?.length && sum(fit.min) > available;
  measure(
    due.filter((entry) => overflows(entry) && !entry[0].max),
    "max-content",
    (fit, widths) => (fit.max = widths),
  );
  for (const entry of due) {
    const [fit, available] = entry;
    fit.fittedAt = available;
    const { min, max } = fit;
    fit.apply(
      overflows(entry) && min && max
        ? min.map((least, i) => Math.max(least, Math.min(max[i] ?? least, PREFERRED_MAX_COLUMN_WIDTH)))
        : null,
    );
  }
}

// One observer and one initial-mount microtask batch for every table:
// mounting tables read no layout between renders (one pass per commit), while
// newly mounted tables still finish fitting before ResizeObserver fires so
// virtualized scroll containers never observe unfitted table heights.
const tableFits = new Map<Element, TableFit>();
const pendingInitialFits = new Set<TableFit>();
let initialFitScheduled = false;
let fitObserver: ResizeObserver | null = null;
let awaitedFonts: Promise<unknown> | null = null;

function flushInitialFits(): void {
  initialFitScheduled = false;
  if (pendingInitialFits.size === 0) return;
  const batch = Array.from(pendingInitialFits);
  pendingInitialFits.clear();
  const ready = batch.filter(
    (fit) => fit.wrapper.isConnected && fit.wrapper.clientWidth > 0 && fit.table.rows.length > 0,
  );
  if (ready.length > 0) flushSync(() => fitTables(ready));
}

function scheduleInitialFit(fit: TableFit): void {
  pendingInitialFits.add(fit);
  if (initialFitScheduled) return;
  initialFitScheduled = true;
  queueMicrotask(flushInitialFits);
}

function watchFit(fit: TableFit): () => void {
  tableFits.set(fit.wrapper, fit);
  if (typeof ResizeObserver !== "undefined") {
    fitObserver ??= new ResizeObserver((entries) => {
      const fits = entries.flatMap((entry) => tableFits.get(entry.target) ?? []);
      if (fits.some((watched) => watched.fittedAt < 0)) flushSync(() => fitTables(fits));
      else fitTables(fits);
    });
    fitObserver.observe(fit.wrapper);
    scheduleInitialFit(fit);
  } else {
    fitTables([fit]);
  }
  // Content widths change when a web font replaces its fallback. Once the
  // fonts have loaded, `ready` resolves at once and a second measure of every
  // table would only repeat the first.
  const fonts = typeof document === "undefined" ? undefined : document.fonts;
  if (fonts && fonts.status !== "loaded" && awaitedFonts !== fonts.ready) {
    const ready = (awaitedFonts = fonts.ready);
    void ready.then(() => {
      for (const watched of tableFits.values()) watched.basis = null;
      fitTables(tableFits.values());
    });
  }
  return () => {
    pendingInitialFits.delete(fit);
    tableFits.delete(fit.wrapper);
    fitObserver?.unobserve(fit.wrapper);
    if (tableFits.size === 0) {
      fitObserver?.disconnect();
      fitObserver = null;
    }
  };
}

interface ColumnEdges {
  /** Left offset of each column's handle within the wrapper's scroll area. */
  lefts: number[];
  top: number;
  headerHeight: number;
}

const NO_EDGES: ColumnEdges = { lefts: [], top: 0, headerHeight: 0 };

function sameEdges(a: ColumnEdges, b: ColumnEdges): boolean {
  return (
    a.top === b.top &&
    a.headerHeight === b.headerHeight &&
    a.lefts.length === b.lefts.length &&
    a.lefts.every((left, i) => left === b.lefts[i])
  );
}

function measureEdges(wrapper: HTMLElement, table: HTMLTableElement): ColumnEdges {
  const cells = headerCells(table);
  if (cells.length === 0) return NO_EDGES;
  const box = wrapper.getBoundingClientRect();
  const zoom = previewZoom(table);
  const row = cells[0]!.parentElement!.getBoundingClientRect();
  return {
    // Centred on the edge, except the last, which stays inside the scroll box:
    // overhanging it would add a few pixels of horizontal scroll to every table.
    lefts: cells.map((cell, i) => {
      const right = Math.round(
        (cell.getBoundingClientRect().right - box.left) / zoom - wrapper.clientLeft + wrapper.scrollLeft,
      );
      return i === cells.length - 1 ? right - HANDLE_WIDTH : right - HANDLE_WIDTH / 2;
    }),
    top: Math.round((row.top - box.top) / zoom - wrapper.clientTop + wrapper.scrollTop),
    headerHeight: Math.round(row.height / zoom),
  };
}

export interface RichTableFrameProps {
  model: RichTableModel;
  /** The table's Markdown, read when it is copied. */
  getMarkdown: () => string;
  /** Editor-only actions for the row of the targeted cell. */
  rowAction?: (cell: HTMLTableCellElement, options: RichTableActionOptions) => ReactNode;
  /** Editor-only actions for the column of the targeted cell, on its header. */
  columnAction?: (cell: HTMLTableCellElement, options: RichTableActionOptions) => ReactNode;
  /** The cell holding the editor's caret; targeted when no cell is hovered. */
  caretCell?: HTMLTableCellElement | null;
  /** Receives the `<table>`, for rows rendered outside React. */
  tableRef?: (table: HTMLTableElement | null) => void;
  children?: ReactNode;
}

export interface RichTableActionOptions {
  onOpenChange: (open: boolean) => void;
}

// The frame sizes each handle's slot; the handle fills it.
const ACTION_HANDLE_SIZE = 24;
const ACTION_HANDLE_GAP = 4;
const ACTION_SLOT_ATTRIBUTE = "data-rich-table-action";

interface ActionAnchor {
  cell: HTMLTableCellElement;
  row: { left: number; top: number };
  /** Null while too little of the cell is inside the table's visible width. */
  column: { left: number; top: number } | null;
}

/** The left edge of the nearest ancestor that clips overflow, if any. */
function clippingLeft(element: HTMLElement): number {
  for (let node = element.parentElement; node && node !== document.body; node = node.parentElement) {
    if (/hidden|clip|auto|scroll/.test(getComputedStyle(node).overflowX)) return node.getBoundingClientRect().left;
  }
  return -Infinity;
}

function measureActionAnchor(
  root: HTMLElement,
  wrapper: HTMLElement,
  table: HTMLTableElement,
  cell: HTMLTableCellElement,
): ActionAnchor | null {
  const row = cell.parentElement;
  const header = table.rows[0];
  if (!cell.isConnected || !(row instanceof HTMLTableRowElement) || !header || !table.contains(row)) {
    return null;
  }
  const zoom = previewZoom(table);
  const rootRect = root.getBoundingClientRect();
  const wrapperRect = wrapper.getBoundingClientRect();
  const rowRect = row.getBoundingClientRect();
  const headerRect = header.getBoundingClientRect();
  const cellRect = cell.getBoundingClientRect();
  // The row handle sits left of the table, or just inside its edge where the
  // table has no room beside it (a comment box clips its padding).
  const rowLeft = Math.max(
    (wrapperRect.left - rootRect.left) / zoom - ACTION_HANDLE_GAP - ACTION_HANDLE_SIZE,
    (clippingLeft(root) - rootRect.left) / zoom + ACTION_HANDLE_GAP / 2,
  );
  // The column handle sits on the header above the cell, inside the part of
  // the cell the scroll box shows and clear of the next column's resize
  // handle; a merged cell spans all of its columns.
  const visibleLeft = Math.max(cellRect.left, wrapperRect.left);
  const visibleRight = Math.min(cellRect.right, wrapperRect.right);
  const handleRoom = Math.min(cellRect.width / zoom, ACTION_HANDLE_SIZE + ACTION_HANDLE_GAP);
  return {
    cell,
    row: { left: rowLeft, top: (rowRect.top - rootRect.top + rowRect.height / 2) / zoom },
    // Hidden while too little of the cell shows: the handle would sit over the
    // neighbouring column and read as that column's.
    column:
      (visibleRight - visibleLeft) / zoom < handleRoom
        ? null
        : {
            left: (visibleRight - rootRect.left) / zoom - ACTION_HANDLE_GAP - ACTION_HANDLE_SIZE,
            top: (headerRect.top - rootRect.top) / zoom + ACTION_HANDLE_GAP,
          },
  };
}

function sameActionAnchor(a: ActionAnchor | null, b: ActionAnchor | null): boolean {
  if (a === null || b === null) return a === b;
  return (
    a.cell === b.cell &&
    a.row.left === b.row.left &&
    a.row.top === b.row.top &&
    a.column?.left === b.column?.left &&
    a.column?.top === b.column?.top
  );
}

export function RichTableFrame({
  model,
  getMarkdown,
  rowAction,
  columnAction,
  caretCell = null,
  tableRef: onTable,
  children,
}: RichTableFrameProps) {
  const { t } = useT("editor");
  const columnCount = model.headerText.length;
  const storageKey = useMemo(() => columnWidthKey(model), [model]);

  const [widths, setWidths] = useState<number[] | null>(null);
  const [dragging, setDragging] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const mountedRef = useRef(true);
  const rootRef = useRef<HTMLDivElement | null>(null);
  const tableRef = useRef<HTMLTableElement | null>(null);
  const wrapperRef = useRef<HTMLDivElement>(null);
  const rowSlotRef = useRef<HTMLDivElement | null>(null);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearTimeout(copyTimerRef.current);
    };
  }, []);
  const hasActions = rowAction !== undefined || columnAction !== undefined;
  const [hoverCell, setHoverCell] = useState<HTMLTableCellElement | null>(null);
  // While a menu is open, or a handle has focus, its cell stays the target
  // wherever the pointer or caret goes. Handles only keep focus from the
  // keyboard: a menu closed with the pointer does not return focus to them.
  const [menuCell, setMenuCell] = useState<HTMLTableCellElement | null>(null);
  const [focusCell, setFocusCell] = useState<HTMLTableCellElement | null>(null);
  // While Tab walks the table's own controls (toolbar, resize handles), the
  // handles follow them for the cell the caret was last in, so Tab reaches
  // them too: inside the table, Tab moves between cells.
  const [chromeCell, setChromeCell] = useState<HTMLTableCellElement | null>(null);
  const lastCaretCellRef = useRef<HTMLTableCellElement | null>(null);
  useLayoutEffect(() => {
    if (caretCell) lastCaretCellRef.current = caretCell;
  }, [caretCell]);
  const activeCell = hasActions ? (menuCell ?? focusCell ?? hoverCell ?? caretCell ?? chromeCell) : null;
  const activeCellRef = useRef(activeCell);
  // Kept after the target goes, so the handles fade out where they were.
  const [actionAnchor, setActionAnchor] = useState<ActionAnchor | null>(null);
  const setTable = useCallback(
    (table: HTMLTableElement | null) => {
      tableRef.current = table;
      onTable?.(table);
    },
    [onTable],
  );
  const widthsRef = useRef(widths);
  useLayoutEffect(() => {
    widthsRef.current = widths;
  }, [widths]);

  // Layout effect: stored widths apply before the first paint, so a resized
  // table does not flash at its automatic layout on every mount. A table being
  // edited changes its key with every keystroke; its widths move to the new
  // key as long as the columns stay the same.
  const keyRef = useRef(storageKey);
  useLayoutEffect(() => {
    const previousKey = keyRef.current;
    keyRef.current = storageKey;
    const stored = readColumnWidths(storageKey, columnCount);
    const carried =
      !stored && previousKey !== storageKey && widthsRef.current?.length === columnCount
        ? widthsRef.current
        : null;
    if (carried) {
      writeColumnWidths(previousKey, null);
      writeColumnWidths(storageKey, carried);
    }
    setWidths(stored ?? carried);
  }, [storageKey, columnCount]);

  const [autoWidths, setAutoWidths] = useState<number[] | null>(null);
  useLayoutEffect(() => {
    const wrapper = wrapperRef.current;
    const table = tableRef.current;
    if (!wrapper || !table || widths) return;
    const fit: TableFit = {
      wrapper,
      table,
      apply: (next) => setAutoWidths((prev) => (sameWidths(prev, next) ? prev : next)),
      basis: null,
      min: null,
      max: null,
      fittedAt: -1,
    };
    return watchFit(fit);
  }, [widths, model]);

  const userWidths = widths?.length === columnCount ? widths : null;
  const resized = userWidths !== null;
  const columnWidths = userWidths ?? (autoWidths?.length === columnCount ? autoWidths : null);

  const [edges, setEdges] = useState(NO_EDGES);
  const syncEdges = useCallback(() => {
    const wrapper = wrapperRef.current;
    const table = tableRef.current;
    if (!wrapper || !table) return;
    const next = measureEdges(wrapper, table);
    setEdges((prev) => (sameEdges(prev, next) ? prev : next));
  }, []);
  // A mounting table leaves its first read to its observer below, which
  // reports once the document is laid out; read here, every table mounting
  // with a document would lay it out again.
  const edgesObserved = useRef(false);
  useLayoutEffect(() => {
    if (edgesObserved.current || typeof ResizeObserver === "undefined") syncEdges();
    edgesObserved.current = true;
  }, [syncEdges, columnWidths, model]);
  useEffect(() => {
    const table = tableRef.current;
    if (!table || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(syncEdges);
    observer.observe(table);
    return () => observer.disconnect();
  }, [syncEdges]);

  // Measured when the target changes, not on every pointer move. Edits,
  // resizing and horizontal scrolling move the target too.
  const syncActionAnchor = useCallback(() => {
    const root = rootRef.current;
    const wrapper = wrapperRef.current;
    const table = tableRef.current;
    const cell = activeCellRef.current;
    if (!root || !wrapper || !table || !cell) return;
    const next = measureActionAnchor(root, wrapper, table, cell);
    setActionAnchor((prev) => (sameActionAnchor(prev, next) ? prev : next));
    if (!next) {
      // The cell left the table: nothing holds it as the target any more.
      setMenuCell((prev) => (prev === cell ? null : prev));
      setFocusCell((prev) => (prev === cell ? null : prev));
      setChromeCell((prev) => (prev === cell ? null : prev));
    }
  }, []);
  useLayoutEffect(() => {
    activeCellRef.current = activeCell;
    syncActionAnchor();
  }, [activeCell, syncActionAnchor, model, columnWidths]);

  // The keyboard way in: target the given cell, then focus its row handle.
  useEffect(() => {
    const root = rootRef.current;
    if (!root || !hasActions) return;
    const focusActions = (event: Event) => {
      const cell = (event as CustomEvent<unknown>).detail;
      if (!(cell instanceof HTMLTableCellElement) || !tableRef.current?.contains(cell)) return;
      event.preventDefault();
      flushSync(() => setFocusCell(cell));
      rowSlotRef.current?.querySelector<HTMLElement>("button")?.focus();
    };
    root.addEventListener(RICH_TABLE_FOCUS_ACTIONS_EVENT, focusActions);
    return () => root.removeEventListener(RICH_TABLE_FOCUS_ACTIONS_EVENT, focusActions);
  }, [hasActions]);

  const [overflow, setOverflow] = useState({ start: false, end: false });
  useEffect(() => {
    const wrapper = wrapperRef.current;
    if (!wrapper) return;
    const sync = () => {
      const start = wrapper.scrollLeft > 0;
      const end = wrapper.scrollLeft + wrapper.clientWidth < wrapper.scrollWidth - 1;
      setOverflow((prev) => (prev.start === start && prev.end === end ? prev : { start, end }));
      syncActionAnchor();
    };
    sync();
    wrapper.addEventListener("scroll", sync, { passive: true });
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(sync);
    observer?.observe(wrapper);
    if (tableRef.current) observer?.observe(tableRef.current);
    return () => {
      wrapper.removeEventListener("scroll", sync);
      observer?.disconnect();
    };
  }, [syncActionAnchor]);

  const resize = useMemo(() => {
    const renderedWidths = (): number[] => {
      const table = tableRef.current;
      if (!table) return [];
      const zoom = previewZoom(table);
      return headerCells(table).map((cell) => clampWidth(cell.getBoundingClientRect().width / zoom));
    };
    const baseWidths = () => widthsRef.current ?? renderedWidths();
    const commit = (next: number[]) => {
      setWidths(next);
      writeColumnWidths(storageKey, next);
    };
    const columnOf = (handle: HTMLElement) => Number(handle.dataset.column ?? -1);

    return {
      begin(event: ReactPointerEvent<HTMLElement>) {
        const handle = event.currentTarget;
        const index = columnOf(handle);
        if (index < 0) return;
        event.preventDefault();
        event.stopPropagation();

        const startX = event.clientX;
        const { pointerId } = event;
        const table = tableRef.current;
        const zoom = table ? previewZoom(table) : 1;
        const badge = handle.querySelector<HTMLElement>("[data-width-badge]");
        const restingHeight = handle.style.height;
        let base: number[] | null = null;
        let latest: number[] | null = null;

        const move = (pointerEvent: PointerEvent) => {
          const delta = pointerEvent.clientX - startX;
          if (!base && Math.abs(delta) < RESIZE_DRAG_THRESHOLD) return;
          if (!base) {
            base = baseWidths();
            handle.dataset.resizing = "";
            if (table) handle.style.height = `${table.offsetHeight}px`;
            setDragging(true);
          }
          const width = clampWidth((base[index] ?? 0) + delta / zoom);
          latest = base.map((w, i) => (i === index ? width : w));
          if (badge) badge.textContent = `${width}px`;
          setWidths(latest);
        };
        const stop = () => {
          window.removeEventListener("pointermove", move);
          window.removeEventListener("pointerup", stop);
          window.removeEventListener("pointercancel", stop);
          window.removeEventListener("blur", stop);
          handle.removeEventListener("lostpointercapture", stop);
          if (handle.hasPointerCapture?.(pointerId)) handle.releasePointerCapture?.(pointerId);
          delete handle.dataset.resizing;
          handle.style.height = restingHeight;
          setDragging(false);
          if (latest) commit(latest);
        };

        window.addEventListener("pointermove", move);
        window.addEventListener("pointerup", stop);
        window.addEventListener("pointercancel", stop);
        // Releasing outside the window never delivers pointerup.
        window.addEventListener("blur", stop);
        handle.addEventListener("lostpointercapture", stop);
        handle.setPointerCapture?.(pointerId);
      },

      autoFit(handle: HTMLElement) {
        const table = tableRef.current;
        const index = columnOf(handle);
        if (!table || index < 0) return;
        const base = baseWidths();
        const widest = measureColumns([table], "max-content")[0]?.[index] ?? 0;
        if (widest > 0) {
          commit(base.map((w, i) => (i === index ? clampWidth(widest, MAX_AUTO_FIT_WIDTH) : w)));
        }
      },

      nudge(event: ReactKeyboardEvent<HTMLElement>) {
        if (event.key !== "ArrowLeft" && event.key !== "ArrowRight") return;
        const index = columnOf(event.currentTarget);
        if (index < 0) return;
        event.preventDefault();
        const step = event.shiftKey ? KEYBOARD_STEP_LARGE : KEYBOARD_STEP;
        const delta = event.key === "ArrowRight" ? step : -step;
        commit(baseWidths().map((w, i) => (i === index ? clampWidth(w + delta) : w)));
      },
    };
  }, [storageKey]);

  const resetWidths = () => {
    setWidths(null);
    writeColumnWidths(storageKey, null);
  };

  const copyMarkdown = async () => {
    if ((await copyText(getMarkdown())) && mountedRef.current) {
      setCopied(true);
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 2000);
    }
  };

  const chrome = { [RICH_TABLE_CHROME_ATTRIBUTE]: "", contentEditable: false } as const;
  const toolbarButton =
    "flex h-6 items-center justify-center gap-1 rounded-sm text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

  const trackHoverCell = (event: ReactPointerEvent<HTMLDivElement>) => {
    const cell = (event.target as Element).closest<HTMLTableCellElement>("th, td");
    const next = cell && tableRef.current?.contains(cell) ? cell : null;
    if (next) setHoverCell((prev) => (prev === next ? prev : next));
  };
  const actionOptions: RichTableActionOptions = {
    onOpenChange: (open) => setMenuCell(open ? activeCellRef.current : null),
  };
  const actionsVisible = activeCell !== null && actionAnchor?.cell === activeCell;
  // Focus on the frame's controls, not on the table's cells or on a portaled
  // popup (a menu, the expanded dialog) whose React events bubble here.
  const isChrome = (node: EventTarget | null): node is Node =>
    node instanceof Node && !!rootRef.current?.contains(node) && !tableRef.current?.contains(node);
  const trackChromeFocus = (event: ReactFocusEvent<HTMLDivElement>) => {
    if (!isChrome(event.target)) return;
    const table = tableRef.current;
    const last = lastCaretCellRef.current;
    const cell = last && table?.contains(last) ? last : (table?.rows[1]?.cells[0] ?? table?.rows[0]?.cells[0] ?? null);
    setChromeCell((prev) => prev ?? cell);
  };
  const trackChromeBlur = (event: ReactFocusEvent<HTMLDivElement>) => {
    if (isChrome(event.target) && !isChrome(event.relatedTarget)) setChromeCell(null);
  };
  const actionSlot = actionAnchor && {
    ...chrome,
    [ACTION_SLOT_ATTRIBUTE]: "",
    inert: !actionsVisible,
    // A handle's menu is portaled out of the slot, but React still bubbles its
    // focus events here; only the handle itself counts.
    onFocus: (event: ReactFocusEvent<HTMLDivElement>) => {
      if (event.currentTarget.contains(event.target)) setFocusCell(actionAnchor.cell);
    },
    onBlur: (event: ReactFocusEvent<HTMLDivElement>) => {
      if (!event.currentTarget.contains(event.target)) return;
      const next = event.relatedTarget;
      if (!(next instanceof Element && next.closest(`[${ACTION_SLOT_ATTRIBUTE}]`))) setFocusCell(null);
    },
  };
  const actionHandleClass = cn(
    "absolute z-20 flex size-6 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
    !actionsVisible && "pointer-events-none opacity-0",
  );

  return (
    <div
      ref={rootRef}
      className="rich-table group/table relative"
      data-resized={resized ? "" : undefined}
      onPointerMove={hasActions ? trackHoverCell : undefined}
      onPointerLeave={hasActions ? () => setHoverCell(null) : undefined}
      onFocus={hasActions ? trackChromeFocus : undefined}
      onBlur={hasActions ? trackChromeBlur : undefined}
    >
      {/* Above the table, inside its top margin: over the table it would cover
          the last columns' headers and resize handles, and in the flow it
          would make the space above the table taller than the space below.
          The outer strip stays hoverable and only as wide as its buttons, so
          the pointer moving from the table into the toolbar area still counts
          as hovering the table. The inner wrapper holds the hidden state: no
          fade and no pointer events while hidden. As tables scroll under a
          stationary pointer, an opacity transition on every table restarts
          continually (keeping style and paint on the main thread), and hidden
          buttons passing under the cursor must not capture hover or arm
          tooltips. They become interactive once the table is hovered or holds
          keyboard focus. */}
      <div {...chrome} className="rich-table-toolbar absolute right-0 bottom-full h-6">
        <div className="flex h-full items-center gap-0.5 pointer-events-none opacity-0 group-hover/table:pointer-events-auto group-hover/table:opacity-100 focus-within:pointer-events-auto focus-within:opacity-100 [@media(hover:none)]:pointer-events-auto [@media(hover:none)]:opacity-100">
          {resized && (
            <button type="button" onClick={resetWidths} className={cn(toolbarButton, "px-1.5 text-caption")}>
              <RotateCcw className="size-3.5" />
              {t(($) => $.table.reset_widths)}
            </button>
          )}
          <DeferredTooltip
            content={t(($) => $.table.expand)}
            trigger={
              <button
                type="button"
                onClick={() => setExpanded(true)}
                className={cn(toolbarButton, "w-6")}
                aria-label={t(($) => $.table.expand)}
              >
                <Maximize2 className="size-3.5" />
              </button>
            }
          />
          <DeferredTooltip
            content={copied ? t(($) => $.table.copied) : t(($) => $.table.copy_markdown)}
            trigger={
              <button
                type="button"
                onClick={copyMarkdown}
                className={cn(toolbarButton, "w-6")}
                aria-label={t(($) => $.table.copy_markdown)}
              >
                <CopyCheckIcon copied={copied} />
              </button>
            }
          />
        </div>
      </div>
      <div className="relative">
        <div ref={wrapperRef} className="tableWrapper">
          <table
            ref={setTable}
            data-column-widths={columnWidths ? "" : undefined}
            style={columnWidths ? { width: sum(columnWidths) } : undefined}
          >
            {/* Always rendered, so it stays ahead of rows appended outside React. */}
            <colgroup>
              {columnWidths?.map((width, index) => (
                <col key={index} style={{ width }} />
              ))}
            </colgroup>
            {children}
          </table>
          {model.headerText.map((name, index) => (
            <div
              key={index}
              {...chrome}
              role="separator"
              aria-orientation="vertical"
              aria-label={t(($) => $.table.resize_column, { name })}
              tabIndex={0}
              data-column={index}
              data-edge={index === columnCount - 1 ? "end" : undefined}
              className="rich-table-resize-handle"
              style={{ left: edges.lefts[index] ?? 0, top: edges.top, height: edges.headerHeight || undefined }}
              onPointerDown={resize.begin}
              onDoubleClick={(event) => {
                event.preventDefault();
                resize.autoFit(event.currentTarget);
              }}
              onKeyDown={resize.nudge}
            >
              <span data-width-badge="" aria-hidden />
            </div>
          ))}
        </div>
        {/* Columns continue past the edge: a shadow, not a fade to a background
            colour, because the same table renders on cards, pages and chat. */}
        <div
          aria-hidden
          data-overflow-shadow={overflow.start ? "start" : undefined}
          className={cn(
            "pointer-events-none absolute inset-y-px left-px w-3 rounded-l-[var(--radius)] transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
            overflow.start ? "opacity-100" : "opacity-0",
          )}
          style={{ background: `linear-gradient(to right, ${SCROLL_SHADOW}, transparent)` }}
        />
        <div
          aria-hidden
          data-overflow-shadow={overflow.end ? "end" : undefined}
          className={cn(
            "pointer-events-none absolute inset-y-px right-px w-3 rounded-r-[var(--radius)] transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
            overflow.end ? "opacity-100" : "opacity-0",
          )}
          style={{ background: `linear-gradient(to left, ${SCROLL_SHADOW}, transparent)` }}
        />
      </div>
      {rowAction && actionAnchor && actionSlot && (
        <div
          {...actionSlot}
          ref={rowSlotRef}
          className={cn(actionHandleClass, "-translate-y-1/2")}
          style={actionAnchor.row}
        >
          {rowAction(actionAnchor.cell, actionOptions)}
        </div>
      )}
      {columnAction && actionAnchor?.column && actionSlot && (
        <div {...actionSlot} className={actionHandleClass} style={actionAnchor.column}>
          {columnAction(actionAnchor.cell, actionOptions)}
        </div>
      )}
      {expanded && (
        <RichTableDialog model={model} open={expanded} onOpenChange={setExpanded} getMarkdown={getMarkdown} />
      )}
      {/* Owns the cursor for the whole drag, so cells that declare their own
          (links, text) cannot override it, and keeps text unselectable. */}
      {dragging &&
        typeof document !== "undefined" &&
        createPortal(
          <div aria-hidden className="fixed inset-0 z-50 cursor-col-resize touch-none select-none" />,
          document.body,
        )}
    </div>
  );
}

// Rendered children of the table. Memoized on their identity so a drag, which
// re-renders the frame every frame for its widths, never re-renders the cells.
const TableContent = memo(function TableContent({ children }: { children: ReactNode }) {
  return <>{children}</>;
});

type RichTableProps = ComponentPropsWithoutRef<"table"> & ExtraProps;

/** react-markdown's `table` override. */
export function RichTable({ children, node }: RichTableProps) {
  const { source, rendered } = useContext(RichTableSourceContext);
  const model = useMemo(() => readTableModel(children), [children]);
  const getMarkdown = () =>
    tableMarkdownFromSource(source, rendered, node?.position?.start.offset, node?.position?.end.offset);
  return (
    <RichTableFrame model={model} getMarkdown={getMarkdown}>
      <TableContent>{children}</TableContent>
    </RichTableFrame>
  );
}
