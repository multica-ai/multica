import { useState } from "react";
import { act, fireEvent, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useModalStore } from "@multica/core/modals";
import { ModalRegistry } from "../../modals/registry";
import { renderWithI18n } from "../../test/i18n";
import { InboxSnoozeMenu, SNOOZE_MENU_CLASS } from "./inbox-snooze-menu";

vi.mock("../../run-verification", () => ({ HeldRunsModal: () => null, SecondFactorPromptHost: () => null }));

const onSnooze = vi.fn();

async function findDay(date: Date): Promise<HTMLElement> {
  await screen.findByRole("dialog");
  // The calendar loads lazily, which can take a while on a busy test run.
  await act(() => vi.dynamicImportSettled());
  return vi.waitUntil(
    () => document.querySelector<HTMLElement>(`button[data-day="${date.toLocaleDateString()}"]`),
    { timeout: 10_000 },
  );
}

function Harness({
  initialOpen = true,
  onUnsnooze,
  onCancel,
}: {
  initialOpen?: boolean;
  onUnsnooze?: () => void;
  onCancel?: () => void;
}) {
  const [open, setOpen] = useState(initialOpen);
  return (
    <>
      <button type="button" onClick={() => setOpen(true)}>
        Open from outside
      </button>
      <ModalRegistry />
      <InboxSnoozeMenu
        open={open}
        onOpenChange={setOpen}
        onSnooze={onSnooze}
        onUnsnooze={onUnsnooze}
        onCancel={onCancel}
        trigger={<button type="button">Snooze</button>}
      />
    </>
  );
}

