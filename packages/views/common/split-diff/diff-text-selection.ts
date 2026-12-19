import { diffLineKey, resolveDiffRange, type DiffLayout, type DiffLineSlot } from "./diff-line-selection";

/** Read only code endpoints; gutters, forms and another file cannot start a range. */
export function readDiffTextSelection(container: HTMLElement, slots: readonly DiffLineSlot[], mode: DiffLayout) {
  const selection = container.ownerDocument.getSelection();
  if (!selection || selection.isCollapsed || !selection.rangeCount) return null;
  const endpoint = (node: Node | null) => {
    const element = node instanceof Element ? node : node?.parentElement;
    const row = element?.closest<HTMLElement>("[data-change-diff-side]");
    const code = element?.closest("pre") ?? (row?.dataset.changeDiffKind === "empty" ? row.querySelector("pre") : null);
    if (!row || !code || !container.contains(row)) return null;
    const side = row.dataset.changeDiffSide;
    const line = Number(row.querySelector("[data-change-diff-line]")?.getAttribute("data-change-diff-line"));
    if (side !== "before" && side !== "after") return null;
    const itemIndex = Number(row.closest<HTMLElement>("[data-diff-item-index]")?.dataset.diffItemIndex);
    if (!line) {
      const pool = slots.filter((slot) => slot.side === side);
      if (!Number.isFinite(itemIndex) || !pool.length) return null;
      const nearest = pool.reduce((best, slot) => Math.abs(slot.itemIndex - itemIndex) < Math.abs(best.itemIndex - itemIndex) ? slot : best);
      return { key: nearest.key, code, itemIndex, projected: true };
    }
    return { key: diffLineKey(side, line), code, itemIndex, projected: false };
  };
  const anchor = endpoint(selection.anchorNode);
  const focus = endpoint(selection.focusNode);
  if (!anchor || !focus) return null;
  const anchorSlot = slots.find((slot) => slot.key === anchor.key);
  const focusSlot = slots.find((slot) => slot.key === focus.key);
  if (!anchorSlot || !focusSlot) return null;
  const lines = resolveDiffRange(slots, mode, { anchor: anchor.key, focus: focus.key });
  if (!lines.length) return null;
  const nativeRange = selection.getRangeAt(0);
  // A boundary at the very start of the next line does not select that line.
  const covered = lines.filter((line) => {
    if (line.key !== anchor.key && line.key !== focus.key) return true;
    const endpoint = line.key === anchor.key ? anchor : focus;
    if (endpoint.projected) return true;
    const code = endpoint.code;
    const prefix = container.ownerDocument.createRange();
    prefix.selectNodeContents(code);
    if (code.contains(nativeRange.endContainer)) {
      prefix.setEnd(nativeRange.endContainer, nativeRange.endOffset);
      if (!prefix.toString().length) return false;
    }
    return true;
  });
  if (!covered.length) return null;
  const first = covered[0]!;
  const last = covered[covered.length - 1]!;
  const backwards = lines[0]?.key !== anchor.key;
  const anchorIndex = Number.isFinite(anchor.itemIndex) ? anchor.itemIndex : anchorSlot.itemIndex;
  const focusIndex = Number.isFinite(focus.itemIndex) ? focus.itemIndex : focusSlot.itemIndex;
  return {
    range: { anchor: backwards ? last.key : first.key, focus: backwards ? first.key : last.key },
    lines: covered,
    nativeRange,
    code: anchor.code,
    itemRange: [
      Math.min(anchorIndex, focusIndex),
      Math.max(anchorIndex, focusIndex),
    ] as const,
  };
}
