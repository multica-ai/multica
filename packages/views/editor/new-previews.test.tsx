// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { strToU8, zipSync } from "fflate";
import { SpreadsheetPreview } from "./spreadsheet-preview";
import { DocxPreview } from "./docx-preview";
import { ArchivePreview } from "./archive-preview";
import { DiffPreview } from "./diff-preview";
import { NotebookPreview } from "./notebook-preview";
import { parseNotebook } from "./utils/parse-notebook";
import { buildSampleBiff8Xls } from "./utils/parse-xls.test";
import * as zipBudget from "./utils/zip-budget";

vi.mock("../i18n", () => ({
  useT: () => ({
    t: (selector: (dict: Record<string, Record<string, string>>) => string, params?: Record<string, unknown>) => {
      const dict = {
        attachment: {
          preview_loading: "Loading preview...",
          preview_failed: "Couldn't load preview",
          preview_too_large: "Too large",
          preview_unsupported: "Unsupported",
          download_failed: "Download failed",
          back: "Back",
          table_empty: "No rows",
          table_rows: `${params?.count ?? 0} rows`,
          table_columns: `${params?.count ?? 0} columns`,
          spreadsheet_sheets: "Sheets",
          spreadsheet_truncated: `Showing first ${params?.max ?? 0} rows`,
          docx_empty: "This document is empty.",
          archive_empty: "This archive is empty.",
          archive_filter: "Filter files...",
          archive_no_matches: "No matching files",
          archive_select_file: "Select a file to preview",
          archive_truncated: "truncated",
          archive_files: `${params?.count ?? 0} files`,
          diff_files: `${params?.count ?? 0} files changed`,
          notebook_cells: `${params?.count ?? 0} cells`,
        },
        image: { download: "Download" },
      };
      try {
        return selector(dict);
      } catch {
        return "";
      }
    },
  }),
}));

function toArrayBuffer(u8: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(u8.byteLength);
  copy.set(u8);
  return copy.buffer;
}

function buildMinimalXlsx(): ArrayBuffer {
  const zipped = zipSync({
    "[Content_Types].xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
        `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
        `<Default Extension="xml" ContentType="application/xml"/>` +
        `<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
        `<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
        `<Override PartName="/xl/worksheets/sheet2.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
        `</Types>`,
    ),
    "_rels/.rels": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
        `<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
        `</Relationships>`,
    ),
    "xl/workbook.xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">` +
        `<sheets>` +
        `<sheet name="Summary" sheetId="1" r:id="rId1"/>` +
        `<sheet name="Details" sheetId="2" r:id="rId2"/>` +
        `</sheets>` +
        `</workbook>`,
    ),
    "xl/_rels/workbook.xml.rels": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
        `<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
        `<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/>` +
        `</Relationships>`,
    ),
    "xl/worksheets/sheet1.xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
        `<row r="1"><c r="A1" t="inlineStr"><is><t>Metric</t></is></c><c r="B1" t="inlineStr"><is><t>Value</t></is></c></row>` +
        `<row r="2"><c r="A2" t="inlineStr"><is><t>Revenue</t></is></c><c r="B2"><v>4200</v></c></row>` +
        `</sheetData></worksheet>`,
    ),
    "xl/worksheets/sheet2.xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
        `<row r="1"><c r="A1" t="inlineStr"><is><t>Region</t></is></c></row>` +
        `<row r="2"><c r="A2" t="inlineStr"><is><t>APAC</t></is></c></row>` +
        `</sheetData></worksheet>`,
    ),
  });
  return toArrayBuffer(zipped);
}

function buildMinimalDocx(paragraphText: string): ArrayBuffer {
  const zipped = zipSync({
    "[Content_Types].xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
        `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
        `<Default Extension="xml" ContentType="application/xml"/>` +
        `<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
        `</Types>`,
    ),
    "_rels/.rels": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
        `<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
        `</Relationships>`,
    ),
    "word/document.xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
        `<w:body><w:p><w:r><w:t>${paragraphText}</w:t></w:r></w:p></w:body>` +
        `</w:document>`,
    ),
  });
  return toArrayBuffer(zipped);
}

