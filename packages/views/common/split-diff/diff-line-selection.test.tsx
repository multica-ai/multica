// @vitest-environment jsdom

import { act, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { GitHubSplitDiff, type DiffLineSelection } from "./github-split-diff";
import {
  diffLineSlots,
  diffRangeAnchor,
  findDiffRange,
  resolveDiffRange,
  type DiffLineRange,
} from "./diff-line-selection";
import { buildSplitDiff, collapseUnchangedRows, type DiffViewItem } from "./split-diff-model";

// Two hunks: lines 2-3 change, lines 4-12 are unchanged (collapsed between),
// line 13 changes.
const before = ["a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k", "l", "m"].join("\n") + "\n";
const after = ["a", "B", "C2", "d", "e", "f", "g", "h", "i", "j", "k", "l", "M", "n"].join("\n") + "\n";
const items = collapseUnchangedRows(buildSplitDiff(before, after));

describe("diff line slots and ranges", () => {
  it("keeps a range inside its anchor's hunk", () => {
    const slots = diffLineSlots(items, "unified");
    const lines = resolveDiffRange(slots, "unified", { anchor: "after:2", focus: "after:13" });
    expect(lines.length).toBeGreaterThan(0);
    expect(lines.every((slot) => slot.hunk === lines[0]!.hunk)).toBe(true);
    expect(lines.map((slot) => slot.key)).not.toContain("after:13");
  });

  it("keeps a split-view range on its anchor's side", () => {
    const slots = diffLineSlots(items, "split");
    const lines = resolveDiffRange(slots, "split", { anchor: "before:2", focus: "after:3" });
    expect(lines.map((slot) => slot.side)).toEqual(lines.map(() => "before"));
  });

  it("lets a unified range span removed and added lines", () => {
    const slots = diffLineSlots(items, "unified");
    const lines = resolveDiffRange(slots, "unified", { anchor: "before:2", focus: "after:3" });
    const anchor = diffRangeAnchor(lines)!;
    expect(anchor.before).toEqual([2, 3]);
    expect(anchor.after).toEqual([2, 3]);
    expect(anchor.start).toEqual({ side: "before", line: 2 });
    expect(anchor.end).toEqual({ side: "after", line: 3 });
    // Unified draws each changed row's removed line, then its added line.
    expect(anchor.quote).toBe("b\nB\nc\nC2");
  });

  it("finds a stored range again, or reports it gone", () => {
    const slots = diffLineSlots(items, "unified");
    expect(findDiffRange(slots, { after: [2, 3] })?.map((s) => s.key)).toEqual(["after:2", "after:3"]);
    expect(findDiffRange(diffLineSlots(items, "split"), { before: [2, 3], after: [2, 3] })?.map((s) => s.key))
      .toEqual(["before:2", "after:2", "before:3", "after:3"]);
    expect(findDiffRange(slots, { after: [13, 99] })).toBeNull();
  });
});

function Harness({
  mode = "unified",
  disabledReason,
  onCommit = () => {},
  onCancel,
  items: drawn = items,
}: {
  mode?: "split" | "unified";
  disabledReason?: string;
  onCommit?: (range: DiffLineRange) => void;
  onCancel?: () => void;
  items?: DiffViewItem[];
}) {
  const [range, setRange] = useState<DiffLineRange | null>(null);
  const selection: DiffLineSelection = {
    range,
    onRangeChange: setRange,
    onCommit,
    onCancel,
    disabledReason,
    lineLabel: (side, line) => `Annotate ${side === "after" ? "new" : "old"} line ${line}`,
  };
  return (
    <>
      <output data-testid="range">{range ? `${range.anchor}..${range.focus}` : ""}</output>
      <GitHubSplitDiff
        items={drawn}
        mode={mode}
        virtualize={false}
        expandUnchangedLabel={(count) => `Show ${count}`}
        onExpandCollapse={() => {}}
        lineSelection={selection}
      />
    </>
  );
}

const line = (side: "old" | "new", n: number) => screen.getByRole("button", { name: `Annotate ${side} line ${n}` });

describe("GitHubSplitDiff line selection", () => {
  it("draws exactly what it did before when no selection is passed", () => {
    const { container } = render(
      <GitHubSplitDiff items={items} mode="unified" virtualize={false} expandUnchangedLabel={(c) => `Show ${c}`} onExpandCollapse={() => {}} />,
    );
    expect(container.querySelector("[data-diff-line-key]")).toBeNull();
    expect(container.querySelectorAll("[data-change-diff-line]").length).toBeGreaterThan(0);
    for (const gutter of container.querySelectorAll("[data-change-diff-line]")) {
      expect(gutter.tagName).toBe("SPAN");
      expect(gutter).not.toHaveAttribute("tabindex");
    }
    expect(container.querySelectorAll("button")).toHaveLength(1); // the collapsed-lines bar only
  });

  it("selects one line on click and commits on release", () => {
    const onCommit = vi.fn();
    render(<Harness onCommit={onCommit} />);
    fireEvent.pointerDown(line("new", 2), { button: 0 });
    fireEvent.pointerUp(document);
    expect(screen.getByTestId("range")).toHaveTextContent("after:2..after:2");
    expect(onCommit).toHaveBeenCalledWith({ anchor: "after:2", focus: "after:2" });
    expect(line("new", 2)).toHaveAttribute("aria-pressed", "true");
  });

  it("extends a range by dragging along the line numbers and by Shift+click", () => {
    const onCommit = vi.fn();
    render(<Harness onCommit={onCommit} />);
    fireEvent.pointerDown(line("old", 2), { button: 0 });
    fireEvent.pointerEnter(line("new", 2));
    fireEvent.pointerUp(document);
    expect(onCommit).toHaveBeenLastCalledWith({ anchor: "before:2", focus: "after:2" });
    fireEvent.pointerDown(line("new", 3), { button: 0, shiftKey: true });
    fireEvent.pointerUp(document);
    expect(screen.getByTestId("range")).toHaveTextContent("before:2..after:3");
  });

  it("is one tab stop per file; arrows move, Shift extends, Enter commits and Esc cancels", () => {
    const onCommit = vi.fn();
    const onCancel = vi.fn();
    render(<Harness mode="split" onCommit={onCommit} onCancel={onCancel} />);
    const stops = screen.getAllByRole("button", { name: /^Annotate/ }).filter((b) => b.tabIndex === 0);
    expect(stops).toHaveLength(1);
    act(() => stops[0]!.focus());
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(line("old", 2));
    fireEvent.keyDown(document.activeElement!, { key: "ArrowDown", shiftKey: true });
    expect(screen.getByTestId("range")).toHaveTextContent("before:2..before:3");
    fireEvent.keyDown(document.activeElement!, { key: "Enter" });
    expect(onCommit).toHaveBeenCalledWith({ anchor: "before:2", focus: "before:3" });
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    expect(screen.getByTestId("range")).toHaveTextContent("");
    expect(onCancel).toHaveBeenCalled();
  });

  it("keeps a split-view selection on one side", () => {
    render(<Harness mode="split" />);
    fireEvent.pointerDown(line("old", 2), { button: 0 });
    fireEvent.pointerEnter(line("new", 3));
    fireEvent.pointerUp(document);
    expect(line("new", 3)).toHaveAttribute("aria-pressed", "false");
    expect(line("old", 2)).toHaveAttribute("aria-pressed", "true");
  });

  it("shows the affordance but picks nothing at the annotation limit", () => {
    const onCommit = vi.fn();
    render(<Harness disabledReason="You can add up to 20 annotations." onCommit={onCommit} />);
    const target = line("new", 2);
    expect(target).toHaveAttribute("aria-disabled", "true");
    expect(target).toHaveAttribute("title", "You can add up to 20 annotations.");
    fireEvent.pointerDown(target, { button: 0 });
    fireEvent.pointerUp(document);
    expect(onCommit).not.toHaveBeenCalled();
  });
});
