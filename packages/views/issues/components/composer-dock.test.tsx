import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { BackToTopButton, ComposerDock, JumpToLatestButton } from "./composer-dock";

describe("JumpToLatestButton", () => {
  it("is a round button named by its label, with no count when nothing is new", () => {
    const onClick = vi.fn();
    render(<JumpToLatestButton onClick={onClick} label="Jump to latest" />);

    const button = screen.getByRole("button", { name: "Jump to latest" });
    expect(button).toHaveClass("rounded-full");
    expect(button).not.toHaveTextContent("Jump to latest");
    expect(button.querySelector("[data-jump-count]")).toBeNull();

    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("counts the comments that arrived while away", () => {
    render(<JumpToLatestButton onClick={() => {}} label="3 new comments" count={3} />);

    const button = screen.getByRole("button", { name: "3 new comments" });
    expect(button.querySelector("[data-jump-count]")).toHaveTextContent(/^3$/);
  });

  it("caps the count at 9+", () => {
    render(<JumpToLatestButton onClick={() => {}} label="12 new comments" count={12} />);

    expect(
      screen.getByRole("button", { name: "12 new comments" }).querySelector("[data-jump-count]"),
    ).toHaveTextContent(/^9\+$/);
  });

  it("can mount without entrance animation for initial page load", () => {
    const { container } = render(
      <JumpToLatestButton onClick={() => {}} label="Jump to latest" animateEnter={false} />,
    );
    expect(container.querySelector("[data-jump-animate-enter='false']")).not.toBeNull();
  });
});

describe("BackToTopButton", () => {
  it("is a round button named by its label", () => {
    const onClick = vi.fn();
    render(<BackToTopButton onClick={onClick} label="Back to top" />);

    const button = screen.getByRole("button", { name: "Back to top" });
    expect(button).toHaveClass("rounded-full");
    expect(button).not.toHaveTextContent("Back to top");

    fireEvent.click(button);
    expect(onClick).toHaveBeenCalledOnce();
  });

  it("can mount without entrance animation for initial page load", () => {
    const { container } = render(
      <BackToTopButton onClick={() => {}} label="Back to top" animateEnter={false} />,
    );
    expect(container.querySelector("[data-back-to-top-animate-enter='false']")).not.toBeNull();
  });
});

describe("ComposerDock", () => {
  it("floats only Jump to latest at the right edge above the composer", () => {
    const { container } = render(
      <ComposerDock
        className="bottom-full"
        jump={<JumpToLatestButton key="jump" onClick={() => {}} label="Jump to latest" />}
      />,
    );

    const dock = container.querySelector<HTMLElement>("[data-composer-dock]")!;
    expect(dock).toHaveClass("justify-end", "bottom-full");
    expect(dock).toContainElement(screen.getByRole("button", { name: "Jump to latest" }));
  });

  it("gives Back to top its own slot beside Jump to latest, so neither moves the other", () => {
    const { container } = render(
      <ComposerDock
        className="bottom-full"
        jump={<JumpToLatestButton key="jump" onClick={() => {}} label="Jump to latest" />}
        top={<BackToTopButton key="top" onClick={() => {}} label="Back to top" />}
      />,
    );

    const dock = container.querySelector<HTMLElement>("[data-composer-dock]")!;
    const jump = screen.getByRole("button", { name: "Jump to latest" });
    const top = screen.getByRole("button", { name: "Back to top" });
    expect(dock).toContainElement(jump);
    expect(dock).toContainElement(top);

    // Both pinned, one 2.5rem button plus a 0.5rem gap apart: a slot that
    // stays put whether or not the neighbour is rendered.
    expect(jump).toHaveClass("size-10");
    expect(top).toHaveClass("size-10");
    expect(jump.parentElement).toHaveClass("absolute", "right-0");
    expect(top.parentElement).toHaveClass("absolute", "right-12");
  });
});
