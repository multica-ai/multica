"use client";

import { useCallback, useEffect, useRef } from "react";
import {
  clampDocsTreeWidth,
  clampListColumnWidth,
  clampSidebarWidth,
  useSidebarResize,
} from "@multica/ui/components/ui/sidebar";
import { useT } from "../i18n";

const RESIZE_DRAG_THRESHOLD = 2;

/**
 * Which committed width a column is sized by. Each independent split surface
 * writes to its own CSS variable and storage key so resizing one column never
 * resizes a sibling column or another page's pane.
 */
export type PanelWidth = "nav" | "list" | "docs" | "chat";

const WIDTH_VARIABLE: Record<PanelWidth, string> = {
  nav: "--sidebar-width",
  list: "--list-column-width",
  docs: "--docs-tree-width",
  chat: "--chat-list-width",
};

/**
 * A column's trailing edge: drag to resize, click to collapse. Every column
 * sized by the same width variable shares the one committed width. The preview
 * writes the width straight onto the panel element and commits once on
 * release, so a drag re-renders nothing until the pointer comes up.
 */
export function PanelResizeHandle({
  panelRef,
  onToggle,
  width = "nav",
}: {
  panelRef: React.RefObject<HTMLElement | null>;
  onToggle?: () => void;
  width?: PanelWidth;
}) {
  const { t } = useT("ui");
  const {
    commitWidth,
    commitListWidth,
    commitDocsTreeWidth,
    commitChatListWidth,
  } = useSidebarResize();
  const cancelRef = useRef<(() => void) | null>(null);
  const draggedRef = useRef(false);

  useEffect(() => () => cancelRef.current?.(), []);

  const onPointerDown = useCallback(
    (e: React.PointerEvent<HTMLButtonElement>) => {
      const panel = panelRef.current;
      if (e.button !== 0 || e.isPrimary === false || !panel) return;
      e.preventDefault();
      cancelRef.current?.();
      draggedRef.current = false;
      const clamp =
        width === "docs"
          ? clampDocsTreeWidth
          : width === "list" || width === "chat"
            ? clampListColumnWidth
            : clampSidebarWidth;
      const commit =
        width === "docs"
          ? commitDocsTreeWidth
          : width === "chat"
            ? commitChatListWidth
            : width === "list"
              ? commitListWidth
              : commitWidth;
      const variable = WIDTH_VARIABLE[width];
      const handle = e.currentTarget;
      const pointerId = e.pointerId;
      const startX = e.clientX;
      const startWidth = clamp(panel.getBoundingClientRect().width);
      let latestWidth = startWidth;
      const wrapper =
        width === "nav"
          ? panel.closest<HTMLElement>('[data-slot="sidebar-wrapper"]')
          : null;
      const liveConsumers = wrapper
        ? Array.from(wrapper.querySelectorAll<HTMLElement>("[data-sidebar-resize-consumer]"))
        : [];
      handle.setAttribute("data-resizing", "true");
      document.documentElement.setAttribute("data-sidebar-resizing", "true");

      const finish = (mode: "commit" | "cancel") => {
        document.removeEventListener("pointermove", onMove);
        document.removeEventListener("pointerup", onUp);
        document.removeEventListener("pointercancel", onCancel);
        window.removeEventListener("blur", onBlur);
        handle.removeAttribute("data-resizing");
        document.documentElement.removeAttribute("data-sidebar-resizing");
        if (mode === "commit" && draggedRef.current) commit(latestWidth);
        panel.style.removeProperty(variable);
        for (const consumer of liveConsumers) {
          consumer.style.removeProperty("--sidebar-live-width");
        }
        cancelRef.current = null;
        if (handle.hasPointerCapture?.(pointerId)) handle.releasePointerCapture?.(pointerId);
      };
      const onMove = (event: PointerEvent) => {
        if (event.pointerId !== pointerId) return;
        const delta = event.clientX - startX;
        if (!draggedRef.current && Math.abs(delta) < RESIZE_DRAG_THRESHOLD) return;
        draggedRef.current = true;
        const next = clamp(startWidth + delta);
        if (next === latestWidth) return;
        latestWidth = next;
        panel.style.setProperty(variable, `${next}px`);
        for (const consumer of liveConsumers) {
          consumer.style.setProperty("--sidebar-live-width", `${next}px`);
        }
      };
      const onUp = (event: PointerEvent) => {
        if (event.pointerId === pointerId) finish("commit");
      };
      const onCancel = (event: PointerEvent) => {
        if (event.pointerId === pointerId) finish("cancel");
      };
      const onBlur = () => finish("cancel");

      document.addEventListener("pointermove", onMove);
      document.addEventListener("pointerup", onUp);
      document.addEventListener("pointercancel", onCancel);
      window.addEventListener("blur", onBlur);
      cancelRef.current = () => finish("cancel");
      handle.setPointerCapture?.(pointerId);
    },
    [commitChatListWidth, commitDocsTreeWidth, commitListWidth, commitWidth, panelRef, width],
  );

  return (
    <button
      type="button"
      data-slot="space-panel-resize"
      aria-label={t(($) => $.toggle_sidebar)}
      title={t(($) => $.toggle_sidebar)}
      tabIndex={-1}
      onPointerDown={onPointerDown}
      onClick={() => {
        if (!draggedRef.current) onToggle?.();
      }}
      className="absolute inset-y-0 left-0 z-20 w-2 cursor-ew-resize touch-none after:absolute after:inset-y-0 after:left-0 after:w-px after:-translate-x-px after:transition-colors hover:after:bg-ring/60"
    />
  );
}
