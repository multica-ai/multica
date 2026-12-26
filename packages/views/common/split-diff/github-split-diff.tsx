"use client";

import {
  createContext,
  Fragment,
  useContext,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type PointerEvent as ReactPointerEvent,
  type ReactNode,
  type RefObject,
} from "react";
import { useDiffTextSelection } from "./use-diff-text-selection";
import { DiffSelectionEntry } from "./diff-selection-entry";
import { useVirtualizer } from "@tanstack/react-virtual";
import { ChevronDown, Plus, UnfoldVertical } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { highlightBlock, highlightToLines } from "../task-transcript/diff-highlight";
import {
  SPLIT_UNIFIED_BREAKPOINT,
  VIRTUALIZE_MIN_ITEMS,
  type DiffViewItem,
  type SplitDiffCell,
  type SplitDiffRow,
} from "./split-diff-model";
import {
  diffLineKey,
  diffLineSlots,
  navigableSlots,
  resolveDiffRange,
  type DiffLineRange,
  type DiffLineSide,
  type DiffLineSlot,
} from "./diff-line-selection";
import "../../editor/styles/code.css";

export type GitHubSplitMode = "split" | "unified";

/** `sign` keeps +/- after the line number. `tint` is GitHub: no sign, gutter wash. */
export type GitHubSplitGutter = "sign" | "tint";

type SideHtml = { left?: string; right?: string };

/** How a line with a saved note is drawn. */
export interface DiffLineDecoration {
  /** The line belongs to a saved note's range: drawn with a brand edge. */
  annotated?: boolean;
}

/**
 * Optional per-line selection on the line numbers. Without it the renderer
 * draws exactly what it always has. With it, each line number becomes one
 * stop of a roving tab group: click, drag or Shift+click picks a range, ↑/↓
 * move, Shift+↑/↓ extend, Enter commits and Esc cancels. The caller owns the
 * range and what a committed range opens.
 */
export interface DiffLineSelection {
  /** Offer a comment action for native code selections. */
  textSelection?: boolean;
  range: DiffLineRange | null;
  onRangeChange: (range: DiffLineRange | null) => void;
  onCommit: (range: DiffLineRange) => void;
  onCancel?: () => void;
  lineLabel: (side: DiffLineSide, line: number) => string;
  /** Set when no new range may be picked; the affordance stays visible but inert. */
  disabledReason?: string;
  decorations?: ReadonlyMap<string, DiffLineDecoration>;
  /** Rendered under a drawn item, e.g. a composer under a range's last row. */
  renderAfterItem?: (itemIndex: number) => ReactNode;
  /** Move focus to a line number; bump `seq` to repeat the same line. */
  focusRequest?: { key: string; seq: number } | null;
}

interface LineSelectionContextValue {
  selected: ReadonlySet<string>;
  activeKey: string | null;
  decorations?: ReadonlyMap<string, DiffLineDecoration>;
  disabledReason?: string;
  lineLabel: (side: DiffLineSide, line: number) => string;
  onPointerDown: (key: string, event: ReactPointerEvent) => void;
  onPointerEnter: (key: string) => void;
  onKeyDown: (key: string, event: ReactKeyboardEvent) => void;
  onFocus: (key: string) => void;
}

const LineSelectionContext = createContext<LineSelectionContextValue | null>(null);

function TabArrow() {
  return (
    <span data-diff-tab="" className="diff-tab select-none text-faint-foreground" aria-hidden="true">
      →
    </span>
  );
}

function TabbedText({ text }: { text: string }) {
  if (!text.includes("\t")) return text;
  const chunks = text.split("\t");
  return (
    <>
      {chunks.map((chunk, index) => (
        <Fragment key={index}>
          {index > 0 ? <TabArrow /> : null}
          {chunk}
        </Fragment>
      ))}
    </>
  );
}

function decorateTabsHtml(html: string): string {
  if (!html.includes("\t")) return html;
  return html.replaceAll(
    "\t",
    '<span data-diff-tab="" class="diff-tab select-none text-faint-foreground" aria-hidden="true">→</span>',
  );
}

