import { act, renderHook } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { useHeldOrder } from "./use-sortable-list";

const setup = (ids: string[], canSave = true) =>
  renderHook((props: { ids: string[]; canSave: boolean }) => useHeldOrder(props.ids, props.canSave), {
    initialProps: { ids, canSave },
  });

describe("useHeldOrder", () => {
  it("shows the dropped order before the saved order catches up", () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    act(() => result.current.hold(["b", "c", "a"]));
    expect(result.current.ids).toEqual(["b", "c", "a"]);
    // A refetch that returns the same order is not the write landing.
    rerender({ ids: ["a", "b", "c"], canSave: true });
    expect(result.current.ids).toEqual(["b", "c", "a"]);
    rerender({ ids: ["b", "c", "a"], canSave: true });
    expect(result.current.ids).toEqual(["b", "c", "a"]);
  });

  it("goes back with the saved order when the write is rolled back", () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    act(() => result.current.hold(["b", "c", "a"]));
    rerender({ ids: ["b", "c", "a"], canSave: true });
    rerender({ ids: ["a", "b", "c"], canSave: true });
    expect(result.current.ids).toEqual(["a", "b", "c"]);
  });

  it("gives way to a row added or removed elsewhere", () => {
    const { result, rerender } = setup(["a", "b", "c"]);
    act(() => result.current.hold(["b", "c", "a"]));
    rerender({ ids: ["a", "b"], canSave: true });
    expect(result.current.ids).toEqual(["a", "b"]);
  });

  it("holds nothing while a write would be ignored", () => {
    const { result } = setup(["a", "b"], false);
    act(() => result.current.hold(["b", "a"]));
    expect(result.current.ids).toEqual(["a", "b"]);
  });
});
