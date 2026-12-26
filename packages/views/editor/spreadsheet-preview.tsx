"use client";

/**
 * SpreadsheetPreview — multi-sheet `.xlsx` (OOXML) and `.xls` (BIFF8) viewer
 * backed by the shared virtualized `TableGrid`.
 *
 * Security & memory bounds:
 *   - `.xlsx`: inspects the ZIP central directory (`assertZipUnpackBudget`),
 *     reads sheet descriptors via XML parser (`readXlsxSheetDescriptors`), and
 *     validates each sheet's row/col span & cumulative cell budget BEFORE
 *     `read-excel-file` allocates dense arrays (covering both the primary lazy
 *     `readSheet` path and the `readXlsxFile` fallback path).
 *   - `.xls`: opens lazily via `openXlsWorkbook` and decodes only the active
 *     sheet on demand, enforcing the same pre-allocation row/col span and
 *     cumulative cell limits.
 */

import { useEffect, useRef, useState } from "react";
import { Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { TableGrid } from "./table-preview";
import { toTable, type ParsedTable } from "./utils/parse-delimited";
import { isOle2Container, openXlsWorkbook, type XlsWorkbookHandle } from "./utils/parse-xls";
import {
  assertAllXlsxSheetsBudget,
  assertSheetSpanBudget,
  assertXlsxSheetBudget,
  DEFAULT_SPREADSHEET_BUDGET,
  readXlsxSheetDescriptors,
  type SpreadsheetBudget,
  type XlsxSheetDescriptor,
} from "./utils/spreadsheet-budget";
import { assertZipUnpackBudget, PreviewBudgetExceededError } from "./utils/zip-budget";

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

async function parseSingleXlsxSheet(
  data: ArrayBuffer,
  sheet: XlsxSheetDescriptor,
  cumulativeCells: number,
  budget: SpreadsheetBudget,
): Promise<{ parsed: ParsedSheet; nextCumulativeCells: number }> {
  // Check dense grid dimensions from raw worksheet XML BEFORE read-excel-file
  // allocates rows/columns.
  let nextCumulative = cumulativeCells;
  if (sheet.targetPath) {
    nextCumulative = await assertXlsxSheetBudget(data, sheet.targetPath, cumulativeCells, budget);
  } else {
    await assertAllXlsxSheetsBudget(data, budget);
  }

  const { readSheet } = await import("read-excel-file/universal-single-thread");
  const rows = await readSheet(data, sheet.name);
  const colCount = rows.reduce((max, row) => Math.max(max, row.length), 0);
  if (!sheet.targetPath) {
    nextCumulative = assertSheetSpanBudget(rows.length, colCount, cumulativeCells, budget);
  }

  const stringRows = rows.map((row) => row.map(formatCellValue));
  return {
    parsed: {
      name: sheet.name,
      table: toTable(stringRows),
      truncated: false,
    },
    nextCumulativeCells: nextCumulative,
  };
}

export function SpreadsheetPreview({
  data,
  onErrorFallback,
  onTooLargeFallback,
  budget = DEFAULT_SPREADSHEET_BUDGET,
}: {
  data: ArrayBuffer;
  onErrorFallback: (message?: string) => React.ReactNode;
  onTooLargeFallback?: () => React.ReactNode;
  budget?: SpreadsheetBudget;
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
  const [sheetError, setSheetError] = useState<"too_large" | "error" | null>(null);

  const sheetCacheRef = useRef<Map<number, ParsedSheet>>(new Map());
  const xlsHandleRef = useRef<XlsWorkbookHandle | null>(null);
  const xlsxDescriptorsRef = useRef<XlsxSheetDescriptor[]>([]);
  const xlsxCumulativeCellsRef = useRef(0);

  // Initialize workbook metadata and parse ONLY the first sheet on mount.
  useEffect(() => {
    let cancelled = false;
    sheetCacheRef.current = new Map();
    xlsHandleRef.current = null;
    xlsxDescriptorsRef.current = [];
    xlsxCumulativeCellsRef.current = 0;
    setStatus({ kind: "loading" });
    setActiveIndex(0);
    setActiveSheet(null);
    setSheetError(null);

    async function init() {
      const bytes = new Uint8Array(data);
      if (isOle2Container(bytes)) {
        const handle = openXlsWorkbook(data, budget);
        if (handle.sheetNames.length === 0) throw new Error("No worksheets in workbook");
        const firstRaw = handle.readSheet(0);
        const first: ParsedSheet = {
          name: firstRaw.name,
          table: toTable(firstRaw.rows),
          truncated: firstRaw.truncated,
        };
        if (cancelled) return;
        xlsHandleRef.current = handle;
        sheetCacheRef.current.set(0, first);
        setActiveSheet(first);
        setStatus({
          kind: "ready",
          sheetNames: handle.sheetNames,
          format: "xls",
        });
        return;
      }

      // OOXML (.xlsx): verify ZIP unpack budget BEFORE decompressing any sheet.
      await assertZipUnpackBudget(data);
      const descriptors = await readXlsxSheetDescriptors(data);
      if (descriptors && descriptors.length > 0) {
        const { parsed: first, nextCumulativeCells } = await parseSingleXlsxSheet(
          data,
          descriptors[0]!,
          0,
          budget,
        );
        if (cancelled) return;
        xlsxDescriptorsRef.current = descriptors;
        xlsxCumulativeCellsRef.current = nextCumulativeCells;
        sheetCacheRef.current.set(0, first);
        setActiveSheet(first);
        setStatus({
          kind: "ready",
          sheetNames: descriptors.map((d) => d.name),
          format: "xlsx",
        });
        return;
      }

      // Non-standard workbook XML fallback: inspect EVERY worksheet XML span
      // and cumulative cell total BEFORE calling readXlsxFile.
      await assertAllXlsxSheetsBudget(data, budget);
      const { default: readXlsxFile } = await import("read-excel-file/universal-single-thread");
      const allSheets = await readXlsxFile(data);
      if (allSheets.length === 0) throw new Error("No worksheets in workbook");
      const cache = new Map<number, ParsedSheet>();
      let cumulative = 0;
      allSheets.forEach((s, idx) => {
        const colCount = s.data.reduce((max, row) => Math.max(max, row.length), 0);
        cumulative = assertSheetSpanBudget(s.data.length, colCount, cumulative, budget);
        cache.set(idx, {
          name: s.sheet,
          table: toTable(s.data.map((row) => row.map(formatCellValue))),
          truncated: false,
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
  }, [data, budget]);

  // Lazily parse newly selected sheets on demand (both `.xlsx` and `.xls`).
  useEffect(() => {
    if (status.kind !== "ready") return;
    const cached = sheetCacheRef.current.get(activeIndex);
    if (cached) {
      setSheetError(null);
      setActiveSheet(cached);
      setSheetLoading(false);
      return;
    }

    if (status.format === "xls") {
      const handle = xlsHandleRef.current;
      if (!handle) return;
      try {
        const raw = handle.readSheet(activeIndex);
        const parsed: ParsedSheet = {
          name: raw.name,
          table: toTable(raw.rows),
          truncated: raw.truncated,
        };
        sheetCacheRef.current.set(activeIndex, parsed);
        setSheetError(null);
        setActiveSheet(parsed);
        setSheetLoading(false);
      } catch (error: unknown) {
        setActiveSheet(null);
        setSheetLoading(false);
        setSheetError(error instanceof PreviewBudgetExceededError ? "too_large" : "error");
      }
      return;
    }

    const descriptor = xlsxDescriptorsRef.current[activeIndex];
    if (!descriptor) return;

    let cancelled = false;
    setSheetError(null);
    setSheetLoading(true);
    parseSingleXlsxSheet(data, descriptor, xlsxCumulativeCellsRef.current, budget).then(
      ({ parsed, nextCumulativeCells }) => {
        if (cancelled) return;
        xlsxCumulativeCellsRef.current = nextCumulativeCells;
        sheetCacheRef.current.set(activeIndex, parsed);
        setSheetError(null);
        setActiveSheet(parsed);
        setSheetLoading(false);
      },
      (error: unknown) => {
        if (cancelled) return;
        setActiveSheet(null);
        setSheetLoading(false);
        setSheetError(error instanceof PreviewBudgetExceededError ? "too_large" : "error");
      },
    );
    return () => {
      cancelled = true;
    };
  }, [activeIndex, data, status, budget]);

  if (status.kind === "loading") {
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

  if (status.kind === "error") {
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

  if (sheetError) {
    const fallback =
      sheetError === "too_large"
        ? (onTooLargeFallback ? onTooLargeFallback() : onErrorFallback())
        : onErrorFallback();
    if (!sheetTabs) {
      return <>{fallback}</>;
    }
    return (
      <div className="flex h-full w-full flex-col px-6 pb-6 pt-2">
        <div className="mx-auto w-full shrink-0 overflow-hidden rounded-lg bg-background text-foreground">
          {sheetTabs}
        </div>
        <div className="flex min-h-0 flex-1 items-center justify-center">{fallback}</div>
      </div>
    );
  }

  if (sheetLoading || !activeSheet) {
    const spinner = (
      <div className="dark flex h-full items-center justify-center gap-2 text-body text-muted-foreground">
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
        {t(($) => $.attachment.preview_loading)}
      </div>
    );
    if (!sheetTabs) return spinner;
    return (
      <div className="flex h-full w-full flex-col px-6 pb-6 pt-2">
        <div className="mx-auto w-full shrink-0 overflow-hidden rounded-lg bg-background text-foreground">
          {sheetTabs}
        </div>
        <div className="flex min-h-0 flex-1 items-center justify-center">{spinner}</div>
      </div>
    );
  }

  return (
    <TableGrid
      key={activeIndex}
      header={activeSheet.table.header}
      rows={activeSheet.table.rows}
      columnCount={activeSheet.table.columnCount}
      headerSlot={sheetTabs}
      footerExtra={
        activeSheet.truncated
          ? ` · ${t(($) => $.attachment.spreadsheet_truncated, { max: budget.maxRows })}`
          : undefined
      }
      testId="spreadsheet-preview"
    />
  );
}
