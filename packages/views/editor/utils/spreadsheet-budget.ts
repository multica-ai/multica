/**
 * Pre-allocation cell and span budgets for `.xlsx` and `.xls` previews.
 *
 * Inspects workbook/worksheet XML (for `.xlsx`) or BIFF8 cell coordinates
 * (for `.xls`) BEFORE dense row/column matrices are allocated, so sparse or
 * multi-sheet workbooks exceeding safe memory limits abort early with
 * `PreviewBudgetExceededError` and guide the reader to download.
 */

import { PreviewBudgetExceededError, readSmallZipEntry } from "./zip-budget";

export interface SpreadsheetBudget {
  maxRows: number;
  maxCols: number;
  maxSheetCells: number;
  maxTotalCells: number;
}

export const DEFAULT_SPREADSHEET_BUDGET: SpreadsheetBudget = {
  maxRows: 50_000,
  maxCols: 512,
  maxSheetCells: 500_000,
  maxTotalCells: 1_000_000,
};

export interface XlsxSheetDescriptor {
  name: string;
  /** Resolved path inside the `.xlsx` ZIP archive, if found via rels. */
  targetPath: string | null;
}

export function columnLettersToIndex(letters: string): number {
  let col = 0;
  for (let i = 0; i < letters.length; i++) {
    const code = letters.charCodeAt(i);
    const upper = code >= 97 ? code - 32 : code;
    if (upper < 65 || upper > 90) return 0;
    col = col * 26 + (upper - 64);
  }
  return col;
}

export function parseCellRef(ref: string): { row: number; col: number } | null {
  const match = /^([A-Za-z]+)(\d+)$/.exec(ref.trim());
  if (!match) return null;
  const col = columnLettersToIndex(match[1]!);
  const row = Number.parseInt(match[2]!, 10);
  if (!Number.isFinite(row) || row <= 0 || col <= 0) return null;
  return { row, col };
}

function normalizeZipTargetPath(baseDir: string, target: string): string {
  const trimmed = target.trim().replace(/\\/g, "/");
  if (trimmed.startsWith("/")) return trimmed.slice(1);
  const combined = baseDir ? `${baseDir}/${trimmed}` : trimmed;
  const parts: string[] = [];
  for (const seg of combined.split("/")) {
    if (!seg || seg === ".") continue;
    if (seg === "..") parts.pop();
    else parts.push(seg);
  }
  return parts.join("/");
}

function decodeXmlEntities(text: string): string {
  return text
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
    .replace(/&#x([0-9a-fA-F]+);/g, (_, hex: string) =>
      String.fromCodePoint(Number.parseInt(hex, 16)),
    )
    .replace(/&#(\d+);/g, (_, dec: string) =>
      String.fromCodePoint(Number.parseInt(dec, 10)),
    );
}

/**
 * Parses an XML string using the native `DOMParser` when available (browsers
 * and jsdom). Returns `null` when unavailable or if the XML is malformed.
 */
function parseXmlDocument(xml: string): Document | null {
  if (typeof DOMParser === "undefined") return null;
  const doc = new DOMParser().parseFromString(xml, "application/xml");
  if (doc.getElementsByTagName("parsererror").length > 0) return null;
  return doc;
}

function getAttrByLocalName(el: Element, localName: string): string | null {
  const direct = el.getAttribute(localName);
  if (direct !== null) return direct;
  for (let i = 0; i < el.attributes.length; i++) {
    const attr = el.attributes[i]!;
    if (attr.localName === localName || attr.name.endsWith(`:${localName}`)) {
      return attr.value;
    }
  }
  return null;
}

