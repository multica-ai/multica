"use client";

/**
 * SpreadsheetPreview — multi-sheet `.xlsx` viewer backed by `read-excel-file`
 * and the shared virtualized `TableGrid`.
 *
 * The parser is dynamically imported so initial page bundles pay zero cost
 * until a user opens a spreadsheet.
 */

import { useEffect, useState } from "react";
import { Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { TableGrid } from "./table-preview";
import { toTable, type ParsedTable } from "./utils/parse-delimited";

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

async function parseWorkbook(data: ArrayBuffer): Promise<ParsedSheet[]> {
  const { default: readXlsxFile } = await import("read-excel-file/universal-single-thread");
  const sheets = await readXlsxFile(data);
  return sheets.map((sheet) => {
    const truncated = sheet.data.length > MAX_SHEET_ROWS + 1;
    const rawRows = truncated ? sheet.data.slice(0, MAX_SHEET_ROWS + 1) : sheet.data;
    const stringRows = rawRows.map((row) => row.map(formatCellValue));
    return {
      name: sheet.sheet,
      table: toTable(stringRows),
      truncated,
    };
  });
}

export function SpreadsheetPreview({
  data,
  onErrorFallback,
}: {
  data: ArrayBuffer;
  onErrorFallback: (message?: string) => React.ReactNode;
}) {
  const { t } = useT("editor");
  const [state, setState] = useState<
    | { status: "loading" }
    | { status: "ready"; sheets: ParsedSheet[] }
    | { status: "error"; message: string }
  >({ status: "loading" });
  const [activeIndex, setActiveIndex] = useState(0);

  useEffect(() => {
    let cancelled = false;
    setState({ status: "loading" });
    setActiveIndex(0);
    parseWorkbook(data).then(
      (sheets) => {
        if (!cancelled) setState({ status: "ready", sheets });
      },
      (error: unknown) => {
        if (!cancelled) {
          setState({
            status: "error",
            message: error instanceof Error ? error.message : String(error),
          });
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [data]);

  if (state.status === "loading") {
    return (
      <div className="dark flex h-full items-center justify-center gap-2 text-body text-muted-foreground">
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
        {t(($) => $.attachment.preview_loading)}
      </div>
    );
  }

  if (state.status === "error" || state.sheets.length === 0) {
    return <>{onErrorFallback()}</>;
  }

  const sheet = state.sheets[activeIndex] ?? state.sheets[0]!;
  const sheetTabs = state.sheets.length > 1 ? (
    <div
      role="tablist"
      aria-label={t(($) => $.attachment.spreadsheet_sheets)}
      className="flex shrink-0 items-center gap-1 overflow-x-auto border-b border-border bg-muted/40 px-2 py-1.5"
    >
      {state.sheets.map((item, index) => {
        const selected = index === activeIndex;
        return (
          <button
            key={`${item.name}:${index}`}
            type="button"
            role="tab"
            aria-selected={selected}
            onClick={() => setActiveIndex(index)}
            className={cn(
              "shrink-0 rounded-md px-2.5 py-1 text-caption font-medium transition-colors",
              selected
                ? "bg-background text-foreground shadow-xs"
                : "text-muted-foreground hover:bg-muted hover:text-foreground",
            )}
          >
            {item.name}
          </button>
        );
      })}
    </div>
  ) : undefined;

  return (
    <TableGrid
      key={activeIndex}
      header={sheet.table.header}
      rows={sheet.table.rows}
      columnCount={sheet.table.columnCount}
      headerSlot={sheetTabs}
      footerExtra={
        sheet.truncated
          ? ` · ${t(($) => $.attachment.spreadsheet_truncated, { max: MAX_SHEET_ROWS })}`
          : undefined
      }
      testId="spreadsheet-preview"
    />
  );
}