function cellHasWordHighlight(cell: SplitDiffCell): boolean {
  return (
    cell.kind !== "empty" &&
    cell.parts.some((part) => part.type === "equal") &&
    cell.parts.some((part) => part.type !== "equal")
  );
}

/** lowlight output only: the hast serializer escapes text; sole elements are `hljs-*` spans. */
function HighlightedHtml({ html }: { html: string }) {
  // Stable payload avoids replacing selection endpoints on unrelated renders.
  const markup = useMemo(() => ({ __html: decorateTabsHtml(html) }), [html]);
  return <span className="hljs" dangerouslySetInnerHTML={markup} />;
}

function highlightedPart(text: string, language: string | undefined) {
  const html = language ? highlightBlock(text, language) : null;
  return html ? <HighlightedHtml html={html} /> : <TabbedText text={text} />;
}

function DiffParts({
  cell,
  language,
  lineHtml,
}: {
  cell: SplitDiffCell;
  language?: string;
  lineHtml?: string;
}) {
  if (cell.kind === "empty") return null;
  // Line text stays the default foreground.
  // Word-level ins/del keep a wash; whole-line add/remove only tint the row
  // (and GitHub gutter), not the entire line as a word hit.
  if (!cellHasWordHighlight(cell)) {
    if (lineHtml) return <HighlightedHtml html={lineHtml} />;
    return highlightedPart(cell.text, language);
  }
  return (
    <>
      {cell.parts.map((part, index) => {
        const body = highlightedPart(part.text, language);
        if (part.type === "equal") {
          return <span key={index}>{body}</span>;
        }
        if (part.type === "remove") {
          return (
            <del
              key={index}
              className="rounded-xs bg-destructive/30 px-[2px] text-foreground no-underline [box-decoration-break:clone]"
            >
              {body}
            </del>
          );
        }
        return (
          <ins
            key={index}
            className="rounded-xs bg-success/30 px-[2px] text-foreground no-underline [box-decoration-break:clone]"
          >
            {body}
          </ins>
        );
      })}
    </>
  );
}

function buildItemHighlights(items: DiffViewItem[], language: string | undefined): (SideHtml | undefined)[] {
  if (!language) return items.map(() => undefined);
  const leftLines: string[] = [];
  const rightLines: string[] = [];
  for (const item of items) {
    if (item.type !== "row") continue;
    if (item.row.left.kind !== "empty") leftLines.push(item.row.left.text);
    if (item.row.right.kind !== "empty") rightLines.push(item.row.right.text);
  }
  const leftHtml = leftLines.length > 0 ? highlightToLines(leftLines.join("\n"), language) : null;
  const rightHtml = rightLines.length > 0 ? highlightToLines(rightLines.join("\n"), language) : null;
  let leftIndex = 0;
  let rightIndex = 0;
  return items.map((item) => {
    if (item.type !== "row") return undefined;
    const html: SideHtml = {};
    if (item.row.left.kind !== "empty") html.left = leftHtml?.[leftIndex++];
    if (item.row.right.kind !== "empty") html.right = rightHtml?.[rightIndex++];
    return html;
  });
}

function signFor(kind: SplitDiffCell["kind"]): string {
  if (kind === "remove") return "-";
  if (kind === "add") return "+";
  return "";
}

