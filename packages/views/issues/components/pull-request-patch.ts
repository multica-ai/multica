import { highlightToLines, languageForPath } from "../../common/task-transcript/diff-highlight";
import { parseUnifiedDiff, type DiffLine } from "../../editor/utils/parse-diff";

export interface PatchLine extends DiffLine {
  html?: string;
}

export interface PatchRow {
  left?: PatchLine;
  right?: PatchLine;
  hunk?: { header: string; text: string };
}

export function parsePatch(patch: string, filename: string) {
  const lines: PatchLine[] = parseUnifiedDiff(patch).files[0]?.lines ?? [];
  const language = languageForPath(filename);
  // Bound grammar work independently of how many rows fit on screen.
  if (language && patch.length <= 48_000 && lines.length <= 1_500) {
    for (const side of ["oldLine", "newLine"] as const) {
      const code = lines.filter((line) => line[side] !== null);
      const html = highlightToLines(code.map((line) => line.content).join("\n"), language);
      code.forEach((line, index) => {
        if (html?.[index]) line.html = html[index];
      });
    }
  }
  return lines;
}

function patchText(line: PatchLine) {
  const prefix = { add: "+", del: "-", context: " ", hunk: "", meta: "" };
  return prefix[line.kind] + line.content;
}

/** Align each run of deletions with the additions that immediately follow it.
 * Hunk text always uses the original order, even with hidden context. */
export function patchRows(lines: PatchLine[], split: boolean, context: boolean) {
  const rows: PatchRow[] = [];
  for (let i = 0; i < lines.length;) {
    const line = lines[i]!;
    if (line.kind === "hunk") {
      let end = i + 1;
      while (end < lines.length && lines[end]?.kind !== "hunk") end++;
      rows.push({ hunk: { header: line.content, text: lines.slice(i, end).map(patchText).join("\n") } });
    } else if (split && (line.kind === "del" || line.kind === "add")) {
      const start = i;
      while (lines[i]?.kind === "del") i++;
      const middle = i;
      while (lines[i]?.kind === "add") i++;
      for (let n = 0; n < Math.max(middle - start, i - middle); n++) {
        rows.push({
          left: start + n < middle ? lines[start + n] : undefined,
          right: middle + n < i ? lines[middle + n] : undefined,
        });
      }
      continue;
    } else if (context || line.kind !== "context") {
      rows.push({ left: line, right: split ? line : undefined });
    }
    i++;
  }
  return rows;
}
