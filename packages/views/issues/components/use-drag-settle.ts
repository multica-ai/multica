import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type Dispatch,
  type SetStateAction,
} from "react";

/**
 * Content equality for the column map (`columnId -> ordered issue ids`). Two
 * maps are equal when they have the same column keys and each column's id list
 * matches element-for-element. Used to skip no-op `setColumns` writes.
 */
function columnsEqual(
  a: Record<string, string[]>,
  b: Record<string, string[]>,
): boolean {
  if (a === b) return true;
  const aKeys = Object.keys(a);
  const bKeys = Object.keys(b);
  if (aKeys.length !== bKeys.length) return false;
  for (const key of aKeys) {
    const av = a[key];
    const bv = b[key];
    if (av === bv) continue;
    if (!av || !bv || av.length !== bv.length) return false;
    for (let i = 0; i < av.length; i++) {
      if (av[i] !== bv[i]) return false;
    }
  }
  return true;
}

/**
 * Shared drag/settle state machine for the issue boards (board-view, list-view).
 *
 * All drag surfaces follow the same contract:
 *
 *   - Between drags, callers read `derivedColumns` synchronously on the same
 *     render — no 1-frame `useEffect` mirror lag and no transient empty flash
 *     when a collapsed status group or hidden column arrives (MUL-11745).
 *   - While dragging (`beginDrag`), or while a drop is settling (`beginSettle`),
 *     a local override snapshot freezes the columns so an optimistic move isn't
 *     clobbered by a cache change that lands mid-flight.
 *   - On settle (or `clearColumns` on cancel/no-op), the lock and override
 *     release so the surface immediately reflects the reconciled cache.
 */
export function useDragSettle(derivedColumns: Record<string, string[]>) {
  const isDraggingRef = useRef(false);
  const isSettlingRef = useRef(false);
  // Throttles onDragOver: set true after a local move, cleared one frame later.
  const recentlyMovedRef = useRef(false);

  // Content-equality stabilized reference for `derivedColumns`. Even if an
  // upstream input churns a fresh-but-content-equal map every render (the
  // MUL-4985 cold-load failure mode), downstream effects see the same object
  // reference and cannot spin into an update loop.
  const stableDerivedRef = useRef(derivedColumns);
  if (!columnsEqual(stableDerivedRef.current, derivedColumns)) {
    stableDerivedRef.current = derivedColumns;
  }
  const stableDerived = stableDerivedRef.current;

  const [overrideColumns, setOverrideColumns] = useState<Record<
    string,
    string[]
  > | null>(null);

  const isLocked = isDraggingRef.current || isSettlingRef.current;
  const columns =
    isLocked && overrideColumns !== null ? overrideColumns : stableDerived;
  const columnsRef = useRef(columns);
  columnsRef.current = columns;

  // Equality-guarded optimistic column setter for active drags / settles.
  const setColumns = useCallback<
    Dispatch<SetStateAction<Record<string, string[]>>>
  >((update) => {
    setOverrideColumns((prev) => {
      const base = prev ?? columnsRef.current;
      const next =
        typeof update === "function"
          ? (update as (p: Record<string, string[]>) => Record<string, string[]>)(
              base,
            )
          : update;
      return prev !== null && columnsEqual(prev, next) ? prev : next;
    });
  }, []);

  useEffect(() => {
    const id = requestAnimationFrame(() => {
      recentlyMovedRef.current = false;
    });
    return () => cancelAnimationFrame(id);
  }, [columns]);

  /**
   * Lock the column map at the start of a drag and snapshot the current layout
   * so mid-drag refetches cannot shift rows under the pointer.
   */
  const beginDrag = useCallback(() => {
    isDraggingRef.current = true;
    setOverrideColumns(columnsRef.current);
  }, []);

  /** Release any local drag override (used on cancel or no-op drop). */
  const clearColumns = useCallback(() => {
    setOverrideColumns(null);
  }, []);

  /**
   * Engage the settle lock and return the `onSettled` callback to hand to the
   * move mutation. The callback releases the lock and returns to live cache
   * columns unless another drag has already begun.
   */
  const beginSettle = useCallback(() => {
    isSettlingRef.current = true;
    setOverrideColumns((prev) => prev ?? columnsRef.current);
    return () => {
      isSettlingRef.current = false;
      if (!isDraggingRef.current) {
        setOverrideColumns(null);
      }
    };
  }, []);

  return {
    columns,
    setColumns,
    clearColumns,
    beginDrag,
    columnsRef,
    isDraggingRef,
    isSettlingRef,
    recentlyMovedRef,
    beginSettle,
  };
}