function parseWorkbookXmlEntries(
  workbookXml: string,
  relsXml: string | null,
): XlsxSheetDescriptor[] | null {
  const relTargets = new Map<string, string>();
  if (relsXml) {
    const relDoc = parseXmlDocument(relsXml);
    if (relDoc) {
      const relNodes = relDoc.getElementsByTagName("*");
      for (let i = 0; i < relNodes.length; i++) {
        const node = relNodes[i]!;
        if (node.localName !== "Relationship") continue;
        const id = node.getAttribute("Id");
        const target = node.getAttribute("Target");
        if (id && target) {
          relTargets.set(id, normalizeZipTargetPath("xl", target));
        }
      }
    } else {
      const relRe = /<(?:[a-zA-Z0-9_-]+:)?Relationship\b([^>]*?)\/?>/gi;
      let m: RegExpExecArray | null;
      while ((m = relRe.exec(relsXml)) !== null) {
        const attrs = m[1]!;
        const id = /\bId=(?:"([^"]*)"|'([^']*)')/.exec(attrs);
        const target = /\bTarget=(?:"([^"]*)"|'([^']*)')/.exec(attrs);
        const idVal = id?.[1] ?? id?.[2];
        const targetVal = target?.[1] ?? target?.[2];
        if (idVal && targetVal) {
          relTargets.set(idVal, normalizeZipTargetPath("xl", targetVal));
        }
      }
    }
  }

  const doc = parseXmlDocument(workbookXml);
  if (doc) {
    const sheets: XlsxSheetDescriptor[] = [];
    const nodes = doc.getElementsByTagName("*");
    for (let i = 0; i < nodes.length; i++) {
      const node = nodes[i]!;
      if (node.localName !== "sheet") continue;
      const name = node.getAttribute("name");
      if (name === null) continue;
      const relId = getAttrByLocalName(node, "id");
      sheets.push({
        name,
        targetPath: relId ? (relTargets.get(relId) ?? null) : null,
      });
    }
    return sheets.length > 0 ? sheets : null;
  }

  // Fallback for Node environments without DOMParser: properly handle
  // double-quoted values containing single quotes (e.g. `name="O'Brien"`)
  // and single-quoted values containing double quotes.
  const sheets: XlsxSheetDescriptor[] = [];
  const tagRe = /<(?:[a-zA-Z0-9_-]+:)?sheet\b([^>]*?)\/?>/g;
  let m: RegExpExecArray | null;
  while ((m = tagRe.exec(workbookXml)) !== null) {
    const attrs = m[1]!;
    const nameMatch = /\bname=(?:"([^"]*)"|'([^']*)')/.exec(attrs);
    if (!nameMatch) continue;
    const rawName = nameMatch[1] ?? nameMatch[2] ?? "";
    const relMatch = /\b(?:[a-zA-Z0-9_-]+:)?id=(?:"([^"]*)"|'([^']*)')/.exec(attrs);
    const relId = relMatch?.[1] ?? relMatch?.[2] ?? null;
    sheets.push({
      name: decodeXmlEntities(rawName),
      targetPath: relId ? (relTargets.get(relId) ?? null) : null,
    });
  }
  return sheets.length > 0 ? sheets : null;
}

/**
 * Reads ordered worksheet descriptors (`name` + ZIP target path) from
 * `xl/workbook.xml` and `xl/_rels/workbook.xml.rels` using an XML parser.
 */
export async function readXlsxSheetDescriptors(
  data: ArrayBuffer,
): Promise<XlsxSheetDescriptor[] | null> {
  const [wbBytes, relsBytes] = await Promise.all([
    readSmallZipEntry(data, "xl/workbook.xml"),
    readSmallZipEntry(data, "xl/_rels/workbook.xml.rels"),
  ]);
  if (!wbBytes) return null;
  const decoder = new TextDecoder("utf-8");
  return parseWorkbookXmlEntries(
    decoder.decode(wbBytes),
    relsBytes ? decoder.decode(relsBytes) : null,
  );
}

/**
 * Computes the dense grid span (`maxRow` × `maxCol`) a worksheet XML will
 * cause `read-excel-file` to allocate, by checking `<dimension ref="...">`,
 * `<row r="...">`, and `<c r="...">` references without building a row matrix.
 */