function DiffSide({
  cell,
  line,
  side,
  withBorder,
  language,
  html,
  gutter = "sign",
}: {
  cell: SplitDiffCell;
  line: number | null;
  side: "before" | "after";
  withBorder?: boolean;
  language?: string;
  html?: string;
  gutter?: GitHubSplitGutter;
}) {
  const empty = cell.kind === "empty";
  const tint = gutter === "tint";
  const selection = useContext(LineSelectionContext);
  const key = selection && line !== null && !empty ? diffLineKey(side, line) : null;
  const selected = key !== null && selection!.selected.has(key);
  const decoration = key !== null ? selection!.decorations?.get(key) : undefined;
  const gutterClass = cn(
    "flex w-10 shrink-0 items-start justify-end self-stretch border-r py-0.5 pr-1.5 font-mono text-micro leading-5 tabular-nums select-none",
    tint && cell.kind === "remove" && "bg-destructive/20 text-destructive",
    tint && cell.kind === "add" && "bg-success/20 text-success",
    tint && cell.kind === "equal" && "bg-muted/80 text-muted-foreground",
    tint && empty && "bg-muted/30 text-muted-foreground",
    !tint && "bg-muted/80 text-muted-foreground",
  );
  return (
    <div
      data-change-diff-side={side}
      data-change-diff-kind={cell.kind}
      data-change-diff-gutter={gutter}
      data-diff-line-selected={selected ? "" : undefined}
      data-diff-line-annotated={decoration?.annotated ? "" : undefined}
      className={cn(
        "flex min-w-0 items-stretch border-b",
        withBorder && "sm:border-r",
        cell.kind === "remove" && "bg-destructive/10",
        cell.kind === "add" && "bg-success/10",
        empty && "bg-muted/30",
        key !== null && "relative",
        selected && "bg-brand/10",
        decoration?.annotated && "shadow-[inset_2px_0_0_var(--brand)]",
      )}
    >
      {key !== null && selection ? (
        <button
          type="button"
          data-change-diff-line={line ?? ""}
          data-diff-line-key={key}
          tabIndex={selection.activeKey === key ? 0 : -1}
          aria-label={selection.lineLabel(side, line!)}
          aria-pressed={selected}
          aria-disabled={selection.disabledReason ? true : undefined}
          title={selection.disabledReason}
          onPointerDown={(event) => selection.onPointerDown(key, event)}
          onPointerEnter={() => selection.onPointerEnter(key)}
          onKeyDown={(event) => selection.onKeyDown(key, event)}
          onFocus={() => selection.onFocus(key)}
          className={cn(
            gutterClass,
            "group/line relative cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset",
            selection.disabledReason && "cursor-not-allowed",
          )}
        >
          <span className="group-hover/line:invisible group-focus-visible/line:invisible">{line}</span>
          <span
            aria-hidden
            className={cn(
              "absolute inset-0 hidden items-center justify-center text-brand group-hover/line:flex group-focus-visible/line:flex",
              selection.disabledReason && "text-muted-foreground",
            )}
          >
            <Plus className="size-3.5" />
          </span>
        </button>
      ) : (
        <span data-change-diff-line={line ?? ""} className={gutterClass}>
          {line ?? ""}
        </span>
      )}
      {tint ? null : (
        <span
          data-change-diff-sign={signFor(cell.kind) || " "}
          className={cn(
            "flex w-4 shrink-0 items-start justify-center self-stretch py-0.5 font-mono text-caption leading-5 select-none",
            cell.kind === "remove" && "text-destructive",
            cell.kind === "add" && "text-success",
          )}
        >
          {signFor(cell.kind)}
        </span>
      )}
      <pre className="min-h-[1.5rem] min-w-0 flex-1 px-1 py-0.5 font-mono text-caption leading-5 text-foreground whitespace-pre-wrap break-all [overflow-wrap:anywhere]">
        {empty ? null : <DiffParts cell={cell} language={language} lineHtml={html} />}
      </pre>
    </div>
  );
}

function hunkMarker(item: { hunk: { oldStart: number; oldCount: number; newStart: number; newCount: number } }): string {
  return `@@ -${item.hunk.oldStart},${item.hunk.oldCount} +${item.hunk.newStart},${item.hunk.newCount} @@`;
}

function CollapsePane({
  item,
  withBorder,
}: {
  item: Extract<DiffViewItem, { type: "collapse" }>;
  withBorder?: boolean;
}) {
  const Icon = item.trailing ? ChevronDown : UnfoldVertical;
  const marker = hunkMarker(item);
  return (
    <span
      className={cn(
        "flex min-w-0 items-start border-b bg-muted py-1.5 text-caption text-muted-foreground",
        withBorder && "sm:border-r",
        item.trailing && "py-1",
      )}
    >
      <span className="flex w-10 shrink-0 justify-center pt-0.5">
        <Icon className="size-3.5" aria-hidden="true" />
      </span>
      {item.trailing ? null : (
        <span className="min-w-0 pr-2">
          <span className="font-mono">{marker}</span>
          {item.preview ? (
            <span className="mt-0.5 block truncate font-mono text-micro">{item.preview}</span>
          ) : null}
        </span>
      )}
    </span>
  );
}

