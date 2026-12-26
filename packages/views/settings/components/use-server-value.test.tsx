// @vitest-environment jsdom

import { describe, expect, it } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { useServerValue } from "./use-server-value";

const same = (left: string, right: string) => left === right;

function renderServerValue(initial: string) {
  return renderHook(({ cached }) => useServerValue(cached, same), {
    initialProps: { cached: initial },
  });
}

describe("useServerValue", () => {
  it("follows changes made elsewhere", () => {
    const { result, rerender } = renderServerValue("A");

    rerender({ cached: "B" });

    expect(result.current.value).toBe("B");
    expect(result.current.saving).toBe(false);
  });

  it("skips its own optimistic value and keeps the old one when the save fails", () => {
    const { result, rerender } = renderServerValue("A");

    let save!: ReturnType<typeof result.current.begin>;
    act(() => {
      save = result.current.begin("B");
    });
    rerender({ cached: "B" });
    expect(result.current.value).toBe("A");
    expect(result.current.saving).toBe(true);

    act(() => save.fail());
    rerender({ cached: "A" });

    expect(result.current.value).toBe("A");
    expect(result.current.saving).toBe(false);
  });

  it("moves to the sent value when the save succeeds", () => {
    const { result, rerender } = renderServerValue("A");

    let save!: ReturnType<typeof result.current.begin>;
    act(() => {
      save = result.current.begin("B");
    });
    rerender({ cached: "B" });
    act(() => save.succeed());

    expect(result.current.value).toBe("B");
  });

  it("follows a newer value that replaces a failed save's rollback", () => {
    const { result, rerender } = renderServerValue("A");

    let save!: ReturnType<typeof result.current.begin>;
    act(() => {
      save = result.current.begin("B");
    });
    rerender({ cached: "B" });
    act(() => save.fail());
    rerender({ cached: "C" });

    expect(result.current.value).toBe("C");
  });

  it.each([true, false])(
    "keeps the original value through refreshes until settlement (accepted=%s)",
    (accepted) => {
      const { result, rerender } = renderServerValue("A");
      let save!: ReturnType<typeof result.current.begin>;
      act(() => {
        save = result.current.begin("B");
      });
      rerender({ cached: "B" });
      rerender({ cached: "C" });
      rerender({ cached: "D" });
      expect(result.current.value).toBe("A");

      act(() => {
        if (accepted) save.succeed();
        else save.fail();
      });
      expect(result.current.value).toBe(accepted ? "B" : "D");
      expect(result.current.saving).toBe(false);
      rerender({ cached: "E" });
      expect(result.current.value).toBe("E");
    },
  );
});
