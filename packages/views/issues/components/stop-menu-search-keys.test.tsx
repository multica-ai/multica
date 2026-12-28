import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { stopMenuSearchKeys } from "./advanced-filter-panel";

// The menu listens above the search box: whatever reaches it can close the
// menu (Escape) or move focus into the list (arrows).
function renderSearch() {
  const menuKeyDown = vi.fn();
  render(
    <div onKeyDown={menuKeyDown}>
      <input aria-label="Search" onKeyDown={stopMenuSearchKeys} />
    </div>,
  );
  return { input: screen.getByRole("textbox", { name: "Search" }), menuKeyDown };
}

describe("stopMenuSearchKeys", () => {
  it.each(["Escape", "Tab", "ArrowDown", "ArrowUp"])("lets %s reach the menu", (key) => {
    const { input, menuKeyDown } = renderSearch();

    fireEvent.keyDown(input, { key });

    expect(menuKeyDown).toHaveBeenCalledTimes(1);
  });

  it("keeps typed characters from the menu's typeahead", () => {
    const { input, menuKeyDown } = renderSearch();

    fireEvent.keyDown(input, { key: "a" });

    expect(menuKeyDown).not.toHaveBeenCalled();
  });

  it.each([
    ["standard composition signal", "Escape", { isComposing: true, keyCode: 27 }],
    ["Safari composition signal", "Escape", { isComposing: false, keyCode: 229 }],
    ["standard composition signal", "ArrowDown", { isComposing: true, keyCode: 40 }],
  ])("keeps %s %s in the input", (_name, key, eventInit) => {
    const { input, menuKeyDown } = renderSearch();

    fireEvent.keyDown(input, { key, ...eventInit });

    expect(menuKeyDown).not.toHaveBeenCalled();
  });
});
