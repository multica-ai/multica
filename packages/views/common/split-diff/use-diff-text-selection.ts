"use client";

import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { defaultRangeExtractor, type Range as VirtualRange } from "@tanstack/react-virtual";
import { MAX_ANNOTATION_QUOTE_LENGTH } from "@multica/core/drafts/reply-annotation";
import { isImeComposing } from "@multica/core/utils";
import { diffLineSlots, type DiffLayout, type DiffLineRange } from "./diff-line-selection";
import type { DiffViewItem } from "./split-diff-model";
import type { DiffLineSelection } from "./github-split-diff";
import { readDiffTextSelection } from "./diff-text-selection";

export interface DiffTextEntry {
  portal: HTMLElement;
  range: DiffLineRange;
  start: number;
  end: number;
  left: number;
  top: number;
  aboveTop: number;
  maxWidth: number;
  minLeft: number;
  minTop: number;
  maxBottom: number;
}

export function useDiffTextSelection(
  containerRef: RefObject<HTMLDivElement | null>,
  items: DiffViewItem[],
  mode: DiffLayout,
  selection: DiffLineSelection | undefined,
) {
  const slots = useMemo(() => diffLineSlots(items, mode), [items, mode]);
  const [entry, setEntry] = useState<DiffTextEntry | null>(null);
  const [pinned, setPinned] = useState<number[]>([]);
  const latest = useRef(selection);
  latest.current = selection;
  const refresh = useRef<() => void>(() => {});

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const doc = container.ownerDocument;
    let frame = 0;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let pressed = false;
    const read = () => {
      const picked = readDiffTextSelection(container, slots, mode);
      const indices = picked ? Array.from(
        { length: picked.itemRange[1] - picked.itemRange[0] + 1 },
        (_, i) => picked.itemRange[0] + i,
      ) : [];
      // Keep native selection nodes mounted even when the affordance is unavailable.
      setPinned((old) => old.length === indices.length && old.every((v, i) => v === indices[i]) ? old : indices);
      const current = latest.current;
      if (!picked || !current?.textSelection || current.disabledReason ||
        picked.lines.map((line) => line.text).join("\n").length > MAX_ANNOTATION_QUOTE_LENGTH) {
        setEntry(null);
        return;
      }
      if (pressed) return;
      const bounds = container.getBoundingClientRect();
      const clip = { top: Math.max(0, bounds.top), bottom: Math.min(innerHeight, bounds.bottom),
        left: Math.max(0, bounds.left), right: Math.min(innerWidth, bounds.right) };
      for (let el = container.parentElement; el; el = el.parentElement) {
        const style = getComputedStyle(el);
        const rect = el.getBoundingClientRect();
        if (/(auto|scroll|hidden|clip)/.test(style.overflowY)) {
          clip.top = Math.max(clip.top, rect.top);
          clip.bottom = Math.min(clip.bottom, rect.bottom);
        }
        if (/(auto|scroll|hidden|clip)/.test(style.overflowX)) {
          clip.left = Math.max(clip.left, rect.left);
          clip.right = Math.min(clip.right, rect.right);
        }
      }
      const rects = [...picked.nativeRange.getClientRects()].filter((r) => r.width && r.height);
      const isVisible = (r: DOMRect | undefined) => r && r.bottom > clip.top && r.top < clip.bottom && r.right > clip.left && r.left < clip.right;
      const visible = rects.filter(isVisible);
      if ((!isVisible(rects[0]) && !isVisible(rects.at(-1))) || !visible.length) {
        setEntry(null);
        return;
      }
      const last = visible[visible.length - 1]!;
      const selectionTop = Math.min(...visible.map((rect) => rect.top));
      const selectionBottom = Math.max(...visible.map((rect) => rect.bottom));
      // Short diffs can be shorter than the selection plus action. Keep visibility tied
      // to the code viewport, but let its overlay use the enclosing surface.
      // Portaling within the dialog also avoids the file's collapse clipping
      // without making the action an outside click on the dialog.
      const portal = container.closest<HTMLElement>('[data-slot="dialog-content"]') ?? doc.body;
      const surface = portal.getBoundingClientRect();
      const inBody = portal === doc.body;
      const origin = inBody ? { left: -scrollX, top: -scrollY } : {
        left: surface.left + portal.clientLeft - portal.scrollLeft,
        top: surface.top + portal.clientTop - portal.scrollTop,
      };
      const top = Math.max(0, inBody ? 0 : surface.top);
      const bottom = Math.min(innerHeight, inBody ? innerHeight : surface.bottom);
      const leftEdge = Math.max(clip.left, picked.code.getBoundingClientRect().left) + 8;
      const rightEdge = clip.right - 8;
      setEntry({
        portal,
        range: picked.range,
        start: picked.lines[0]!.line,
        end: picked.lines[picked.lines.length - 1]!.line,
        left: Math.min(rightEdge, Math.max(leftEdge, last.right)) - origin.left,
        top: selectionBottom + 6 - origin.top,
        aboveTop: selectionTop - 6 - origin.top,
        maxWidth: Math.max(0, rightEdge - leftEdge),
        minLeft: leftEdge - origin.left,
        minTop: top + 8 - origin.top,
        maxBottom: bottom - 8 - origin.top,
      });
    };
    const schedule = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(read);
    };
    refresh.current = schedule;
    const change = () => {
      // Pin immediately, before a virtual scroll can discard the endpoints.
      read();
      clearTimeout(timer);
      timer = setTimeout(schedule, 250);
    };
    const down = (event: PointerEvent) => {
      if (event.target instanceof Element && event.target.closest("[data-diff-selection-entry]")) return;
      pressed = true;
      if (!(event.target instanceof Node) || !container.contains(event.target)) {
        if (readDiffTextSelection(container, slots, mode)) doc.getSelection()?.removeAllRanges();
        setEntry(null);
      }
    };
    const up = () => { pressed = false; schedule(); };
    const key = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || isImeComposing(event) || !readDiffTextSelection(container, slots, mode)) return;
      event.preventDefault();
      event.stopPropagation();
      doc.getSelection()?.removeAllRanges();
      setEntry(null);
    };
    doc.addEventListener("selectionchange", change);
    doc.addEventListener("pointerdown", down, true);
    doc.addEventListener("pointerup", up);
    doc.addEventListener("pointercancel", up);
    window.addEventListener("keydown", key, true);
    doc.addEventListener("scroll", schedule, true);
    window.addEventListener("resize", schedule);
    const observer = new ResizeObserver(schedule);
    observer.observe(container);
    schedule();
    return () => {
      refresh.current = () => {};
      clearTimeout(timer);
      cancelAnimationFrame(frame);
      observer.disconnect();
      doc.removeEventListener("selectionchange", change);
      doc.removeEventListener("pointerdown", down, true);
      doc.removeEventListener("pointerup", up);
      doc.removeEventListener("pointercancel", up);
      window.removeEventListener("keydown", key, true);
      doc.removeEventListener("scroll", schedule, true);
      window.removeEventListener("resize", schedule);
    };
  }, [containerRef, slots, mode]);

  useEffect(() => { refresh.current(); }, [selection?.textSelection, selection?.disabledReason]);
  const rangeExtractor = useMemo(() => (range: VirtualRange) =>
    [...new Set([...defaultRangeExtractor(range), ...pinned.filter((i) => i < range.count)])].sort((a, b) => a - b), [pinned]);
  const commit = () => {
    if (!entry || !latest.current?.textSelection || latest.current.disabledReason) return;
    const next = entry.range;
    containerRef.current?.ownerDocument.getSelection()?.removeAllRanges();
    setEntry(null);
    latest.current.onRangeChange(next);
    latest.current.onCommit(next);
  };
  return { entry: selection?.textSelection && !selection.disabledReason ? entry : null, rangeExtractor, commit };
}
