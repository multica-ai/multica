/**
 * Detects whether a markdown message contains at least one active explicit
 * skill link (`[/label](slash://skill/<id>)` or `[$label](slash://skill/<id>)`)
 * outside fenced code blocks, inline code spans, and blockquotes.
 *
 * Mirrors the server's Goldmark AST check (`util.HasActiveSkillRef`) so the
 * composer's steering/queue preview matches actual server dispatch semantics.
 */
const ACTIVE_SKILL_LINK_RE = /(?<!!)\[[/$](?:\\.|[^\]\\])+\]\(slash:\/\/skill\/[^)]+\)/;

/**
 * Strips fenced code blocks, blockquote lines, and inline code spans while
 * keeping ordinary markdown prose intact.
 */
function stripInactiveSkillContexts(markdown: string): string {
  const lines = markdown.split(/\r?\n/);
  const kept: string[] = [];
  let fenceChar: "`" | "~" | null = null;
  let fenceLen = 0;

  for (const line of lines) {
    if (fenceChar !== null) {
      const closeMatch = line.match(/^\s{0,3}(`{3,}|~{3,})\s*$/);
      if (closeMatch && closeMatch[1]![0] === fenceChar && closeMatch[1]!.length >= fenceLen) {
        fenceChar = null;
        fenceLen = 0;
      }
      continue;
    }

    const openMatch = line.match(/^\s{0,3}(`{3,}|~{3,})/);
    if (openMatch) {
      const marker = openMatch[1]!;
      if (marker[0] === "`" && line.slice(openMatch[0].length).includes("`")) {
        // Not a fenced code block (backticks in info string); treat as normal line.
      } else {
        fenceChar = marker[0] as "`" | "~";
        fenceLen = marker.length;
        continue;
      }
    }

    // Blockquote lines (up to 3 leading spaces before `>`) are inactive.
    if (/^\s{0,3}>/.test(line)) {
      continue;
    }

    kept.push(line);
  }

  // Strip inline code spans (`...`, ``...``, etc.) across the remaining text.
  const joined = kept.join("\n");
  let out = "";
  let i = 0;
  while (i < joined.length) {
    if (joined[i] === "`") {
      let ticks = 1;
      while (i + ticks < joined.length && joined[i + ticks] === "`") {
        ticks++;
      }
      const delimiter = "`".repeat(ticks);
      const closeIdx = joined.indexOf(delimiter, i + ticks);
      if (closeIdx !== -1) {
        // Ensure the closing run has exact length (CommonMark code span rule).
        let end = closeIdx + ticks;
        while (end < joined.length && joined[end] === "`") {
          end++;
        }
        if (end - closeIdx === ticks) {
          i = end;
          continue;
        }
      }
      out += delimiter;
      i += ticks;
      continue;
    }
    out += joined[i];
    i++;
  }
  return out;
}

export function hasActiveSkillRef(markdown: string): boolean {
  if (!markdown.includes("](slash://skill/")) return false;
  return ACTIVE_SKILL_LINK_RE.test(stripInactiveSkillContexts(markdown));
}
