import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { ComposerDock, JumpToLatestButton } from "./composer-dock";

describe("JumpToLatestButton", () => {
  it("renders a compact round button named by its label when nothing is new", () => {
    const onClick = vi.fn();
    render(<JumpToLatestButton onClick={onClick} label="Jump to latest" />);

    const button = screen.getByRole("button", { name: "Jump to latest" });
    expect(button).toHaveClass("rounded-full", "h-8", "min-w-8", "px-0");
    expect(button).not.toHaveTextContent("Jump to latest");
    expect(button.querySelector("[data-jump-new-pill]")).toBeNull();

    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("expands into an unread pill showing the label when comments arrive while away", () => {
    const onClick = vi.fn();
    render(<JumpToLatestButton onClick={onClick} label="3 new comments" count={3} />);

    const button = screen.getByRole("button", { name: "3 new comments" });
    expect(button).toHaveClass("rounded-full", "h-8", "px-3");
    expect(button.querySelector("[data-jump-new-pill]")).toHaveTextContent(/^3 new comments$/);

    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("preserves the same button element and keyboard focus when unread count transitions from 0 to 1", () => {
    const onClick = vi.fn();
    const { rerender } = render(
      <JumpToLatestButton onClick={onClick} label="Jump to latest" count={0} />,
    );

    const idleButton = screen.getByRole("button", { name: "Jump to latest" });
    act(() => {
      idleButton.focus();
    });
    expect(idleButton).toHaveFocus();

    rerender(<JumpToLatestButton onClick={onClick} label="1 new comment" count={1} />);

    const pillButton = screen.getByRole("button", { name: "1 new comment" });
    expect(pillButton).toBe(idleButton);
    expect(pillButton).toHaveFocus();
    expect(pillButton.querySelector("[data-jump-new-pill]")).toHaveTextContent(/^1 new comment$/);

    fireEvent.click(pillButton);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("can mount without entrance animation for initial page load", () => {
    const { container } = render(
      <JumpToLatestButton onClick={() => {}} label="Jump to latest" animateEnter={false} />,
    );
    expect(container.querySelector("[data-jump-animate-enter='false']")).not.toBeNull();
  });
});

describe("ComposerDock", () => {
  it("centers Jump to latest above the composer", () => {
    const { container } = render(
      <ComposerDock
        className="bottom-full"
        jump={<JumpToLatestButton key="jump" onClick={() => {}} label="Jump to latest" />}
      />,
    );

    const dock = container.querySelector<HTMLElement>("[data-composer-dock]")!;
    expect(dock).toHaveClass("justify-center", "bottom-full");
    expect(dock).toContainElement(screen.getByRole("button", { name: "Jump to latest" }));
  });
});