function CollapseBar({
  item,
  mode,
  onExpand,
  expandUnchangedLabel,
}: {
  item: Extract<DiffViewItem, { type: "collapse" }>;
  mode: GitHubSplitMode;
  onExpand: () => void;
  expandUnchangedLabel: (count: number) => string;
}) {
  return (
    <button
      type="button"
      data-change-diff-collapse={item.hidden.length}
      className={cn("w-full text-left hover:brightness-[0.98]", mode === "split" && "grid grid-cols-2")}
      aria-label={expandUnchangedLabel(item.hidden.length)}
      onClick={onExpand}
    >
      <CollapsePane item={item} withBorder={mode === "split"} />
      {mode === "split" ? <CollapsePane item={item} /> : null}
    </button>
  );
}

function HunkBar({
  item,
  mode,
}: {
  item: Extract<DiffViewItem, { type: "hunk" }>;
  mode: GitHubSplitMode;
}) {
  const marker = hunkMarker(item);
  const pane = (
    <span
      className={cn(
        "flex min-w-0 items-start border-b bg-muted py-1.5 font-mono text-caption text-muted-foreground",
        mode === "split" && "sm:border-r",
      )}
    >
      <span className="flex w-10 shrink-0 justify-center pt-0.5">
        <UnfoldVertical className="size-3.5" aria-hidden="true" />
      </span>
      <span className="min-w-0 pr-2">
        <span>{marker}</span>
        {item.preview ? (
          <span className="mt-0.5 block truncate font-mono text-micro">{item.preview}</span>
        ) : null}
      </span>
    </span>
  );
  if (mode === "unified") return pane;
  return (
    <div className="grid grid-cols-2">
      {pane}
      <span className="flex min-w-0 items-start border-b bg-muted py-1.5" />
    </div>
  );
}

function SplitRow({
  row,
  highlight,
  language,
  gutter,
}: {
  row: SplitDiffRow;
  highlight?: SideHtml;
  language?: string;
  gutter?: GitHubSplitGutter;
}) {
  return (
    <div className="grid grid-cols-2">
      <DiffSide
        cell={row.left}
        line={row.leftLine}
        side="before"
        withBorder
        language={language}
        html={highlight?.left}
        gutter={gutter}
      />
      <DiffSide
        cell={row.right}
        line={row.rightLine}
        side="after"
        language={language}
        html={highlight?.right}
        gutter={gutter}
      />
    </div>
  );
}

function UnifiedRow({
  row,
  highlight,
  language,
  gutter,
}: {
  row: SplitDiffRow;
  highlight?: SideHtml;
  language?: string;
  gutter?: GitHubSplitGutter;
}) {
  if (row.left.kind === "equal" && row.right.kind === "equal") {
    return (
      <DiffSide
        cell={row.right}
        line={row.rightLine}
        side="after"
        language={language}
        html={highlight?.right}
        gutter={gutter}
      />
    );
  }
  return (
    <>
      {row.left.kind !== "empty" ? (
        <DiffSide
          cell={row.left}
          line={row.leftLine}
          side="before"
          language={language}
          html={highlight?.left}
          gutter={gutter}
        />
      ) : null}
      {row.right.kind !== "empty" && row.right.kind !== "equal" ? (
        <DiffSide
          cell={row.right}
          line={row.rightLine}
          side="after"
          language={language}
          html={highlight?.right}
          gutter={gutter}
        />
      ) : null}
    </>
  );
}

function DiffItemView({
  item,
  mode,
  highlight,
  language,
  gutter,
  onExpandCollapse,
  expandUnchangedLabel,
}: {
  item: DiffViewItem;
  mode: GitHubSplitMode;
  highlight?: SideHtml;
  language?: string;
  gutter?: GitHubSplitGutter;
  onExpandCollapse: (id: string) => void;
  expandUnchangedLabel: (count: number) => string;
}) {
  if (item.type === "collapse") {
    return (
      <CollapseBar
        item={item}
        mode={mode}
        expandUnchangedLabel={expandUnchangedLabel}
        onExpand={() => onExpandCollapse(item.id)}
      />
    );
  }
  if (item.type === "hunk") {
    return <HunkBar item={item} mode={mode} />;
  }
  if (mode === "unified") {
    return <UnifiedRow row={item.row} highlight={highlight} language={language} gutter={gutter} />;
  }
  return <SplitRow row={item.row} highlight={highlight} language={language} gutter={gutter} />;
}

