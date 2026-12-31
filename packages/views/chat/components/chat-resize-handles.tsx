"use client";

import React from "react";
import { cn } from "@multica/ui/lib/utils";
import type { DragDir } from "./use-chat-resize";

interface ChatResizeHandlesProps {
  onDragStart: (e: React.PointerEvent, dir: DragDir) => void;
  /** Enable right-edge and top-right handles when the window is inset from the container's right margin. */
  allowRightResize?: boolean;
}

export function ChatResizeHandles({
  onDragStart,
  allowRightResize = false,
}: ChatResizeHandlesProps) {
  return (
    <>
      {/* Left edge — expands width when dragged left */}
      <div
        aria-hidden
        data-resize-handle="left"
        onPointerDown={(e) => onDragStart(e, "left")}
        className="absolute left-0 top-4 bottom-0 w-1 z-10 cursor-col-resize"
      />
      {/* Top edge — expands height when dragged up */}
      <div
        aria-hidden
        data-resize-handle="top"
        onPointerDown={(e) => onDragStart(e, "top")}
        className={cn(
          "absolute top-0 left-4 h-1 z-10 cursor-row-resize",
          allowRightResize ? "right-4" : "right-0",
        )}
      />
      {/* Top-left corner — expands both width and height */}
      <div
        aria-hidden
        data-resize-handle="corner"
        onPointerDown={(e) => onDragStart(e, "corner")}
        className="absolute top-0 left-0 size-4 z-20 cursor-nw-resize"
      />
      {allowRightResize && (
        <>
          {/* Right edge — expands width when dragged right */}
          <div
            aria-hidden
            data-resize-handle="right"
            onPointerDown={(e) => onDragStart(e, "right")}
            className="absolute right-0 top-4 bottom-0 w-1 z-10 cursor-col-resize"
          />
          {/* Top-right corner — expands both width and height */}
          <div
            aria-hidden
            data-resize-handle="top-right"
            onPointerDown={(e) => onDragStart(e, "top-right")}
            className="absolute top-0 right-0 size-4 z-20 cursor-ne-resize"
          />
        </>
      )}
    </>
  );
}
