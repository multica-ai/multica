"use client";

import { useId } from "react";
import type { UseQueryResult } from "@tanstack/react-query";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@multica/ui/components/ui/select";

export interface RemoteAgentSelectProps {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}

export function RemoteAgentSelect({ value, onChange, disabled, query, labels }: RemoteAgentSelectProps & {
  query: UseQueryResult<{ id: string; name: string }[], Error>;
  labels: {
    label: string; placeholder: string; hint: string; loading: string;
    empty: string; missing: string; refresh: string;
  };
}) {
  const labelId = useId();
  const items = query.data ?? [];
  const missing =
    !!value && query.isSuccess && !items.some((item) => item.id === value);
  return (
    <div className="space-y-2">
      <p id={labelId} className="text-caption font-medium">
        {labels.label}
      </p>
      <Select
        items={items.map((item) => ({ value: item.id, label: item.name }))}
        value={value || null}
        onValueChange={(next) => onChange(next ?? "")}
        disabled={disabled || query.isPending || !items.length}
      >
        <SelectTrigger className="w-full" aria-labelledby={labelId}>
          <SelectValue placeholder={labels.placeholder} />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          {items.map((item) => (
            <SelectItem key={item.id} value={item.id}>
              {item.name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <p className="text-caption text-muted-foreground">
        {labels.hint}
      </p>
      {query.isPending && (
        <p role="status" className="text-caption text-muted-foreground">
          {labels.loading}
        </p>
      )}
      {query.isError && (
        <p role="alert" className="text-caption text-destructive">
          {query.error.message}
        </p>
      )}
      {query.isSuccess && !items.length && (
        <p role="status" className="text-caption text-muted-foreground">
          {labels.empty}
        </p>
      )}
      {missing && (
        <p role="alert" className="text-caption text-destructive">
          {labels.missing}
        </p>
      )}
      <Button
        type="button"
        variant="ghost"
        size="sm"
        disabled={disabled || query.isFetching}
        onClick={() => void query.refetch()}
      >
        {labels.refresh}
      </Button>
    </div>
  );
}
