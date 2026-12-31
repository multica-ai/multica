"use client";

import { useState } from "react";
import { Milestone } from "@multica/ui/icons";
import type { UpdateIssueRequest } from "@multica/core/types";
import { PropertyPicker, PickerItem } from "./property-picker";
import { useT } from "../../../i18n";

/**
 * Highest stage assigned among a parent's children (0 when none are staged).
 * Tells {@link StagePicker} how far to extend its option list so an already-used
 * higher stage stays selectable when creating or editing a sibling.
 */
export function maxSiblingStage(children: readonly { stage: number | null }[]): number {
  return children.reduce((m, c) => (c.stage != null && c.stage > m ? c.stage : m), 0);
}

const DEFAULT_STAGES = 10;
const CONTIGUOUS_LIMIT = 100;
const MAX_STAGE = 2_147_483_647; // The API stores a positive int32.

export function stageOptions(stage: number | null, maxStage = 0): number[] {
  const highest = Math.max(stage ?? 0, maxStage);
  // A sparse stage number must never determine the size of an allocation.
  const end = highest > CONTIGUOUS_LIMIT ? DEFAULT_STAGES : Math.max(DEFAULT_STAGES, highest + 1);
  const options = Array.from({ length: end }, (_, i) => i + 1);
  if (highest > CONTIGUOUS_LIMIT) {
    if (stage != null && stage > end && stage < highest) options.push(stage);
    options.push(highest);
    if (highest < MAX_STAGE) options.push(highest + 1);
  }
  return options;
}

function matchingStages(options: number[], query: string): number[] {
  const input = query.trim();
  if (!input) return options;
  const stage = Number(input);
  if (!/^\d+$/.test(input) || stage < 1 || stage > MAX_STAGE) return [];

  // Enter commits the first match. Always put the exact number ahead of
  // prefix matches, including when it isn't one of the suggested stages.
  return [stage, ...options.filter((n) => n !== stage && String(n).startsWith(String(stage)))];
}

export function StagePicker({
  stage,
  onUpdate,
  maxStage = 0,
  trigger: customTrigger,
  triggerRender,
  tooltip,
  header,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  align,
  defaultOpen = false,
}: {
  stage: number | null;
  onUpdate: (updates: Partial<UpdateIssueRequest>) => void;
  /** Highest stage among siblings, so the picker can offer one beyond it. */
  maxStage?: number;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement;
  /** Hover tooltip naming the property; hidden while the picker is open. */
  tooltip?: React.ReactNode;
  header?: React.ReactNode;
  open?: boolean;
  onOpenChange?: (v: boolean) => void;
  align?: "start" | "center" | "end";
  /** Open the picker on first mount (progressive-disclosure sidebars). */
  defaultOpen?: boolean;
}) {
  const [internalOpen, setInternalOpen] = useState(defaultOpen);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const { t } = useT("issues");

  const [query, setQuery] = useState("");
  const options = open ? matchingStages(stageOptions(stage, maxStage), query) : [];

  return (
    <PropertyPicker
      open={open}
      onOpenChange={setOpen}
      width="w-52 max-h-(--available-height)"
      listMaxHeight="max-h-96"
      searchInputMode="numeric"
      searchable
      searchPlaceholder={t(($) => $.stage.placeholder)}
      onSearchChange={setQuery}
      align={align}
      triggerRender={triggerRender}
      tooltip={tooltip}
      header={header}
      trigger={
        customTrigger ?? (
          <>
            <Milestone className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">
              {stage == null
                ? t(($) => $.stage.none)
                : t(($) => $.stage.value, { n: stage })}
            </span>
          </>
        )
      }
    >
      {/* "No stage" — always the first row, matching every other picker. Keeps
          the value rows' icon column so the labels line up. */}
      <PickerItem
        emptyValue
        selected={stage == null}
        onClick={() => {
          onUpdate({ stage: null });
          setOpen(false);
        }}
      >
        <span className="inline-flex items-center gap-1.5 text-caption text-muted-foreground">
          <Milestone className="h-3 w-3 shrink-0" />
          <span className="truncate">{t(($) => $.stage.none)}</span>
        </span>
      </PickerItem>
      {open && options.length === 0 && (
        <div role="status" className="px-2 py-2 text-caption text-muted-foreground">
          {t(($) => $.stage.invalid, { max: MAX_STAGE })}
        </div>
      )}
      {options.map((s) => (
        <PickerItem
          key={s}
          selected={s === stage}
          onClick={() => {
            onUpdate({ stage: s });
            setOpen(false);
          }}
        >
          <span className="inline-flex items-center gap-1.5 text-caption">
            <Milestone className="h-3 w-3 shrink-0 text-muted-foreground" />
            {t(($) => $.stage.value, { n: s })}
          </span>
        </PickerItem>
      ))}
    </PropertyPicker>
  );
}
