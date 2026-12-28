import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../../test/i18n";
import { maxSiblingStage, stageOptions, StagePicker } from "./stage-picker";

afterEach(cleanup);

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

const defaults = [1, 2, 3, 4, 5, 6, 7, 8, 9, 10];

describe("stageOptions", () => {
  it("offers ten stages by default and keeps ordinary stages contiguous", () => {
    expect(stageOptions(null)).toEqual(defaults);
    expect(stageOptions(1, 5)).toEqual(defaults);
    expect(stageOptions(10)).toEqual([...defaults, 11]);
    expect(stageOptions(null, 25)).toEqual(Array.from({ length: 26 }, (_, i) => i + 1));
    expect(stageOptions(null, 100)).toHaveLength(101);
    expect(stageOptions(null, 101)).toEqual([...defaults, 101, 102]);
  });

  it("keeps sparse current, highest and next stages without expanding the gaps", () => {
    expect(stageOptions(null, 3_000_001)).toEqual([...defaults, 3_000_001, 3_000_002]);
    expect(stageOptions(21, 3_000_001)).toEqual([...defaults, 21, 3_000_001, 3_000_002]);
    expect(stageOptions(3_000_001)).toEqual([...defaults, 3_000_001, 3_000_002]);
  });

  it("never suggests a stage above the int32 limit", () => {
    const max = 2_147_483_647;
    expect(stageOptions(null, max - 1)).toEqual([...defaults, max - 1, max]);
    expect(stageOptions(max, max)).toEqual([...defaults, max]);
  });
});

describe("StagePicker", () => {
  function setup(maxStage = 0) {
    const onUpdate = vi.fn();
    renderWithI18n(<StagePicker stage={null} maxStage={maxStage} onUpdate={onUpdate} defaultOpen />);
    const dialog = within(screen.getByRole("dialog"));
    const input = dialog.getByRole("textbox");
    const search = (value: string) => fireEvent.change(input, { target: { value } });
    const enter = () => fireEvent.keyDown(input, { key: "Enter" });
    return { dialog, search, enter, onUpdate };
  }

  it("selects an unlisted stage on Enter and resets the search on reopen", async () => {
    const { search, enter, onUpdate } = setup(3_000_001);
    search("21");
    enter();
    expect(onUpdate).toHaveBeenCalledWith({ stage: 21 });
    fireEvent.click(await screen.findByRole("button", { name: "No stage" }));
    expect(await screen.findByRole("textbox")).toHaveValue("");
    expect(screen.getByText("Stage 3000002")).toBeInTheDocument();
  });

  it("shows an exact match once and prioritizes it over prefix matches", () => {
    const { dialog, search, enter, onUpdate } = setup(25);
    search("2");
    expect(dialog.getByText("Stage 2")).toBeInTheDocument();
    expect(dialog.getByText("Stage 21")).toBeInTheDocument();
    expect(dialog.queryByText("Stage 12")).toBeNull();
    enter();
    expect(onUpdate).toHaveBeenCalledWith({ stage: 2 });
  });

  it("rejects invalid input without clearing the stage and allows clicking the upper bound", () => {
    const { dialog, search, enter, onUpdate } = setup();
    for (const value of ["0", "-2", "1.5", "1e3", "4x", "2147483648"]) {
      search(value);
      expect(dialog.getByRole("status")).toHaveTextContent("2147483647");
      enter();
      expect(onUpdate).not.toHaveBeenCalled();
    }
    search("2147483647");
    fireEvent.click(dialog.getByText("Stage 2147483647"));
    expect(onUpdate).toHaveBeenCalledWith({ stage: 2_147_483_647 });
  });
});
