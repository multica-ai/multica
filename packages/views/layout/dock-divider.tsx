"use client";

import type { RefObject } from "react";
import { DOCKED_PEEK_WIDTH, clampDockedPeekWidth } from "@multica/core/issues/stores/issue-opening-store";

export const MIN_CONTENT_WIDTH = 360;
export const MIN_DOCK_WIDTH = DOCKED_PEEK_WIDTH.min + MIN_CONTENT_WIDTH;

const DOCK_DIVIDER_STEP = 16;

/**
 * The docked panel's left edge, dragged (or moved with the arrow keys) to set
 * its width. The width follows the pointer without easing and is saved on
 * release; the content always keeps `MIN_CONTENT_WIDTH`.
 */
export function DockDivider({
  panelRef,
  label,
  width,
  onDrag,
  onCommit,
}: {
  label: string;
  width: number;
  onCommit: (width: number) => void;
  panelRef: RefObject<HTMLElement | null>;
  onDrag: (width: number | null) => void;
}) {
  const fit = (next: number) => {
    const host = panelRef.current?.parentElement?.getBoundingClientRect().width ?? 0;
    return clampDockedPeekWidth(host > 0 ? Math.min(next, host - MIN_CONTENT_WIDTH) : next);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuemin={DOCKED_PEEK_WIDTH.min}
      aria-valuemax={DOCKED_PEEK_WIDTH.max}
      aria-valuenow={width}
      tabIndex={0}
      className="group/divider pointer-events-auto absolute inset-y-0 -left-1.5 z-10 w-3 cursor-col-resize touch-none outline-none"
      onPointerDown={(event) => {
        if (event.button !== 0) return;
        event.preventDefault();
        const handle = event.currentTarget;
        handle.setPointerCapture(event.pointerId);
        const startX = event.clientX;
        const startWidth = fit(width);
        let latest = startWidth;
        const onMove = (move: PointerEvent) => {
          latest = fit(startWidth + startX - move.clientX);
          onDrag(latest);
        };
        const onUp = () => {
          handle.removeEventListener("pointermove", onMove);
          handle.removeEventListener("pointerup", onUp);
          handle.removeEventListener("pointercancel", onUp);
          onCommit(latest);
          onDrag(null);
        };
        handle.addEventListener("pointermove", onMove);
        handle.addEventListener("pointerup", onUp);
        handle.addEventListener("pointercancel", onUp);
      }}
      onKeyDown={(event) => {
        const step = event.key === "ArrowLeft" ? DOCK_DIVIDER_STEP : event.key === "ArrowRight" ? -DOCK_DIVIDER_STEP : 0;
        if (!step) return;
        event.preventDefault();
        const current = panelRef.current?.offsetWidth || width;
        onCommit(fit(current + step));
      }}
    >
      <span className="absolute inset-y-0 left-1/2 w-px -translate-x-1/2 bg-transparent transition-colors group-hover/divider:bg-brand/50 group-focus-visible/divider:bg-brand group-active/divider:bg-brand" />
    </div>
  );
}
