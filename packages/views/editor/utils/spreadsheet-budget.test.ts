// @vitest-environment node
import { describe, expect, it } from "vitest";
import { strToU8, zipSync } from "fflate";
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
});