function wrapQuery(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

describe("new attachment preview renderers (MUL-11302)", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it("SpreadsheetPreview renders multi-sheet XLSX and switches tabs", async () => {
    const data = buildMinimalXlsx();
    render(<SpreadsheetPreview data={data} onErrorFallback={() => <div>err</div>} />);

    await waitFor(() => {
      expect(screen.getByTestId("spreadsheet-preview")).toBeTruthy();
    });
    expect(screen.getByRole("tab", { name: "Summary" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "Details" })).toBeTruthy();
    expect(screen.getByText("Metric")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "Details" }));
    await waitFor(() => {
      expect(screen.getByText("Region")).toBeTruthy();
    });
  });

  it("DocxPreview converts DOCX to sanitized HTML", async () => {
    const data = buildMinimalDocx("Quarterly product roadmap");
    render(
      <DocxPreview
        data={data}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId("docx-preview")).toBeTruthy();
    });
    expect(screen.getByText("Quarterly product roadmap")).toBeTruthy();
  });

  it("ArchivePreview renders file tree, auto-selects README, and switches files", async () => {
    const data = toArrayBuffer(
      zipSync({
        "README.md": strToU8("# Project Docs\nWelcome inside archive."),
        "src/app.ts": strToU8("export const answer = 42;"),
      }),
    );
    render(wrapQuery(<ArchivePreview data={data} format="zip" onErrorFallback={() => <div>err</div>} />));

    await waitFor(() => {
      expect(screen.getByTestId("archive-preview")).toBeTruthy();
    });
    await waitFor(() => {
      expect(screen.getByText("Welcome inside archive.")).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("button", { name: "src" }));
    fireEvent.click(screen.getByRole("button", { name: /app\.ts/ }));
    await waitFor(() => {
      expect(screen.getByText(/answer/)).toBeTruthy();
    });
  });

  it("DiffPreview renders unified diff stats, lines, and collapses file cards", () => {
    const diff = [
      "diff --git a/app.ts b/app.ts",
      "--- a/app.ts",
      "+++ b/app.ts",
      "@@ -1,2 +1,2 @@",
      "-const a = 1;",
      "+const a = 2;",
    ].join("\n");
    render(<DiffPreview text={diff} wrap={false} />);

    expect(screen.getByTestId("diff-preview")).toBeTruthy();
    expect(screen.getByText("app.ts")).toBeTruthy();
    expect(screen.getByText("const a = 2;")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: /app\.ts/ }));
    expect(screen.queryByText("const a = 2;")).toBeNull();
  });

  it("NotebookPreview renders cells and strips unsafe script tags from HTML outputs", async () => {
    const parsed = parseNotebook(
      JSON.stringify({
        nbformat: 4,
        metadata: { kernelspec: { language: "python" } },
        cells: [
          { cell_type: "markdown", source: "## Metrics" },
          {
            cell_type: "code",
            execution_count: 1,
            source: "df.head()",
            outputs: [
              { output_type: "stream", name: "stdout", text: "done\n" },
              {
                output_type: "execute_result",
                data: {
                  "text/html": '<table><tr><td>safe_cell</td></tr></table><script>window.__xss=1</script>',
                },
              },
            ],
          },
        ],
      }),
    );
    expect(parsed.ok).toBe(true);
    if (!parsed.ok) return;

    const { container } = render(wrapQuery(<NotebookPreview notebook={parsed.notebook} />));
    expect(screen.getByTestId("notebook-preview")).toBeTruthy();
    expect(screen.getByText("[1]")).toBeTruthy();
    expect(screen.getByText("done")).toBeTruthy();
    await waitFor(() => {
      expect(screen.getByText("safe_cell")).toBeTruthy();
    });
    expect(container.querySelector("script")).toBeNull();
  });

  it("SpreadsheetPreview renders a real multi-sheet BIFF8 .xls workbook", async () => {
    const xls = buildSampleBiff8Xls();
    render(<SpreadsheetPreview data={xls} onErrorFallback={() => <div>err</div>} />);

    await waitFor(() => {
      expect(screen.getByTestId("spreadsheet-preview")).toBeTruthy();
    });
    expect(screen.getByRole("tab", { name: "Summary" })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "中文表" })).toBeTruthy();
    expect(screen.getByText("Metric")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "中文表" }));
    await waitFor(() => {
      expect(screen.getByText("Region")).toBeTruthy();
    });
  });

  it("SpreadsheetPreview invokes onTooLargeFallback when ZIP unpack budget is exceeded", async () => {
    vi.spyOn(zipBudget, "assertZipUnpackBudget").mockRejectedValueOnce(
      new zipBudget.PreviewBudgetExceededError(),
    );
    const data = buildMinimalXlsx();
    render(
      <SpreadsheetPreview
        data={data}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>budget-exceeded</div>}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText("budget-exceeded")).toBeTruthy();
    });
  });

  it("ArchivePreview guides oversized ZIP entries to download the full archive instead of failing silently", async () => {
    // 17 MiB of zeros compresses to ~17 KB in ZIP, declaring originalSize > 16 MiB.
    const hugeZeros = new Uint8Array(17 * 1024 * 1024);
    const data = toArrayBuffer(zipSync({ "dump.log": hugeZeros }));
    const onDownloadArchive = vi.fn();
    render(
      wrapQuery(
        <ArchivePreview
          data={data}
          format="zip"
          onErrorFallback={() => <div>err</div>}
          onDownloadArchive={onDownloadArchive}
        />,
      ),
    );

    await waitFor(() => {
      expect(screen.getByText("Too large")).toBeTruthy();
    });
    // Only the full-archive Download button is shown (not the broken per-entry header button).
    const buttons = screen.getAllByRole("button", { name: "Download" });
    expect(buttons).toHaveLength(1);
    fireEvent.click(buttons[0]!);
    expect(onDownloadArchive).toHaveBeenCalledTimes(1);
  });
});
