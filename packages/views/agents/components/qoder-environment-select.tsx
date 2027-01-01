"use client";

import { useId } from "react";
import { useQuery } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { api } from "@multica/core/api";
import { qoderEnvironmentId } from "@multica/core/agents";
import { useFeatureEnabled } from "@multica/core/config";
import { QODER_AGENT_ENVIRONMENT_FLAG } from "@multica/core/feature-flags";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  qoderEnvironmentsOptions,
  qoderKey,
} from "@multica/core/runtimes/qoder";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@multica/ui/components/ui/select";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../../i18n";

const CONNECTION_DEFAULT = "__connection_default__";

function useQoderEnvironmentCatalog(enabled = true) {
  const wsId = useWorkspaceId();
  const environments = useQuery({
    ...qoderEnvironmentsOptions(wsId),
    enabled,
  });
  const connection = useQuery({
    queryKey: qoderKey(wsId),
    queryFn: () => api.getQoderConnection(wsId),
    staleTime: 30_000,
    enabled,
  });
  return { environments, connection };
}

/**
 * Optional per-agent Qoder environment override. Empty value means "use the
 * connection default environment". Hidden while the feature flag is off.
 */
export function QoderEnvironmentSelect({
  value,
  onChange,
  disabled = false,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled?: boolean;
}) {
  const enabled = useFeatureEnabled(QODER_AGENT_ENVIRONMENT_FLAG, false);
  if (!enabled) return null;
  return (
    <QoderEnvironmentSelectField
      value={value}
      onChange={onChange}
      disabled={disabled}
    />
  );
}

function QoderEnvironmentSelectField({
  value,
  onChange,
  disabled,
}: {
  value: string;
  onChange: (value: string) => void;
  disabled: boolean;
}) {
  const { t } = useT("runtimes");
  const labelId = useId();
  const { environments: query, connection } = useQoderEnvironmentCatalog();
  const items = query.data ?? [];
  const defaultId = connection.data?.environmentId ?? "";
  const defaultName =
    items.find((item) => item.id === defaultId)?.name ?? defaultId;
  const defaultLabel = defaultName
    ? t(($) => $.qoder.use_default_environment, { name: defaultName })
    : t(($) => $.qoder.use_default_environment_plain);
  const selected = value
    ? items.find((item) => item.id === value)
    : undefined;
  const missing = !!value && query.isSuccess && !selected;
  const archived = !!selected?.archivedAt;
  const selfHosted = selected?.type === "self_hosted";
  const options = [
    { value: CONNECTION_DEFAULT, label: defaultLabel },
    ...items.map((item) => ({
      value: item.id,
      label:
        item.archivedAt != null
          ? `${item.name} (${t(($) => $.qoder.environment_archived_label)})`
          : item.type === "self_hosted"
            ? `${item.name} (${t(($) => $.qoder.environment_self_hosted_label)})`
            : item.name,
    })),
  ];
  return (
    <div className="space-y-2">
      <p id={labelId} className="text-caption font-medium">
        {t(($) => $.qoder.environment)}
      </p>
      <Select
        items={options}
        value={value || CONNECTION_DEFAULT}
        onValueChange={(next) =>
          onChange(next === CONNECTION_DEFAULT ? "" : (next ?? ""))
        }
        disabled={disabled || query.isPending}
      >
        <SelectTrigger className="w-full" aria-labelledby={labelId}>
          <SelectValue placeholder={t(($) => $.qoder.select_environment)} />
        </SelectTrigger>
        <SelectContent alignItemWithTrigger={false}>
          <SelectItem value={CONNECTION_DEFAULT}>{defaultLabel}</SelectItem>
          {items.map((item) => {
            const unavailable =
              item.archivedAt != null || item.type === "self_hosted";
            return (
              <SelectItem
                key={item.id}
                value={item.id}
                disabled={unavailable}
              >
                {item.archivedAt != null
                  ? `${item.name} (${t(($) => $.qoder.environment_archived_label)})`
                  : item.type === "self_hosted"
                    ? `${item.name} (${t(($) => $.qoder.environment_self_hosted_label)})`
                    : item.name}
              </SelectItem>
            );
          })}
        </SelectContent>
      </Select>
      <p className="text-caption text-muted-foreground">
        {t(($) => $.qoder.environment_hint)}
      </p>
      {query.isPending && (
        <p role="status" className="text-caption text-muted-foreground">
          {t(($) => $.qoder.loading)}
        </p>
      )}
      {query.isError && (
        <p role="alert" className="text-caption text-destructive">
          {query.error.message}
        </p>
      )}
      {query.isSuccess && !items.length && (
        <p role="status" className="text-caption text-muted-foreground">
          {t(($) => $.qoder.no_environments)}
        </p>
      )}
      {missing && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.qoder.environment_unavailable, { id: value })}
        </p>
      )}
      {archived && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.qoder.environment_archived_warning)}
        </p>
      )}
      {selfHosted && (
        <p role="alert" className="text-caption text-destructive">
          {t(($) => $.qoder.environment_self_hosted_warning)}
        </p>
      )}
      <Button
        type="button"
        variant="ghost"
        size="sm"
        disabled={disabled || query.isFetching}
        onClick={() => void query.refetch()}
      >
        {t(($) => $.qoder.refresh_catalog)}
      </Button>
    </div>
  );
}

/**
 * Read-only effective environment for the agent properties panel. The caller
 * gates rendering on the feature flag.
 */
export function QoderEnvironmentSummary({
  agent,
}: {
  agent: Pick<Agent, "runtime_config">;
}) {
  const { t } = useT("runtimes");
  const wsId = useWorkspaceId();
  const override = qoderEnvironmentId(agent.runtime_config);
  const environments = useQuery(qoderEnvironmentsOptions(wsId));
  const connection = useQuery({
    queryKey: qoderKey(wsId),
    queryFn: () => api.getQoderConnection(wsId),
    staleTime: 30_000,
  });
  const effectiveId = override || connection.data?.environmentId || "";
  const item = environments.data?.find((entry) => entry.id === effectiveId);
  const name = item?.name || effectiveId;
  const source = override
    ? t(($) => $.qoder.environment_source_agent)
    : t(($) => $.qoder.environment_source_connection);
  const unavailable =
    (!!override && environments.isSuccess && !item) ||
    !!item?.archivedAt ||
    item?.type === "self_hosted";
  return (
    <>
      <span className={cn("truncate", unavailable && "text-destructive")}>
        {name || "—"}
      </span>
      {effectiveId ? (
        <span className="truncate text-faint-foreground">· {source}</span>
      ) : null}
    </>
  );
}
