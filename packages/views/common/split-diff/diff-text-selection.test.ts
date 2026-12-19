import { afterEach, describe, expect, it } from "vitest";
import { readDiffTextSelection } from "./diff-text-selection";
import { diffRangeAnchor, type DiffLineSlot } from "./diff-line-selection";

// Native Range mapping without mounting components: partial character quotes
// must still use whole lines, and clamping must match the gutter contract.
const slots: DiffLineSlot[] = [
  { key: "before:1", side: "before", line: 1, itemIndex: 0, hunk: 0, text: "old one", kind: "remove" },
  { key: "after:1", side: "after", line: 1, itemIndex: 0, hunk: 0, text: "new one", kind: "add" },
  { key: "before:2", side: "before", line: 2, itemIndex: 1, hunk: 0, text: "old two", kind: "remove" },
  { key: "after:2", side: "after", line: 2, itemIndex: 1, hunk: 0, text: "new two", kind: "add" },
  { key: "after:10", side: "after", line: 10, itemIndex: 3, hunk: 1, text: "last", kind: "add" },
];

function fixture() {
  const container = document.createElement("div");
  for (const slot of slots) {
    const row = document.createElement("div");
    row.dataset.changeDiffSide = slot.side;
    const gutter = document.createElement("button");
    gutter.dataset.changeDiffLine = String(slot.line);
    gutter.textContent = String(slot.line);
    const code = document.createElement("pre");
    code.textContent = slot.text;
    row.append(gutter, code);
    container.append(row);
  }
  document.body.append(container);
  const node = (index: number) => container.children[index]!.querySelector("pre")!.firstChild!;
  const select = (a: number, start: number, b: number, end: number) =>
    document.getSelection()!.setBaseAndExtent(node(a), start, node(b), end);
  return { container, select };
}

afterEach(() => { document.getSelection()?.removeAllRanges(); document.body.replaceChildren(); });

describe("native diff selection", () => {
  it("turns a partial character selection into one whole line without changing the native selection", () => {
    const { container, select } = fixture();
    select(1, 2, 1, 5);
    const result = readDiffTextSelection(container, slots, "split")!;
    expect(diffRangeAnchor(result.lines)).toMatchObject({ after: [1, 1], quote: "new one" });
    expect(document.getSelection()?.toString()).toBe("w o");
  });

  it("clamps cross-side selection to the starting side", () => {
    const { container, select } = fixture();
    select(0, 1, 3, 3);
    const result = readDiffTextSelection(container, slots, "split")!;
    expect(diffRangeAnchor(result.lines)).toMatchObject({ before: [1, 2], quote: "old one\nold two" });
    expect(result.range).toEqual({ anchor: "before:1", focus: "before:2" });
  });

  it("clamps to the starting hunk while keeping native endpoints pinned", () => {
    const { container, select } = fixture();
    select(1, 2, 4, 2);
    const result = readDiffTextSelection(container, slots, "split")!;
    expect(result.range).toEqual({ anchor: "after:1", focus: "after:2" });
    expect(result.itemRange).toEqual([0, 3]);
  });

  it("preserves a reverse selection's starting hunk", () => {
    const { container, select } = fixture();
    select(4, 2, 1, 2);
    expect(readDiffTextSelection(container, slots, "split")?.range)
      .toEqual({ anchor: "after:10", focus: "after:10" });
  });

  it("clamps a padding endpoint to a real line and pins the padding node too", () => {
    const { container } = fixture();
    const padding = document.createElement("div");
    padding.dataset.diffItemIndex = "2";
    padding.dataset.changeDiffSide = "after";
    padding.dataset.changeDiffKind = "empty";
    padding.append(document.createElement("pre"));
    container.insertBefore(padding, container.lastChild);
    const start = container.children[1]!.querySelector("pre")!.firstChild!;
    document.getSelection()!.setBaseAndExtent(start, 2, padding.firstChild!, 0);
    const result = readDiffTextSelection(container, slots, "split")!;
    expect(result.range).toEqual({ anchor: "after:1", focus: "after:2" });
    expect(result.itemRange).toEqual([0, 2]);
  });

  it.each([false, true])("excludes an end boundary at column zero (reverse: %s)", (reverse) => {
    const { container, select } = fixture();
    if (reverse) select(3, 0, 1, 2);
    else select(1, 2, 3, 0);
    expect(readDiffTextSelection(container, slots, "split")?.lines.map((line) => line.key)).toEqual(["after:1"]);
  });

  it("allows unified removed and added lines using the existing quote order", () => {
    const { container, select } = fixture();
    select(0, 2, 3, 3);
    expect(diffRangeAnchor(readDiffTextSelection(container, slots, "unified")!.lines)?.quote)
      .toBe("old one\nnew one\nold two\nnew two");
  });

  it("does not offer an entry for a collapsed selection or another file", () => {
    const { container, select } = fixture();
    select(1, 2, 1, 2);
    expect(readDiffTextSelection(container, slots, "split")).toBeNull();
    select(1, 2, 3, 2);
    expect(readDiffTextSelection(document.createElement("div"), slots, "split")).toBeNull();
  });
});
