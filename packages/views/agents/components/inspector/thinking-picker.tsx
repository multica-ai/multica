"use client";

import { useState } from "react";
import { Brain, ChevronDown } from "@multica/ui/icons";
import type { RuntimeModelThinkingLevel } from "@multica/core/types";
import { Label } from "@multica/ui/components/ui/label";
import {
  PickerItem,
  PropertyPicker,
} from "../../../issues/components/pickers";
import { CHIP_CLASS } from "./chip";
import { useT } from "../../../i18n";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";

/**
 * Per-agent reasoning/effort picker (MUL-2339). Renders only when the
 * current model exposes a non-empty `supported_levels` set — Claude, Codex,
 * and OpenCode today; every other provider gets nothing. The catalog is daemon-
 * discovered, so the value/label pairs match each CLI's own UI (`Low`,
 * `Extra high`, …) verbatim; never normalised across providers.
 *
 * Empty string is the "no override" sentinel: the backend omits the
 * effort flag entirely and the upstream CLI's own config / built-in
 * default decides what the model runs at. We render that state as
 * "Follow CLI config" rather than singling out one level as the
 * factory default, because the actual default at runtime is owned by
 * the user's local CLI install, not by Multica's catalog.
 */
export function ThinkingPicker({
  value,
  levels,
  canEdit = true,
  allowClear = true,
  inheritedLevelLabel,
  variant = "chip",
  showLabel = true,
  onChange,
}: {
  /** Persisted thinking_level — "" means "follow local CLI config" (or the
   *  model's own built-in tier when `inheritedLevelLabel` is supplied). */
  value: string;
  /** Supported levels for the current (runtime, model) pair. Usually
   *  non-empty when the row is shown, but the stale-orphan clear path
   *  in ThinkingPropRow mounts the picker with an empty list plus a
   *  persisted value so the user can see and clear the dangling token. */
  levels: RuntimeModelThinkingLevel[];
  /** When false, render a static read-only display and skip the popover. */
  canEdit?: boolean;
  /** ZCode requires an explicit reasoning level for reasoning-capable models. */
  allowClear?: boolean;
  /** Display label of the built-in effort tier encoded in a legacy model ID
   *  (e.g. "High" for Antigravity `gemini-4-neon-high`). Shown when `value`
   *  is empty and used in the clear-override button copy without writing back
   *  the inherited level. */
  inheritedLevelLabel?: string;
  variant?: "chip" | "field";
  showLabel?: boolean;
  onChange: (next: string) => Promise<void> | void;
}) {
  const { t } = useT("agents");
  const [open, setOpen] = useState(false);

  const selected = value ? levels.find((l) => l.value === value) : undefined;
  const emptyLabel = inheritedLevelLabel
    ? t(($) => $.pickers.thinking_inherited_from_model, {
        level: inheritedLevelLabel,
      })
    : t(($) => $.pickers.thinking_default);
  // Unknown-but-set value (model swap that dropped the option, CLI upgrade
  // that trimmed the catalog): show the raw token so the user can see what
  // is actually persisted and clear it, rather than silently labelling it
  // "Default" when the backend would still send the stale value.
  const triggerLabel = selected ? selected.label : value || emptyLabel;
  const clearLabel = inheritedLevelLabel
    ? t(($) => $.pickers.thinking_restore_model_level, {
        level: inheritedLevelLabel,
      })
    : t(($) => $.pickers.thinking_clear);
  const clearTitle = inheritedLevelLabel
    ? t(($) => $.pickers.thinking_restore_model_level_title, {
        level: inheritedLevelLabel,
      })
    : t(($) => $.pickers.thinking_clear_title);
  const triggerTitle = t(($) => $.pickers.thinking_tooltip, {
    value: triggerLabel,
  });

  const select = async (next: string) => {
    setOpen(false);
    if (next !== value) await onChange(next);
  };

  if (!canEdit) {
    if (variant === "field") {
      const control = (
        <div className="flex min-h-10 items-center gap-2 rounded-lg border border-input bg-input/50 px-3 text-body text-muted-foreground">
          <Brain className="h-4 w-4 shrink-0" aria-hidden="true" />
          <span className="min-w-0 truncate">{triggerLabel}</span>
        </div>
      );
      if (!showLabel) return control;
      return (
        <div className="flex min-w-0 flex-col">
          <Label>{t(($) => $.inspector.prop_thinking)}</Label>
          <div className="mt-1.5">{control}</div>
        </div>
      );
    }
    return (
      <span
        className="min-w-0 truncate px-1.5 py-0.5 font-mono text-micro text-muted-foreground"
        title={triggerTitle}
      >
        {triggerLabel}
      </span>
    );
  }

  const picker = (
    <PropertyPicker
      open={open}
      onOpenChange={setOpen}
      width={
        variant === "field"
          ? "w-[var(--anchor-width)] min-w-[14rem] max-w-md"
          : "w-auto min-w-[14rem] max-w-md"
      }
      align="start"
      tooltip={triggerTitle}
      triggerRender={
        <button
          type="button"
          className={
            variant === "field"
              ? `${showLabel ? "mt-1.5 " : ""}flex min-h-10 w-full min-w-0 items-center gap-2 rounded-lg border border-input bg-transparent px-3 text-left text-body transition-colors hover:bg-muted focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring`
              : CHIP_CLASS
          }
          aria-label={triggerTitle}
        />
      }
      trigger={
        <>
          {variant === "field" ? (
            <Brain
              className="h-4 w-4 shrink-0 text-muted-foreground"
              aria-hidden="true"
            />
          ) : null}
          <span
            className={
              variant === "field"
                ? "min-w-0 flex-1 truncate"
                : "min-w-0 truncate font-mono text-micro"
            }
          >
            {triggerLabel}
          </span>
          {variant === "field" ? (
            <ChevronDown
              className={`h-4 w-4 shrink-0 text-muted-foreground transition-transform ${
                open ? "rotate-180" : ""
              }`}
              aria-hidden="true"
            />
          ) : null}
        </>
      }
    >
      {levels.map((l) => (
        <PickerItem
          key={l.value}
          selected={l.value === value}
          onClick={() => void select(l.value)}
        >
          {/* PickerItem wraps children in a flex `<span>`. Putting a
              `<div>` inside that <span> is block-in-inline (invalid HTML5)
              and triggers browser quirks that shift descendant x-position.
              Use a `<span>` with explicit `block` + `text-left` so layout
              is deterministic across rows regardless of whether the label
              row has the `default` badge sibling. */}
          {/* No model-factory-default badge here on purpose: when the
              picker is "Follow CLI config" (value === ""), Multica omits
              `--effort` and the local CLI config decides — the model's
              factory default is irrelevant to what actually fires, so
              flagging one option as "default" was misleading. */}
          <span className="block min-w-0 flex-1 text-left">
            <span className="truncate text-label font-medium">{l.label}</span>
            {l.description && (
              <span className="mt-0.5 block text-micro leading-snug text-muted-foreground">
                {l.description}
              </span>
            )}
          </span>
        </PickerItem>
      ))}

      {value && allowClear && (
        <TooltipHint label={clearTitle}>
          <button
            type="button"
            onClick={() => void select("")}
            className="mt-1 flex w-full items-center border-t px-3 py-2 text-left text-caption text-muted-foreground transition-colors hover:bg-accent/50"
          >
            {clearLabel}
          </button>
        </TooltipHint>
      )}
    </PropertyPicker>
  );

  if (variant === "field") {
    if (!showLabel) return picker;
    return (
      <div className="flex min-w-0 flex-col">
        <Label>{t(($) => $.inspector.prop_thinking)}</Label>
        {picker}
      </div>
    );
  }

  return picker;
}
