"use client";

import type { ReactNode } from "react";
import type { ChainedCommands, Editor } from "@tiptap/core";
import { Selection } from "@tiptap/pm/state";
import { TableMap, cellAround } from "@tiptap/pm/tables";
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  Columns3,
  Rows3,
  Trash2,
} from "@multica/ui/icons";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useT } from "../../i18n";
import type { RichTableActionOptions } from "../../rich-content/rich-table";

const triggerClass =
  "flex size-6 items-center justify-center rounded-md border border-border bg-background px-1 text-muted-foreground shadow-sm transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

function TableActionMenu({
  label,
  icon,
  align = "start",
  onOpenChange,
  children,
}: {
  label: string;
  icon: ReactNode;
  align?: "start" | "end";
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
}) {
  return (
    <DropdownMenu onOpenChange={onOpenChange}>
      <DropdownMenuTrigger
        onMouseDown={(event) => event.preventDefault()}
        render={<button type="button" className={triggerClass} aria-label={label} title={label} />}
      >
        {icon}
      </DropdownMenuTrigger>
      <DropdownMenuContent align={align} side="bottom" className="w-48">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

interface TableCellTarget {
  /** Position before the cell, in the current document. */
  cellPos: number;
  row: number;
  column: number;
  rowCount: number;
  columnCount: number;
}

/**
 * Where a rendered cell is in the current document. Read on every render and
 * again on every click, so an edit made while a menu is open (a collaborator
 * typing above the table, a deleted row) never redirects an action to another
 * row or column; a cell that is gone resolves to null.
 */
function resolveTableCell(
  editor: Editor,
  getPos: () => number | undefined,
  cell: HTMLTableCellElement,
): TableCellTarget | null {
  const tablePos = getPos();
  if (tablePos == null || editor.isDestroyed || !cell.isConnected || !editor.view.dom.contains(cell)) {
    return null;
  }
  let inside: number;
  try {
    inside = editor.view.posAtDOM(cell, 0);
  } catch {
    return null;
  }
  const $cell = cellAround(editor.state.doc.resolve(inside));
  if (!$cell || $cell.before(-1) !== tablePos) return null;
  const map = TableMap.get($cell.node(-1));
  const rect = map.findCell($cell.pos - $cell.start(-1));
  return {
    cellPos: $cell.pos,
    row: rect.top,
    column: rect.left,
    rowCount: map.height,
    columnCount: map.width,
  };
}

// Markdown has no table without a header row: removing it, or inserting a row
// above it, would leave an empty header and turn the old header into a body row.
const canInsertRowAbove = (target: TableCellTarget) => target.row > 0;
const canDeleteRow = (target: TableCellTarget) => target.row > 0;
const canDeleteColumn = (target: TableCellTarget) => target.columnCount > 1;

function runInCell(
  editor: Editor,
  getPos: () => number | undefined,
  cell: HTMLTableCellElement,
  allowed: (target: TableCellTarget) => boolean,
  command: (chain: ChainedCommands) => ChainedCommands,
) {
  const target = resolveTableCell(editor, getPos, cell);
  if (!target || !allowed(target)) return;
  const chain = editor
    .chain()
    .focus(null, { scrollIntoView: false })
    // `near` finds a valid caret whatever the cell starts with.
    .command(({ tr }) => {
      tr.setSelection(Selection.near(tr.doc.resolve(target.cellPos + 1)));
      return true;
    });
  command(chain).run();
}

const always = () => true;

interface TableActionsProps extends RichTableActionOptions {
  editor: Editor;
  getPos: () => number | undefined;
  cell: HTMLTableCellElement;
}

export function TableRowActions({ editor, getPos, cell, onOpenChange }: TableActionsProps) {
  const { t } = useT("editor");
  const target = resolveTableCell(editor, getPos, cell);
  if (!target) return null;
  const label = `${t(($) => $.table.row_actions)} ${target.row + 1}`;
  const run = (allowed: (target: TableCellTarget) => boolean, command: (chain: ChainedCommands) => ChainedCommands) =>
    runInCell(editor, getPos, cell, allowed, command);

  return (
    <TableActionMenu label={label} icon={<Rows3 className="size-3.5" />} onOpenChange={onOpenChange}>
      <DropdownMenuItem
        disabled={!canInsertRowAbove(target)}
        onClick={() => run(canInsertRowAbove, (chain) => chain.addRowBefore())}
      >
        <ArrowUp className="size-3.5" />
        {t(($) => $.table.insert_row_above)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => run(always, (chain) => chain.addRowAfter())}>
        <ArrowDown className="size-3.5" />
        {t(($) => $.table.insert_row_below)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDeleteRow(target)}
        onClick={() => run(canDeleteRow, (chain) => chain.deleteRow())}
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_row)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}

export function TableColumnActions({ editor, getPos, cell, onOpenChange }: TableActionsProps) {
  const { t } = useT("editor");
  const target = resolveTableCell(editor, getPos, cell);
  if (!target) return null;
  const label = `${t(($) => $.table.column_actions)} ${target.column + 1}`;
  const run = (allowed: (target: TableCellTarget) => boolean, command: (chain: ChainedCommands) => ChainedCommands) =>
    runInCell(editor, getPos, cell, allowed, command);

  return (
    <TableActionMenu
      label={label}
      icon={<Columns3 className="size-3.5" />}
      align="end"
      onOpenChange={onOpenChange}
    >
      <DropdownMenuItem onClick={() => run(always, (chain) => chain.addColumnBefore())}>
        <ArrowLeft className="size-3.5" />
        {t(($) => $.table.insert_column_left)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => run(always, (chain) => chain.addColumnAfter())}>
        <ArrowRight className="size-3.5" />
        {t(($) => $.table.insert_column_right)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDeleteColumn(target)}
        onClick={() => run(canDeleteColumn, (chain) => chain.deleteColumn())}
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_column)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}
