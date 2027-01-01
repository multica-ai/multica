import type { ReactNode } from "react";
import type { Label } from "@multica/core/types";
import { groupIssueLabels } from "@multica/core/labels/key";

export function LabelGroups({
  labels, scope = "issue", children,
}: {
  labels: Label[];
  scope?: "issue" | "skill";
  children: (label: Label) => ReactNode;
}) {
  if (scope === "skill") return labels.map(children);
  return groupIssueLabels(labels).flatMap(([key, group]) => [
    key && (
      <div key={key} className="truncate px-2 pt-2 pb-1 text-caption font-medium text-muted-foreground">
        {key}
      </div>
    ),
    ...group.map(children),
  ]);
}