export function inspectWorksheetXmlSpan(xml: string): {
  maxRow: number;
  maxCol: number;
  gridCells: number;
} {
  let maxRow = 0;
  let maxCol = 0;

  const dimMatch = /<(?:[a-zA-Z0-9_-]+:)?dimension\b[^>]*\bref=(?:"([^"]*)"|'([^']*)')/i.exec(xml);
  const dimRef = dimMatch?.[1] ?? dimMatch?.[2];
  if (dimRef) {
    for (const part of dimRef.split(":")) {
      const parsed = parseCellRef(part);
      if (parsed) {
        if (parsed.row > maxRow) maxRow = parsed.row;
        if (parsed.col > maxCol) maxCol = parsed.col;
      }
    }
  }

  // Scan <row>, </row>, and <c> tags in document order using the same
  // implicit row/column resolution rules as `read-excel-file` so worksheets
  // with omitted, stale, or namespace-prefixed <dimension> / `r` attributes
  // cannot undercount allocated rows or cells.
  let prevRowNumber = 0;
  let activeRowNumber: number | null = null;
  let inRow = false;
  let prevCellRow = 0;
  let prevCellCol = 0;

  const finalizeOpenRow = () => {
    if (!inRow) return;
    const resolvedRow = activeRowNumber ?? prevRowNumber + 1;
    prevRowNumber = resolvedRow;
    if (resolvedRow > maxRow) maxRow = resolvedRow;
    activeRowNumber = null;
    inRow = false;
  };

  const tagRe = /<(\/?)(?:[a-zA-Z0-9_-]+:)?(row|c)(?=[\s/>])([^>]*)>/g;
  let m: RegExpExecArray | null;
  while ((m = tagRe.exec(xml)) !== null) {
    const isClose = m[1] === "/";
    const tag = m[2]!;
    const attrs = m[3]!;
    if (tag === "row") {
      if (isClose) {
        finalizeOpenRow();
        continue;
      }
      finalizeOpenRow();
      const rMatch = /\br=(?:"(\d+)"|'(\d+)')/.exec(attrs);
      const rVal = rMatch ? Number.parseInt((rMatch[1] ?? rMatch[2])!, 10) : NaN;
      activeRowNumber = Number.isFinite(rVal) && rVal > 0 ? rVal : null;
      inRow = true;
      if (activeRowNumber !== null && activeRowNumber > maxRow) {
        maxRow = activeRowNumber;
      }
      if (attrs.trimEnd().endsWith("/")) {
        finalizeOpenRow();
      }
    } else if (!isClose) {
      const refMatch = /\br=(?:"([A-Za-z]+\d+)"|'([A-Za-z]+\d+)')/.exec(attrs);
      const parsed = refMatch ? parseCellRef((refMatch[1] ?? refMatch[2])!) : null;
      if (parsed) {
        if (activeRowNumber === null || parsed.row > activeRowNumber) {
          activeRowNumber = parsed.row;
        }
        prevCellRow = parsed.row;
        prevCellCol = parsed.col;
        if (parsed.row > maxRow) maxRow = parsed.row;
        if (parsed.col > maxCol) maxCol = parsed.col;
      } else {
        if (activeRowNumber === null) {
          activeRowNumber = prevRowNumber + 1;
        }
        const cellRow = activeRowNumber;
        const cellCol = prevCellRow === cellRow ? prevCellCol + 1 : 1;
        prevCellRow = cellRow;
        prevCellCol = cellCol;
        if (cellRow > maxRow) maxRow = cellRow;
        if (cellCol > maxCol) maxCol = cellCol;
      }
    }
  }
  finalizeOpenRow();

  return { maxRow, maxCol, gridCells: maxRow * maxCol };
}

/**
 * Checks a single sheet's dense dimensions against `budget` and the running
 * `cumulativeCells` total. Returns the new cumulative cell count or throws
 * `PreviewBudgetExceededError` before allocation.
 */
export function assertSheetSpanBudget(
  maxRow: number,
  maxCol: number,
  cumulativeCells: number,
  budget: SpreadsheetBudget = DEFAULT_SPREADSHEET_BUDGET,
): number {
  if (maxRow > budget.maxRows || maxCol > budget.maxCols) {
    throw new PreviewBudgetExceededError("Spreadsheet dimensions exceed preview limit");
  }
  const sheetCells = maxRow * maxCol;
  if (sheetCells > budget.maxSheetCells) {
    throw new PreviewBudgetExceededError("Worksheet cell count exceeds preview limit");
  }
  const nextTotal = cumulativeCells + sheetCells;
  if (nextTotal > budget.maxTotalCells) {
    throw new PreviewBudgetExceededError("Workbook cumulative cell count exceeds preview limit");
  }
  return nextTotal;
}

/**
 * Inspects a specific worksheet XML inside an `.xlsx` buffer before
 * `read-excel-file` parses it, returning the updated cumulative cell count.
 */
export async function assertXlsxSheetBudget(
  data: ArrayBuffer,
  targetPath: string,
  cumulativeCells: number,
  budget: SpreadsheetBudget = DEFAULT_SPREADSHEET_BUDGET,
): Promise<number> {
  const xmlBytes = await readSmallZipEntry(data, targetPath, 32 * 1024 * 1024);
  if (!xmlBytes) return cumulativeCells;
  const xml = new TextDecoder("utf-8").decode(xmlBytes);
  const { maxRow, maxCol } = inspectWorksheetXmlSpan(xml);
  return assertSheetSpanBudget(maxRow, maxCol, cumulativeCells, budget);
}

/**
 * Inspects every worksheet XML (`xl/worksheets/*.xml`) inside an `.xlsx`
 * buffer before falling back to `readXlsxFile(data)` (which parses all sheets).
 */
export async function assertAllXlsxSheetsBudget(
  data: ArrayBuffer,
  budget: SpreadsheetBudget = DEFAULT_SPREADSHEET_BUDGET,
): Promise<void> {
  const { unzipSync } = await import("fflate");
  const bytes = new Uint8Array(data);
  const worksheetNames: string[] = [];

  unzipSync(bytes, {
    filter(file) {
      if (/^xl\/worksheets\/[^/]+\.xml$/i.test(file.name)) {
        worksheetNames.push(file.name);
      }
      return false;
    },
  });

  let cumulative = 0;
  for (const name of worksheetNames) {
    cumulative = await assertXlsxSheetBudget(data, name, cumulative, budget);
  }
}
