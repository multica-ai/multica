/**
 * Jupyter Notebook (`.ipynb`, nbformat v3/v4) parser for attachment previews.
 */

export type NotebookOutput =
  | { kind: "stream"; name: "stdout" | "stderr"; text: string }
  | { kind: "error"; ename: string; evalue: string; traceback: string }
  | { kind: "image"; mime: string; base64: string }
  | { kind: "html"; html: string }
  | { kind: "markdown"; markdown: string }
  | { kind: "text"; text: string };

export interface NotebookCell {
  cellType: "markdown" | "code" | "raw";
  source: string;
  executionCount: number | null;
  outputs: NotebookOutput[];
}

export interface ParsedNotebook {
  language: string;
  cells: NotebookCell[];
}

export type NotebookParseResult =
  | { ok: true; notebook: ParsedNotebook }
  | { ok: false; message: string };

const SAFE_IMAGE_MIMES = ["image/png", "image/jpeg", "image/gif", "image/webp"] as const;
// eslint-disable-next-line no-control-regex
const ANSI_ESCAPE_RE = /\u001b\[[0-9;]*[a-zA-Z]/g;

function joinSource(raw: unknown): string {
  if (typeof raw === "string") return raw;
  if (Array.isArray(raw)) {
    return raw.map((part) => (typeof part === "string" ? part : "")).join("");
  }
  return "";
}

function stripAnsi(text: string): string {
  return text.replace(ANSI_ESCAPE_RE, "");
}

function parseCellOutput(raw: unknown): NotebookOutput | null {
  if (!raw || typeof raw !== "object") return null;
  const output = raw as Record<string, unknown>;
  const outputType = output.output_type;

  if (outputType === "stream") {
    const name = output.name === "stderr" ? "stderr" : "stdout";
    const text = stripAnsi(joinSource(output.text));
    return { kind: "stream", name, text };
  }

  if (outputType === "error") {
    const ename = typeof output.ename === "string" ? output.ename : "Error";
    const evalue = typeof output.evalue === "string" ? output.evalue : "";
    const tb = Array.isArray(output.traceback)
      ? stripAnsi(output.traceback.map((l) => (typeof l === "string" ? l : "")).join("\n"))
      : "";
    return { kind: "error", ename, evalue, traceback: tb };
  }

  if (outputType === "display_data" || outputType === "execute_result") {
    const data = output.data;
    if (!data || typeof data !== "object") return null;
    const bundle = data as Record<string, unknown>;

    for (const mime of SAFE_IMAGE_MIMES) {
      if (bundle[mime]) {
        const b64 = joinSource(bundle[mime]).replace(/\s+/g, "");
        if (b64) return { kind: "image", mime, base64: b64 };
      }
    }
    if (bundle["text/html"]) {
      const html = joinSource(bundle["text/html"]);
      if (html.trim()) return { kind: "html", html };
    }
    if (bundle["text/markdown"]) {
      const markdown = joinSource(bundle["text/markdown"]);
      if (markdown.trim()) return { kind: "markdown", markdown };
    }
    if (bundle["text/plain"]) {
      const text = stripAnsi(joinSource(bundle["text/plain"]));
      return { kind: "text", text };
    }
  }

  return null;
}

export function parseNotebook(text: string): NotebookParseResult {
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch (err) {
    return { ok: false, message: err instanceof Error ? err.message : String(err) };
  }

  if (!raw || typeof raw !== "object" || !Array.isArray((raw as { cells?: unknown }).cells)) {
    return { ok: false, message: "Missing notebook cells array" };
  }

  const doc = raw as {
    cells: unknown[];
    metadata?: {
      kernelspec?: { language?: unknown };
      language_info?: { name?: unknown };
    };
  };

  const lang =
    (typeof doc.metadata?.kernelspec?.language === "string" && doc.metadata.kernelspec.language) ||
    (typeof doc.metadata?.language_info?.name === "string" && doc.metadata.language_info.name) ||
    "python";

  const cells: NotebookCell[] = [];
  for (const item of doc.cells) {
    if (!item || typeof item !== "object") continue;
    const cell = item as Record<string, unknown>;
    const cellType =
      cell.cell_type === "markdown"
        ? "markdown"
        : cell.cell_type === "code"
          ? "code"
          : "raw";
    const source = joinSource(cell.source);
    const executionCount =
      typeof cell.execution_count === "number" ? cell.execution_count : null;
    const outputs: NotebookOutput[] = [];
    if (cellType === "code" && Array.isArray(cell.outputs)) {
      for (const out of cell.outputs) {
        const parsedOut = parseCellOutput(out);
        if (parsedOut) outputs.push(parsedOut);
      }
    }
    cells.push({ cellType, source, executionCount, outputs });
  }

  return {
    ok: true,
    notebook: { language: lang.toLowerCase(), cells },
  };
}
