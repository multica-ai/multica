import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { DateOnlyPicker } from "./date-only-picker";

describe("date picker progressive disclosure", () => {
  afterEach(() => {
    vi.useRealTimers();
  });
  it("keeps the calendar mounted when its one-shot defaultOpen flag clears", async () => {
    const props = { value: null, onChange: vi.fn(), icon: <span />, placeholder: "Start date", emptyLabel: "No date" };
    const { rerender } = renderWithI18n(<DateOnlyPicker {...props} defaultOpen />);
    await act(() => vi.dynamicImportSettled());
    expect(await screen.findByRole("grid")).toBeVisible();
    rerender(<DateOnlyPicker {...props} defaultOpen={false} />);
    expect(screen.getByRole("grid")).toBeVisible();
  });

  it("selects a calendar day after loading and closes the picker", async () => {
    const onChange = vi.fn();
    renderWithI18n(<DateOnlyPicker value="2026-11-05" onChange={onChange} icon={<span />} placeholder="Start date" emptyLabel="No date" defaultOpen />);
    await act(() => vi.dynamicImportSettled());
    await screen.findByRole("grid");
    const target = new Date(2026, 10, 6);
    fireEvent.click(document.querySelector(`button[data-day="${target.toLocaleDateString()}"]`)!);
    expect(onChange).toHaveBeenCalledWith("2026-11-06");
    await waitFor(() => expect(screen.queryByRole("grid")).not.toBeInTheDocument());
  });

  it("omits trailing Enter icons and places disambiguation notes on a full-width second line", async () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 11, 20, 12, 0)); // Sunday
    const onChange = vi.fn();
    renderWithI18n(
      <DateOnlyPicker
        value={null}
        onChange={onChange}
        icon={<span />}
        placeholder="Due date"
        emptyLabel="No due date"
        defaultOpen
      />,
    );
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "next monday" } });

    const first = screen.getByText("2026-12-21").closest("button")!;
    const second = screen.getByText("2026-12-28").closest("button")!;

    expect(first.querySelector("svg.icon-corner-down-left")).toBeNull();
    expect(second.querySelector("svg.icon-corner-down-left")).toBeNull();
    expect(first.className).not.toMatch(/\bhover:bg-/);
    expect(second.className).not.toMatch(/\bhover:bg-/);
    expect(first).toHaveClass("bg-accent");
    expect(second).not.toHaveClass("bg-accent");

    // Auxiliary disambiguation note spans the full row width below the date line.
    const firstNote = screen.getByText("Tomorrow (start of next week)");
    const secondNote = screen.getByText("Following Monday");
    expect(firstNote.parentElement).toBe(first);
    expect(secondNote.parentElement).toBe(second);

    // Pointer rests on first candidate, then ArrowDown moves Enter target to second
    // without leaving a stale hover highlight on the first row.
    fireEvent.mouseEnter(first, { clientX: 10, clientY: 10 });
    expect(first).toHaveClass("bg-accent");
    expect(second).not.toHaveClass("bg-accent");

    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(first).not.toHaveClass("bg-accent");
    expect(second).toHaveClass("bg-accent");

    // Stationary mouseMove does not steal highlight back; genuine movement does.
    fireEvent.mouseMove(first, { clientX: 10, clientY: 10 });
    expect(second).toHaveClass("bg-accent");
    fireEvent.mouseMove(first, { clientX: 14, clientY: 10 });
    expect(first).toHaveClass("bg-accent");
    expect(second).not.toHaveClass("bg-accent");

    // ArrowDown + Enter commits the second candidate ("2026-12-28").
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(first).not.toHaveClass("bg-accent");
    expect(second).toHaveClass("bg-accent");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onChange).toHaveBeenCalledWith("2026-12-28");
  });
});
