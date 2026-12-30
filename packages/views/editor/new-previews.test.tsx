// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { strToU8, zipSync } from "fflate";
import { SpreadsheetPreview } from "./spreadsheet-preview";
import { DocxPreview } from "./docx-preview";
import { ArchivePreview } from "./archive-preview";
import { DiffPreview } from "./diff-preview";
import { NotebookPreview } from "./notebook-preview";
import { parseNotebook } from "./utils/parse-notebook";
import { buildSampleBiff8Xls, buildSparseTwoSheetXls } from "./utils/parse-xls.test";
import * as spreadsheetBudget from "./utils/spreadsheet-budget";
import * as zipBudget from "./utils/zip-budget";
import { METAFILE_MAX_ENTRY_BYTES } from "./utils/metafile";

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
          docx_frame_title: "Word document preview",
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

function buildCustomXlsx(
  sheets: Array<{ name: string; xml: string }>,
): ArrayBuffer {
  const files: Record<string, Uint8Array> = {
    "[Content_Types].xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
        `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
        `<Default Extension="xml" ContentType="application/xml"/>` +
        `<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
        sheets
          .map(
            (_, i) =>
              `<Override PartName="/xl/worksheets/sheet${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`,
          )
          .join("") +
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
        sheets
          .map(
            (s, i) =>
              `<sheet name="${s.name.replace(/&/g, "&amp;").replace(/"/g, "&quot;")}" sheetId="${i + 1}" r:id="rId${i + 1}"/>`,
          )
          .join("") +
        `</sheets></workbook>`,
    ),
    "xl/_rels/workbook.xml.rels": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
        sheets
          .map(
            (_, i) =>
              `<Relationship Id="rId${i + 1}" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`,
          )
          .join("") +
        `</Relationships>`,
    ),
  };
  sheets.forEach((s, i) => {
    files[`xl/worksheets/sheet${i + 1}.xml`] = strToU8(s.xml);
  });
  return toArrayBuffer(zipSync(files));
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

function buildDocx({
  body,
  documentRels = "",
  files = {},
}: {
  body: string;
  documentRels?: string;
  files?: Record<string, string | Uint8Array>;
}): ArrayBuffer {
  const zipped = zipSync({
    "[Content_Types].xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
        `<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
        `<Default Extension="xml" ContentType="application/xml"/>` +
        `<Default Extension="html" ContentType="text/html"/>` +
        `<Default Extension="emf" ContentType="image/x-emf"/>` +
        `<Default Extension="wmf" ContentType="image/x-wmf"/>` +
        `<Default Extension="png" ContentType="image/png"/>` +
        `<Default Extension="bin" ContentType="application/octet-stream"/>` +
        `<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
        `</Types>`,
    ),
    "_rels/.rels": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
        `<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
        `</Relationships>`,
    ),
    ...(documentRels && {
      "word/_rels/document.xml.rels": strToU8(
        `<?xml version="1.0" encoding="UTF-8"?>` +
          `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
          documentRels +
          `</Relationships>`,
      ),
    }),
    "word/document.xml": strToU8(
      `<?xml version="1.0" encoding="UTF-8"?>` +
        `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
        `xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
        `xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
        `xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
        `xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
        `<w:body>${body}</w:body>` +
        `</w:document>`,
    ),
    ...Object.fromEntries(
      Object.entries(files).map(([path, content]) => [
        path,
        typeof content === "string" ? strToU8(content) : content,
      ]),
    ),
  });
  return toArrayBuffer(zipped);
}

function buildMinimalEmf(): Uint8Array {
  const bytes = new Uint8Array(88 + 24 + 20);
  const view = new DataView(bytes.buffer);
  // EMR_HEADER
  view.setUint32(0, 1, true);
  view.setUint32(4, 88, true);
  view.setInt32(8, 0, true);
  view.setInt32(12, 0, true);
  view.setInt32(16, 100, true);
  view.setInt32(20, 50, true);
  view.setInt32(24, 0, true);
  view.setInt32(28, 0, true);
  view.setInt32(32, 2646, true);
  view.setInt32(36, 1323, true);
  view.setUint32(40, 0x464d4520, true); // " EMF"
  view.setUint32(44, 0x00010000, true);
  view.setUint32(48, bytes.byteLength, true);
  view.setUint32(52, 3, true);
  view.setUint16(56, 1, true);
  view.setUint32(60, 0, true);
  view.setUint32(64, 0, true);
  view.setUint32(68, 0, true);
  view.setInt32(72, 100, true);
  view.setInt32(76, 50, true);
  view.setInt32(80, 2646, true);
  view.setInt32(84, 1323, true);
  // EMR_RECTANGLE
  view.setUint32(88, 43, true);
  view.setUint32(92, 24, true);
  view.setInt32(96, 0, true);
  view.setInt32(100, 0, true);
  view.setInt32(104, 100, true);
  view.setInt32(108, 50, true);
  // EMR_EOF
  view.setUint32(112, 14, true);
  view.setUint32(116, 20, true);
  view.setUint32(128, 20, true);
  return bytes;
}

function buildMinimalWmf(version = 0x0300, placeable = false): Uint8Array {
  const headerSize = 18;
  const rectSize = 14;
  const eofSize = 6;
  const placeableSize = placeable ? 22 : 0;
  const bytes = new Uint8Array(placeableSize + headerSize + rectSize + eofSize);
  const view = new DataView(bytes.buffer);
  if (placeable) {
    view.setUint32(0, 0x9ac6cdd7, true);
    view.setInt16(6, 0, true);
    view.setInt16(8, 0, true);
    view.setInt16(10, 100, true);
    view.setInt16(12, 50, true);
    view.setUint16(14, 1440, true);
  }
  const offset = placeableSize;
  view.setUint16(offset, 1, true); // memory metafile
  view.setUint16(offset + 2, 9, true); // header size in words
  view.setUint16(offset + 4, version, true);
  view.setUint32(offset + 6, (headerSize + rectSize + eofSize) / 2, true);
  view.setUint32(offset + 12, 7, true); // max record in words
  const record = offset + headerSize;
  view.setUint32(record, 7, true);
  view.setUint16(record + 4, 0x041b, true); // META_RECTANGLE
  view.setInt16(record + 6, 50, true);
  view.setInt16(record + 8, 100, true);
  view.setInt16(record + 10, 0, true);
  view.setInt16(record + 12, 0, true);
  const eof = record + rectSize;
  view.setUint32(eof, 3, true);
  view.setUint16(eof + 4, 0, true);
  return bytes;
}

function docxImageDrawing(relId: string, cx = 914400, cy = 457200): string {
  return (
    `<w:p><w:r><w:drawing><wp:inline><wp:extent cx="${cx}" cy="${cy}"/>` +
    `<wp:docPr id="1" name="Picture 1"/><a:graphic>` +
    `<a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">` +
    `<pic:pic><pic:nvPicPr><pic:cNvPr id="0" name="image"/><pic:cNvPicPr/></pic:nvPicPr>` +
    `<pic:blipFill><a:blip r:embed="${relId}"/></pic:blipFill>` +
    `<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="${cx}" cy="${cy}"/></a:xfrm></pic:spPr>` +
    `</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`
  );
}

