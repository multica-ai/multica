"use client";

import { useMemo, useState } from "react";
import { ListTodo } from "@multica/ui/icons";
import type { IssueWorkflow } from "@multica/core/types";
import { PropertyPicker, PickerItem } from "./property-picker";
import { useT } from "../../../i18n";

/** Above this many options the flat list stops being scannable. */
const SEARCH_THRESHOLD = 9;

/**
 * Picks one of a project's bound workflows for a new issue (MUL-12100).
 * Callers pass the bindings in binding order — the create dialog holds them
 * anyway to validate the seed — and hide the picker when there are fewer than
 * two: with one workflow the project default is the only sensible value.
 */
export function WorkflowPicker({
  workflowId,
  options,
  onUpdate,
  triggerRender,
  tooltip,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  align = "start",
}: {
  /** The current selection; null shows no row checked and no name. */
  workflowId: string | null;
  /** The project's bound workflows, in binding order. */
  options: IssueWorkflow[];
  onUpdate: (workflowId: string | null) => void;
  triggerRender?: React.ReactElement;
  /** Hover tooltip naming the property; hidden while the picker is open. */
  tooltip?: React.ReactNode;
  open?: boolean;
  onOpenChange?: (v: boolean) => void;
  align?: "start" | "center" | "end";
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const [query, setQuery] = useState("");
  const { t } = useT("issues");

  const current = options.find((workflow) => workflow.id === workflowId) ?? null;
  const options_ = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return options;
    return options.filter((workflow) => workflow.name.toLowerCase().includes(q));
  }, [options, query]);

  return (
    <PropertyPicker
      open={open}
      onOpenChange={(v) => {
        if (!v) setQuery("");
        setOpen(v);
      }}
      width="w-56"
      align={align}
      triggerRender={triggerRender}
      tooltip={tooltip}
      searchable={options.length > SEARCH_THRESHOLD}
      searchPlaceholder={t(($) => $.workflows.settings.filter_projects)}
      onSearchChange={setQuery}
      trigger={
        current ? (
          <>
            <ListTodo className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{current.name}</span>
          </>
        ) : null
      }
    >
      {options_.map((workflow) => (
        <PickerItem
          key={workflow.id}
          selected={workflow.id === workflowId}
          onClick={() => {
            setOpen(false);
            setQuery("");
            onUpdate(workflow.id);
          }}
        >
          <ListTodo className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
          <span className="min-w-12 truncate">{workflow.name}</span>
          {workflow.is_default && (
            <span className="ml-auto shrink-0 pl-2 text-caption text-muted-foreground">
              {t(($) => $.workflows.default_name)}
            </span>
          )}
        </PickerItem>
      ))}
    </PropertyPicker>
  );
}
