"use client";

import { useEffect, useId, useRef, useState } from "react";
import { CalendarDays, ExternalLink, X } from "@multica/ui/icons";
import { toast } from "sonner";
import type { Issue, IssueProperty, IssuePropertyValue } from "@multica/core/types";
import { hasUnknownActorRef, isListPropertyType, MAX_ISSUE_PROPERTY_SELECT_VALUES } from "@multica/core/types";
import {
  useSetIssueProperty,
  useUnsetIssueProperty,
} from "@multica/core/properties";
import { formatDateOnly } from "@multica/core/issues/date";
import {
  Popover,
  PopoverTrigger,
  PopoverContent,
} from "@multica/ui/components/ui/popover";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Input } from "@multica/ui/components/ui/input";
import { DateOnlyPopoverBody } from "../../../common/date-only-picker";
import { useIsIosStandalonePwa } from "../../../platform/standalone";
import { useLocale, useT } from "../../../i18n";
import { matchesPinyin } from "../../../editor/extensions/pinyin-match";
import { PropertyPicker, PickerItem, PickerEmpty } from "./property-picker";
import { IssuePropertyDisplay, IssuePropertyPicker } from "./issue-property-picker";
import { ActorPropertyPicker, ActorPropertyDisplay } from "./actor-property-picker";
import { paletteColor } from "@multica/core/appearance";

const EDITABLE_PROPERTY_TYPES = [
  "select",
  "multi_select",
  "date",
  "checkbox",
  "text",
  "number",
  "url",
  "actor",
  "multi_actor",
  "issue",
  "multi_issue",
  "multi_text",
  "multi_url",
];

/**
 * Whether the editor must degrade to read-only (Clear is still offered, so a
 * stale value can always be cleaned up). Three reasons:
 *
 *   1. The definition is archived.
 *   2. The definition's type is newer than this build.
 *   3. A single `actor` value references a kind this build cannot parse. It
 *      would otherwise render as empty and the user, believing the field is
 *      unset, would overwrite a value they were never shown. `multi_actor` is
 *      exempt: its toggle round-trips unknown entries instead of replacing the
 *      whole value (MUL-6286 review).
 */
export function isCustomPropertyReadOnly(
  property: IssueProperty,
  value: IssuePropertyValue | undefined,
): boolean {
  if (property.archived) return true;
  if (!EDITABLE_PROPERTY_TYPES.includes(property.type)) return true;
  if (property.type === "actor" && hasUnknownActorRef(value)) return true;
  return false;
}

/**
 * Value editor for one custom property on one issue. The editor shape
 * follows the definition type:
 *
 *   select        → PropertyPicker with one PickerItem per option
 *   multi_select  → PropertyPicker with toggling items (stays open)
 *   date          → Calendar popover (mirrors DueDatePicker)
 *   checkbox      → Yes / No picker
 *   issue / multi_issue → searchable issue references
 *   actor         → member picker (commits and closes)
 *   multi_actor   → member picker with toggling items (stays open)
 *   text/number/url → popover with an input, Enter commits
 *   multi_text/multi_url → popover with removable rows + an appending input
 *
 * Archived definitions render read-only: the popover only offers Clear
 * (the server rejects new values on archived properties but always allows
 * unset). Unknown types from newer servers degrade to the read-only view.
 */
export function CustomPropertyValueEditor({
  issue,
  property,
  compact,
  defaultOpen = false,
  open,
  onOpenChange,
}: {
  issue: Issue;
  property: IssueProperty;
  compact?: boolean;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
}) {
  const setProperty = useSetIssueProperty();
  const unsetProperty = useUnsetIssueProperty();
  const value = issue.properties[property.id];
  const onError = (error: unknown) =>
    toast.error(error instanceof Error ? error.message : String(error));

  return (
    <CustomPropertyValueInput
      key={`${issue.id}:${property.id}`}
      property={property}
      value={value}
      compact={compact}
      defaultOpen={defaultOpen}
      open={open}
      onOpenChange={onOpenChange}
      onChange={(next) => {
        // List editors await the write and show failures beside the draft.
        if (isListPropertyType(property.type) && !isCustomPropertyReadOnly(property, value)) {
          const variables = { issueId: issue.id, propertyId: property.id };
          return (next === undefined
            ? unsetProperty.mutateAsync(variables)
            : setProperty.mutateAsync({ ...variables, value: next })
          ).then(() => {});
        }
        if (next === undefined) {
          return unsetProperty.mutate(
            { issueId: issue.id, propertyId: property.id },
            { onError },
          );
        }
        return setProperty.mutate(
          { issueId: issue.id, propertyId: property.id, value: next },
          { onError },
        );
      }}
    />
  );
}

