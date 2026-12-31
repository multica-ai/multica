"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { issueKeys, issueReferenceOptions } from "@multica/core/issues";
import { useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { searchIssuesLite } from "@multica/core/search-index";
import { issueReferenceIds, type IssuePropertyValue } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { Pencil } from "@multica/ui/icons";
import { useDebouncedValue } from "../../../common/use-debounced-value";
import { useT } from "../../../i18n";
import { AppLink } from "../../../navigation";
import { PropertyPicker, PickerItem } from "./property-picker";

const MAX_REFERENCES = 20;

function Reference({ id, linked, wrap }: { id: string; linked: boolean; wrap?: boolean }) {
  const { t } = useT("issues");
  const paths = useWorkspacePaths();
  const { data, isPending, isError } = useQuery(issueReferenceOptions(useWorkspaceId(), id));
  if (isPending) return <span className="h-4 w-16 rounded-xs bg-muted" />;
  if (!data || isError) {
    return <span className="truncate text-muted-foreground">{t(($) => $.pickers.custom_property.unknown_value)}</span>;
  }
  const label = `${data.identifier} ${data.title}`;
  if (!linked) return <span className="truncate">{label}</span>;
  return (
    <AppLink
      href={paths.issueDetail(issueRouteRef(data))}
      newTabTitle={label}
      onClick={(event) => event.stopPropagation()}
      className={cn(
        "relative z-10 max-w-full text-info hover:underline",
        wrap ? "line-clamp-2 whitespace-normal break-words text-left [overflow-wrap:anywhere]" : "truncate",
      )}
    >
      {label}
    </AppLink>
  );
}

export function IssuePropertyDisplay({
  value,
  linked = false,
  wrap = false,
}: {
  value: IssuePropertyValue;
  linked?: boolean;
  wrap?: boolean;
}) {
  const ids = issueReferenceIds(value);
  return (
    <span className={cn("flex min-w-0 gap-1", wrap ? "flex-col items-start" : "items-center overflow-hidden")}>
      {(wrap ? ids : ids.slice(0, 1)).map((id) => (
        <Reference key={id} id={id} linked={linked} wrap={wrap} />
      ))}
      {!wrap && ids.length > 1 && <span className="shrink-0 text-muted-foreground">+{ids.length - 1}</span>}
    </span>
  );
}

export function IssuePropertyPicker({
  value, multiple, onChange, trigger, triggerRender, open, onOpenChange, emptyRow, compact,
}: {
  value: IssuePropertyValue | undefined;
  multiple: boolean;
  compact?: boolean;
  onChange: (value: IssuePropertyValue | undefined) => void;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement<Record<string, unknown>>;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  emptyRow: React.ReactNode;
}) {
  const { t } = useT("issues");
  const { t: modal } = useT("modals");
  const { t: search } = useT("search");
  const wsId = useWorkspaceId();
  const [input, setInput] = useState("");
  const query = input.trim();
  const settled = useDebouncedValue(query, 200);
  const result = useQuery({
    queryKey: [...issueKeys.references(wsId), "search", settled],
    queryFn: ({ signal }) => searchIssuesLite({ q: settled, limit: 20, include_closed: true, signal }),
    enabled: open && !!wsId && !!query && query === settled,
    gcTime: 0,
    retry: false,
  });
  const selected = issueReferenceIds(value);
  const toggle = (id: string) => {
    if (!multiple) {
      onChange(selected.includes(id) ? undefined : id);
      onOpenChange(false);
      return;
    }
    const next = selected.includes(id) ? selected.filter((entry) => entry !== id) : [...selected, id];
    onChange(next.length ? next : undefined);
  };
  const separateLinks = !trigger && !triggerRender;
  const hasLinks = separateLinks && value !== undefined;
  const picker = (
    <PropertyPicker
      open={open}
      onOpenChange={(next) => {
        if (!next) setInput("");
        onOpenChange(next);
      }}
      align="start"
      width="w-80"
      triggerRender={hasLinks ? (
        <button
          type="button"
          aria-label={t(($) => $.batch.property_edit)}
          className="shrink-0 cursor-pointer rounded-xs p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground"
        />
      ) : triggerRender}
      trigger={trigger ?? (hasLinks ? (
        <Pencil className="size-3.5" />
      ) : (
        <span className="text-muted-foreground">{t(($) => $.pickers.custom_property.empty)}</span>
      ))}
      searchable
      searchPending={!!query && (query !== settled || result.isPending)}
      searchPlaceholder={modal(($) => $.issue_picker.search_placeholder)}
      onSearchChange={setInput}
    >
      {emptyRow}
      {!query && selected.map((id) => (
        <PickerItem key={id} selected onClick={() => toggle(id)}>
          <Reference id={id} linked={false} />
        </PickerItem>
      ))}
      {!query ? (
        <p className="px-2 py-1.5 text-caption text-muted-foreground">{modal(($) => $.issue_picker.prompt_to_search)}</p>
      ) : query !== settled || result.isPending ? (
        <p className="px-2 py-1.5 text-caption text-muted-foreground">{modal(($) => $.issue_picker.searching)}</p>
      ) : result.isError ? (
        <p className="px-2 py-1.5 text-caption text-muted-foreground">{search(($) => $.search_status.failed)}</p>
      ) : !result.data.issues.length ? (
        <p className="px-2 py-1.5 text-caption text-muted-foreground">{modal(($) => $.issue_picker.no_results)}</p>
      ) : result.data.issues.map((issue) => (
        <PickerItem
          key={issue.id}
          selected={selected.includes(issue.id)}
          disabled={multiple && selected.length >= MAX_REFERENCES && !selected.includes(issue.id)}
          onClick={() => toggle(issue.id)}
          truncationTooltip={issue.title}
        >
          <span className="shrink-0 text-caption text-muted-foreground">{issue.identifier}</span>
          <span className="truncate">{issue.title}</span>
        </PickerItem>
      ))}
    </PropertyPicker>
  );
  if (!separateLinks) return picker;
  return (
    <span className="flex min-w-0 items-start gap-2">
      {hasLinks && <IssuePropertyDisplay value={value} linked wrap={!compact} />}
      {picker}
    </span>
  );
}
