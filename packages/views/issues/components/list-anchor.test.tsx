import { render, renderHook } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { captureListAnchor, useListAnchor } from "./list-anchor";

function listFixture() {
  const { container, getByTestId } = render(
    <div data-tab-scroll-root="list" data-testid="list">
      <div data-slot="accordion-item">
        <div data-mc="issue-group-header" data-status="todo" data-testid="header" />
        <div data-mc="issue-row" data-peek-target="covered" data-testid="covered" />
        <div data-mc="issue-row" data-peek-target="visible" data-testid="visible" />
      </div>
    </div>,
  );
  const list = getByTestId("list");
  list.scrollTop = 740;
  const box = (name: string, top: number, height: number) =>
    vi.spyOn(getByTestId(name), "getBoundingClientRect").mockReturnValue(new DOMRect(0, top, 320, height));
  box("list", 100, 500);
  box("header", 100, 32);
  box("covered", 120, 40);
  const visible = box("visible", 160, 40);
  return { container, list, visible };
}

describe("list layout changes", () => {
  it("excludes the partially obscured row and measures from the sticky header", () => {
    const { container, list } = listFixture();
    expect(captureListAnchor(container)).toEqual({ id: "visible", offset: 28 });
    list.scrollTop = 0;
    expect(captureListAnchor(container)).toBeNull();
  });

  it("restores the same issue and relative offset, then yields to manual scrolling", () => {
    const { container, list, visible } = listFixture();
    const anchor = captureListAnchor(container);
    visible.mockReturnValue(new DOMRect(0, 185, 640, 32));
    const { rerender } = renderHook(() =>
      useListAnchor(list, anchor, () => ({ status: "todo", index: 1 })),
    );
    expect(list.scrollTop).toBe(765);
    list.dispatchEvent(new Event("wheel"));
    list.scrollTop = 240;
    rerender();
    expect(list.scrollTop).toBe(240);
  });
});
