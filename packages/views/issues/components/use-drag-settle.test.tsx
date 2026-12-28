/**
 * @vitest-environment jsdom
 */
import { describe, it, expect } from "vitest";
import { render, act } from "@testing-library/react";
import { useDragSettle } from "./use-drag-settle";

describe("useDragSettle", () => {
  // MUL-4985 defense-in-depth: an unstable upstream input that rebuilds a
  // fresh-but-content-equal column map every render must yield the same
  // `columns` reference so downstream effects cannot spin into an update loop.
  it("keeps a stable column reference when derived columns rebuild content-equally every render", () => {
    const observed: Array<Record<string, string[]>> = [];
    function Harness({ tick }: { tick: number }) {
      const { columns } = useDragSettle({ todo: ["a", "b"] });
      observed.push(columns);
      return <div data-tick={tick}>{Object.keys(columns).join(",")}</div>;
    }

    const { rerender } = render(<Harness tick={1} />);
    rerender(<Harness tick={2} />);
    expect(observed).toHaveLength(2);
    expect(observed[1]).toBe(observed[0]);
  });

  // MUL-11745: between drags, derived column changes must take effect on the
  // SAME render with zero useEffect lag (preventing a 1-frame empty flash when
  // a collapsed status group expands or finishes loading).
  it("reflects derived column updates synchronously on the same render between drags", () => {
    const snapshots: string[] = [];
    function Harness({ next }: { next: Record<string, string[]> }) {
      const { columns } = useDragSettle(next);
      snapshots.push((columns.todo ?? []).join(","));
      return <div data-testid="cols">{(columns.todo ?? []).join(",")}</div>;
    }

    const { getByTestId, rerender } = render(<Harness next={{ todo: [] }} />);
    expect(getByTestId("cols").textContent).toBe("");

    rerender(<Harness next={{ todo: ["a", "b"] }} />);
    expect(getByTestId("cols").textContent).toBe("a,b");
    expect(snapshots).toEqual(["", "a,b"]);
  });

  it("freezes optimistic drag and settle columns until settle completes, then resumes live cache columns", () => {
    let controls!: ReturnType<typeof useDragSettle>;
    function Harness({ next }: { next: Record<string, string[]> }) {
      controls = useDragSettle(next);
      return <div data-testid="cols">{JSON.stringify(controls.columns)}</div>;
    }

    const { getByTestId, rerender } = render(
      <Harness next={{ todo: ["a", "b"], done: [] }} />,
    );

    act(() => {
      controls.beginDrag();
      controls.setColumns({ todo: ["b"], done: ["a"] });
    });
    expect(getByTestId("cols").textContent).toBe('{"todo":["b"],"done":["a"]}');

    // A cache update arriving mid-drag must not clobber the optimistic state.
    rerender(<Harness next={{ todo: ["a", "b", "c"], done: [] }} />);
    expect(getByTestId("cols").textContent).toBe('{"todo":["b"],"done":["a"]}');

    // Transition to settling: still frozen until onSettled fires.
    let finishSettle!: () => void;
    act(() => {
      controls.isDraggingRef.current = false;
      finishSettle = controls.beginSettle();
    });
    rerender(<Harness next={{ todo: ["b", "c"], done: ["a"] }} />);
    expect(getByTestId("cols").textContent).toBe('{"todo":["b"],"done":["a"]}');

    // Once settled, live cache columns appear immediately.
    act(() => {
      finishSettle();
    });
    expect(getByTestId("cols").textContent).toBe('{"todo":["b","c"],"done":["a"]}');
  });
});
