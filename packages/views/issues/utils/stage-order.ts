import type { Issue } from "@multica/core/types";

type Child = Pick<Issue, "id" | "parent_issue_id" | "stage">;

export function orderedStageParents(issues: Child[]): string[] {
  const seen = new Set<string>();
  const parents = new Set<string>();
  for (const { parent_issue_id: parent, stage } of issues) {
    if (!parent || stage == null) continue;
    const key = `${parent}:${stage}`;
    if (seen.has(key)) parents.add(parent);
    seen.add(key);
  }
  return [...parents].sort();
}

// Project onto the existing slots in each column *after* combining pages.
// Server cursors, filters, other cards and manual column moves stay intact.
export function applyStageOrder(columns: Record<string, string[]>, issues: Child[], order: string[]) {
  const byId = new Map(issues.map((issue) => [issue.id, issue]));
  const rank = new Map(order.map((id, index) => [id, index]));
  for (const ids of Object.values(columns)) {
    const slots = new Map<string, number[]>();
    ids.forEach((id, index) => {
      const issue = byId.get(id);
      if (!issue?.parent_issue_id || issue.stage == null || !rank.has(id)) return;
      const key = `${issue.parent_issue_id}:${issue.stage}`;
      const group = slots.get(key);
      if (group) group.push(index);
      else slots.set(key, [index]);
    });
    for (const group of slots.values()) {
      if (group.length < 2) continue;
      const sorted = group.map((index) => ids[index]!).sort((a, b) => rank.get(a)! - rank.get(b)!);
      group.forEach((slot, index) => { ids[slot] = sorted[index]!; });
    }
  }
}
