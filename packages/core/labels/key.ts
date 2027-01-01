import type { Label } from "../types";

// Mirror internal/issuelabel. The trailing :: distinguishes a live key
// filter from an exact label UUID, including in persisted views.
export function issueLabelKey(name: string): string {
  const match = /^([^:,\s\u0085]+)::[^:\s\u0085][^:]*$/.exec(name);
  return match ? match[1]!.replace(/[A-Z]/g, (c) => c.toLowerCase()) + "::" : "";
}

export function groupIssueLabels(labels: readonly Label[]) {
  const groups = new Map<string, Label[]>([["", []]]);
  for (const label of labels) {
    const key = issueLabelKey(label.name);
    const group = groups.get(key);
    if (group) group.push(label);
    else groups.set(key, [label]);
  }
  return [...groups].filter(([, rows]) => rows.length > 0);
}

export function addIssueLabel(labels: readonly Label[], next: Label) {
  const key = issueLabelKey(next.name);
  return [
    ...labels.filter((l) => l.id !== next.id && (!key || issueLabelKey(l.name) !== key)),
    next,
  ];
}

export function addDraftLabel(ids: string[], catalog: readonly Label[], next: Label) {
  const key = issueLabelKey(next.name);
  const replaced = new Set(
    key ? catalog.filter((l) => issueLabelKey(l.name) === key).map((l) => l.id) : [],
  );
  return [...ids.filter((id) => id !== next.id && !replaced.has(id)), next.id];
}

export function matchesIssueLabel(label: Label, filters: readonly string[]) {
  if (filters.includes(label.id)) return true;
  const key = issueLabelKey(label.name);
  return !!key && filters.some((f) => f.endsWith("::") && issueLabelKey(f + "x") === key);
}
