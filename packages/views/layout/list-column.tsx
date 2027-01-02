"use client";

import { useRef, useState } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { useSidebarSafe } from "@multica/ui/components/ui/sidebar";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useAppShell } from "./app-shell-context";
import { PanelResizeHandle, type PanelWidth } from "./panel-resize-handle";
import {
  CHAT_LIST_WIDTH_CLASS,
  DOCS_TREE_WIDTH_CLASS,
  FUSED_COLUMN_CLASS,
  LIST_COLUMN_WIDTH_CLASS,
  NAV_PEEK_CLASS,
  PANEL_SURFACE_CLASS,
} from "./rail-styles";

const PEEK_EXIT_DURATION = 0.11;

const WIDTH_CLASS: Record<PanelWidth, string> = {
  nav: "w-(--sidebar-width)",
  list: LIST_COLUMN_WIDTH_CLASS,
  docs: DOCS_TREE_WIDTH_CLASS,
  chat: CHAT_LIST_WIDTH_CLASS,
};

/**
 * The list column of a list-and-detail page (Chat, Settings). It takes
 * the space panel's resize edge and collapse motion. A `nav` column (Settings)
 * also takes the panel's width, so its divider stays put when switching
 * spaces; a `list` column (Chat) shares the wider list width instead,
 * because its rows carry far more than the nav's labels. It stays mounted
 * while collapsed, keeping the list's scroll position.
 */
export function ListColumn({
  collapsed = false,
  width = "nav",
  onToggle: onToggleProp,
  className,
  innerClassName,
  children,
}: {
  collapsed?: boolean;
  width?: PanelWidth;
  /**
   * Click action on the resize divider. Omit for the shell's default
   * `toggleNav`; pass `null` to keep drag-resizing without collapsing a
   * parent sidebar on click.
   */
  onToggle?: (() => void) | null;
  className?: string;
  innerClassName?: string;
  children: React.ReactNode;
}) {
  const ref = useRef<HTMLElement>(null);
  const sidebar = useSidebarSafe();
  const shell = useAppShell();
  const reduceMotion = useReducedMotion();
  const onToggle =
    onToggleProp === undefined
      ? (shell?.toggleNav ?? sidebar?.toggleSidebar)
      : (onToggleProp ?? undefined);
  // Hovering this space's rail item while collapsed floats the column itself
  // over the page. Only the inner box moves, so the column keeps its width
  // (no collapse motion) and the list keeps its state.
  const peeking = collapsed && !!shell?.peekSpace && shell.peekSpace === shell.space;
  // Derived during render so the column keeps floating on the very frame the
  // peek ends; a post-commit effect would drop it for one frame and skip the
  // exit animation.
  const [prevPeeking, setPrevPeeking] = useState(peeking);
  const [peekExiting, setPeekExiting] = useState(false);
  if (peeking !== prevPeeking) {
    setPrevPeeking(peeking);
    setPeekExiting(!peeking && collapsed && !reduceMotion);
  } else if (peekExiting && (!collapsed || reduceMotion)) {
    setPeekExiting(false);
  }

  const floating = peeking || peekExiting;
  // The fixed-width list slides inside the card. A hover preview uses the
  // same surface and must stay hidden when its exit hands back to the list.
  const animateStyle =
    peeking && !reduceMotion
      ? { opacity: [0, 1], x: [-8, 0] }
      : peekExiting
        ? { opacity: 0, x: -8 }
        : collapsed && !peeking
          ? { opacity: 0, x: "-100%" }
          : { opacity: 1, x: "0%" };
  const transition = peeking && !reduceMotion
    ? { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }
    : peekExiting
      ? { duration: PEEK_EXIT_DURATION, ease: UI_EASE_IN }
      : reduceMotion
        ? { duration: 0 }
        : { duration: UI_MOTION_DURATION.standard, ease: UI_EASE_OUT };

  return (
    <>
      <aside
        ref={ref}
        data-slot="list-column"
        data-mc="sidebar"
        data-state={collapsed ? "collapsed" : "expanded"}
        inert={collapsed && !peeking}
        className={cn(
          "relative flex h-full shrink-0",
          !floating && PANEL_SURFACE_CLASS,
          !floating && shell?.fusedCard && FUSED_COLUMN_CLASS,
          collapsed ? "w-0" : cn(WIDTH_CLASS[width], "overflow-hidden"),
          collapsed && !floating && "z-10",
          className,
        )}
      >
        <motion.div
          data-slot={peeking ? "list-column-peek" : undefined}
          onPointerEnter={peeking ? shell.holdPeek : undefined}
          onPointerLeave={peeking ? shell.releasePeek : undefined}
          initial={false}
          animate={animateStyle}
          transition={transition}
          onAnimationComplete={() => {
            if (peekExiting) setPeekExiting(false);
          }}
          className={cn(
            "flex h-full shrink-0 flex-col overflow-hidden",
            floating ? NAV_PEEK_CLASS : cn("border-r bg-inherit", innerClassName, shell?.fusedCard && "md:border-transparent"),
            peekExiting && "pointer-events-none",
            WIDTH_CLASS[width],
          )}
        >
          {children}
        </motion.div>
      </aside>
      {!collapsed && sidebar && !sidebar.isCompact && (onToggle || onToggleProp === null) && (
        <div className="relative w-0 shrink-0">
          <PanelResizeHandle panelRef={ref} onToggle={onToggle} width={width} />
        </div>
      )}
    </>
  );
}
