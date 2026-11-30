// @vitest-environment jsdom

import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { renderWithI18n } from "../../../test/i18n";
import { CONTIGUOUS_STAGE_CAP, maxSiblingStage, stageOptions, StagePicker } from "./stage-picker";

describe("maxSiblingStage", () => {
  it("returns 0 when nothing is staged", () => {
    expect(maxSiblingStage([])).toBe(0);
    expect(maxSiblingStage([{ stage: null }, { stage: null }])).toBe(0);
  });

  it("returns the highest assigned stage, ignoring unstaged children", () => {
    expect(
      maxSiblingStage([{ stage: 1 }, { stage: 5 }, { stage: null }, { stage: 3 }]),
    ).toBe(5);
  });
});

describe("stageOptions", () => {
  it("floors at Stage 1–3 when nothing higher exists", () => {
    expect(stageOptions(null, 0)).toEqual([1, 2, 3]);
    expect(stageOptions(1, 0)).toEqual([1, 2, 3]);
  });

  // The regression Elon flagged: a parent already has a Stage 5 child, so the
  // picker must keep Stage 5 selectable and offer a new Stage 6 — not floor at 3.
  it("extends one beyond the highest sibling stage", () => {
    expect(stageOptions(null, 5)).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it("extends one beyond the current stage even without siblings", () => {
    expect(stageOptions(5, 0)).toEqual([1, 2, 3, 4, 5, 6]);
  });

  it("keeps a contiguous list when the next stage is at the cap", () => {
    expect(stageOptions(CONTIGUOUS_STAGE_CAP - 1, 0)).toEqual(
      Array.from({ length: CONTIGUOUS_STAGE_CAP }, (_, i) => i + 1),
    );
    expect(stageOptions(CONTIGUOUS_STAGE_CAP, 0)).toEqual(
      Array.from({ length: CONTIGUOUS_STAGE_CAP + 1 }, (_, i) => i + 1),
    );
  });

  it("does not allocate a contiguous list up to a large sparse stage", () => {
    const options = stageOptions(3_000_001, 0);
    expect(options).toEqual([
      ...Array.from({ length: CONTIGUOUS_STAGE_CAP }, (_, i) => i + 1),
      3_000_001,
      3_000_002,
    ]);
    expect(options).toHaveLength(CONTIGUOUS_STAGE_CAP + 2);
  });

  it("keeps a large sibling stage selectable and offers one beyond it", () => {
    expect(stageOptions(null, 3_000_001)).toEqual([
      ...Array.from({ length: CONTIGUOUS_STAGE_CAP }, (_, i) => i + 1),
      3_000_001,
      3_000_002,
    ]);
  });

  it("includes both a sparse current stage and a higher sibling max", () => {
    expect(stageOptions(25, 30)).toEqual([
      ...Array.from({ length: CONTIGUOUS_STAGE_CAP }, (_, i) => i + 1),
      25,
      30,
      31,
    ]);
  });

  it("ignores non-finite or non-positive inputs instead of expanding", () => {
    expect(stageOptions(Number.NaN, 0)).toEqual([1, 2, 3]);
    expect(stageOptions(Number.POSITIVE_INFINITY, 0)).toEqual([1, 2, 3]);
    expect(stageOptions(-5, 0)).toEqual([1, 2, 3]);
  });
});

function pickerItems(): string[] {
  return Array.from(document.querySelectorAll("[data-picker-item]")).map(
    (el) => (el.textContent ?? "").trim(),
  );
}

describe("StagePicker", () => {
  it("does not render option rows while the popover is closed", () => {
    renderWithI18n(<StagePicker stage={3_000_001} onUpdate={() => {}} />);

    expect(screen.getByText("Stage 3000001")).toBeInTheDocument();
    expect(pickerItems()).toEqual([]);
  });

  it("renders a bounded list that still includes a large current stage when open", () => {
    renderWithI18n(
      <StagePicker stage={3_000_001} onUpdate={() => {}} open onOpenChange={() => {}} />,
    );

    const items = pickerItems();
    expect(items[0]).toBe("No stage");
    expect(items).toContain("Stage 1");
    expect(items).toContain(`Stage ${CONTIGUOUS_STAGE_CAP}`);
    expect(items).toContain("Stage 3000001");
    expect(items).toContain("Stage 3000002");
    expect(items).not.toContain("Stage 21");
    expect(items).toHaveLength(CONTIGUOUS_STAGE_CAP + 3);
  });

  it("commits a selected stage from the open list", async () => {
    const onUpdate = vi.fn();
    const user = userEvent.setup();
    renderWithI18n(
      <StagePicker stage={3_000_001} onUpdate={onUpdate} open onOpenChange={() => {}} />,
    );

    await user.click(screen.getByRole("button", { name: "Stage 1" }));
    expect(onUpdate).toHaveBeenCalledWith({ stage: 1 });
  });
});
