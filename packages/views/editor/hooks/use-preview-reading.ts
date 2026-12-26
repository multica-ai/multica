import { useLayoutEffect, useRef } from "react";
import { useIsPresent } from "motion/react";
import {
  clampZoom,
  MAX_TABLES,
  readPosition,
  savePosition,
  type ReadingPosition,
} from "../utils/preview-reading";
import { wheelZoomFactor } from "../utils/zoom-transform";

export function usePreviewReading(sessionKey?: string) {
  const viewportRef = useRef<HTMLDivElement>(null);
  const sheetRef = useRef<HTMLDivElement>(null);
  const present = useIsPresent();

  useLayoutEffect(() => {
    const viewport = viewportRef.current;
    const sheet = sheetRef.current;
    if (!present || !viewport || !sheet || !sessionKey) return;
    // Presence changes before unmount. Flush at that boundary, leaving the
    // outgoing sheet exactly as it was for the duration of the fade.
    return trackReading(sessionKey, viewport, sheet);
  }, [present, sessionKey]);

  return { viewportRef, sheetRef };
}

function trackReading(key: string, viewport: HTMLElement, sheet: HTMLElement) {
  const target = readPosition(key) ?? { x: 0, y: 0, z: 1, tw: [] };
  const wrappers = sheet.getElementsByClassName("tableWrapper");
  const tables = () => Array.from({ length: Math.min(wrappers.length, MAX_TABLES) }, (_, i) => wrappers[i]!);
  let zoom = target.z;

  // A percentage width would shrink as zoom grows, reflowing the text
  // instead of magnifying it. Keep the original max-width and auto margins.
  const sizeSheet = () => {
    sheet.style.width = zoom === 1 ? "" : viewport.clientWidth + "px";
  };
  const applyZoom = () => {
    sizeSheet();
    sheet.style.zoom = String(zoom);
    sheet.style.setProperty("--preview-doc-zoom", String(zoom));
  };
  applyZoom();
  const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(sizeSheet);
  observer?.observe(viewport);

  function snapshot(): ReadingPosition {
    return {
      x: Math.max(0, viewport.scrollLeft),
      y: Math.max(0, viewport.scrollTop),
      z: zoom,
      tw: tables().map((table) => Math.max(0, table.scrollLeft)),
    };
  }

  // Never use a clamped intermediate offset as the next restore target.
  // The table layout and images can settle after the text has mounted.
  function restore() {
    if (viewport.scrollLeft !== target.x) viewport.scrollLeft = target.x;
    if (viewport.scrollTop !== target.y) viewport.scrollTop = target.y;
    tables().forEach((table, i) => {
      const left = target.tw[i] ?? 0;
      if (table.scrollLeft === left) return;
      table.scrollLeft = left;
      // WebKit truncates both the zoomed scroll coordinate and its
      // readback. Replaying that integer can lose a pixel on each open.
      const applied = table.scrollLeft;
      if (
        Number.isInteger(left) &&
        Number.isInteger(applied) &&
        applied < left &&
        applied < table.scrollWidth - table.clientWidth &&
        !Number.isInteger(zoom)
      ) {
        table.scrollLeft = left + 1;
      }
    });
  }
  restore();
  let latest = snapshot();
  let frame = 0;
  const deadline = performance.now() + 1500;
  function finishRestore() {
    if (!frame) return;
    cancelAnimationFrame(frame);
    frame = 0;
    latest = snapshot();
  }
  if (target.x || target.y || target.tw.some(Boolean)) {
    const dimensions = () =>
      [
        viewport.scrollWidth,
        viewport.scrollHeight,
        viewport.clientWidth,
        viewport.clientHeight,
        ...tables().map((t) => t.scrollWidth - t.clientWidth),
      ].join(",");
    let previous = dimensions();
    const follow = () => {
      if (performance.now() >= deadline) return finishRestore();
      const current = dimensions();
      if (current !== previous) {
        previous = current;
        restore();
      }
      frame = requestAnimationFrame(follow);
    };
    frame = requestAnimationFrame(follow);
  }

  // Each effect owns its timer and last snapshot. Cleanup can run after
  // React has already replaced the DOM with a different attachment.
  let pending: number | undefined;
  function flush() {
    if (pending === undefined) return;
    window.clearTimeout(pending);
    pending = undefined;
    savePosition(key, latest);
  }
  function changed() {
    if (frame) return;
    const next = snapshot();
    if (
      next.x === latest.x &&
      next.y === latest.y &&
      next.z === latest.z &&
      next.tw.every((x, i) => x === (latest.tw[i] ?? 0))
    )
      return;
    latest = next;
    window.clearTimeout(pending);
    pending = window.setTimeout(flush, 250);
  }
  function onWheel(event: WheelEvent) {
    if (event.defaultPrevented || !event.ctrlKey || event.metaKey || event.altKey) return;
    if (
      event.target instanceof Element &&
      sheet.contains(event.target.closest('[role="dialog"], [role="menu"], [popover]'))
    )
      return;
    event.preventDefault();
    const next = clampZoom(zoom * wheelZoomFactor(event.deltaY, event.deltaMode));
    if (!Number.isFinite(next) || next === zoom) return;
    const before = sheet.getBoundingClientRect();
    zoom = next;
    applyZoom();
    const after = sheet.getBoundingClientRect();
    if (before.width && before.height) {
      viewport.scrollLeft +=
        after.left + ((event.clientX - before.left) * after.width) / before.width - event.clientX;
      viewport.scrollTop +=
        after.top + ((event.clientY - before.top) * after.height) / before.height - event.clientY;
    }
    changed();
  }

  const listeners = new AbortController();
  const { signal } = listeners;
  for (const type of ["wheel", "touchstart", "pointerdown"]) {
    viewport.addEventListener(type, finishRestore, { capture: true, passive: true, signal });
  }
  document.addEventListener("keydown", finishRestore, { capture: true, signal });
  viewport.addEventListener("wheel", onWheel, { passive: false, signal });
  viewport.addEventListener("scroll", changed, { capture: true, signal });
  return () => {
    listeners.abort();
    observer?.disconnect();
    if (frame) cancelAnimationFrame(frame);
    flush();
  };
}
