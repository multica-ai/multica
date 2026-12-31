"use client";

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
  type RefObject,
} from "react";
import { useReducedMotion } from "@multica/core/appearance";
import { usePanelRef, type Layout, type PanelSize } from "react-resizable-panels";
import {
  isEditableShortcutTarget,
  isPortalLayerShortcutTarget,
  isShortcutSafeInEditable,
  shortcutMatchesEvent,
  useShortcut,
} from "@multica/core/shortcuts";
import { isImeComposing } from "@multica/core/utils";
import { cn } from "@multica/ui/lib/utils";

export const rightSidebarPanelMotionProps = {
  "data-right-sidebar-panel": "true",
  // The group clips at the right edge. Let the closing scroller slide over
  // the newly available space even though its panel already occupies zero.
  style: { position: "relative", overflow: "visible" },
} as const;

export function getAnimatedRightSidebarInitialOpen(
  defaultOpen: boolean,
  defaultLayout: Layout | undefined,
  panelId = "sidebar",
) {
  const restoredSize = defaultLayout?.[panelId];
  return typeof restoredSize === "number" ? restoredSize > 0 : defaultOpen;
}

export function useAnimatedRightSidebarState(initialOpen: boolean) {
  const panelRef = usePanelRef();
  const contentRef = useRef<HTMLDivElement>(null);
  // Changing defaultSize re-registers the panel and drops its expand-to size.
  const [defaultOpen] = useState(initialOpen);
  const [open, setOpen] = useState(initialOpen);

  const toggle = useCallback(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const nextOpen = panel.isCollapsed();
    const content = contentRef.current;
    if (content && !nextOpen) {
      // Freeze only the outgoing surface. The next open (and every drag)
      // follows the live panel width. No frame-by-frame measurement.
      content.style.setProperty("--exit-width", `${content.offsetWidth}px`);
    }
    if (nextOpen) panel.expand();
    else panel.collapse();
    setOpen(nextOpen);
  }, [panelRef]);

  const handleResize = useCallback((size: PanelSize) => {
    setOpen(size.asPercentage > 0 || size.inPixels > 0);
  }, []);

  return { open, defaultOpen, panelRef, contentRef, toggle, handleResize };
}

/** Toggle the right sidebar only for the visible detail page that owns it. */
export function useRightSidebarShortcut(
  targetRef: RefObject<HTMLElement | null>,
  onToggle: () => void,
) {
  const shortcut = useShortcut("toggleRightSidebar");

  useEffect(() => {
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.repeat || isImeComposing(event)) return;
      if (!shortcutMatchesEvent(shortcut, event)) return;
      // Typing must never toggle the sidebar, nor may a field in a dialog
      // toggle the page behind it.
      if (
        isEditableShortcutTarget(event.target) &&
        (!isShortcutSafeInEditable(shortcut) || isPortalLayerShortcutTarget(event.target))
      ) return;

      const target = targetRef.current;
      if (!target || target.getClientRects().length === 0) return;

      event.preventDefault();
      onToggle();
    };

    document.addEventListener("keydown", handleKeyDown);
    return () => document.removeEventListener("keydown", handleKeyDown);
  }, [onToggle, shortcut, targetRef]);
}

export function AnimatedRightSidebar({
  open,
  contentRef,
  children,
  className,
  contentClassName = "p-4",
}: {
  open: boolean;
  contentRef: RefObject<HTMLDivElement | null>;
  children: ReactNode;
  className?: string;
  contentClassName?: string;
}) {
  const reduceMotion = useReducedMotion();
  return (
    <div
      ref={contentRef}
      data-sidebar-scroller=""
      inert={!open}
      // This scroller is also the containing block for absolute descendants
      // (including screen-reader labels in the execution log, MUL-8100).
      className={cn(
        "absolute inset-y-0 right-0 w-full overflow-x-hidden overflow-y-auto [scrollbar-gutter:stable] border-l",
        !reduceMotion && "transition-[translate] duration-(--duration-ui-standard) ease-ui-out motion-reduce:transition-none",
        !open && "pointer-events-none w-[var(--exit-width,0px)] translate-x-full bg-page-canvas",
        className,
      )}
    >
      <div className={contentClassName}>{children}</div>
    </div>
  );
}
