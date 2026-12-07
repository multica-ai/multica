"use client";

import type { ReactNode } from "react";
import { useEditorState, type Editor } from "@tiptap/react";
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
import { DeferredTooltip } from "../../common/deferred-tooltip";

const triggerClass =
  "flex h-6 items-center justify-center gap-0.5 rounded-sm px-1 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:pointer-events-none disabled:opacity-40";

// Keep the editor selection without asking ProseMirror to scroll it into view.
// A NodeView toolbar is already visible; scrolling would also make the commands
// depend on layout APIs that are absent in the test DOM.
function commandChain(editor: Editor) {
  return editor.chain().focus(undefined, { scrollIntoView: false });
}

function TableActionMenu({
  label,
  icon,
  disabled,
  children,
}: {
  label: string;
  icon: ReactNode;
  disabled: boolean;
  children: ReactNode;
}) {
  return (
    <DropdownMenu>
      <DeferredTooltip
        content={label}
        openOnFocus
        trigger={
          <DropdownMenuTrigger
            disabled={disabled}
            onMouseDown={(event) => event.preventDefault()}
            render={<button type="button" className={triggerClass} aria-label={label} />}
          >
            {icon}
            <ChevronDown className="size-3" />
          </DropdownMenuTrigger>
        }
      />
      <DropdownMenuContent align="end" side="bottom" className="w-48">
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function TableEditControls({
  editor,
  getPos,
  nodeSize,
}: {
  editor: Editor;
  getPos: () => number | undefined;
  nodeSize: number;
}) {
  const { t } = useT("editor");
  const selectionInTable = useEditorState({
    editor,
    selector: ({ editor: current }) => {
      const start = getPos();
      if (start == null) return false;
      const { from, to, $from, $to } = current.state.selection;
      const endpointInCell = (resolved: typeof $from) => {
        for (let depth = resolved.depth; depth > 0; depth--) {
          const name = resolved.node(depth).type.name;
          if (name === "tableCell" || name === "tableHeader") return true;
          if (name === "table") return false;
        }
        return false;
      };
      return from >= start && to <= start + nodeSize && endpointInCell($from) && endpointInCell($to);
    },
  });

  const canAddRowBefore = selectionInTable && editor.can().addRowBefore();
  const canAddRowAfter = selectionInTable && editor.can().addRowAfter();
  const canDeleteRow = selectionInTable && editor.can().deleteRow();
  const canAddColumnBefore = selectionInTable && editor.can().addColumnBefore();
  const canAddColumnAfter = selectionInTable && editor.can().addColumnAfter();
  const canDeleteColumn = selectionInTable && editor.can().deleteColumn();

  return (
    <>
      <TableActionMenu
        label={t(($) => $.table.row_actions)}
        icon={<Rows3 className="size-3.5" />}
        disabled={!selectionInTable}
      >
        <DropdownMenuItem
          disabled={!canAddRowBefore}
          onClick={() => commandChain(editor).addRowBefore().run()}
        >
          <ArrowUp className="size-3.5" />
          {t(($) => $.table.insert_row_above)}
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={!canAddRowAfter}
          onClick={() => commandChain(editor).addRowAfter().run()}
        >
          <ArrowDown className="size-3.5" />
          {t(($) => $.table.insert_row_below)}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          disabled={!canDeleteRow}
          onClick={() => commandChain(editor).deleteRow().run()}
        >
          <Trash2 className="size-3.5" />
          {t(($) => $.table.delete_row)}
        </DropdownMenuItem>
      </TableActionMenu>
      <TableActionMenu
        label={t(($) => $.table.column_actions)}
        icon={<Columns3 className="size-3.5" />}
        disabled={!selectionInTable}
      >
        <DropdownMenuItem
          disabled={!canAddColumnBefore}
          onClick={() => commandChain(editor).addColumnBefore().run()}
        >
          <ArrowLeft className="size-3.5" />
          {t(($) => $.table.insert_column_left)}
        </DropdownMenuItem>
        <DropdownMenuItem
          disabled={!canAddColumnAfter}
          onClick={() => commandChain(editor).addColumnAfter().run()}
        >
          <ArrowRight className="size-3.5" />
          {t(($) => $.table.insert_column_right)}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem
          variant="destructive"
          disabled={!canDeleteColumn}
          onClick={() => commandChain(editor).deleteColumn().run()}
        >
          <Trash2 className="size-3.5" />
          {t(($) => $.table.delete_column)}
        </DropdownMenuItem>
      </TableActionMenu>
    </>
  );
}
