"use client";

import { useCallback, useLayoutEffect, useRef, useState } from "react";
import { useSortable } from "@dnd-kit/sortable";
import { prefersReducedMotion } from "@multica/core/appearance";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";

/**
 * `ids` in the order the user just dropped them, until the saved order moves.
 *
 * dnd-kit clears its transforms in the commit that handles the drop, while an
 * optimistic Query write reaches its observers a task later. Rendering the
 * saved order in between puts every row back in its old place for a few
 * frames. Call `hold` in `onDragEnd` with the write, so both land together.
 *
 * Any change to `ids` drops the held order, so a change from another device
 * wins. So does the write settling: a write that is ignored, or that fails
 * before its optimistic order renders, never changes `ids`. A write only
 * releases its own order, not that of a later drop.
 */
export function useHeldOrder<Id extends string>(ids: Id[]) {
  const [held, setHeld] = useState<{ over: string; ids: Id[] } | null>(null);
  const saved = ids.join("\n");
  const current = held?.over === saved ? held : null;
  if (held && !current) setHeld(null);
  return {
    ids: current?.ids ?? ids,
    hold: useCallback(
      (next: Id[], write: Promise<void>) => {
        const order = { over: saved, ids: next };
        setHeld(order);
        void write.then(() => setHeld((latest) => (latest === order ? null : latest)));
      },
      [saved],
    ),
  };
}

/**
 * `useSortable` for a row dragged in place, without a `DragOverlay`. dnd-kit
 * gives such a row no drop animation, so it would jump from the pointer to its
 * slot; this glides it there.
 */
export function useSortableRow(id: string) {
  const sortable = useSortable({ id });
  const { node, isDragging, transform } = sortable;
  // Where the drag last drew the row. `offsetTop` ignores transforms, so it is
  // read once per drag, not on every move.
  const drag = useRef<{ top: number; x: number; y: number } | null>(null);

  useLayoutEffect(() => {
    const row = node.current;
    if (!row) return;
    if (isDragging) {
      const top = drag.current?.top ?? row.offsetTop;
      drag.current = { top, x: transform?.x ?? 0, y: transform?.y ?? 0 };
      return;
    }
    const from = drag.current;
    if (!from) return;
    drag.current = null;
    const y = from.top + from.y - row.offsetTop;
    if ((!from.x && !y) || prefersReducedMotion() || typeof row.animate !== "function") return;
    row.animate(
      [
        // Above the rows it crosses, as it was during the drag.
        { transform: `translate3d(${from.x}px, ${y}px, 0)`, zIndex: 10 },
        { transform: "none", zIndex: 10 },
      ],
      { duration: UI_MOTION_DURATION.fast * 1000, easing: UI_EASE_OUT_CSS },
    );
  }, [isDragging, node, transform?.x, transform?.y]);

  return sortable;
}
