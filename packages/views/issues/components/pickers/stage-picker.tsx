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

/**
 * Cap on how far {@link stageOptions} expands the contiguous 1..N prefix.
 * Sparse or large values (a current stage or sibling max above this cap) are
 * included discretely, plus one beyond the highest value, instead of allocating
 * every integer up to that value — which would freeze the tab for a stage like
 * 3000001.
 */
export const CONTIGUOUS_STAGE_CAP = 20;

function isPositiveInt(n: number): boolean {
  return Number.isInteger(n) && n > 0 && Number.isSafeInteger(n);
}

/**
 * Stage options the picker offers. Always includes Stage 1–3 at a minimum, then
 * a contiguous prefix up to {@link CONTIGUOUS_STAGE_CAP}, any existing sparse
 * `stage` / `maxStage` values above that cap, and one beyond the highest value
 * so a new stage can be added.
 */
export function stageOptions(stage: number | null, maxStage = 0): number[] {
  const current = stage != null && isPositiveInt(stage) ? stage : 0;
  const sibling = isPositiveInt(maxStage) ? maxStage : 0;
  const highest = Math.max(current, sibling, 2);
  const top = highest + 1;
  const contiguousTop = Math.min(top, CONTIGUOUS_STAGE_CAP);

  const options = new Set<number>();
  for (let i = 1; i <= contiguousTop; i++) options.add(i);
  if (current > contiguousTop) options.add(current);
  if (sibling > contiguousTop) options.add(sibling);
  if (top > contiguousTop) options.add(top);
  return [...options].sort((a, b) => a - b);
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

  // Build the option list only while the popover is open. PropertyPicker still
  // receives these as children even when closed, so expanding them on every
  // render would freeze the issue page for a large stage value.
  const options = open ? stageOptions(stage, maxStage) : [];

  return (
    <PropertyPicker
      open={open}
      onOpenChange={setOpen}
      width="w-44"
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
      {open ? (
        <>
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
        </>
      ) : null}
    </PropertyPicker>
  );
}
