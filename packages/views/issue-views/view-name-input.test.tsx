import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../test/i18n";
import { ViewNameInput } from "./view-name-input";

function renderInput() {
  const onCommit = vi.fn();
  const onDone = vi.fn();
  renderWithI18n(<ViewNameInput initial="My view" onCommit={onCommit} onDone={onDone} />);
  const input = screen.getByRole("textbox");
  fireEvent.change(input, { target: { value: "yanjiu" } });
  return { input, onCommit, onDone };
}

describe("ViewNameInput", () => {
  it.each([
    ["standard composition signal", "Enter", { isComposing: true, keyCode: 13 }],
    ["Safari composition signal", "Enter", { isComposing: false, keyCode: 229 }],
    ["standard composition signal", "Escape", { isComposing: true, keyCode: 27 }],
    ["Safari composition signal", "Escape", { isComposing: false, keyCode: 229 }],
  ])("keeps editing on %s %s", (_name, key, eventInit) => {
    const { input, onCommit, onDone } = renderInput();

    fireEvent.keyDown(input, { key, ...eventInit });

    expect(onCommit).not.toHaveBeenCalled();
    expect(onDone).not.toHaveBeenCalled();
    expect(input).toHaveValue("yanjiu");
  });

  it("commits on Enter after composition", () => {
    const { input, onCommit, onDone } = renderInput();
    fireEvent.change(input, { target: { value: "研究" } });

    fireEvent.keyDown(input, { key: "Enter", keyCode: 13 });

    expect(onCommit).toHaveBeenCalledWith("研究");
    expect(onDone).toHaveBeenCalledWith(true);
  });

  it("commits when the page goes away", () => {
    const { onCommit } = renderInput();

    fireEvent(window, new Event("pagehide"));

    expect(onCommit).toHaveBeenCalledExactlyOnceWith("yanjiu");
  });

  it("cancels on Escape after composition", () => {
    const { input, onCommit, onDone } = renderInput();

    fireEvent.keyDown(input, { key: "Escape", keyCode: 27 });

    expect(onCommit).not.toHaveBeenCalled();
    expect(onDone).toHaveBeenCalledWith(false);
  });
});