export function useContainerSplitMode(containerRef: RefObject<HTMLElement | null>): {
  mode: GitHubSplitMode;
  width: number;
} {
  const [width, setWidth] = useState(0);

  useLayoutEffect(() => {
    const el = containerRef.current;
    if (!el) return undefined;

    const read = () => {
      const measured = el.getBoundingClientRect().width || el.clientWidth;
      setWidth((current) => (current === measured ? current : measured));
    };
    read();
    const observer = new ResizeObserver(read);
    observer.observe(el);
    window.addEventListener("resize", read);
    return () => {
      observer.disconnect();
      window.removeEventListener("resize", read);
    };
  }, [containerRef]);

  return {
    // jsdom reports 0; keep the desktop default until we have a real width.
    mode: width > 0 && width < SPLIT_UNIFIED_BREAKPOINT ? "unified" : "split",
    width,
  };
}

export function GitHubSplitDiff({
  items,
  mode = "split",
  gutter = "sign",
  virtualize,
  language,
  expandUnchangedLabel,
  onExpandCollapse,
  className,
  lineSelection,
}: {
  items: DiffViewItem[];
  mode?: GitHubSplitMode;
  gutter?: GitHubSplitGutter;
  virtualize?: boolean;
  language?: string;
  expandUnchangedLabel: (count: number) => string;
  onExpandCollapse: (id: string) => void;
  className?: string;
  /** Off by default: without it no line is selectable and nothing changes. */
  lineSelection?: DiffLineSelection;
}) {
  const parentRef = useRef<HTMLDivElement>(null);
  const staticRef = useRef<HTMLDivElement>(null);
  const enableVirtual = virtualize === true || (virtualize !== false && items.length >= VIRTUALIZE_MIN_ITEMS);
  const highlights = useMemo(() => buildItemHighlights(items, language), [items, language]);
  const textSelection = useDiffTextSelection(enableVirtual ? parentRef : staticRef, items, mode, lineSelection);
  const virtualizer = useVirtualizer({
    count: items.length,
    getScrollElement: () => parentRef.current,
    estimateSize: (index) => (items[index]?.type === "row" ? 24 : 40),
    overscan: 12,
    rangeExtractor: textSelection.rangeExtractor,
    enabled: enableVirtual,
  });

  const selectionContext = useLineSelection({
    items,
    mode,
    lineSelection,
    containerRef: enableVirtual ? parentRef : staticRef,
    scrollToIndex: enableVirtual ? (index) => virtualizer.scrollToIndex(index, { align: "auto" }) : undefined,
  });

  const renderItem = (item: DiffViewItem, index: number) => (
    <>
      <DiffItemView
        item={item}
        mode={mode}
        highlight={highlights[index]}
        language={language}
        gutter={gutter}
        onExpandCollapse={onExpandCollapse}
        expandUnchangedLabel={expandUnchangedLabel}
      />
      {lineSelection?.renderAfterItem?.(index)}
    </>
  );

  if (!enableVirtual) {
    return (
      <LineSelectionContext.Provider value={selectionContext}>
        <div className="relative">
          <div
            ref={staticRef}
            data-github-split-diff=""
            data-github-split-mode={mode}
            className={cn("transcript-code overflow-x-auto", className)}
          >
            {items.map((item, index) => (
              <div key={itemKey(item, index)} data-diff-item-index={index}>{renderItem(item, index)}</div>
            ))}
          </div>
          <DiffSelectionEntry entry={textSelection.entry} onCommit={textSelection.commit} />
        </div>
      </LineSelectionContext.Provider>
    );
  }

  return (
    <LineSelectionContext.Provider value={selectionContext}>
      <div className="relative">
        <div
          ref={parentRef}
          data-github-split-diff=""
          data-github-split-mode={mode}
          className={cn("transcript-code max-h-[min(32rem,50vh)] overflow-auto", className)}
        >
          <div className="relative w-full" style={{ height: virtualizer.getTotalSize() }}>
            {virtualizer.getVirtualItems().map((virtualRow) => {
              const item = items[virtualRow.index];
              if (!item) return null;
              return (
                <div
                  key={virtualRow.key}
                  data-index={virtualRow.index}
                  data-diff-item-index={virtualRow.index}
                  ref={virtualizer.measureElement}
                  className="absolute top-0 left-0 w-full"
                  style={{ transform: `translateY(${virtualRow.start}px)` }}
                >
                  {renderItem(item, virtualRow.index)}
                </div>
              );
            })}
          </div>
        </div>
        <DiffSelectionEntry entry={textSelection.entry} onCommit={textSelection.commit} />
      </div>
    </LineSelectionContext.Provider>
  );
}

