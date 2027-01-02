"use client";

import type { ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { useWorkspaceId } from "@multica/core/hooks";
import { qoderModelsOptions } from "@multica/core/runtimes/qoder";
import { Button } from "@multica/ui/components/ui/button";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@multica/ui/components/ui/select";
import { useT } from "../../i18n";

const DEFAULT_OPTION = "__qoder_default__";

export type QoderModelSelection = {
  model: string;
  thinkingLevel: string;
  contextWindow: number | null;
};

/**
 * Model, reasoning effort and context-window overrides for a Qoder Cloud
 * Agents run. They are applied per Session, so the shared Qoder Agent is never
 * modified. Empty values follow the Qoder Agent's own configuration.
 */
export function QoderModelFields({
  value,
  onChange,
  disabled = false,
  stacked = false,
}: {
  value: QoderModelSelection;
  onChange: (next: QoderModelSelection) => void;
  disabled?: boolean;
  stacked?: boolean;
}) {
  const wsId = useWorkspaceId();
  const { t } = useT("runtimes");
  const query = useQuery(qoderModelsOptions(wsId));
  const models = query.data ?? [];
  const selected = models.find((model) => model.id === value.model) ?? null;
  const efforts = selected?.efforts ?? [];
  const windows = selected?.availableContextWindows ?? [];
  const effortKnown = !value.thinkingLevel || efforts.includes(value.thinkingLevel);
  const windowKnown =
    value.contextWindow == null || windows.includes(value.contextWindow);
  const offline = disabled || query.isPending;

  const changeModel = (model: string) =>
    onChange({ model, thinkingLevel: "", contextWindow: null });

  return (
    <div className={stacked ? "space-y-3" : "grid gap-3 sm:grid-cols-3"}>
      <Field label={t(($) => $.qoder.model)}>
        <Select
          items={[
            { value: DEFAULT_OPTION, label: t(($) => $.qoder.follow_default) },
            ...models.map((model) => ({
              value: model.id,
              label: model.displayName,
            })),
          ]}
          value={value.model || DEFAULT_OPTION}
          onValueChange={(next) =>
            changeModel(next === DEFAULT_OPTION ? "" : (next ?? ""))
          }
          disabled={offline || (!models.length && !value.model)}
        >
          <SelectTrigger className="w-full">
            <SelectValue placeholder={t(($) => $.qoder.follow_default)} />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectItem value={DEFAULT_OPTION}>{t(($) => $.qoder.follow_default)}</SelectItem>
            {models.map((model) => (
              <SelectItem key={model.id} value={model.id}>
                {model.displayName}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>

      <Field label={t(($) => $.qoder.effort)}>
        <Select
          items={[
            { value: DEFAULT_OPTION, label: t(($) => $.qoder.follow_default) },
            ...efforts.map((effort) => ({ value: effort, label: effort })),
            ...(!effortKnown && value.thinkingLevel
              ? [{ value: value.thinkingLevel, label: value.thinkingLevel }]
              : []),
          ]}
          value={value.thinkingLevel || DEFAULT_OPTION}
          onValueChange={(next) =>
            onChange({
              ...value,
              thinkingLevel: next === DEFAULT_OPTION ? "" : (next ?? ""),
            })
          }
          disabled={offline || !value.model || (!efforts.length && !value.thinkingLevel)}
        >
          <SelectTrigger className="w-full">
            <SelectValue placeholder={t(($) => $.qoder.follow_default)} />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectItem value={DEFAULT_OPTION}>{t(($) => $.qoder.follow_default)}</SelectItem>
            {efforts.map((effort) => (
              <SelectItem key={effort} value={effort}>
                {effort}
              </SelectItem>
            ))}
            {!effortKnown && value.thinkingLevel ? (
              <SelectItem value={value.thinkingLevel}>
                {value.thinkingLevel}
              </SelectItem>
            ) : null}
          </SelectContent>
        </Select>
      </Field>

      <Field label={t(($) => $.qoder.context_window)}>
        <Select
          items={[
            { value: DEFAULT_OPTION, label: t(($) => $.qoder.follow_default) },
            ...windows.map((window) => ({
              value: String(window),
              label: formatWindow(window),
            })),
            ...(!windowKnown && value.contextWindow != null
              ? [
                  {
                    value: String(value.contextWindow),
                    label: formatWindow(value.contextWindow),
                  },
                ]
              : []),
          ]}
          value={
            value.contextWindow == null
              ? DEFAULT_OPTION
              : String(value.contextWindow)
          }
          onValueChange={(next) =>
            onChange({
              ...value,
              contextWindow:
                next && next !== DEFAULT_OPTION ? Number(next) : null,
            })
          }
          disabled={offline || !value.model || (!windows.length && value.contextWindow == null)}
        >
          <SelectTrigger className="w-full">
            <SelectValue placeholder={t(($) => $.qoder.follow_default)} />
          </SelectTrigger>
          <SelectContent alignItemWithTrigger={false}>
            <SelectItem value={DEFAULT_OPTION}>{t(($) => $.qoder.follow_default)}</SelectItem>
            {windows.map((window) => (
              <SelectItem key={window} value={String(window)}>
                {formatWindow(window)}
              </SelectItem>
            ))}
            {!windowKnown && value.contextWindow != null ? (
              <SelectItem value={String(value.contextWindow)}>
                {formatWindow(value.contextWindow)}
              </SelectItem>
            ) : null}
          </SelectContent>
        </Select>
      </Field>

      {query.isPending ? (
        <p role="status" className="text-caption text-muted-foreground sm:col-span-3">
          {t(($) => $.qoder.loading)}
        </p>
      ) : null}
      {query.isError ? (
        <div role="alert" className="flex items-center gap-2 text-caption text-destructive sm:col-span-3">
          <span>{query.error.message || t(($) => $.qoder.models_failed)}</span>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={query.isFetching}
            onClick={() => void query.refetch()}
          >
            {t(($) => $.qoder.refresh_catalog)}
          </Button>
        </div>
      ) : null}
      {query.isSuccess && !models.length ? (
        <p role="status" className="text-caption text-muted-foreground sm:col-span-3">
          {t(($) => $.qoder.no_models)}
        </p>
      ) : null}
      {value.model && query.isSuccess && !selected ? (
        <p role="alert" className="text-caption text-destructive sm:col-span-3">
          {t(($) => $.qoder.model_unavailable)}
        </p>
      ) : null}
      {value.model ? (
        <p className="text-caption text-muted-foreground sm:col-span-3">
          {t(($) => $.qoder.model_override_hint)}
        </p>
      ) : null}
    </div>
  );
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 space-y-1.5">
      <p className="text-caption font-medium">{label}</p>
      {children}
    </div>
  );
}

function formatWindow(tokens: number): string {
  return tokens >= 1000 ? `${Math.round(tokens / 1000)}K` : String(tokens);
}
