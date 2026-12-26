import type { DiffViewItem, SplitDiffKind } from "./split-diff-model";

export type DiffLineSide = "before" | "after";

/** One selectable line as the renderer draws it, in display order. */
export interface DiffLineSlot {
  /** `${side}:${line}` — unique within one file's diff. */
  key: string;
  itemIndex: number;
  /** Index of the hunk the line belongs to; collapsed and hunk bars split hunks. */
  hunk: number;
  side: DiffLineSide;
  line: number;
  text: string;
  kind: SplitDiffKind;
}

export interface DiffLineRange {
  anchor: string;
  focus: string;
}

export type DiffLayout = "split" | "unified";

export function diffLineKey(side: DiffLineSide, line: number): string {
  return `${side}:${line}`;
}

/**
 * Every line a reader can pick, in the order it is drawn. Split view draws a
 * row's before cell then its after cell; unified draws an unchanged line once,
 * as its after line, and a changed row as its removed line then its added line.
 */
export function diffLineSlots(items: readonly DiffViewItem[], layout: DiffLayout): DiffLineSlot[] {
  const slots: DiffLineSlot[] = [];
  let hunk = 0;
  let inRows = false;
  items.forEach((item, itemIndex) => {
    if (item.type !== "row") {
      if (inRows) hunk += 1;
      inRows = false;
      return;
    }
    inRows = true;
    const { row } = item;
    const push = (side: DiffLineSide) => {
      const cell = side === "before" ? row.left : row.right;
      const line = side === "before" ? row.leftLine : row.rightLine;
      if (line === null || cell.kind === "empty") return;
      slots.push({ key: diffLineKey(side, line), itemIndex, hunk, side, line, text: cell.text, kind: cell.kind });
    };
    const unchanged = row.left.kind === "equal" && row.right.kind === "equal";
    if (layout === "unified" && unchanged) {
      push("after");
      return;
    }
    push("before");
    if (layout === "split" || row.right.kind !== "equal") push("after");
  });
  return slots;
}

/** The lines keyboard focus steps through from `from`: one side in split view. */
export function navigableSlots(slots: readonly DiffLineSlot[], layout: DiffLayout, from: DiffLineSlot): DiffLineSlot[] {
  return layout === "split" ? slots.filter((slot) => slot.side === from.side) : [...slots];
}

/**
 * The lines a range covers. A range stays in its anchor's hunk, and in split
 * view on its anchor's side: a focus outside either is pulled back to the
 * nearest line that is inside.
 */
export function resolveDiffRange(
  slots: readonly DiffLineSlot[],
  layout: DiffLayout,
  range: DiffLineRange | null,
): DiffLineSlot[] {
  if (!range) return [];
  const anchor = slots.find((slot) => slot.key === range.anchor);
  if (!anchor) return [];
  const pool = navigableSlots(slots, layout, anchor).filter((slot) => slot.hunk === anchor.hunk);
  const anchorAt = pool.indexOf(anchor);
  const focus = slots.find((slot) => slot.key === range.focus);
  let focusAt = focus ? pool.indexOf(focus) : -1;
  if (focusAt < 0) {
    if (!focus) focusAt = anchorAt;
    else {
      // Outside the hunk or on the other side: clamp toward where it points.
      const order = slots.indexOf(focus) - slots.indexOf(anchor);
      focusAt = order < 0 ? 0 : pool.length - 1;
      if (layout === "split" && focus.side !== anchor.side && focus.hunk === anchor.hunk) {
        // Same row on the other side: the nearest same-side line by position.
        const nearest = pool.reduce((best, slot, index) =>
          Math.abs(slot.itemIndex - focus.itemIndex) < Math.abs(pool[best]!.itemIndex - focus.itemIndex) ? index : best, anchorAt);
        focusAt = nearest;
      }
    }
  }
  const [from, to] = anchorAt <= focusAt ? [anchorAt, focusAt] : [focusAt, anchorAt];
  return pool.slice(from, to + 1);
}

/** A resolved range as stored on an annotation. */
export function diffRangeAnchor(lines: readonly DiffLineSlot[]) {
  const first = lines[0];
  const last = lines[lines.length - 1];
  if (!first || !last) return null;
  const span = (side: DiffLineSide): [number, number] | undefined => {
    const numbers = lines.filter((slot) => slot.side === side).map((slot) => slot.line);
    return numbers.length ? [Math.min(...numbers), Math.max(...numbers)] : undefined;
  };
  return {
    start: { side: first.side, line: first.line },
    end: { side: last.side, line: last.line },
    before: span("before"),
    after: span("after"),
    quote: lines.map((slot) => slot.text).join("\n"),
  };
}

/**
 * Find a stored range again in the current drawing, in either layout, by the
 * lines it covers on each side. Null when any of those lines is no longer drawn.
 */
export function findDiffRange(
  slots: readonly DiffLineSlot[],
  spans: { before?: [number, number]; after?: [number, number] },
): DiffLineSlot[] | null {
  const within = (slot: DiffLineSlot) => {
    const span = spans[slot.side];
    return !!span && slot.line >= span[0] && slot.line <= span[1];
  };
  const lines = slots.filter(within);
  const unique = new Set(lines.map((slot) => slot.key)).size;
  const expected = (["before", "after"] as const).reduce((sum, side) => {
    const span = spans[side];
    return sum + (span ? span[1] - span[0] + 1 : 0);
  }, 0);
  return expected > 0 && unique === expected ? lines : null;
}
