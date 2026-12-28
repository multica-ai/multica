import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ClearablePillButton, PillButton } from "./pill-button";
import { SegmentedToggle } from "./segmented-toggle";

afterEach(cleanup);

describe("single-line shared controls", () => {
  it("keeps PillButton and ClearablePillButton labels on one line without vertical clipping", () => {
    render(
      <>
        <PillButton>Priority</PillButton>
        <ClearablePillButton onClear={vi.fn()} clearLabel="Clear project">
          <span>Project alpha</span>
        </ClearablePillButton>
      </>,
    );

    const pills = document.querySelectorAll("[data-mc='pill-button']");
    expect(pills).toHaveLength(2);
    for (const pill of pills) {
      const cls = (pill.getAttribute("class") ?? "").split(/\s+/);
      expect(cls).toContain("whitespace-nowrap");
      expect(cls).toContain("min-w-0");
      expect(cls).toContain("overflow-hidden");
    }
  });

  it("keeps SegmentedToggle options single-line and supports natural widths for variable-length filter strips", () => {
    const onChange = vi.fn();
    const { rerender } = render(
      <SegmentedToggle
        value="all"
        onChange={onChange}
        options={[
          ["all", "All"],
          ["docs", "Documents"],
        ]}
      />,
    );

    const gridGroup = document.querySelector("[data-mc='segmented-toggle']");
    expect(gridGroup?.getAttribute("class")).toContain("grid");
    expect(gridGroup?.getAttribute("class")).toContain("auto-cols-fr");
    for (const btn of screen.getAllByRole("button")) {
      expect(btn.getAttribute("class")).toContain("whitespace-nowrap");
      expect(btn.getAttribute("class")).toContain("shrink-0");
    }

    rerender(
      <SegmentedToggle
        value="all"
        onChange={onChange}
        equalWidth={false}
        options={[
          ["all", "Tout 1"],
          ["docs", "Documents 0"],
          ["videos", "Vidéos 0"],
        ]}
      />,
    );

    const flexGroup = document.querySelector("[data-mc='segmented-toggle']");
    expect(flexGroup?.getAttribute("class")).toContain("inline-flex");
    expect(flexGroup?.getAttribute("class")).not.toContain("auto-cols-fr");
  });
});
