// @vitest-environment node
import { describe, expect, it } from "vitest";
import { applyStageOrder, orderedStageParents } from "./stage-order";

const row = (id: string, parent = "p", stage: number | null = 1) =>
  ({ id, parent_issue_id: parent, stage });

describe("board stage order", () => {
  it("fills only visible sibling slots as filtered pages arrive", () => {
    const order = ["d", "a", "hidden", "c", "b", "f", "e"];
    const first = [row("b"), row("e", "q"), row("other", "p", 2), row("a"), row("d")];
    const columns = { todo: ["b", "e", "other", "a"], backlog: ["d"] };
    applyStageOrder(columns, first, order);
    expect(columns.todo).toEqual(["a", "e", "other", "b"]);
    columns.todo.push("c", "free", "f");
    applyStageOrder(columns, [...first, row("c"), row("free", "p", null), row("f", "q")], order);
    expect(columns).toEqual({ todo: ["a", "f", "other", "c", "b", "free", "e"], backlog: ["d"] });
  });

  it("skips singleton stages and unstaged rows and preserves legacy server order", () => {
    const rows = [row("b"), row("a"), row("s", "q", 2), row("t", "q", 3), row("u", "q", null)];
    expect(orderedStageParents(rows)).toEqual(["p"]);
    const columns = { todo: ["b", "s", "a"] };
    applyStageOrder(columns, rows, []);
    expect(columns.todo).toEqual(["b", "s", "a"]);
  });
});
