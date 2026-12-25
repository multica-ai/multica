// @vitest-environment node
import { describe, expect, it } from "vitest";
import { strToU8, zipSync } from "fflate";
import { readSheet } from "read-excel-file/universal-single-thread";
import {
  assertAllXlsxSheetsBudget,
  assertXlsxSheetBudget,
  inspectWorksheetXmlSpan,
  readXlsxSheetDescriptors,
  type SpreadsheetBudget,
} from "./spreadsheet-budget";
import { PreviewBudgetExceededError } from "./zip-budget";

function toArrayBuffer(u8: Uint8Array): ArrayBuffer {
  const copy = new Uint8Array(u8.byteLength);
  copy.set(u8);
  return copy.buffer;
}

function buildXlsxFromSheets(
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

describe("spreadsheet-budget", () => {
  it("reads sheet descriptors with apostrophes, CJK, and XML entities in exact order", async () => {
    const xlsx = buildXlsxFromSheets([
      { name: "总计", xml: `<worksheet><sheetData/></worksheet>` },
      { name: "O'Brien", xml: `<worksheet><sheetData/></worksheet>` },
      { name: 'R&D "Q4"', xml: `<worksheet><sheetData/></worksheet>` },
      { name: "Details", xml: `<worksheet><sheetData/></worksheet>` },
    ]);

    const descriptors = await readXlsxSheetDescriptors(xlsx);
    expect(descriptors).toEqual([
      { name: "总计", targetPath: "xl/worksheets/sheet1.xml" },
      { name: "O'Brien", targetPath: "xl/worksheets/sheet2.xml" },
      { name: 'R&D "Q4"', targetPath: "xl/worksheets/sheet3.xml" },
      { name: "Details", targetPath: "xl/worksheets/sheet4.xml" },
    ]);
  });

  it("inspects sparse, namespaced, and implicit-index worksheet XML spans without allocating rows", () => {
    const sparse =
      `<worksheet><dimension ref="A1:A50003"/><sheetData>` +
      `<row r="1"><c r="A1"><v>1</v></c></row>` +
      `<row r="50003"><c r="A50003"><v>2</v></c></row>` +
      `</sheetData></worksheet>`;
    expect(inspectWorksheetXmlSpan(sparse)).toEqual({
      maxRow: 50003,
      maxCol: 1,
      gridCells: 50003,
    });

    // Omitted <dimension> + namespace-prefixed tags + implicit row/cell indices.
    const namespaced =
      `<x:worksheet xmlns:x="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><x:sheetData>` +
      `<x:row><x:c><x:v>1</x:v></x:c><x:c><x:v>2</x:v></x:c></x:row>` +
      `<x:row><x:c r="Z100"><x:v>3</x:v></x:c></x:row>` +
      `</x:sheetData></x:worksheet>`;
    expect(inspectWorksheetXmlSpan(namespaced)).toEqual({
      maxRow: 100,
      maxCol: 26,
      gridCells: 2600,
    });
  });

  it("rejects sparse sheets and cumulative multi-sheet totals before allocation", async () => {
    const smallBudget: SpreadsheetBudget = {
      maxRows: 100,
      maxCols: 20,
      maxSheetCells: 500,
      maxTotalCells: 700,
    };

    const sparseXlsx = buildXlsxFromSheets([
      {
        name: "Sparse",
        xml: `<worksheet><sheetData><row r="1"><c r="A1"><v>1</v></c></row><row r="200"><c r="A200"><v>2</v></c></row></sheetData></worksheet>`,
      },
    ]);
    await expect(
      assertXlsxSheetBudget(sparseXlsx, "xl/worksheets/sheet1.xml", 0, smallBudget),
    ).rejects.toBeInstanceOf(PreviewBudgetExceededError);
    await expect(assertAllXlsxSheetsBudget(sparseXlsx, smallBudget)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );

    // Two sheets each 40x10 = 400 cells: individually within maxSheetCells (500),
    // cumulatively 800 > maxTotalCells (700).
    const twoSheetXlsx = buildXlsxFromSheets([
      {
        name: "S1",
        xml: `<worksheet><sheetData><row r="40"><c r="J40"><v>1</v></c></row></sheetData></worksheet>`,
      },
      {
        name: "S2",
        xml: `<worksheet><sheetData><row r="40"><c r="J40"><v>2</v></c></row></sheetData></worksheet>`,
      },
    ]);
    const afterFirst = await assertXlsxSheetBudget(
      twoSheetXlsx,
      "xl/worksheets/sheet1.xml",
      0,
      smallBudget,
    );
    expect(afterFirst).toBe(400);
    await expect(
      assertXlsxSheetBudget(twoSheetXlsx, "xl/worksheets/sheet2.xml", afterFirst, smallBudget),
    ).rejects.toBeInstanceOf(PreviewBudgetExceededError);
    await expect(assertAllXlsxSheetsBudget(twoSheetXlsx, smallBudget)).rejects.toBeInstanceOf(
      PreviewBudgetExceededError,
    );
  });

  it("counts implicit row numbers identically to explicit row numbers and readSheet, rejecting before allocation on both paths", async () => {
    const sheet2Xml =
      `<?xml version="1.0" encoding="UTF-8"?>` +
      `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
      `<row r="1"><c r="A1"><v>1</v></c><c r="B1"><v>2</v></c></row>` +
      `<row r="2"><c r="A2"><v>3</v></c><c r="B2"><v>4</v></c></row>` +
      `</sheetData></worksheet>`;

    // Explicit row indices: A4..A7 (7 rows, 1 col = 7 cells)
    const explicitSheet1Xml =
      `<?xml version="1.0" encoding="UTF-8"?>` +
      `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
      `<row r="4"><c r="A4"><v>1</v></c></row>` +
      `<row r="5"><c r="A5"><v>2</v></c></row>` +
      `<row r="6"><c r="A6"><v>3</v></c></row>` +
      `<row r="7"><c r="A7"><v>4</v></c></row>` +
      `</sheetData></worksheet>`;

    // Implicit row indices after first cell r="A4": must also resolve to rows 4, 5, 6, 7 (7 rows, 1 col = 7 cells)
    const implicitSheet1Xml =
      `<?xml version="1.0" encoding="UTF-8"?>` +
      `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
      `<row><c r="A4"><v>1</v></c></row>` +
      `<row><c><v>2</v></c></row>` +
      `<row><c><v>3</v></c></row>` +
      `<row><c><v>4</v></c></row>` +
      `</sheetData></worksheet>`;

    // 1) Pre-flight XML span matches between explicit and implicit forms.
    const explicitSpan = inspectWorksheetXmlSpan(explicitSheet1Xml);
    const implicitSpan = inspectWorksheetXmlSpan(implicitSheet1Xml);
    expect(explicitSpan).toEqual({ maxRow: 7, maxCol: 1, gridCells: 7 });
    expect(implicitSpan).toEqual(explicitSpan);

    const explicitXlsx = buildXlsxFromSheets([
      { name: "First", xml: explicitSheet1Xml },
      { name: "Second", xml: sheet2Xml },
    ]);
    const implicitXlsx = buildXlsxFromSheets([
      { name: "First", xml: implicitSheet1Xml },
      { name: "Second", xml: sheet2Xml },
    ]);

    // 2) Cross-check against real `readSheet` output (7 rows in First, 2x2 in Second = 11 total cells).
    for (const wb of [explicitXlsx, implicitXlsx]) {
      const s1 = await readSheet(wb, "First");
      const s2 = await readSheet(wb, "Second");
      expect(s1.length).toBe(7);
      expect(s1[0]?.length ?? 0).toBe(1);
      expect(s2.length).toBe(2);
      expect(s2[0]?.length ?? 0).toBe(2);
    }

    // 3) maxRows = 5: both per-sheet and all-sheets preflight reject both workbooks.
    const maxRowsBudget: SpreadsheetBudget = {
      maxRows: 5,
      maxCols: 10,
      maxSheetCells: 50,
      maxTotalCells: 100,
    };
    for (const wb of [explicitXlsx, implicitXlsx]) {
      await expect(
        assertXlsxSheetBudget(wb, "xl/worksheets/sheet1.xml", 0, maxRowsBudget),
      ).rejects.toBeInstanceOf(PreviewBudgetExceededError);
      await expect(assertAllXlsxSheetsBudget(wb, maxRowsBudget)).rejects.toBeInstanceOf(
        PreviewBudgetExceededError,
      );
    }

    // 4) maxTotalCells = 9: Sheet 1 (7 cells) passes, Sheet 2 (+4 = 11 > 9) rejected on both paths.
    const maxTotalBudget: SpreadsheetBudget = {
      maxRows: 20,
      maxCols: 10,
      maxSheetCells: 20,
      maxTotalCells: 9,
    };
    for (const wb of [explicitXlsx, implicitXlsx]) {
      const afterFirst = await assertXlsxSheetBudget(
        wb,
        "xl/worksheets/sheet1.xml",
        0,
        maxTotalBudget,
      );
      expect(afterFirst).toBe(7);
      await expect(
        assertXlsxSheetBudget(wb, "xl/worksheets/sheet2.xml", afterFirst, maxTotalBudget),
      ).rejects.toBeInstanceOf(PreviewBudgetExceededError);
      await expect(assertAllXlsxSheetsBudget(wb, maxTotalBudget)).rejects.toBeInstanceOf(
        PreviewBudgetExceededError,
      );
    }
  });
});
