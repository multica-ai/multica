import { act, cleanup, fireEvent, render, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DayButton } from "react-day-picker";
import { Calendar } from "./calendar";

afterEach(cleanup);

function dayButton(container: HTMLElement, date: Date) {
  return container.querySelector<HTMLButtonElement>(
    `button[data-day="${date.toLocaleDateString()}"]`,
  )!;
}

describe("Calendar keyboard focus", () => {
  it.each([
    ["ArrowRight", new Date(2026, 10, 5), new Date(2026, 10, 6)],
    ["ArrowLeft", new Date(2026, 10, 5), new Date(2026, 10, 4)],
    ["ArrowDown", new Date(2026, 10, 5), new Date(2026, 10, 12)],
    ["ArrowUp", new Date(2026, 10, 5), new Date(2026, 9, 29)],
    ["ArrowRight", new Date(2026, 10, 30), new Date(2026, 11, 1)],
    ["ArrowLeft", new Date(2026, 10, 1), new Date(2026, 9, 31)],
    ["Home", new Date(2026, 10, 5), new Date(2026, 10, 1)],
    ["End", new Date(2026, 10, 5), new Date(2026, 10, 7)],
    ["PageUp", new Date(2026, 10, 5), new Date(2026, 9, 5)],
    ["PageDown", new Date(2026, 10, 5), new Date(2026, 11, 5)],
  ])("moves DOM focus with %s from %s to %s", async (key, selected, target) => {
    const onSelect = vi.fn();
    const { container } = render(
      <Calendar mode="single" selected={selected} defaultMonth={selected} onSelect={onSelect} />,
    );
    const initial = dayButton(container, selected);
    act(() => initial.focus());

    fireEvent.keyDown(initial, { key });

    await waitFor(() => expect(dayButton(container, target)).toHaveFocus());
    expect(onSelect).not.toHaveBeenCalled();
    fireEvent.click(document.activeElement!);
    expect(onSelect.mock.calls[0]?.[0]).toEqual(target);
  });

  it("skips disabled days and leaves their buttons disabled", async () => {
    const selected = new Date(2026, 10, 5);
    const disabled = new Date(2026, 10, 6);
    const onSelect = vi.fn();
    const { container } = render(
      <Calendar
        mode="single"
        selected={selected}
        defaultMonth={selected}
        disabled={disabled}
        onSelect={onSelect}
      />,
    );
    expect(dayButton(container, disabled)).toBeDisabled();
    fireEvent.click(dayButton(container, disabled));
    expect(onSelect).not.toHaveBeenCalled();

    const initial = dayButton(container, selected);
    act(() => initial.focus());
    fireEvent.keyDown(initial, { key: "ArrowRight" });

    await waitFor(() => expect(dayButton(container, new Date(2026, 10, 7))).toHaveFocus());
  });

  it("keeps a caller's custom day button", () => {
    const { container } = render(
      <Calendar
        mode="single"
        defaultMonth={new Date(2026, 10, 1)}
        components={{
          DayButton: (props) => <DayButton {...props} data-custom-day="true" />,
        }}
      />,
    );

    expect(container.querySelector("button[data-custom-day=true]")).toBeInTheDocument();
    expect(container.querySelector("button[data-day]")).toBeNull();
  });
});

describe("Calendar layout and state classes", () => {
  it("stretches root and month_grid table to full container width", () => {
    const { container } = render(
      <Calendar mode="single" defaultMonth={new Date(2026, 11, 1)} />,
    );

    const root = container.querySelector('[data-slot="calendar"]')!;
    const table = container.querySelector("table")!;
    expect(root).toHaveClass("w-full");
    expect(root).not.toHaveClass("w-fit");
    expect(table).toHaveClass("w-full", "border-collapse");
  });

  it("styles today on the day button only when unselected and leaves the cell uncolored", () => {
    const today = new Date();
    const otherDay = new Date(today.getFullYear(), today.getMonth(), today.getDate() === 1 ? 2 : 1);

    const onSelect = vi.fn();
    const { container, rerender } = render(
      <Calendar mode="single" selected={otherDay} defaultMonth={today} onSelect={onSelect} />,
    );

    const todayCell = container.querySelector('td[data-today="true"]')!;
    const todayBtn = dayButton(container, today);
    expect(todayCell).not.toHaveClass("bg-muted");
    expect(todayBtn).toHaveClass("bg-muted");
    expect(todayBtn).toHaveAttribute("data-variant", "ghost");

    rerender(<Calendar mode="single" selected={today} defaultMonth={today} onSelect={onSelect} />);
    const selectedTodayBtn = dayButton(container, today);
    expect(selectedTodayBtn).not.toHaveClass("bg-muted");
    expect(selectedTodayBtn).toHaveAttribute("data-variant", "default");
  });

  it("applies continuous range classes without clipping endpoints", () => {
    const from = new Date(2026, 11, 14);
    const mid = new Date(2026, 11, 15);
    const to = new Date(2026, 11, 16);

    const { container } = render(
      <Calendar mode="range" selected={{ from, to }} defaultMonth={from} />,
    );

    expect(dayButton(container, from)).toHaveAttribute("data-variant", "default");
    expect(dayButton(container, to)).toHaveAttribute("data-variant", "default");
    expect(dayButton(container, mid)).toHaveAttribute("data-range-middle", "true");
    expect(dayButton(container, mid).closest("td")).toHaveClass("bg-muted");
  });

  it.each([false, true])(
    "escapes rdp range modifier underscores in arbitrary selectors (showWeekNumber=%s)",
    (showWeekNumber) => {
      const day = new Date(2026, 11, 14);
      const { container } = render(
        <Calendar
          mode="range"
          selected={{ from: day, to: day }}
          defaultMonth={day}
          showWeekNumber={showWeekNumber}
        />,
      );

      const cellClass = dayButton(container, day).closest("td")!.className;
      expect(cellClass).toContain(String.raw`:not(.rdp-range\_end)`);
      expect(cellClass).toContain(String.raw`:not(.rdp-range\_start)`);
      expect(cellClass).not.toContain(":not(.rdp-range_end)");
      expect(cellClass).not.toContain(":not(.rdp-range_start)");
    },
  );
});
