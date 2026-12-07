"use client";

import type { ReactNode } from "react";
import type { Editor } from "@tiptap/react";
import type { Node as ProseMirrorNode } from "@tiptap/pm/model";
import {
  ArrowDown,
  ArrowLeft,
  ArrowRight,
  ArrowUp,
  ChevronDown,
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
import type { RichTableActionTarget } from "../../rich-content/rich-table";

const triggerClass =
  "flex h-6 min-w-6 items-center justify-center gap-0.5 rounded-md border border-border bg-background px-1 text-muted-foreground shadow-sm transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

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
        <ChevronDown className="size-3" />
      </DropdownMenuTrigger>
      <DropdownMenuContent align={align} side="bottom" className="w-48">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** The cursor inside one specific table cell, rather than the editor's previous selection. */
function cellCursorPosition(
  node: ProseMirrorNode,
  getPos: () => number | undefined,
  rowIndex: number,
  columnIndex: number,
): number | null {
  const tableStart = getPos();
  const row = node.child(rowIndex);
  if (tableStart == null || row.childCount === 0) return null;

  let rowOffset = 0;
  for (let index = 0; index < rowIndex; index++) rowOffset += node.child(index).nodeSize;

  const cellIndex = Math.min(columnIndex, row.childCount - 1);
  const cell = row.child(cellIndex);
  let cellOffset = 0;
  for (let index = 0; index < cellIndex; index++) cellOffset += row.child(index).nodeSize;

  const cellStart = tableStart + 1 + rowOffset + 1 + cellOffset;
  return Math.min(cellStart + 2, cellStart + cell.nodeSize - 2);
}

export function TableRowActions({
  editor,
  node,
  getPos,
  target,
  onOpenChange,
}: {
  editor: Editor;
  node: ProseMirrorNode;
  getPos: () => number | undefined;
  target: RichTableActionTarget;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("editor");
  const position = cellCursorPosition(node, getPos, target.rowIndex, target.columnIndex);
  if (position == null) return null;
  const label = `${t(($) => $.table.row_actions)} ${target.rowIndex + 1}`;
  const canDelete = node.childCount > 1;

  return (
    <TableActionMenu
      label={label}
      icon={<Rows3 className="size-3.5" />}
      onOpenChange={onOpenChange}
    >
      <DropdownMenuItem
        onClick={() =>
          editor.chain().focus(position, { scrollIntoView: false }).addRowBefore().run()
        }
      >
        <ArrowUp className="size-3.5" />
        {t(($) => $.table.insert_row_above)}
      </DropdownMenuItem>
      <DropdownMenuItem
        onClick={() =>
          editor.chain().focus(position, { scrollIntoView: false }).addRowAfter().run()
        }
      >
        <ArrowDown className="size-3.5" />
        {t(($) => $.table.insert_row_below)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDelete}
        onClick={() => editor.chain().focus(position, { scrollIntoView: false }).deleteRow().run()}
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_row)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}

export function TableColumnActions({
  editor,
  node,
  getPos,
  target,
  onOpenChange,
}: {
  editor: Editor;
  node: ProseMirrorNode;
  getPos: () => number | undefined;
  target: RichTableActionTarget;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useT("editor");
  const position = cellCursorPosition(node, getPos, target.rowIndex, target.columnIndex);
  if (position == null) return null;
  const label = `${t(($) => $.table.column_actions)} ${target.columnIndex + 1}`;
  const canDelete = (node.firstChild?.childCount ?? 0) > 1;

  return (
    <TableActionMenu
      label={label}
      icon={<Columns3 className="size-3.5" />}
      align="end"
      onOpenChange={onOpenChange}
    >
      <DropdownMenuItem
        onClick={() =>
          editor.chain().focus(position, { scrollIntoView: false }).addColumnBefore().run()
        }
      >
        <ArrowLeft className="size-3.5" />
        {t(($) => $.table.insert_column_left)}
      </DropdownMenuItem>
      <DropdownMenuItem
        onClick={() =>
          editor.chain().focus(position, { scrollIntoView: false }).addColumnAfter().run()
        }
      >
        <ArrowRight className="size-3.5" />
        {t(($) => $.table.insert_column_right)}
      </DropdownMenuItem>
      <DropdownMenuSeparator />
      <DropdownMenuItem
        variant="destructive"
        disabled={!canDelete}
        onClick={() =>
          editor.chain().focus(position, { scrollIntoView: false }).deleteColumn().run()
        }
      >
        <Trash2 className="size-3.5" />
        {t(($) => $.table.delete_column)}
      </DropdownMenuItem>
    </TableActionMenu>
  );
}