function docxParagraph(text: string, runProps = "", paragraphProps = ""): string {
  return `<w:p><w:pPr>${paragraphProps}</w:pPr><w:r><w:rPr>${runProps}</w:rPr><w:t xml:space="preserve">${text}</w:t></w:r></w:p>`;
}

// jsdom fires an iframe's load event but ignores `srcdoc`; write the markup
// into the frame first, as a browser would have parsed it.
const emulatedFrames = new WeakSet<HTMLIFrameElement>();
function emulateSrcdoc(event: Event) {
  const frame = event.target;
  if (!(frame instanceof HTMLIFrameElement) || !frame.hasAttribute("srcdoc")) return;
  if (emulatedFrames.has(frame)) return;
  emulatedFrames.add(frame);
  const doc = frame.contentDocument!;
  doc.open();
  doc.write(frame.getAttribute("srcdoc")!);
  doc.close();
}

async function renderedDocxFrame(): Promise<Document> {
  const frame = (await screen.findByTestId("docx-preview")) as HTMLIFrameElement;
  await waitFor(() => {
    expect(frame.parentElement!.className).not.toContain("invisible");
  });
  return frame.contentDocument!;
}

function wrapQuery(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
}

describe("new attachment preview renderers (MUL-11302)", () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    document.addEventListener("load", emulateSrcdoc, true);
  });

  afterEach(() => {
    document.removeEventListener("load", emulateSrcdoc, true);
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

  it("DocxPreview lays the document out with its own formatting inside a script-free frame", async () => {
    const data = buildDocx({
      body:
        docxParagraph("Quarterly product roadmap", `<w:color w:val="FF0000"/><w:sz w:val="44"/>`, `<w:jc w:val="center"/>`) +
        docxParagraph("Name:", "") +
        docxParagraph("          ", `<w:u w:val="single"/>`),
    });
    render(
      <DocxPreview
        data={data}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );

    const frame = (await screen.findByTestId("docx-preview")) as HTMLIFrameElement;
    expect(frame.getAttribute("sandbox")).toBe("allow-same-origin");
    expect(frame.getAttribute("srcdoc")).toContain("default-src 'none'");
    const doc = await renderedDocxFrame();
    // Rendered into the frame, not the app document.
    expect(screen.queryByText("Quarterly product roadmap")).toBeNull();
    const title = [...doc.querySelectorAll("span")].find(
      (span) => span.textContent === "Quarterly product roadmap",
    );
    expect(title?.style.color).toBe("rgb(255, 0, 0)");
    expect(title?.closest("p")?.style.textAlign).toBe("center");
    const blank = [...doc.querySelectorAll("span")].find((span) => span.textContent === "          ");
    expect(blank?.style.textDecoration).toContain("underline");
  });

  it("DocxPreview drops unsafe links and embedded HTML chunks, and opens safe links in a new tab", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const data = buildDocx({
      body:
        `<w:p><w:hyperlink r:id="rIdSafe"><w:r><w:t>Safe link</w:t></w:r></w:hyperlink></w:p>` +
        `<w:p><w:hyperlink r:id="rIdScript"><w:r><w:t>Script link</w:t></w:r></w:hyperlink></w:p>` +
        `<w:altChunk r:id="rIdChunk"/>`,
      documentRels:
        `<Relationship Id="rIdSafe" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/guide" TargetMode="External"/>` +
        `<Relationship Id="rIdScript" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="javascript:alert(1)" TargetMode="External"/>` +
        `<Relationship Id="rIdChunk" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/aFChunk" Target="chunk.html"/>`,
      files: { "word/chunk.html": "<html><body><script>alert(1)</script>Chunk</body></html>" },
    });
    render(
      <DocxPreview
        data={data}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );

    const doc = await renderedDocxFrame();
    const anchors = [...doc.querySelectorAll("a")];
    const safe = anchors.find((a) => a.textContent === "Safe link")!;
    const script = anchors.find((a) => a.textContent === "Script link")!;
    expect(safe.getAttribute("href")).toBe("https://example.com/guide");
    expect(script.hasAttribute("href")).toBe(false);
    expect(doc.querySelector("iframe")).toBeNull();

    fireEvent.click(safe);
    expect(open).toHaveBeenCalledWith("https://example.com/guide", "_blank", "noopener,noreferrer");
  });

  it("DocxPreview turns HYPERLINK fields into links and exposes Word headings as headings", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    const fieldRun = (inner: string) => `<w:r>${inner}</w:r>`;
    const data = buildDocx({
      body:
        `<w:p><w:pPr><w:pStyle w:val="Custom1"/></w:pPr><w:r><w:t>Section Heading</w:t></w:r></w:p>` +
        `<w:p><w:pPr><w:pStyle w:val="Sub"/></w:pPr><w:r><w:t>Sub Heading</w:t></w:r></w:p>` +
        `<w:p>` +
        fieldRun(`<w:fldChar w:fldCharType="begin"/>`) +
        fieldRun(`<w:instrText xml:space="preserve"> HYPERLINK "https://example.org/form" </w:instrText>`) +
        fieldRun(`<w:fldChar w:fldCharType="separate"/>`) +
        `<w:r><w:t>Open Form</w:t></w:r>` +
        fieldRun(`<w:fldChar w:fldCharType="end"/>`) +
        `</w:p>` +
        `<w:p>` +
        fieldRun(`<w:fldChar w:fldCharType="begin"/>`) +
        fieldRun(`<w:instrText xml:space="preserve"> HYPERLINK "javascript:alert(1)" </w:instrText>`) +
        fieldRun(`<w:fldChar w:fldCharType="separate"/>`) +
        `<w:r><w:t>Script Field</w:t></w:r>` +
        fieldRun(`<w:fldChar w:fldCharType="end"/>`) +
        `</w:p>`,
      documentRels: `<Relationship Id="rIdStyles" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>`,
      files: {
        "word/styles.xml":
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
          `<w:style w:type="paragraph" w:styleId="Custom1"><w:name w:val="heading 1"/></w:style>` +
          `<w:style w:type="paragraph" w:styleId="Sub"><w:name w:val="My Subheading"/><w:basedOn w:val="H2"/></w:style>` +
          `<w:style w:type="paragraph" w:styleId="H2"><w:name w:val="heading 2"/></w:style>` +
          `</w:styles>`,
      },
    });
    render(
      <DocxPreview
        data={data}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );

    const doc = await renderedDocxFrame();
    const form = [...doc.querySelectorAll("a")].find((a) => a.textContent === "Open Form");
    expect(form?.getAttribute("href")).toBe("https://example.org/form");
    const script = [...doc.querySelectorAll("a")].find((a) => a.textContent === "Script Field");
    expect(script?.hasAttribute("href")).toBe(false);
    fireEvent.click(form!);
    expect(open).toHaveBeenCalledWith("https://example.org/form", "_blank", "noopener,noreferrer");

    const headings = [...doc.querySelectorAll('[role="heading"]')].map((el) => [
      el.textContent,
      el.getAttribute("aria-level"),
    ]);
    expect(headings).toEqual([
      ["Section Heading", "1"],
      ["Sub Heading", "2"],
    ]);
  });

  it("DocxPreview links fields even without word/_rels/document.xml.rels", async () => {
    const data = buildDocx({
      body:
        `<w:p><w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
        `<w:r><w:instrText xml:space="preserve"> HYPERLINK "https://example.org/form" </w:instrText></w:r>` +
        `<w:r><w:fldChar w:fldCharType="separate"/></w:r><w:r><w:t>Open Form</w:t></w:r>` +
        `<w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>`,
    });
    render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => null} />);
    const doc = await renderedDocxFrame();
    expect(doc.querySelector('a[href="https://example.org/form"]')?.textContent).toBe("Open Form");
  });

  it("DocxPreview replaces the pages and styles when refetched in the same frame", async () => {
    const data = buildDocx({ body: docxParagraph("Only once") });
    const preview = (bytes: ArrayBuffer) => (
      <DocxPreview data={bytes} onBackdropClick={() => {}} onErrorFallback={() => null} />
    );
    const { rerender } = render(preview(data));
    const doc = await renderedDocxFrame();
    const firstPage = doc.querySelector("section.docx");
    const styles = doc.querySelectorAll("#docx-styles style").length;
    rerender(preview(data.slice(0)));
    await waitFor(() => expect(doc.querySelector("section.docx")).not.toBe(firstPage));
    expect(doc.querySelectorAll("section.docx")).toHaveLength(1);
    expect(doc.querySelectorAll("#docx-styles style")).toHaveLength(styles);
    expect(doc.querySelector("section.docx")?.textContent).toBe("Only once");
  });

  const savedPageTwo = `<w:p><w:r><w:lastRenderedPageBreak/><w:t>Page two</w:t></w:r></w:p>`;
  const section = (type: string) => `<w:sectPr><w:type w:val="${type}"/></w:sectPr>`;
  it.each([
    ["a saved page break", docxParagraph("Page one") + savedPageTwo],
    [
      "a manual break followed by a saved break",
      `<w:p><w:r><w:t>Page one</w:t><w:br w:type="page"/></w:r></w:p>` + savedPageTwo,
    ],
    [
      "a next-page section without a saved break",
      docxParagraph("Page one", "", section("continuous")) +
        docxParagraph("Page two") + section("nextPage"),
    ],
    [
      "a next-page section followed by a saved break",
      docxParagraph("Page one", "", section("nextPage")) + savedPageTwo + section("nextPage"),
    ],
  ])("DocxPreview splits once at %s", async (_, body) => {
    const data = buildDocx({ body });
    render(
      <DocxPreview
        data={data}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );

    const doc = await renderedDocxFrame();
    const pages = [...doc.querySelectorAll("section.docx")].map((page) => page.textContent);
    expect(pages).toEqual(["Page one", "Page two"]);
  });

  it("DocxPreview keeps a continuous section on the same page", async () => {
    const data = buildDocx({
      body: docxParagraph("First", "", section("nextPage")) + docxParagraph("Second") + section("continuous"),
    });
    render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => null} />);
    const doc = await renderedDocxFrame();
    expect(doc.querySelectorAll("section.docx")).toHaveLength(1);
    expect(doc.querySelector("section.docx")?.textContent).toBe("FirstSecond");
  });

  it("DocxPreview gives automatic numbers the font of their paragraph style", async () => {
    const ns = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`;
    const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships";
    const data = buildDocx({
      body: docxParagraph("Overview", "", `<w:pStyle w:val="H1"/>`),
      documentRels:
        `<Relationship Id="rS" Type="${rel}/styles" Target="styles.xml"/>` +
        `<Relationship Id="rN" Type="${rel}/numbering" Target="numbering.xml"/>`,
      files: {
        "word/styles.xml":
          `<w:styles ${ns}><w:style w:type="paragraph" w:styleId="Base"><w:name w:val="Base"/><w:rPr><w:b/><w:u w:val="single"/></w:rPr></w:style>` +
          `<w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/><w:basedOn w:val="Base"/>` +
          `<w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:rPr><w:sz w:val="44"/></w:rPr></w:style></w:styles>`,
        "word/numbering.xml":
          `<w:numbering ${ns}><w:abstractNum w:abstractNumId="0"><w:lvl w:ilvl="0"><w:start w:val="1"/>` +
          `<w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl></w:abstractNum>` +
          `<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num></w:numbering>`,
      },
    });
    render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />);

    const doc = await renderedDocxFrame();
    expect(doc.querySelector("p")?.className).toContain("docx-num-1-0");
    const css = [...doc.querySelectorAll("#docx-styles style")].map((style) => style.textContent).join("\n");
    const rule = /:where\(p\.docx_h1\)::before \{([^}]*)\}/.exec(css)?.[1];
    expect(rule).toContain("font-size: 22.00pt");
    expect(rule).toContain("font-weight: bold");
    // Only the font carries over; the heading's underline stays off its number.
    expect(rule).not.toContain("text-decoration");
  });

  describe("DocxPreview metafile images", () => {
    const imageRel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image";
    const converted = "data:image/svg+xml;base64,PHN2Zy8+";
    const png = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10, 0, 0, 0, 0]);

    class FakeMetafileWorker {
      static instances: FakeMetafileWorker[] = [];
      static respond: (request: { id: number; bytes: Uint8Array; maxBytes: number }) => unknown = (
        request,
      ) => ({
        id: request.id,
        ok: true,
        svg: converted,
        inflatedBytes: request.bytes.byteLength,
      });
      requests: { id: number; bytes: Uint8Array; maxBytes: number }[] = [];
      terminated = false;
      private messageListeners: ((event: MessageEvent) => void)[] = [];
      private errorListeners: ((event: Event) => void)[] = [];

      constructor() {
        FakeMetafileWorker.instances.push(this);
      }

      addEventListener(type: string, listener: (event: never) => void) {
        if (type === "message") this.messageListeners.push(listener as (event: MessageEvent) => void);
        if (type === "error") this.errorListeners.push(listener as (event: Event) => void);
      }

      postMessage(request: { id: number; bytes: Uint8Array; maxBytes: number }) {
        this.requests.push(request);
        const response = FakeMetafileWorker.respond(request);
        if (response === undefined) return;
        queueMicrotask(() => {
          if (!this.terminated) {
            for (const listener of this.messageListeners) listener({ data: response } as MessageEvent);
          }
        });
      }

      terminate() {
        this.terminated = true;
      }

      fail() {
        for (const listener of this.errorListeners) listener(new Event("error"));
      }
    }

    beforeEach(() => {
      FakeMetafileWorker.instances = [];
      FakeMetafileWorker.respond = (request) => ({
        id: request.id,
        ok: true,
        svg: converted,
        inflatedBytes: request.bytes.byteLength,
      });
      vi.stubGlobal("Worker", FakeMetafileWorker);
    });

    afterEach(() => {
      vi.unstubAllGlobals();
    });

    it("converts embedded EMF images and leaves browser-supported images unchanged", async () => {
      const emf = buildMinimalEmf();
      const data = buildDocx({
        body: docxImageDrawing("rEmf") + docxImageDrawing("rPng"),
        documentRels:
          `<Relationship Id="rEmf" Type="${imageRel}" Target="media/image1.emf"/>` +
          `<Relationship Id="rPng" Type="${imageRel}" Target="media/image2.png"/>`,
        files: {
          "word/media/image1.emf": emf,
          "word/media/image2.png": png,
        },
      });
      render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />);

      const doc = await renderedDocxFrame();
      const images = [...doc.querySelectorAll("img")];
      expect(images.map((image) => image.getAttribute("src"))).toEqual([
        converted,
        expect.stringMatching(/^data:image\/png;base64,/),
      ]);
      const worker = FakeMetafileWorker.instances[0]!;
      expect(worker.requests).toHaveLength(1);
      expect(worker.requests[0]!.bytes).toEqual(emf);
      expect(worker.requests[0]!.maxBytes).toBe(METAFILE_MAX_ENTRY_BYTES);
      expect(worker.terminated).toBe(true);
    });

    it.each([
      [0x0100, false],
      [0x0300, true],
    ])("converts embedded WMF images (version 0x%s, placeable %s)", async (version, placeable) => {
      const wmf = buildMinimalWmf(version, placeable);
      const data = buildDocx({
        body: docxImageDrawing("rWmf"),
        documentRels: `<Relationship Id="rWmf" Type="${imageRel}" Target="media/image1.wmf"/>`,
        files: { "word/media/image1.wmf": wmf },
      });
      render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />);

      const doc = await renderedDocxFrame();
      expect(doc.querySelector("img")?.getAttribute("src")).toBe(converted);
      const worker = FakeMetafileWorker.instances[0]!;
      expect(worker.requests).toHaveLength(1);
      expect(worker.requests[0]!.bytes).toEqual(wmf);
    });

    it("recognizes a metafile whose content type is generic", async () => {
      const data = buildDocx({
        body: docxImageDrawing("rEmf") + docxImageDrawing("rPng"),
        documentRels:
          `<Relationship Id="rEmf" Type="${imageRel}" Target="media/image1.bin"/>` +
          `<Relationship Id="rPng" Type="${imageRel}" Target="media/image2.bin"/>`,
        files: {
          "word/media/image1.bin": buildMinimalEmf(),
          "word/media/image2.bin": png,
        },
      });
      render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />);

      const doc = await renderedDocxFrame();
      const images = [...doc.querySelectorAll("img")];
      expect(images.map((image) => image.getAttribute("src"))).toEqual([
        converted,
        expect.stringMatching(/^data:application\/octet-stream;base64,/),
      ]);
      expect(FakeMetafileWorker.instances[0]!.requests).toHaveLength(1);
    });

    it("keeps the original image when conversion fails", async () => {
      FakeMetafileWorker.respond = (request) => ({ id: request.id, ok: false, reason: "error" });
      const data = buildDocx({
        body: docxImageDrawing("rEmf"),
        documentRels: `<Relationship Id="rEmf" Type="${imageRel}" Target="media/image1.emf"/>`,
        files: { "word/media/image1.emf": buildMinimalEmf() },
      });
      render(<DocxPreview data={data} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />);

      const doc = await renderedDocxFrame();
      expect(doc.querySelector("img")?.getAttribute("src")).toMatch(/^data:image\/x-emf;base64,/);
    });

    it("terminates the worker when the preview switches files", async () => {
      FakeMetafileWorker.respond = () => undefined;
      const first = buildDocx({
        body: docxImageDrawing("rEmf"),
        documentRels: `<Relationship Id="rEmf" Type="${imageRel}" Target="media/image1.emf"/>`,
        files: { "word/media/image1.emf": buildMinimalEmf() },
      });
      const second = buildDocx({
        body: docxImageDrawing("rEmf"),
        documentRels: `<Relationship Id="rEmf" Type="${imageRel}" Target="media/image1.emf"/>`,
        files: { "word/media/image1.emf": buildMinimalEmf() },
      });
      const preview = (bytes: ArrayBuffer) => (
        <DocxPreview data={bytes} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />
      );
      const { rerender } = render(preview(first));
      await waitFor(() => expect(FakeMetafileWorker.instances[0]?.requests).toHaveLength(1));
      rerender(preview(second));
      await waitFor(() => expect(FakeMetafileWorker.instances[0]?.terminated).toBe(true));
      await waitFor(() => expect(FakeMetafileWorker.instances[1]?.requests).toHaveLength(1));
    });
  });

  describe("DocxPreview tab stops", () => {
    // jsdom has no layout: tabs start at 100px and are 16px wide, the text
    // after them is 10px per character, and "Methods" sits on the next line.
    const rect = (left: number, width: number, top = 0) =>
      ({ left, width, right: left + width, top, bottom: top + 20, height: 20 }) as DOMRect;
    async function renderTabs(body: string, paragraphWidth: number): Promise<Document> {
      vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
        return this.nodeName === "P" ? rect(0, paragraphWidth) : rect(100, 16);
      });
      const install = () => {
        const win = (screen.getByTestId("docx-preview") as HTMLIFrameElement)
          .contentWindow as unknown as typeof globalThis;
        win.Range.prototype.getClientRects = function (this: Range) {
          const [line, next] = this.toString().split("Methods");
          const rects = [rect(116, line!.length * 10)];
          if (next !== undefined) rects.push(rect(0, 100, 20));
          return rects as unknown as DOMRectList;
        };
      };
      document.addEventListener("load", install, true);
      try {
        render(
          <DocxPreview data={buildDocx({ body })} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />,
        );
        return await renderedDocxFrame();
      } finally {
        document.removeEventListener("load", install, true);
      }
    }
    const tabbed = (runs: string, align: string, pos: number) =>
      `<w:p><w:pPr><w:tabs><w:tab w:val="${align}" w:leader="dot" w:pos="${pos}"/></w:tabs></w:pPr>${runs}</w:p>`;
    const entry = (title: string, page: string) => `<w:r><w:t>${title}</w:t><w:tab/><w:t>${page}</w:t></w:r>`;
    const widths = (doc: Document) =>
      [...doc.querySelectorAll<HTMLElement>("[data-leader]")].map((tab) => tab.style.width);

    it("fills a right-aligned tab up to its stop with the leader", async () => {
      const doc = await renderTabs(
        tabbed(entry("Overview", "3"), "right", 6000) + `<w:p>${entry("Overview", "3")}</w:p>`,
        600,
      );
      const [listed, plain] = [...doc.querySelectorAll("p")];
      // Stop at 6000 twips = 400px, minus the 100px before and 10px after it.
      expect(widths(doc)).toEqual(["290px"]);
      expect(listed!.querySelector<HTMLElement>("[data-leader]")?.dataset.leader).toBe("dot");
      expect(listed!.textContent).toBe("Overview\u20033");
      expect(plain!.querySelector("[data-leader]")).toBeNull();
    });

    it("aligns each line of a paragraph split by manual line breaks", async () => {
      const lines = `${entry("Overview", "3")}<w:r><w:br/></w:r>${entry("Methods", "12")}`;
      const doc = await renderTabs(tabbed(lines, "right", 6000), 600);
      expect(widths(doc)).toEqual(["290px", "280px"]);
    });

    // A 624px stop in a 240px cell: a right tab ends at the cell's edge, the
    // others have no room for the text after them and keep the plain space.
    it.each([
      ["left", []],
      ["center", []],
      ["right", ["120px"]],
    ])("does not widen a narrow cell with a %s tab", async (align, expected) => {
      const doc = await renderTabs(tabbed(entry("Cell", "12"), align, 9360), 240);
      expect(widths(doc)).toEqual(expected);
    });
  });

  // An 800px page with its 600px text from 100px, and a 650px table.
  it.each<[string, string, string, number?]>([
    ["centered", `<w:jc w:val="center"/>`, "-25px"],
    ["left-aligned", "", ""],
    ["floating, centered", `<w:tblpPr w:leftFromText="180" w:horzAnchor="margin" w:tblpXSpec="center"/>`, "-25px"],
    ["floating, left", `<w:tblpPr w:leftFromText="180" w:horzAnchor="margin"/>`, "0px"],
    ["floating, right", `<w:tblpPr w:horzAnchor="margin" w:tblpXSpec="right"/>`, "-50px"],
    ["floating, offset", `<w:tblpPr w:horzAnchor="text" w:tblpX="-300"/>`, "-20px"],
    ["floating, offset from the page", `<w:tblpPr w:horzAnchor="page" w:tblpX="900"/>`, "-40px"],
    ["floating, past the page's left edge", `<w:tblpPr w:horzAnchor="page" w:tblpX="-900"/>`, "-100px"],
    ["floating, past the page's right edge", `<w:tblpPr w:horzAnchor="text" w:tblpX="1800"/>`, "50px"],
    ["floating, wider than the page", `<w:tblpPr w:horzAnchor="text" w:tblpX="1800"/>`, "-100px", 900],
  ])("DocxPreview places a table wider than the text: %s", async (_, tableProps, marginLeft, width = 650) => {
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
      if (this.nodeName === "SECTION") return { left: 0, right: 800, width: 800 } as DOMRect;
      if (this.nodeName === "TABLE") return { left: 100, right: 100 + width, width } as DOMRect;
      return { left: 100, right: 700, width: 600, height: 20 } as DOMRect;
    });
    const table = `<w:tbl><w:tblPr>${tableProps}</w:tblPr><w:tr><w:tc>${docxParagraph("Cell")}</w:tc></w:tr></w:tbl>`;
    render(
      <DocxPreview data={buildDocx({ body: table })} onBackdropClick={() => {}} onErrorFallback={() => <div>err</div>} />,
    );
    const doc = await renderedDocxFrame();
    expect(doc.querySelector("table")?.style.marginLeft).toBe(marginLeft);
  });

  it("DocxPreview sizes the frame to cover pages with a fractional height", async () => {
    vi.spyOn(Element.prototype, "getBoundingClientRect").mockReturnValue({ width: 841.7, height: 1170.5 } as DOMRect);
    render(
      <DocxPreview
        data={buildDocx({ body: docxParagraph("One page") })}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
      />,
    );
    await renderedDocxFrame();
    const frame = screen.getByTestId("docx-preview") as HTMLIFrameElement;
    expect(frame.style.width).toBe("842px");
    expect(frame.style.height).toBe("1171px");
  });

  it("DocxPreview invokes onTooLargeFallback when ZIP unpack budget is exceeded", async () => {
    vi.spyOn(zipBudget, "assertZipUnpackBudget").mockRejectedValueOnce(
      new zipBudget.PreviewBudgetExceededError(),
    );
    render(
      <DocxPreview
        data={buildDocx({ body: docxParagraph("Too big") })}
        onBackdropClick={() => {}}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>too large</div>}
      />,
    );
    expect(await screen.findByText("too large")).toBeTruthy();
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

  it.each(["utf-16le", "utf-16be", "utf-8"])(
    "ArchivePreview decodes non-BMP JSON content from %s before parsing",
    async (encoding) => {
      const json = JSON.stringify({ message: "build 🎉 完成" });
      let bytes: Uint8Array;
      if (encoding === "utf-8") {
        bytes = new TextEncoder().encode(json);
      } else {
        const text = "\ufeff" + json;
        bytes = new Uint8Array(text.length * 2);
        const view = new DataView(bytes.buffer);
        // Iterate UTF-16 code units, including both halves of the emoji.
        for (let i = 0; i < text.length; i++) {
          view.setUint16(i * 2, text.charCodeAt(i), encoding === "utf-16le");
        }
      }
      const data = toArrayBuffer(zipSync({ "report.json": bytes }));
      render(wrapQuery(<ArchivePreview data={data} format="zip" onErrorFallback={() => <div>err</div>} />));
      fireEvent.click(await screen.findByRole("button", { name: /report\.json/ }));
      // The parsed tree renders the field as a list row; the source-code
      // fallback (used when JSON parsing fails) has no rows.
      expect(await screen.findByRole("listitem")).toHaveTextContent('message:"build 🎉 完成"');
    },
  );

  it.each([
    ["little-endian", true],
    ["big-endian", false],
  ])("ArchivePreview reads a UTF-16 %s text file", async (_order, littleEndian) => {
    const text = "\ufeffbuild 完成";
    const bytes = new Uint8Array(text.length * 2);
    const view = new DataView(bytes.buffer);
    [...text].forEach((ch, i) => view.setUint16(i * 2, ch.charCodeAt(0), littleEndian));
    const data = toArrayBuffer(zipSync({ "build.log": bytes }));
    render(wrapQuery(<ArchivePreview data={data} format="zip" onErrorFallback={() => <div>err</div>} />));

    fireEvent.click(await screen.findByRole("button", { name: /build\.log/ }));
    expect(await screen.findByText("build 完成")).toBeTruthy();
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

  it("SpreadsheetPreview preserves three sheets including apostrophe names (`总计`, `O'Brien`, `Details`)", async () => {
    const data = buildCustomXlsx([
      {
        name: "总计",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1" t="inlineStr"><is><t>总收入</t></is></c></row>` +
          `<row r="2"><c r="A2"><v>100</v></c></row>` +
          `</sheetData></worksheet>`,
      },
      {
        name: "O'Brien",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1" t="inlineStr"><is><t>Owner</t></is></c></row>` +
          `<row r="2"><c r="A2" t="inlineStr"><is><t>Conan</t></is></c></row>` +
          `</sheetData></worksheet>`,
      },
      {
        name: "Details",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1" t="inlineStr"><is><t>Note</t></is></c></row>` +
          `<row r="2"><c r="A2" t="inlineStr"><is><t>Final</t></is></c></row>` +
          `</sheetData></worksheet>`,
      },
    ]);

    render(<SpreadsheetPreview data={data} onErrorFallback={() => <div>err</div>} />);

    await waitFor(() => {
      expect(screen.getByTestId("spreadsheet-preview")).toBeTruthy();
    });
    const tabs = screen.getAllByRole("tab").map((el) => el.textContent);
    expect(tabs).toEqual(["总计", "O'Brien", "Details"]);
    expect(screen.getByText("总收入")).toBeTruthy();

    fireEvent.click(screen.getByRole("tab", { name: "O'Brien" }));
    await waitFor(() => {
      expect(screen.getByText("Owner")).toBeTruthy();
    });

    fireEvent.click(screen.getByRole("tab", { name: "Details" }));
    await waitFor(() => {
      expect(screen.getByText("Note")).toBeTruthy();
    });
  });

  it("SpreadsheetPreview enforces pre-allocation span and cumulative budgets on XLSX (primary + fallback) and lazy XLS", async () => {
    const tightBudget: spreadsheetBudget.SpreadsheetBudget = {
      maxRows: 50,
      maxCols: 10,
      maxSheetCells: 120,
      maxTotalCells: 150,
    };

    // 1) Sparse XLSX with 2 cells at A1 and A50003: aborted before dense allocation.
    const sparseXlsx = buildCustomXlsx([
      {
        name: "Sparse",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1"><v>1</v></c></row>` +
          `<row r="50003"><c r="A50003"><v>2</v></c></row>` +
          `</sheetData></worksheet>`,
      },
    ]);
    const { unmount } = render(
      <SpreadsheetPreview
        data={sparseXlsx}
        budget={tightBudget}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>sparse-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("sparse-too-large")).toBeTruthy();
    });
    unmount();

    // 2) Fallback path (when workbook.xml descriptors return null): still rejects before readXlsxFile.
    const descSpy = vi
      .spyOn(spreadsheetBudget, "readXlsxSheetDescriptors")
      .mockResolvedValueOnce(null);
    const { unmount: unmountFallback } = render(
      <SpreadsheetPreview
        data={sparseXlsx}
        budget={tightBudget}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>fallback-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("fallback-too-large")).toBeTruthy();
    });
    descSpy.mockRestore();
    unmountFallback();

    // 3) Multi-sheet XLSX cumulative budget: Sheet 1 (20x5 = 100 <= 150) renders;
    // switching to Sheet 2 (20x5 = 100 -> cumulative 200 > 150) triggers too-large fallback.
    const multiXlsx = buildCustomXlsx([
      {
        name: "Part1",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1" t="inlineStr"><is><t>Alpha</t></is></c></row>` +
          `<row r="20"><c r="E20"><v>1</v></c></row>` +
          `</sheetData></worksheet>`,
      },
      {
        name: "Part2",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1" t="inlineStr"><is><t>Beta</t></is></c></row>` +
          `<row r="20"><c r="E20"><v>2</v></c></row>` +
          `</sheetData></worksheet>`,
      },
    ]);
    const { unmount: unmountMulti } = render(
      <SpreadsheetPreview
        data={multiXlsx}
        budget={tightBudget}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>cumulative-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("Alpha")).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("tab", { name: "Part2" }));
    await waitFor(() => {
      expect(screen.getByText("cumulative-too-large")).toBeTruthy();
    });
    // Sheet tabs remain visible so the reader can switch back to previously loaded small sheets.
    fireEvent.click(screen.getByRole("tab", { name: "Part1" }));
    await waitFor(() => {
      expect(screen.getByText("Alpha")).toBeTruthy();
    });
    unmountMulti();

    // 4) Implicit row numbers after cell `r="A4"` (7 rows in Sheet 1, 2x2 in Sheet 2 = 11 cells):
    // rejects before readSheet when maxRows=5 or maxTotalCells=9, and preserves tab switching back.
    const implicitRowXlsx = buildCustomXlsx([
      {
        name: "Implicit",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row><c r="A4"><v>101</v></c></row>` +
          `<row><c><v>102</v></c></row>` +
          `<row><c><v>103</v></c></row>` +
          `<row><c><v>104</v></c></row>` +
          `</sheetData></worksheet>`,
      },
      {
        name: "TwoByTwo",
        xml:
          `<?xml version="1.0" encoding="UTF-8"?>` +
          `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
          `<row r="1"><c r="A1"><v>1</v></c><c r="B1"><v>2</v></c></row>` +
          `<row r="2"><c r="A2"><v>3</v></c><c r="B2"><v>4</v></c></row>` +
          `</sheetData></worksheet>`,
      },
    ]);
    const { unmount: unmountImplicitRows } = render(
      <SpreadsheetPreview
        data={implicitRowXlsx}
        budget={{ maxRows: 5, maxCols: 10, maxSheetCells: 50, maxTotalCells: 100 }}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>implicit-rows-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("implicit-rows-too-large")).toBeTruthy();
    });
    unmountImplicitRows();

    const { unmount: unmountImplicitTotal } = render(
      <SpreadsheetPreview
        data={implicitRowXlsx}
        budget={{ maxRows: 20, maxCols: 10, maxSheetCells: 20, maxTotalCells: 9 }}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>implicit-total-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByTestId("spreadsheet-preview")).toBeTruthy();
      expect(screen.getByText(/6 rows/)).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("tab", { name: "TwoByTwo" }));
    await waitFor(() => {
      expect(screen.getByText("implicit-total-too-large")).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("tab", { name: "Implicit" }));
    await waitFor(() => {
      expect(screen.getByTestId("spreadsheet-preview")).toBeTruthy();
      expect(screen.getByText(/6 rows/)).toBeTruthy();
    });
    unmountImplicitTotal();

    // 5) Lazy BIFF8 .xls: Sheet 1 renders cleanly without expanding sparse inactive Sheet 2;
    // switching to Sheet 2 triggers too-large fallback before allocating 1000x50 cells,
    // and switching back restores Sheet 1.
    const sparseXls = buildSparseTwoSheetXls();
    render(
      <SpreadsheetPreview
        data={sparseXls}
        budget={tightBudget}
        onErrorFallback={() => <div>err</div>}
        onTooLargeFallback={() => <div>xls-too-large</div>}
      />,
    );
    await waitFor(() => {
      expect(screen.getByText("Key")).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("tab", { name: "SparseInactive" }));
    await waitFor(() => {
      expect(screen.getByText("xls-too-large")).toBeTruthy();
    });
    fireEvent.click(screen.getByRole("tab", { name: "Compact" }));
    await waitFor(() => {
      expect(screen.getByText("Key")).toBeTruthy();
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
