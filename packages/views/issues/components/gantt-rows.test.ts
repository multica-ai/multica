// @vitest-environment node

import { describe, expect, it } from "vitest";
import type { Issue } from "@multica/core/types";
import { ganttGroups, ganttRows } from "./gantt-rows";

function issue(id: string, parent: string | null = null, project = "p"): Issue {
  return { id, workspace_id: "w", project_id: project, parent_issue_id: parent } as Issue;
}

function outline(issues: Issue[], ...collapsed: string[]) {
  return ganttGroups(ganttRows(issues), new Set(collapsed))
    .flatMap((group) => group.hidden ? [] : group.rows)
    .map(({ issue, depth, childCount }) => [issue.id, depth, childCount]);
}

describe("ganttRows", () => {
  it("keeps root and sibling order, including children sorted before their parents", () => {
    const rows = [issue("c", "a"), issue("z"), issue("d", "c"), issue("b", "a"), issue("a")];
    expect(outline(rows)).toEqual([
      ["z", 0, 0], ["a", 0, 2], ["c", 1, 1], ["d", 2, 0], ["b", 1, 0],
    ]);
    expect(outline(rows, "c")).toEqual([
      ["z", 0, 0], ["a", 0, 2], ["c", 1, 1], ["b", 1, 0],
    ]);
    expect(outline(rows, "c", "a")).toEqual([["z", 0, 0], ["a", 0, 2]]);
  });

  it("never joins through a missing, filtered or out-of-scope parent", () => {
    expect(outline([
      issue("orphan", "gone"), issue("child", "orphan"),
      issue("other", "a", "q"), { ...issue("foreign", "a"), workspace_id: "v" },
      issue("a"),
    ], "gone", "a")).toEqual([
      ["orphan", 0, 1], ["child", 1, 0], ["other", 0, 0], ["foreign", 0, 0], ["a", 0, 0],
    ]);
  });

  it("breaks cycles without losing branches and keeps the first copy of each ID", () => {
    const rows = [
      issue("leaf", "b"), issue("a", "c"), issue("b", "a"), issue("c", "b"),
      issue("self", "self"), issue("leaf", "c"), issue("a"),
    ];
    expect(outline(rows)).toEqual([
      ["a", 0, 0], ["b", 0, 1], ["leaf", 1, 0], ["c", 0, 0], ["self", 0, 0],
    ]);
    expect(outline(rows, "b")).toEqual([
      ["a", 0, 0], ["b", 0, 1], ["c", 0, 0], ["self", 0, 0],
    ]);
  });

  it("walks a long reversed chain and a wide branch with linear parent reads", () => {
    const size = 20_000;
    let reads = 0;
    const issues = Array.from({ length: size }, (_, index) => ({
      ...issue(String(index)),
      get parent_issue_id() {
        reads++;
        return index === 0 ? null : String(index - 1);
      },
    })).reverse();
    const rows = ganttRows(issues);
    expect(rows).toHaveLength(size);
    expect(ganttGroups(rows, new Set(["1"])).at(-1)).toMatchObject({ depth: size - 1, hidden: true });
    expect(reads).toBeLessThanOrEqual(size * 2);
    const wide = Array.from({ length: size }, (_, i) => issue(String(i), "root"));
    const siblings = ganttRows([...wide, issue("root")]);
    expect(ganttGroups(siblings, new Set())).toHaveLength(2);
    expect(siblings[0]?.childCount).toBe(size);
    expect(siblings.at(-1)?.issue).toBe(wide.at(-1));
  });
});