/** Pointer, keyboard and focus handling for {@link DiffLineSelection}. */
function useLineSelection({
  items,
  mode,
  lineSelection,
  containerRef,
  scrollToIndex,
}: {
  items: DiffViewItem[];
  mode: GitHubSplitMode;
  lineSelection?: DiffLineSelection;
  containerRef: RefObject<HTMLDivElement | null>;
  scrollToIndex?: (index: number) => void;
}): LineSelectionContextValue | null {
  const enabled = !!lineSelection;
  const slots = useMemo(() => (enabled ? diffLineSlots(items, mode) : []), [enabled, items, mode]);
  const range = lineSelection?.range ?? null;
  const selected = useMemo(
    () => new Set(resolveDiffRange(slots, mode, range).map((slot) => slot.key)),
    [slots, mode, range],
  );
  const [activeKey, setActiveKey] = useState<string | null>(null);
  const [pendingFocus, setPendingFocus] = useState<{ key: string; seq: number } | null>(null);
  const latest = useRef({ lineSelection, range, slots });
  latest.current = { lineSelection, range, slots };
  const dragging = useRef(false);

  // The one tab stop: the last line used, else the first line drawn.
  const tabKey = activeKey && slots.some((slot) => slot.key === activeKey) ? activeKey : (slots[0]?.key ?? null);

  const focusRequest = lineSelection?.focusRequest;
  useEffect(() => {
    if (focusRequest) setPendingFocus(focusRequest);
  }, [focusRequest]);

  useEffect(() => {
    if (!pendingFocus) return;
    const find = () =>
      containerRef.current?.querySelector<HTMLElement>(`[data-diff-line-key="${pendingFocus.key}"]`) ?? null;
    const target = find();
    if (target) {
      target.focus({ preventScroll: false });
      if (document.activeElement === target) {
        setActiveKey(pendingFocus.key);
        setPendingFocus(null);
        return;
      }
      const frame = requestAnimationFrame(() => {
        find()?.focus({ preventScroll: false });
        setActiveKey(pendingFocus.key);
        setPendingFocus(null);
      });
      return () => cancelAnimationFrame(frame);
    }
    // A virtualized line may not be mounted yet: bring it into view, then retry.
    const slot = latest.current.slots.find((candidate) => candidate.key === pendingFocus.key);
    if (!slot || !scrollToIndex) {
      setPendingFocus(null);
      return;
    }
    scrollToIndex(slot.itemIndex);
    const frame = requestAnimationFrame(() => {
      find()?.focus();
      setActiveKey(pendingFocus.key);
      setPendingFocus(null);
    });
    return () => cancelAnimationFrame(frame);
  }, [pendingFocus, containerRef, scrollToIndex]);

  useEffect(() => {
    if (!enabled) return;
    const end = () => {
      if (!dragging.current) return;
      dragging.current = false;
      const { lineSelection: current, range: currentRange } = latest.current;
      if (current && currentRange) current.onCommit(currentRange);
    };
    document.addEventListener("pointerup", end);
    document.addEventListener("pointercancel", end);
    return () => {
      document.removeEventListener("pointerup", end);
      document.removeEventListener("pointercancel", end);
    };
  }, [enabled]);

  if (!lineSelection) return null;

  const move = (from: DiffLineSlot, step: number): DiffLineSlot | undefined => {
    const order = navigableSlots(slots, mode, from);
    return order[order.indexOf(from) + step];
  };

  return {
    selected,
    activeKey: tabKey,
    decorations: lineSelection.decorations,
    disabledReason: lineSelection.disabledReason,
    lineLabel: lineSelection.lineLabel,
    onFocus: setActiveKey,
    onPointerDown: (key, event) => {
      if (event.button !== 0 || lineSelection.disabledReason) return;
      // Keep the press from starting a text selection across the code.
      event.preventDefault();
      (event.currentTarget as HTMLElement).focus({ preventScroll: true });
      setActiveKey(key);
      dragging.current = true;
      lineSelection.onRangeChange(
        event.shiftKey && range ? { anchor: range.anchor, focus: key } : { anchor: key, focus: key },
      );
    },
    onPointerEnter: (key) => {
      const current = latest.current.range;
      if (!dragging.current || !current || current.focus === key) return;
      lineSelection.onRangeChange({ anchor: current.anchor, focus: key });
    },
    onKeyDown: (key, event) => {
      const slot = slots.find((candidate) => candidate.key === key);
      if (!slot) return;
      if (event.key === "ArrowDown" || event.key === "ArrowUp") {
        event.preventDefault();
        const next = move(slot, event.key === "ArrowDown" ? 1 : -1);
        if (!next) return;
        if (event.shiftKey && !lineSelection.disabledReason) {
          const anchor = range && selected.has(key) ? range.anchor : key;
          const anchorSlot = slots.find((candidate) => candidate.key === anchor);
          // A range never leaves its hunk.
          if (anchorSlot && next.hunk !== anchorSlot.hunk) return;
          lineSelection.onRangeChange({ anchor, focus: next.key });
        }
        setPendingFocus({ key: next.key, seq: Date.now() });
        return;
      }
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        if (lineSelection.disabledReason) return;
        const committed = range && selected.has(key) ? range : { anchor: key, focus: key };
        if (committed !== range) lineSelection.onRangeChange(committed);
        lineSelection.onCommit(committed);
        return;
      }
      if (event.key === "Escape" && range) {
        event.preventDefault();
        event.stopPropagation();
        lineSelection.onRangeChange(null);
        lineSelection.onCancel?.();
      }
    },
  };
}

