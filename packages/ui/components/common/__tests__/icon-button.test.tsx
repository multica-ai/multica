import type { ReactNode } from "react";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { IconButton } from "../icon-button";
import { TooltipHint } from "../tooltip-hint";
import { DeferredTooltip } from "../deferred-tooltip";
import { TOOLTIP_OPEN_DELAY, TooltipProvider } from "../../ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "../../ui/dropdown-menu";

afterEach(cleanup);

function renderWithTooltips(ui: ReactNode) {
  return render(<TooltipProvider delay={0}>{ui}</TooltipProvider>);
}

async function hover(element: HTMLElement) {
  await act(async () => {
    fireEvent.pointerEnter(element, { pointerType: "mouse" });
    fireEvent.mouseEnter(element);
    fireEvent.pointerMove(element, { pointerType: "mouse" });
    fireEvent.mouseMove(element);
  });
}

describe("IconButton", () => {
  it("names the button with its label and shows label and shortcut on hover", async () => {
    renderWithTooltips(
      <IconButton label="Toggle sidebar" shortcut={<kbd>⌘B</kbd>}>
        <svg />
      </IconButton>,
    );

    const button = screen.getByRole("button", { name: "Toggle sidebar" });
    await hover(button);

    expect(await screen.findByText("⌘B")).toBeInTheDocument();
    expect(screen.getAllByText("Toggle sidebar").length).toBeGreaterThan(0);
  });

  it("stays natively disabled when no reason is given", () => {
    renderWithTooltips(
      <IconButton label="Send" disabled>
        <svg />
      </IconButton>,
    );

    const button = screen.getByRole("button", { name: "Send" });
    expect(button).toBeDisabled();
    expect(button).not.toHaveAttribute("aria-describedby");
  });

  it("keeps a disabled button hoverable and blocks activation when it has a reason", async () => {
    const onClick = vi.fn();
    renderWithTooltips(
      <IconButton label="Send" disabled disabledReason="Upload in progress" onClick={onClick}>
        <svg />
      </IconButton>,
    );

    const button = screen.getByRole("button", { name: "Send" });
    expect(button).not.toBeDisabled();
    expect(button).toHaveAttribute("aria-disabled", "true");
    expect(button).toHaveAccessibleDescription("Upload in progress");

    fireEvent.click(button);
    expect(onClick).not.toHaveBeenCalled();

    await hover(button);
    const popup = document.querySelector("[data-slot='tooltip-content']");
    expect(popup).toHaveTextContent("Upload in progress");
    expect(popup).not.toHaveTextContent("Send");
  });

  it("ignores the reason while enabled", () => {
    const onClick = vi.fn();
    renderWithTooltips(
      <IconButton label="Send" disabledReason="Upload in progress" onClick={onClick}>
        <svg />
      </IconButton>,
    );

    const button = screen.getByRole("button", { name: "Send" });
    expect(button).not.toHaveAttribute("aria-disabled");
    expect(button).not.toHaveAccessibleDescription();
    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("works as a menu trigger's render target", async () => {
    renderWithTooltips(
      <DropdownMenu>
        <DropdownMenuTrigger
          render={
            <IconButton label="More actions">
              <svg />
            </IconButton>
          }
        />
        <DropdownMenuContent>
          <DropdownMenuItem>Rename</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    expect(trigger).toHaveAttribute("aria-haspopup", "menu");
    await act(async () => {
      fireEvent.click(trigger);
    });
    expect(await screen.findByRole("menuitem", { name: "Rename" })).toBeInTheDocument();
  });
});

describe("TooltipHint", () => {
  it("keeps the child's element and name and shows the label on hover", async () => {
    const onClick = vi.fn();
    renderWithTooltips(
      <TooltipHint label="Copy link">
        <button type="button" aria-label="Copy link" className="custom" onClick={onClick}>
          <svg />
        </button>
      </TooltipHint>,
    );

    const button = screen.getByRole("button", { name: "Copy link" });
    expect(button).toHaveClass("custom");
    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();

    await hover(button);
    expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Copy link");
  });

  it("renders the child alone when there is no label", () => {
    renderWithTooltips(
      <TooltipHint label={undefined}>
        <button type="button">Save</button>
      </TooltipHint>,
    );

    const button = screen.getByRole("button", { name: "Save" });
    expect(button).not.toHaveAttribute("data-trigger");
  });

  it("overrides the provider open delay when delay is passed", async () => {
    vi.useFakeTimers();
    try {
      render(
        <TooltipProvider delay={TOOLTIP_OPEN_DELAY}>
          <TooltipHint label="Instant" delay={0}>
            <button type="button">Instant</button>
          </TooltipHint>
          <TooltipHint label="Default">
            <button type="button">Default</button>
          </TooltipHint>
        </TooltipProvider>,
      );

      await hover(screen.getByRole("button", { name: "Default" }));
      await act(async () => {
        vi.advanceTimersByTime(0);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toBeNull();

      await hover(screen.getByRole("button", { name: "Instant" }));
      await act(async () => {
        vi.advanceTimersByTime(0);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Instant");
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("DeferredTooltip", () => {
  it("wraps a menu trigger and stays hidden while its menu is open", async () => {
    vi.useFakeTimers();
    try {
      renderWithTooltips(
        <DropdownMenu>
          <DeferredTooltip
            content="Row actions"
            trigger={
              <DropdownMenuTrigger
                render={
                  <button type="button" aria-label="Row actions">
                    <svg />
                  </button>
                }
              />
            }
          />
          <DropdownMenuContent>
            <DropdownMenuItem>Rename</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>,
      );

      const trigger = screen.getByRole("button", { name: "Row actions" });
      expect(document.querySelector("[data-slot='tooltip-content']")).toBeNull();

      fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(550);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Row actions");

      await act(async () => {
        fireEvent.click(trigger);
      });
      expect(screen.getByRole("menuitem", { name: "Rename" })).toBeInTheDocument();
      expect(trigger).toHaveAttribute("aria-expanded", "true");

      fireEvent.pointerLeave(trigger, { pointerType: "mouse" });
      fireEvent.pointerEnter(trigger, { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(550);
      });
      const popup = document.querySelector("[data-slot='tooltip-content']");
      expect(popup === null || popup.getAttribute("data-open") === null).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });

  it("still shows on an expanded disclosure toggle that has no popup", async () => {
    vi.useFakeTimers();
    try {
      renderWithTooltips(
        <DeferredTooltip
          content="Collapse thread"
          trigger={
            <button type="button" aria-label="Collapse thread" aria-expanded="true">
              <svg />
            </button>
          }
        />,
      );

      fireEvent.pointerEnter(screen.getByRole("button", { name: "Collapse thread" }), { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(550);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Collapse thread");
    } finally {
      vi.useRealTimers();
    }
  });

  it("stays shut while the pointer is on a nested IconButton", async () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(Date.now() + 10_000);
      renderWithTooltips(
        <DeferredTooltip
          content="Open issue"
          trigger={
            <div data-testid="row">
              Issue title
              <IconButton label="Copy link">
                <svg />
              </IconButton>
            </div>
          }
        />,
      );
      const row = screen.getByTestId("row");
      const nested = screen.getByRole("button", { name: "Copy link" });

      fireEvent.pointerEnter(row, { pointerType: "mouse" });
      fireEvent.pointerOver(nested, { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(TOOLTIP_OPEN_DELAY + 50);
      });
      expect(
        screen.queryAllByText("Open issue").some((el) => el.closest("[data-slot='tooltip-content']")),
      ).toBe(false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("waits the shared open delay on a cold hover", async () => {
    vi.useFakeTimers();
    try {
      // Move past any instant-phase window a previous test's tooltip left open.
      vi.setSystemTime(Date.now() + 10_000);
      renderWithTooltips(
        <DeferredTooltip content="Copy" trigger={<button type="button" aria-label="Copy" />} />,
      );

      fireEvent.pointerEnter(screen.getByRole("button", { name: "Copy" }), { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(TOOLTIP_OPEN_DELAY - 50);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toBeNull();
      await act(async () => {
        vi.advanceTimersByTime(100);
      });
      expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Copy");
    } finally {
      vi.useRealTimers();
    }
  });

  it("opens at once when moving over from another tooltip", async () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(Date.now() + 10_000);
      renderWithTooltips(
        <>
          <DeferredTooltip content="Copy" trigger={<button type="button" aria-label="Copy" />} />
          <DeferredTooltip content="Paste" trigger={<button type="button" aria-label="Paste" />} />
        </>,
      );
      const copy = screen.getByRole("button", { name: "Copy" });
      const paste = screen.getByRole("button", { name: "Paste" });

      fireEvent.pointerEnter(copy, { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(TOOLTIP_OPEN_DELAY + 50);
      });
      fireEvent.pointerLeave(copy, { pointerType: "mouse" });
      fireEvent.pointerEnter(paste, { pointerType: "mouse" });
      await act(async () => {
        vi.advanceTimersByTime(10);
      });
      expect(screen.getAllByText("Paste").some((el) => el.closest("[data-slot='tooltip-content']"))).toBe(true);
    } finally {
      vi.useRealTimers();
    }
  });
});
