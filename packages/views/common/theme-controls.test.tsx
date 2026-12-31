// @vitest-environment jsdom
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import { ClearablePillButton, PillButton } from "./pill-button";
import { SegmentedToggle } from "./segmented-toggle";

describe("theme control anchors", () => {
  it("marks the visible pill once even when a picker supplies its own slot", () => {
    const { container } = render(
      <TooltipProvider>
        <PillButton data-slot="popover-trigger">Priority</PillButton>
        <ClearablePillButton onClear={vi.fn()} clearLabel="Clear project">
          Project
        </ClearablePillButton>
      </TooltipProvider>,
    );

    const pills = container.querySelectorAll('[data-mc="pill-button"]');
    expect(pills).toHaveLength(2);
    expect(pills[0]).toBe(screen.getByRole("button", { name: "Priority" }));
    expect(pills[0]).toHaveAttribute("data-slot", "popover-trigger");
    expect(pills[1]).toContainElement(screen.getByRole("button", { name: "Project" }));
    expect(pills[1]).toContainElement(screen.getByRole("button", { name: "Clear project" }));
  });

  it("anchors the track separately from the moving selection", () => {
    const options = [["a", "First"], ["b", "Second"]] as const;
    const toggle = (value: "a" | "b") => (
      <SegmentedToggle value={value} options={options} onChange={vi.fn()} />
    );
    const { container, rerender } = render(toggle("a"));
    const indicator = '[data-mc="segmented-toggle"] [data-mc="segmented-toggle-indicator"]';
    expect(screen.getByRole("button", { name: "First" })).toContainElement(container.querySelector(indicator));
    rerender(toggle("b"));
    expect(container.querySelectorAll(indicator)).toHaveLength(1);
    expect(screen.getByRole("button", { name: "Second" })).toContainElement(container.querySelector(indicator));
  });
});