function itemKey(item: DiffViewItem, index: number): string {
  if (item.type === "collapse" || item.type === "hunk") return item.id;
  return `row-${index}-${item.row.leftLine ?? "x"}-${item.row.rightLine ?? "x"}`;
}

export function DiffStat({ added, removed }: { added: number; removed: number }) {
  if (added === 0 && removed === 0) return null;
  return (
    <span className="ml-auto flex shrink-0 items-center gap-1.5 font-mono text-caption tabular-nums">
      {added > 0 ? (
        <span data-change-diff-stat="added" className="text-success">
          +{added}
        </span>
      ) : null}
      {removed > 0 ? (
        <span data-change-diff-stat="removed" className="text-destructive">
          -{removed}
        </span>
      ) : null}
    </span>
  );
}

export function GitHubSplitDiffHeader({
  label,
  added,
  removed,
  actions,
}: {
  label: ReactNode;
  actions?: ReactNode;
  added: number;
  removed: number;
}) {
  return (
    <div className="flex items-center gap-2 border-b bg-muted/30 px-3 py-2">
      <span className="min-w-0 truncate text-caption font-medium">{label}</span>
      <DiffStat added={added} removed={removed} />
      {actions}
    </div>
  );
}

export function useExpandedCollapseIds() {
  const [expanded, setExpanded] = useState<ReadonlySet<string>>(() => new Set());
  const expand = (id: string) => {
    setExpanded((current) => new Set([...current, id]));
  };
  return [expanded, expand] as const;
}

export function useRenderedDiffItems(collapsed: DiffViewItem[], expanded: ReadonlySet<string>): DiffViewItem[] {
  return useMemo(() => {
    const rendered: DiffViewItem[] = [];
    for (const item of collapsed) {
      if (item.type === "row" || item.type === "hunk") {
        rendered.push(item);
        continue;
      }
      if (expanded.has(item.id)) {
        for (const row of item.hidden) rendered.push({ type: "row", row });
        continue;
      }
      rendered.push(item);
    }
    return rendered;
  }, [collapsed, expanded]);
}