/**
 * Mutation-free custom-property editor. Create flows use this while an issue
 * still exists only as a draft; issue detail wraps it above with the normal
 * optimistic mutations. List editors await onChange before clearing the draft.
 */
export function CustomPropertyValueInput({
  property,
  value,
  onChange,
  compact,
  defaultOpen = false,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  trigger,
  triggerRender,
}: {
  property: IssueProperty;
  value: IssuePropertyValue | undefined;
  onChange: (value: IssuePropertyValue | undefined) => void | Promise<void>;
  compact?: boolean;
  defaultOpen?: boolean;
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement<Record<string, unknown>>;
}) {
  const { t } = useT("issues");
  const [internalOpen, setInternalOpen] = useState(defaultOpen);
  const [optionSearch, setOptionSearch] = useState("");
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const hasValue = value !== undefined;
  const options = property.config.options ?? [];
  const optionQuery = optionSearch.trim().toLowerCase();
  const filteredOptions = options.filter((option) =>
    option.name.toLowerCase().includes(optionQuery) || matchesPinyin(option.name, optionQuery),
  );

  const commit = (next: IssuePropertyValue) => onChange(next);
  const clear = () => onChange(undefined);
  const valueTrigger = trigger ?? (
    <CustomPropertyValueDisplay property={property} value={value} />
  );

  const emptyLabel = (
    <span className="text-muted-foreground">
      {t(($) => $.pickers.custom_property.empty)}
    </span>
  );

  // Empty value as the first row, not a footer button — the position every
  // other picker uses for "no value", and being a real row it can carry the
  // checkmark when the property is unset.
  const emptyRow = (
    <PickerItem
      emptyValue
      selected={!hasValue}
      onClick={() => {
        clear();
        setOpen(false);
      }}
    >
      <span className="text-muted-foreground">{t(($) => $.pickers.custom_property.none)}</span>
    </PickerItem>
  );

  const readOnly = isCustomPropertyReadOnly(property, value);

  if (readOnly) {
    return (
      <PropertyPicker
        open={open}
        onOpenChange={setOpen}
        align="start"
        trigger={valueTrigger}
        triggerRender={triggerRender}
      >
        {emptyRow}
        <p className="px-2 py-1.5 text-caption text-muted-foreground">
          {property.archived
            ? t(($) => $.pickers.custom_property.archived_hint)
            : t(($) => $.pickers.custom_property.unknown_value_hint)}
        </p>
      </PropertyPicker>
    );
  }

  switch (property.type) {
    case "select": {
      return (
        <PropertyPicker
          open={open}
          onOpenChange={setOpen}
          align="start"
          searchable={options.length > 7}
          onSearchChange={setOptionSearch}
          trigger={valueTrigger}
          triggerRender={triggerRender}
        >
          {emptyRow}
          {filteredOptions.map((option) => (
            <PickerItem
              key={option.id}
              selected={value === option.id}
              onClick={() => {
                commit(option.id);
                setOpen(false);
              }}
            >
              <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: paletteColor(option.color) }} />
              <span className="truncate">{option.name}</span>
            </PickerItem>
          ))}
          {filteredOptions.length === 0 && <PickerEmpty />}
        </PropertyPicker>
      );
    }
    case "multi_select": {
      const selected = Array.isArray(value) ? value : [];
      const atCapacity = selected.length >= MAX_ISSUE_PROPERTY_SELECT_VALUES;
      const toggle = (optionId: string) => {
        const next = selected.includes(optionId)
          ? selected.filter((id) => id !== optionId)
          : [...selected, optionId];
        if (next.length === 0) clear();
        else commit(next);
      };
      return (
        <PropertyPicker
          open={open}
          onOpenChange={setOpen}
          align="start"
          searchable={options.length > 7}
          onSearchChange={setOptionSearch}
          trigger={valueTrigger}
          triggerRender={triggerRender}
        >
          {emptyRow}
          {filteredOptions.map((option) => (
            <PickerItem
              key={option.id}
              selected={selected.includes(option.id)}
              disabled={atCapacity && !selected.includes(option.id)}
              onClick={() => toggle(option.id)}
            >
              <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: paletteColor(option.color) }} />
              <span className="truncate">{option.name}</span>
            </PickerItem>
          ))}
          {filteredOptions.length === 0 && <PickerEmpty />}
        </PropertyPicker>
      );
    }
    case "issue":
    case "multi_issue":
      return (
        <IssuePropertyPicker
          multiple={property.type === "multi_issue"}
          compact={compact}
          value={value}
          onChange={onChange}
          open={open}
          onOpenChange={setOpen}
          trigger={trigger}
          triggerRender={triggerRender}
          emptyRow={emptyRow}
        />
      );
    case "actor":
    case "multi_actor":
      return (
        <ActorPropertyPicker
          property={property}
          value={value}
          onChange={onChange}
          open={open}
          onOpenChange={setOpen}
          trigger={valueTrigger}
          triggerRender={triggerRender}
          emptyRow={emptyRow}
        />
      );
    case "multi_text":
    case "multi_url":
      return (
        <ListPropertyEditor
          property={property}
          value={value}
          open={open}
          onOpenChange={setOpen}
          onCommit={commit}
          onClear={clear}
          trigger={valueTrigger}
          triggerRender={triggerRender}
        />
      );
    case "date": {
      const dateStr = typeof value === "string" ? value : null;
      return (
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger
            className={triggerRender ? undefined : "flex items-center gap-1.5 cursor-pointer rounded-xs px-1 -mx-1 hover:bg-accent/30 transition-colors overflow-hidden"}
            render={triggerRender}
          >
            {valueTrigger}
          </PopoverTrigger>
          <PopoverContent className="w-auto gap-0 p-0" align="start">
            <DateOnlyPopoverBody
              value={dateStr}
              emptyLabel={t(($) => $.pickers.custom_property.none)}
              onSelect={(next) => {
                commit(next);
                setOpen(false);
              }}
              onClear={() => {
                clear();
                setOpen(false);
              }}
            />
          </PopoverContent>
        </Popover>
      );
    }
    case "checkbox":
      return (
        <PropertyPicker
          open={open}
          onOpenChange={setOpen}
          align="start"
          trigger={valueTrigger}
          triggerRender={triggerRender}
        >
          {emptyRow}
          <PickerItem
            selected={value === true}
            onClick={() => {
              commit(true);
              setOpen(false);
            }}
          >
            {t(($) => $.pickers.custom_property.true_label)}
          </PickerItem>
          <PickerItem
            selected={value === false}
            onClick={() => {
              commit(false);
              setOpen(false);
            }}
          >
            {t(($) => $.pickers.custom_property.false_label)}
          </PickerItem>
        </PropertyPicker>
      );
    default:
      return (
        <TextishPropertyEditor
          key={property.id}
          property={property}
          value={value}
          open={open}
          onOpenChange={setOpen}
          onCommit={commit}
          onClear={clear}
          emptyLabel={emptyLabel}
          trigger={valueTrigger}
          triggerRender={triggerRender}
        />
      );
  }
}

