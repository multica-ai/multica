"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import type { ChainedCommands, Editor } from "@tiptap/core";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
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
import {
  RICH_TABLE_FOCUS_ACTIONS_EVENT,
  type RichTableActionOptions,
} from "../../rich-content/rich-table";

const triggerClass =
  "flex size-6 items-center justify-center rounded-md border border-border bg-background px-1 text-muted-foreground shadow-surface transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

interface TableCellTarget {
  /** Position before the cell, in the current document. */
  cellPos: number;
  row: number;
  column: number;
  rowSpan: number;
  columnSpan: number;
  columnCount: number;
}

/**
 * Where a rendered cell is in the current document. Read on every render and
 * again on every click; a cell that is gone resolves to null.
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
    rowSpan: rect.bottom - rect.top,
    columnSpan: rect.right - rect.left,
    columnCount: map.width,
  };
}

// Markdown has no table without a header row: removing it, or inserting a row
// above it, would leave an empty header and turn the old header into a body row.
// A merged cell spans several rows or columns; deleting through it would take
// all of them, not the one the user meant.
const canInsertRowAbove = (target: TableCellTarget) => target.row > 0;
const canDeleteRow = (target: TableCellTarget) => target.row > 0 && target.rowSpan === 1;
const canDeleteColumn = (target: TableCellTarget) => target.columnCount > 1 && target.columnSpan === 1;
const always = () => true;

type Allowed = (target: TableCellTarget) => boolean;
type TableCommand = (chain: ChainedCommands) => ChainedCommands;

/**
 * A menu bound to one cell. Opening it records the cell's node; while it is
 * open, the menu acts only if that node is still where the cell resolves. A
 * collaborator's change can hand the cell's DOM to a different cell, so the
 * DOM alone does not identify it. When the node is gone, the menu closes.
 */
function useCellMenu(
  editor: Editor,
  getPos: () => number | undefined,
  cell: HTMLTableCellElement,
  onOpenChange: (open: boolean) => void,
) {
  const [open, setOpen] = useState(false);
  const pinned = useRef<ProseMirrorNode | null>(null);
  const target = resolveTableCell(editor, getPos, cell);
  const stillPinned = (current: TableCellTarget | null): current is TableCellTarget =>
    current !== null && (!open || editor.state.doc.nodeAt(current.cellPos) === pinned.current);

  const changeOpen = (next: boolean) => {
    pinned.current = next && target ? editor.state.doc.nodeAt(target.cellPos) : null;
    setOpen(next);
    onOpenChange(next);
  };
  const stale = open && !stillPinned(target);
  const changeOpenRef = useRef(changeOpen);
  const openRef = useRef(open);
  useEffect(() => {
    changeOpenRef.current = changeOpen;
    openRef.current = open;
  });
  useEffect(() => {
    if (stale) changeOpenRef.current(false);
  }, [stale]);
  // Unmounted with the menu open: release the frame's hold on this cell.
  useEffect(() => () => {
    if (openRef.current) changeOpenRef.current(false);
  }, []);

  const run = (allowed: Allowed, command: TableCommand) => {
    const current = resolveTableCell(editor, getPos, cell);
    if (!stillPinned(current) || !allowed(current)) {
      changeOpen(false);
      return;
    }
    const chain = editor
      .chain()
      .focus(null, { scrollIntoView: false })
      // `near` finds a valid caret whatever the cell starts with.
      .command(({ tr }) => {
        tr.setSelection(Selection.near(tr.doc.resolve(current.cellPos + 1)));
        return true;
      });
    command(chain).run();
  };

  return { target: stale ? null : target, open, changeOpen, run };
}

