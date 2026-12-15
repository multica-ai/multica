"use client";

/**
 * SpreadsheetPreview — multi-sheet `.xlsx` (OOXML) and `.xls` (BIFF8) viewer
 * backed by the shared virtualized `TableGrid`.
 *
 * Security & memory bounds:
 *   - `.xlsx`: inspects the ZIP central directory (`assertZipUnpackBudget`)
 *     before decompressing any entry, reads sheet names from `xl/workbook.xml`,
 *     and parses ONLY the active sheet on demand via `readSheet` (caching
 *     visited sheets per workbook).
 *   - `.xls`: parsed by our zero-dependency OLE2/BIFF8 reader (`parseXlsWorkbook`)
 *     with cycle detection, 32 MiB stream ceiling, and 50k row cap.
 */

import { useEffect, useRef, useState } from "react";
import { Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { TableGrid } from "./table-preview";
import { toTable, type ParsedTable } from "./utils/parse-delimited";
import { isOle2Container, parseXlsWorkbook } from "./utils/parse-xls";
import {
  assertZipUnpackBudget,
  PreviewBudgetExceededError,
  readSmallZipEntry,
} from "./utils/zip-budget";

const MAX_SHEET_ROWS = 50_000;

interface ParsedSheet {
  name: string;
  table: ParsedTable;
  truncated: boolean;
}

function formatCellValue(value: string | number | boolean | Date | null | undefined): string {
  if (value === null || value === undefined) return "";
  if (value instanceof Date) {
    if (Number.isNaN(value.getTime())) return "";
    const iso = value.toISOString();
    return iso.endsWith("T00:00:00.000Z") ? iso.slice(0, 10) : iso.slice(0, 19).replace("T", " ");
  }
  if (typeof value === "boolean") return value ? "TRUE" : "FALSE";
  return String(value);
}

function decodeXmlEntities(text: string): string {
  return text
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'");
}

/**
 * Extracts ordered sheet names from `xl/workbook.xml` without inflating any
 * worksheet XML. Returns `null` if the workbook XML is absent or unusual so
 * callers can fall back to `readXlsxFile`.
 */
async function readXlsxSheetNames(data: ArrayBuffer): Promise<string[] | null> {
  const xmlBytes = await readSmallZipEntry(data, "xl/workbook.xml");
  if (!xmlBytes) return null;
  const xml = new TextDecoder("utf-8").decode(xmlBytes);
  const names: string[] = [];
  const sheetTagRe = /<sheet\b[^>]*\bname=(["'])([^"']*)\1/gi;
  let match: RegExpExecArray | null;
  while ((match = sheetTagRe.exec(xml)) !== null) {
    names.push(decodeXmlEntities(match[2]!));
  }
  return names.length > 0 ? names : null;
}

async function parseSingleXlsxSheet(
  data: ArrayBuffer,
  sheetName: string,
): Promise<ParsedSheet> {
  const { readSheet } = await import("read-excel-file/universal-single-thread");
  const rows = await readSheet(data, sheetName);
  const truncated = rows.length > MAX_SHEET_ROWS + 1;
  const rawRows = truncated ? rows.slice(0, MAX_SHEET_ROWS + 1) : rows;
  const stringRows = rawRows.map((row) => row.map(formatCellValue));
  return {
    name: sheetName,
    table: toTable(stringRows),
    truncated,
  };
}

export function SpreadsheetPreview({
  data,
  onErrorFallback,
  onTooLargeFallback,
}: {
  data: ArrayBuffer;
  onErrorFallback: (message?: string) => React.ReactNode;
  onTooLargeFallback?: () => React.ReactNode;
}) {
  const { t } = useT("editor");
  const [status, setStatus] = useState<
    | { kind: "loading" }
    | { kind: "too_large" }
    | { kind: "error" }
    | { kind: "ready"; sheetNames: string[]; format: "xlsx" | "xls" }
  >({ kind: "loading" });
  const [activeIndex, setActiveIndex] = useState(0);
  const [activeSheet, setActiveSheet] = useState<ParsedSheet | null>(null);
  const [sheetLoading, setSheetLoading] = useState(false);
  const sheetCacheRef = useRef<Map<number, ParsedSheet>>(new Map());

  // Initialize workbook metadata (sheet list for XLSX; full sheets for XLS).
  useEffect(() => {
    let cancelled = false;
    sheetCacheRef.current = new Map();
    setStatus({ kind: "loading" });
    setActiveIndex(0);
    setActiveSheet(null);

    async function init() {
      const bytes = new Uint8Array(data);
      if (isOle2Container(bytes)) {
        const xlsSheets = parseXlsWorkbook(data);
        if (xlsSheets.length === 0) throw new Error("No worksheets in workbook");
        const cache = new Map<number, ParsedSheet>();
        xlsSheets.forEach((s, idx) => {
          cache.set(idx, {
            name: s.name,
            table: toTable(s.rows),
            truncated: s.truncated,
          });
        });
        if (cancelled) return;
        sheetCacheRef.current = cache;
        setActiveSheet(cache.get(0) ?? null);
        setStatus({
          kind: "ready",
          sheetNames: xlsSheets.map((s) => s.name),
          format: "xls",
        });
        return;
      }

      // OOXML (.xlsx): verify ZIP unpack budget BEFORE decompressing any sheet.
      await assertZipUnpackBudget(data);
      const names = await readXlsxSheetNames(data);
      if (names && names.length > 0) {
        const first = await parseSingleXlsxSheet(data, names[0]!);
        if (cancelled) return;
        sheetCacheRef.current.set(0, first);
        setActiveSheet(first);
        setStatus({ kind: "ready", sheetNames: names, format: "xlsx" });
        return;
      }

      // Fallback for non-standard workbook XML paths.
      const { default: readXlsxFile } = await import("read-excel-file/universal-single-thread");
      const allSheets = await readXlsxFile(data);
      if (allSheets.length === 0) throw new Error("No worksheets in workbook");
      const cache = new Map<number, ParsedSheet>();
      allSheets.forEach((s, idx) => {
        const truncated = s.data.length > MAX_SHEET_ROWS + 1;
        const rawRows = truncated ? s.data.slice(0, MAX_SHEET_ROWS + 1) : s.data;
        cache.set(idx, {
          name: s.sheet,
          table: toTable(rawRows.map((row) => row.map(formatCellValue))),
          truncated,
        });
      });
      if (cancelled) return;
      sheetCacheRef.current = cache;
      setActiveSheet(cache.get(0) ?? null);
      setStatus({
        kind: "ready",
        sheetNames: allSheets.map((s) => s.sheet),
        format: "xlsx",
      });
    }

    init().catch((error: unknown) => {
      if (cancelled) return;
      if (error instanceof PreviewBudgetExceededError) {
        setStatus({ kind: "too_large" });
      } else {
        setStatus({ kind: "error" });
      }
    });

    return () => {
      cancelled = true;
    };
  }, [data]);

  // Lazily parse newly selected XLSX sheets on demand.
  useEffect(() => {
    if (status.kind !== "ready") return;
    const cached = sheetCacheRef.current.get(activeIndex);
    if (cached) {
      setActiveSheet(cached);
      setSheetLoading(false);
      return;
    }
    if (status.format !== "xlsx") return;
    const sheetName = status.sheetNames[activeIndex];
    if (!sheetName) return;

    let cancelled = false;
    setSheetLoading(true);
    parseSingleXlsxSheet(data, sheetName).then(
      (parsed) => {
        if (cancelled) return;
        sheetCacheRef.current.set(activeIndex, parsed);
        setActiveSheet(parsed);
        setSheetLoading(false);
      },
      (error: unknown) => {
        if (cancelled) return;
        setSheetLoading(false);
        if (error instanceof PreviewBudgetExceededError) {
          setStatus({ kind: "too_large" });
        } else {
          setStatus({ kind: "error" });
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [activeIndex, data, status]);

  if (status.kind === "loading" || (status.kind === "ready" && !activeSheet && sheetLoading)) {
    return (
      <div className="dark flex h-full items-center justify-center gap-2 text-body text-muted-foreground">
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
        {t(($) => $.attachment.preview_loading)}
      </div>
    );
  }

  if (status.kind === "too_large") {
    return <>{onTooLargeFallback ? onTooLargeFallback() : onErrorFallback()}</>;
  }

  if (status.kind === "error" || !activeSheet) {
    return <>{onErrorFallback()}</>;
  }

  const sheetTabs = status.sheetNames.length > 1 ? (
    <div
      role="tablist"
      aria-label={t(($) => $.attachment.spreadsheet_sheets)}
      className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border bg-muted/40 px-2 py-1.5"
    >
      {status.sheetNames.map((name, index) => {
        const selected = index === activeIndex;
        return (
          <button
            key={`${name}:${index}`}
            type="button"
            role="tab"
            aria-selected={selected}
            onClick={() => setActiveIndex(index)}
            className={cn(
              "shrink-0 rounded-md px-2.5 py-1 text-caption font-medium transition-colors",
              selected
                ? "bg-background text-foreground shadow-surface"
                : "text-muted-foreground hover:bg-muted hover:text-foreground",
            )}
          >
            {name}
          </button>
        );
      })}
    </div>
  ) : undefined;

  return (
    <TableGrid
      key={activeIndex}
      header={activeSheet.table.header}
      rows={activeSheet.table.rows}
      columnCount={activeSheet.table.columnCount}
      headerSlot={sheetTabs}
      footerExtra={
        activeSheet.truncated
          ? ` · ${t(($) => $.attachment.spreadsheet_truncated, { max: MAX_SHEET_ROWS })}`
          : undefined
      }
      testId="spreadsheet-preview"
    />
  );
}