function PropertyLink({ href }: { href: string }) {
  const { t } = useT("issues");
  const standalone = useIsIosStandalonePwa();
  return (
    <IconButton
      label={t(($) => $.pickers.custom_property.open_link)}
      {...(standalone
        ? {
            nativeButton: false,
            role: "link",
            render: <a href={href} target="_blank" rel="noopener noreferrer" />,
          }
        : { type: "button" as const, onClick: () => window.open(href, "_blank", "noopener,noreferrer") })}
    >
      <ExternalLink className="size-3.5" />
    </IconButton>
  );
}

/** Popover-with-input editor shared by text / number / url. */
function TextishPropertyEditor({
  property,
  value,
  open,
  onOpenChange,
  onCommit,
  onClear,
  emptyLabel,
  trigger,
  triggerRender,
}: {
  property: IssueProperty;
  value: IssuePropertyValue | undefined;
  open: boolean;
  onOpenChange: (v: boolean) => void;
  onCommit: (next: IssuePropertyValue) => void;
  onClear: () => void;
  emptyLabel: React.ReactNode;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement<Record<string, unknown>>;
}) {
  const { t } = useT("issues");
  const saved = value === undefined ? "" : String(value);
  const [session, setSession] = useState({ open, baseline: saved, draft: saved });

  // Adopt live values only while clean. Keep the adopted baseline even if a
  // remote value happens to match the draft, so later updates cannot erase it.
  if (
    session.open !== open ||
    (open && session.draft === session.baseline && session.baseline !== saved)
  ) {
    setSession({ open, baseline: saved, draft: saved });
  }
  const draft = session.draft;

  const placeholder =
    property.type === "url"
      ? t(($) => $.pickers.custom_property.url_placeholder)
      : property.type === "number"
        ? t(($) => $.pickers.custom_property.number_placeholder)
        : t(($) => $.pickers.custom_property.value_placeholder);

  const submit = () => {
    const trimmed = draft.trim();
    if (!trimmed) {
      if (value !== undefined) onClear();
      onOpenChange(false);
      return;
    }
    if (property.type === "number") {
      const parsed = Number(trimmed);
      if (Number.isNaN(parsed)) return;
      onCommit(parsed);
    } else {
      onCommit(trimmed);
    }
    onOpenChange(false);
  };

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger
        className={triggerRender ? undefined : "flex items-center gap-1.5 cursor-pointer rounded-xs px-1 -mx-1 hover:bg-accent/30 transition-colors overflow-hidden"}
        render={triggerRender}
      >
        {trigger ?? (value === undefined ? (
          emptyLabel
        ) : (
          <CustomPropertyValueDisplay property={property} value={value} />
        ))}
      </PopoverTrigger>
      <PopoverContent className="w-64 p-2" align="start">
        <form
          onSubmit={(event) => {
            event.preventDefault();
            submit();
          }}
          className="flex items-center gap-2"
        >
          <Input
            autoFocus
            type={property.type === "number" ? "number" : "text"}
            step={property.type === "number" ? "any" : undefined}
            inputMode={property.type === "number" ? "decimal" : undefined}
            value={draft}
            onChange={(event) => {
              const draft = event.target.value;
              setSession((current) => ({ ...current, draft }));
            }}
            placeholder={placeholder}
            className="h-8"
          />
          {property.type === "url" && typeof value === "string" && (
            <PropertyLink href={value} />
          )}
        </form>
      </PopoverContent>
    </Popover>
  );
}