function TableActionMenu({
  editor,
  label,
  icon,
  align = "start",
  open,
  onOpenChange,
  children,
}: {
  editor: Editor;
  label: string;
  icon: ReactNode;
  align?: "start" | "end";
  open: boolean;
  onOpenChange: (open: boolean) => void;
  children: ReactNode;
}) {
  return (
    <DropdownMenu open={open} onOpenChange={onOpenChange}>
      <DropdownMenuTrigger
        onMouseDown={(event) => event.preventDefault()}
        onKeyDown={(event) => {
          // Back to the cell the handles belong to.
          if (event.key === "Escape" && !open) {
            event.preventDefault();
            editor.commands.focus(null, { scrollIntoView: false });
          }
        }}
        render={<button type="button" className={triggerClass} aria-label={label} title={label} />}
      >
        {icon}
      </DropdownMenuTrigger>
      {/* Closed from the keyboard, focus goes back to the handle; closed with
          the pointer, it does not, so the handles go on following the pointer. */}
      <DropdownMenuContent
        align={align}
        side="bottom"
        className="w-auto min-w-48"
        finalFocus={(closeType) => closeType === "keyboard"}
      >
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/**
 * The keyboard way to the handles: with the caret in a table cell, moves
 * focus to that cell's row handle; Tab then reaches the column handle, and
 * Escape comes back. Tab inside a table moves between cells, so it cannot.
 */
export function focusTableActions(editor: Editor): boolean {
  const $cell = cellAround(editor.state.selection.$head);
  if (!$cell) return false;
  const table = editor.view.nodeDOM($cell.before(-1));
  const cell = editor.view.nodeDOM($cell.pos);
  const frame = table instanceof HTMLElement ? table.querySelector(".rich-table") : null;
  if (!frame || !(cell instanceof HTMLTableCellElement)) return false;
  const event = new CustomEvent(RICH_TABLE_FOCUS_ACTIONS_EVENT, { detail: cell, cancelable: true });
  return !frame.dispatchEvent(event);
}

interface TableActionsProps extends RichTableActionOptions {
  editor: Editor;
  getPos: () => number | undefined;
  cell: HTMLTableCellElement;
}

export function TableRowActions({ editor, getPos, cell, onOpenChange }: TableActionsProps) {
  const { t } = useT("editor");
  const menu = useCellMenu(editor, getPos, cell, onOpenChange);
  const { target } = menu;
  if (!target) return null;
  const label = `${t(($) => $.table.row_actions)} ${target.row + 1}`;

  return (
    <TableActionMenu
      editor={editor}
      label={label}
      icon={<Rows3 className="size-3.5" />}
      open={menu.open}
      onOpenChange={menu.changeOpen}
    >
      <DropdownMenuItem
        disabled={!canInsertRowAbove(target)}
        onClick={() => menu.run(canInsertRowAbove, (chain) => chain.addRowBefore())}
      >
        <ArrowUp className="size-3.5" />
        {t(($) => $.table.insert_row_above)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => menu.run(always, (chain) => chain.addRowAfter())}>
        <ArrowDown className="size-3.5" />
        {t(($) => $.table.insert_row_below)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDeleteRow(target)}
        onClick={() => menu.run(canDeleteRow, (chain) => chain.deleteRow())}
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_row)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}

export function TableColumnActions({ editor, getPos, cell, onOpenChange }: TableActionsProps) {
  const { t } = useT("editor");
  const menu = useCellMenu(editor, getPos, cell, onOpenChange);
  const { target } = menu;
  if (!target) return null;
  const label = `${t(($) => $.table.column_actions)} ${target.column + 1}`;

  return (
    <TableActionMenu
      editor={editor}
      label={label}
      icon={<Columns3 className="size-3.5" />}
      align="end"
      open={menu.open}
      onOpenChange={menu.changeOpen}
    >
      <DropdownMenuItem onClick={() => menu.run(always, (chain) => chain.addColumnBefore())}>
        <ArrowLeft className="size-3.5" />
        {t(($) => $.table.insert_column_left)}
      </DropdownMenuItem>
      <DropdownMenuItem onClick={() => menu.run(always, (chain) => chain.addColumnAfter())}>
        <ArrowRight className="size-3.5" />
        {t(($) => $.table.insert_column_right)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDeleteColumn(target)}
        onClick={() => menu.run(canDeleteColumn, (chain) => chain.deleteColumn())}
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_column)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}