describe("InboxSnoozeMenu", () => {
  beforeEach(() => {
    // Monday, November 16, 14:20 local. Only the clock is faked, so the lazy
    // calendar still loads.
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(new Date(2026, 10, 16, 14, 20));
    onSnooze.mockReset();
  });
  afterEach(() => {
    useModalStore.getState().close();
    vi.useRealTimers();
  });

  it("shows the local date and time for every available shortcut", async () => {
    renderWithI18n(<Harness />);
    const items = await screen.findAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual([
      "An hour from nowMon, Nov 16, 3:20 PM",
      "In 3 hoursMon, Nov 16, 5:20 PM",
      "This eveningMon, Nov 16, 6:00 PM",
      "TomorrowTue, Nov 17, 9:00 AM",
      "Next weekMon, Nov 23, 9:00 AM",
      "A month from nowWed, Dec 16, 9:00 AM",
      "Custom...",
    ]);
    fireEvent.click(items[2]!);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 18));
  });

  it("previews typed times and commits the displayed instant once with Enter", async () => {
    renderWithI18n(<Harness />);
    const input = await screen.findByPlaceholderText("Try monday, fri 3pm, 2 days, dec 25...");
    fireEvent.change(input, { target: { value: "4 pm" } });
    expect(screen.getByText("Snooze until Mon, Nov 16, 4:00 PM")).toBeInTheDocument();
    fireEvent.keyDown(input, { key: "Enter", isComposing: true });
    expect(onSnooze).not.toHaveBeenCalled();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledTimes(1);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 16));
    await vi.waitUntil(() => !screen.queryByRole("menu"));
  });

  it("offers one action when the preview and a shortcut coincide", async () => {
    renderWithI18n(<Harness />);
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "1h" } });
    expect(screen.getAllByText(/Mon, Nov 16, 3:20 PM/)).toHaveLength(1);
    fireEvent.click(screen.getByText("Snooze until Mon, Nov 16, 3:20 PM"));
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 15, 20));
  });

  it("does not submit an invalid duration and accepts a corrected one by click", async () => {
    renderWithI18n(<Harness />, { locale: "zh-Hans" });
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "60 周后" } });
    expect(input).toHaveAttribute("aria-invalid", "true");
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: "2 天后" } });
    fireEvent.click(screen.getByRole("menuitem", { name: /延后到.*14:20/ }));
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 18, 14, 20));
  });

  it("picks a day across the year boundary and changes the time before applying", async () => {
    vi.setSystemTime(new Date(2026, 11, 19, 0, 41));
    renderWithI18n(<Harness />);
    expect(await screen.findByText("In the morning")).toBeInTheDocument();
    expect(screen.getByText("Tomorrow")).toBeInTheDocument();
    fireEvent.click(screen.getByText("Custom..."));
    expect(await screen.findByRole("dialog", { name: "Snooze notification until" })).toBeInTheDocument();
    expect(await findDay(new Date(2026, 11, 20))).toHaveAttribute("data-selected-single", "true");
    expect(await findDay(new Date(2026, 11, 18))).toBeDisabled();
    expect(screen.getAllByRole("grid")).toHaveLength(2);
    expect(screen.getByText("December 2026")).toBeInTheDocument();
    expect(screen.getByText("January 2027")).toBeInTheDocument();
    fireEvent.click(await findDay(new Date(2027, 0, 2)));
    const hour = screen.getByRole("textbox", { name: "Hour" });
    fireEvent.keyDown(hour, { key: "1" });
    fireEvent.keyDown(hour, { key: "5" });
    expect(onSnooze).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Apply" }));
    expect(onSnooze).toHaveBeenCalledTimes(1);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2027, 0, 2, 15));
    await vi.waitUntil(() => !screen.queryByRole("dialog"));
  }, 15_000);

  it("blocks a past time and cancels without writing", async () => {
    renderWithI18n(<Harness />);
    fireEvent.click(await screen.findByText("Custom..."));
    fireEvent.click(await findDay(new Date(2026, 10, 16)));
    expect(screen.getByRole("alert")).toHaveTextContent("Pick a time in the future, within a year.");
    expect(screen.getByRole("button", { name: "Apply" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await vi.waitUntil(() => !screen.queryByRole("dialog"));
    expect(onSnooze).not.toHaveBeenCalled();
  }, 15_000);

  it("reads the clock when the parent opens it, as H and the hover card do", async () => {
    renderWithI18n(<Harness initialOpen={false} />);
    vi.setSystemTime(new Date(2026, 10, 16, 16, 20));
    fireEvent.click(screen.getByText("Open from outside"));
    fireEvent.click(await screen.findByRole("menuitem", { name: /^An hour from now/ }));
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 17, 20));
  });

  it("discards the draft on Escape and reopens with a clean input", async () => {
    renderWithI18n(<Harness />);
    fireEvent.change(await screen.findByRole("textbox"), { target: { value: "2d" } });
    fireEvent.click(screen.getByText("Custom..."));
    fireEvent.keyDown(await screen.findByRole("button", { name: "Cancel" }), { key: "Escape" });
    await vi.waitUntil(() => !screen.queryByRole("dialog"));
    fireEvent.click(screen.getByText("Open from outside"));
    expect(await screen.findByRole("textbox")).toHaveValue("");
    expect(onSnooze).not.toHaveBeenCalled();
  }, 15_000);

  it("parses natural weekdays and disambiguates Sunday 'next monday' into two choices", async () => {
    vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");

    fireEvent.change(input, { target: { value: "monday" } });
    expect(screen.getByText("Snooze until Mon, Dec 21, 9:00 AM")).toBeInTheDocument();
    expect(input).toHaveAttribute("aria-invalid", "false");

    fireEvent.change(input, { target: { value: "next monday" } });
    expect(screen.getByText("Tomorrow (start of next week)")).toBeInTheDocument();
    expect(screen.getByText("Following Monday")).toBeInTheDocument();
    fireEvent.click(screen.getByText("Following Monday"));
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 11, 28, 9, 0));
  });

  it("filters matching presets on partial prefixes without flashing an error", async () => {
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "ev" } });
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
    expect(screen.getByText("This evening")).toBeInTheDocument();
    expect(screen.queryByText("Tomorrow")).not.toBeInTheDocument();
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 18, 0));
  });

  it("distinguishes past and over-limit errors when nothing matches", async () => {
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "yesterday" } });
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("status")).toHaveTextContent("Time is in the past. Enter a future time.");

    fireEvent.change(input, { target: { value: "2028-01-01" } });
    expect(screen.getByRole("status")).toHaveTextContent("Exceeds the 1-year limit. Enter a time within a year.");
  });

  it("commits the second disambiguated Monday with ArrowDown + Enter", async () => {
    vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");
    fireEvent.change(input, { target: { value: "next monday" } });
    fireEvent.keyDown(input, { key: "ArrowDown" });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledTimes(1);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 11, 28, 9, 0));
  });

  it("ranks word-start preset matches first on 'm' and suppresses errors on in-progress 'mond'", async () => {
    vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");

    fireEvent.change(input, { target: { value: "mond" } });
    expect(input).toHaveAttribute("aria-invalid", "false");
    expect(screen.queryByRole("status")).not.toBeInTheDocument();

    fireEvent.change(input, { target: { value: "m" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 11, 20, 9, 0));
  });

  it("widens the menu, truncates every row label, and omits trailing Enter icons to avoid hover reflow", async () => {
    renderWithI18n(<Harness onCancel={vi.fn()} onUnsnooze={vi.fn()} />);
    const menu = await screen.findByRole("menu");
    expect(SNOOZE_MENU_CLASS).toContain("w-88");
    expect(menu.className).toContain("w-88");

    const items = screen.getAllByRole("menuitem");
    expect(items.length).toBeGreaterThan(2);

    // Every row keeps its primary label single-line truncated, omits trailing
    // Enter icons, and carries no independent CSS hover background (only the
    // active Enter target highlights).
    for (const item of items) {
      expect(item.querySelector("svg.icon-corner-down-left")).toBeNull();
      expect(item.querySelector(".truncate")).not.toBeNull();
      expect(item.className).not.toMatch(/\bhover:bg-/);
    }

    // Hovering a row only toggles the active background class without
    // inserting or removing any icon nodes.
    fireEvent.mouseEnter(items[2]!);
    items.forEach((item, index) => {
      expect(item.querySelector("svg.icon-corner-down-left")).toBeNull();
      if (index === 2) {
        expect(item).toHaveClass("bg-menu-item-hover");
      } else {
        expect(item).not.toHaveClass("bg-menu-item-hover");
      }
    });

    // Typed candidates follow the same layout invariant without trailing icons.
    vi.setSystemTime(new Date(2026, 11, 20, 2, 18));
    const input = screen.getByRole("textbox");
    fireEvent.change(input, { target: { value: "next monday" } });
    const typedItems = screen.getAllByRole("menuitem");
    expect(typedItems[0]).toHaveClass("bg-menu-item-hover");
    expect(typedItems[1]).not.toHaveClass("bg-menu-item-hover");
    expect(typedItems[0]!.querySelector("svg.icon-corner-down-left")).toBeNull();
    expect(typedItems[1]!.querySelector("svg.icon-corner-down-left")).toBeNull();

    fireEvent.mouseEnter(typedItems[1]!);
    expect(typedItems[0]).not.toHaveClass("bg-menu-item-hover");
    expect(typedItems[1]).toHaveClass("bg-menu-item-hover");
    expect(typedItems[1]!.querySelector("svg.icon-corner-down-left")).toBeNull();
  });

  it("keeps a single active highlight when moving with arrow keys while the pointer stays on a row", async () => {
    renderWithI18n(<Harness />);
    const input = await screen.findByRole("textbox");
    const items = screen.getAllByRole("menuitem");

    // Pointer hovers row 0 ("An hour from now"), then ArrowDown moves Enter target to row 1 ("In 3 hours").
    fireEvent.mouseEnter(items[0]!, { clientX: 20, clientY: 20 });
    expect(items.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([items[0]]);

    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(items.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([items[1]]);

    // Stationary mouseMove at the same coordinates does not steal highlight back; genuine movement does.
    fireEvent.mouseMove(items[0]!, { clientX: 20, clientY: 20 });
    expect(items.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([items[1]]);

    fireEvent.mouseMove(items[0]!, { clientX: 24, clientY: 20 });
    expect(items.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([items[0]]);

    // ArrowDown + Enter commits row 1 ("In 3 hours" -> 17:20).
    fireEvent.keyDown(input, { key: "ArrowDown" });
    expect(items.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([items[1]]);
    fireEvent.keyDown(input, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledTimes(1);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 17, 20));
    await vi.waitUntil(() => !screen.queryByRole("menu"));

    // Reopen: pointer hovers row 1 ("In 3 hours"), then ArrowUp + Enter commits row 0 ("An hour from now" -> 15:20).
    onSnooze.mockReset();
    vi.setSystemTime(new Date(2026, 10, 16, 14, 20));
    fireEvent.click(screen.getByText("Open from outside"));
    const reopenedInput = await screen.findByRole("textbox");
    const reopenedItems = screen.getAllByRole("menuitem");
    fireEvent.mouseEnter(reopenedItems[1]!, { clientX: 20, clientY: 50 });
    expect(reopenedItems.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([reopenedItems[1]]);

    fireEvent.keyDown(reopenedInput, { key: "ArrowUp" });
    expect(reopenedItems.filter((el) => el.classList.contains("bg-menu-item-hover"))).toEqual([reopenedItems[0]]);
    fireEvent.keyDown(reopenedInput, { key: "Enter" });
    expect(onSnooze).toHaveBeenCalledTimes(1);
    expect(onSnooze).toHaveBeenCalledWith(new Date(2026, 10, 16, 15, 20));
  });
});