/**
 * List editor for multi_text / multi_url: current entries as removable rows
 * above an input that appends on Enter. The popover stays open across
 * additions (multi-select interaction); each add/remove commits the whole
 * array, and removing the last entry clears the property.
 */
function ListPropertyEditor({
  property,
  value,
  open,
  onOpenChange,
  onCommit,
  onClear,
  trigger,
  triggerRender,
}: {
  property: IssueProperty;
  value: IssuePropertyValue | undefined;
  open: boolean;
  onOpenChange: (v: boolean) => void;
  onCommit: (next: IssuePropertyValue) => void | Promise<void>;
  onClear: () => void | Promise<void>;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement<Record<string, unknown>>;
}) {
  const { t } = useT("issues");
  const [draft, setDraft] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const savingRef = useRef(false);
  const errorId = useId();

  useEffect(() => {
    if (open) setError(null);
  }, [open]);

  const items = Array.isArray(value) ? value : [];
  const placeholder =
    property.type === "multi_url"
      ? t(($) => $.pickers.custom_property.url_placeholder)
      : t(($) => $.pickers.custom_property.value_placeholder);

  const save = async (next: string[], clearDraft = false) => {
    if (savingRef.current) return;
    savingRef.current = true;
    setSaving(true);
    setError(null);
    try {
      if (next.length === 0) await onClear();
      else await onCommit(next);
      if (clearDraft) setDraft("");
    } catch (error) {
      setError(error instanceof Error ? error.message : String(error));
    } finally {
      savingRef.current = false;
      setSaving(false);
    }
  };

  const add = () => {
    if (savingRef.current) return;
    const trimmed = draft.trim();
    if (!trimmed) return;
    if (property.type === "multi_url" && !/^https?:\/\//i.test(trimmed)) {
      setError(t(($) => $.pickers.custom_property.url_scheme_required));
      return;
    }
    if (items.includes(trimmed)) {
      setDraft("");
      setError(null);
      return;
    }
    void save([...items, trimmed], true);
  };

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger
        className={triggerRender ? undefined : "flex items-center gap-1.5 cursor-pointer rounded-xs px-1 -mx-1 hover:bg-accent/30 transition-colors overflow-hidden"}
        render={triggerRender}
      >
        {trigger}
      </PopoverTrigger>
      <PopoverContent className="w-64 p-2" align="start">
        {items.length > 0 && (
          <ul className="mb-2 max-h-48 overflow-y-auto">
            {items.map((item) => (
              <li key={item} className="flex min-w-0 items-center gap-1 rounded-sm px-1 py-0.5 hover:bg-accent/40">
                <span className="min-w-0 flex-1 truncate text-body">{item}</span>
                {property.type === "multi_url" && (
                  <PropertyLink href={item} />
                )}
                <IconButton
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  label={t(($) => $.pickers.custom_property.remove_item, { value: item })}
                  disabled={saving}
                  onClick={() => void save(items.filter((entry) => entry !== item))}
                >
                  <X className="size-3.5" />
                </IconButton>
              </li>
            ))}
          </ul>
        )}
        <form
          onSubmit={(event) => {
            event.preventDefault();
            add();
          }}
          className="flex items-center gap-2"
          aria-busy={saving}
        >
          <Input
            autoFocus
            value={draft}
            readOnly={saving}
            aria-label={property.name}
            aria-invalid={error !== null}
            aria-describedby={error ? errorId : undefined}
            onChange={(event) => {
              setDraft(event.target.value);
              setError(null);
            }}
            placeholder={placeholder}
            className="h-8"
          />
        </form>
        {error && (
          <p id={errorId} role="alert" className="text-caption text-destructive">
            {error}
          </p>
        )}
      </PopoverContent>
    </Popover>
  );
}

