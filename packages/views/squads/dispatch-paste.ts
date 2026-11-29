// Parsing for the squad dispatch panel's bulk paste. Lines become sub-issue
// titles; Markdown task-list markers and common bullet prefixes are stripped
// so a plan pasted straight from a document lands as clean rows. Checked
// ("- [x]") lines are kept too — the leader pastes the plan they want built,
// and anything already done can be closed after creation.

export interface ParsedDispatchLine {
  title: string;
}

const LIST_PREFIX = /^\s*(?:[-*+]|\d+[.)])\s+/;
const TASK_PREFIX = /^\s*[-*+]\s+\[( |x|X)\]\s*/;

export function parseDispatchPaste(text: string): ParsedDispatchLine[] {
  const rows: ParsedDispatchLine[] = [];
  for (const rawLine of text.split(/\r?\n/)) {
    let title = rawLine;
    title = title.replace(TASK_PREFIX, "");
    title = title.replace(LIST_PREFIX, "");
    title = title.trim();
    if (title.length === 0) continue;
    rows.push({ title });
  }
  return rows;
}
