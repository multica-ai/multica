// @vitest-environment node
import { describe, expect, it } from "vitest";
import { parseNotebook } from "./parse-notebook";

describe("parseNotebook", () => {
  it("parses nbformat v4 markdown, code, raw cells and outputs", () => {
    const nb = JSON.stringify({
      nbformat: 4,
      nbformat_minor: 5,
      metadata: { kernelspec: { language: "Python" } },
      cells: [
        { cell_type: "markdown", source: ["# Analysis\n", "Summary text"] },
        {
          cell_type: "code",
          execution_count: 3,
          source: ["print('ok')\n"],
          outputs: [
            { output_type: "stream", name: "stdout", text: ["\u001b[32mok\u001b[0m\n"] },
            {
              output_type: "display_data",
              data: {
                "image/png": ["iVBORw0KGgo="],
                "text/plain": ["<Figure>"],
              },
            },
            {
              output_type: "execute_result",
              data: { "text/html": ["<table><tr><td>42</td></tr></table>"] },
            },
            {
              output_type: "error",
              ename: "ValueError",
              evalue: "bad value",
              traceback: ["\u001b[31mValueError\u001b[0m: bad value"],
            },
          ],
        },
        { cell_type: "raw", source: "raw block" },
      ],
    });

    const result = parseNotebook(nb);
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.notebook.language).toBe("python");
    expect(result.notebook.cells).toHaveLength(3);

    expect(result.notebook.cells[0]).toEqual({
      cellType: "markdown",
      source: "# Analysis\nSummary text",
      executionCount: null,
      outputs: [],
    });

    const codeCell = result.notebook.cells[1]!;
    expect(codeCell.executionCount).toBe(3);
    expect(codeCell.outputs).toEqual([
      { kind: "stream", name: "stdout", text: "ok\n" },
      { kind: "image", mime: "image/png", base64: "iVBORw0KGgo=" },
      { kind: "html", html: "<table><tr><td>42</td></tr></table>" },
      { kind: "error", ename: "ValueError", evalue: "bad value", traceback: "ValueError: bad value" },
    ]);
  });

  it("returns ok:false for invalid JSON or non-notebook objects", () => {
    expect(parseNotebook("{broken").ok).toBe(false);
    expect(parseNotebook('{"hello":"world"}').ok).toBe(false);
  });
});
