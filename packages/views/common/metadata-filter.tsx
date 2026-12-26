"use client";

import { useMemo } from "react";
import type { IssueMetadata } from "@multica/core/types";
import { collectMetadataKeys, groupByMetadata } from "@multica/core/metadata";
import {
  DropdownMenuCheckboxItem,
  DropdownMenuGroup,
  DropdownMenuLabel,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useT } from "../i18n";
import type { CollectionGroup, CollectionGrouping } from "../layout/collection-list";
import { FILTER_ITEM_CLASS, HoverCheck } from "./hover-check";

/** The Metadata entry of a list's filter menu; absent while no row has any. */
export function MetadataFilterSubmenu({
  metadatas,
  selected,
  onToggle,
}: {
  /** Metadata of the unfiltered rows, so toggling never hides other options. */
  metadatas: readonly (IssueMetadata | undefined)[];
  selected: readonly string[];
  onToggle: (token: string) => void;
}) {
  const { t } = useT("common");
  const keys = useMemo(() => collectMetadataKeys(metadatas), [metadatas]);
  if (keys.length === 0) return null;
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <span className="flex-1">{t(($) => $.metadata.title)}</span>
        {selected.length > 0 && (
          <span className="text-caption font-medium text-primary">{selected.length}</span>
        )}
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-h-72 w-auto min-w-48 overflow-y-auto">
        {keys.map(({ key, values }) => (
          <DropdownMenuGroup key={key}>
            <DropdownMenuLabel className="font-mono">{key}</DropdownMenuLabel>
            {values.map(({ token, label, count }) => (
              <DropdownMenuCheckboxItem
                key={token}
                checked={selected.includes(token)}
                onCheckedChange={() => onToggle(token)}
                className={FILTER_ITEM_CLASS}
              >
                <HoverCheck checked={selected.includes(token)} />
                <span className="min-w-0 max-w-60 truncate">{label}</span>
                <span className="ml-auto pl-3 text-caption text-muted-foreground">{count}</span>
              </DropdownMenuCheckboxItem>
            ))}
          </DropdownMenuGroup>
        ))}
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}

/**
 * The Display menu's grouping by metadata key. Undefined while no row has
 * metadata; a persisted key that is no longer in use reads as ungrouped.
 */
export function useMetadataGrouping(
  metadatas: readonly (IssueMetadata | undefined)[],
  value: string,
  onChange: (key: string) => void,
): CollectionGrouping | undefined {
  const { t } = useT("common");
  return useMemo(() => {
    const keys = [...new Set(metadatas.flatMap((metadata) => Object.keys(metadata ?? {})))].sort();
    if (keys.length === 0) return undefined;
    return {
      value: keys.includes(value) ? value : "",
      onChange,
      options: [
        { value: "", label: t(($) => $.metadata.no_grouping) },
        ...keys.map((key) => ({ value: key, label: key })),
      ],
    };
  }, [metadatas, value, onChange, t]);
}

/** The list sections for the active grouping; undefined while ungrouped. */
export function useMetadataGroups<T>(
  rows: readonly T[],
  grouping: CollectionGrouping | undefined,
  getMetadata: (row: T) => IssueMetadata | undefined,
): CollectionGroup<T>[] | undefined {
  const { t } = useT("common");
  const key = grouping?.value;
  return useMemo(
    () =>
      key
        ? groupByMetadata(rows, key, getMetadata).map((group) => ({
            key: group.token,
            label: group.label ?? t(($) => $.metadata.no_value),
            count: group.rows.length,
            rows: group.rows,
          }))
        : undefined,
    [rows, key, getMetadata, t],
  );
}