/**
 * Read view of a custom property value, shared by row triggers everywhere
 * (sidebar rows now; cards/filters later). Option ids resolve to named,
 * colored chips; unknown ids (option deleted from the definition) are
 * silently dropped rather than rendering raw UUIDs.
 */
export function CustomPropertyValueDisplay({
  linked = false,
  property,
  value,
}: {
  property: IssueProperty;
  value: IssuePropertyValue | undefined;
  linked?: boolean;
}) {
  const { t } = useT("issues");
  const locale = useLocale();
  if (value === undefined) {
    return (
      <span className="text-muted-foreground">
        {t(($) => $.pickers.custom_property.empty)}
      </span>
    );
  }
  const options = property.config.options ?? [];
  switch (property.type) {
    case "select": {
      const option = options.find((o) => o.id === value);
      if (!option) {
        return (
          <span className="text-muted-foreground">
            {t(($) => $.pickers.custom_property.empty)}
          </span>
        );
      }
      return (
        <span className="flex min-w-0 items-center gap-1.5">
          <span className="size-2.5 shrink-0 rounded-full" style={{ backgroundColor: paletteColor(option.color) }} />
          <span className="truncate">{option.name}</span>
        </span>
      );
    }
    case "multi_select": {
      const ids = Array.isArray(value) ? value : [];
      const selected = options.filter((o) => ids.includes(o.id));
      if (selected.length === 0) {
        return (
          <span className="text-muted-foreground">
            {t(($) => $.pickers.custom_property.empty)}
          </span>
        );
      }
      return (
        <span className="flex min-w-0 flex-wrap items-center gap-1">
          {selected.map((option) => (
            <span
              key={option.id}
              className="inline-flex max-w-32 items-center gap-1 rounded-full border border-surface-border px-1.5 py-px text-micro"
            >
              <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: paletteColor(option.color) }} />
              <span className="truncate">{option.name}</span>
            </span>
          ))}
        </span>
      );
    }
    case "issue":
    case "multi_issue":
      return <IssuePropertyDisplay value={value} linked={linked} />;
    case "actor":
    case "multi_actor":
      return (
        <ActorPropertyDisplay
          value={value}
          emptyLabel={
            <span className="text-muted-foreground">
              {t(($) => $.pickers.custom_property.empty)}
            </span>
          }
        />
      );
    case "multi_text":
    case "multi_url": {
      const items = Array.isArray(value) ? value : [];
      if (items.length === 0) {
        return (
          <span className="text-muted-foreground">
            {t(($) => $.pickers.custom_property.empty)}
          </span>
        );
      }
      return (
        <span className="flex min-w-0 flex-wrap items-center gap-1">
          {items.map((item) => (
            <span
              key={item}
              className="inline-flex max-w-48 items-center gap-1 rounded-full border border-surface-border px-1.5 py-px text-micro"
            >
              {property.type === "multi_url" && (
                <ExternalLink className="size-2.5 shrink-0 text-muted-foreground" />
              )}
              <span className="truncate">{item}</span>
            </span>
          ))}
        </span>
      );
    }
    case "date":
      return (
        <span className="flex items-center gap-1.5">
          <CalendarDays className="h-3.5 w-3.5 text-muted-foreground" />
          {typeof value === "string"
            ? formatDateOnly(value, { month: "short", day: "numeric" }, locale)
            : String(value)}
        </span>
      );
    case "checkbox":
      return (
        <span>
          {value === true
            ? t(($) => $.pickers.custom_property.true_label)
            : t(($) => $.pickers.custom_property.false_label)}
        </span>
      );
    case "url":
      return (
        <span className="flex min-w-0 items-center gap-1.5">
          <ExternalLink className="h-3 w-3 shrink-0 text-muted-foreground" />
          <span className="truncate">{String(value)}</span>
        </span>
      );
    default:
      return <span className="truncate tabular-nums">{String(value)}</span>;
  }
}
