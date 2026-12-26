"use client";

import { useId, useState, type ReactNode, type ComponentProps } from "react";
import { CheckCircle2, Loader2, Plug, Settings2, ShieldCheck } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { ConnectionDisclosure } from "./connection-disclosure";
import { LimitsFields } from "./connection-limits";
import { useT } from "../../i18n";

export function ConnectionForm({
  emptyCatalogLabel, children, extraOptions, disclosure, items = [], loading, succeeded, environmentId,
  setEnvironmentId, limits, bounds, setMaxConcurrency, setRunTimeoutMinutes,
  canSubmit, pending, error, submit, submitLabel,
}: {
  emptyCatalogLabel?: string; children: ReactNode; extraOptions?: ReactNode; disclosure: string;
  items?: { id: string; name: string }[]; loading?: boolean; succeeded?: boolean;
  environmentId?: string; setEnvironmentId?: (id: string) => void;
  limits: ComponentProps<typeof LimitsFields>["limits"]; bounds: ComponentProps<typeof LimitsFields>["bounds"];
  setMaxConcurrency: (value: number) => void; setRunTimeoutMinutes: (value: number) => void;
  canSubmit: boolean; pending: boolean; error: Error | null; submit: () => Promise<void>; submitLabel: string;
}) {
  const { t } = useT("runtimes");
  const id = useId();
  const [showExecution, setShowExecution] = useState(false);
  return (
    <form
      className="flex min-h-0 flex-1 flex-col gap-5"
      onSubmit={(event) => {
        event.preventDefault();
        void submit();
      }}
    >
      {children}
      {setEnvironmentId && <div className="space-y-2">
        <p id={id} className="text-caption font-medium">
          {t(($) => $.managed_connection.environment)}
        </p>
        {loading ? (
          <div
            role="status"
            className="flex h-9 items-center gap-2 rounded-lg border bg-muted/30 px-3 text-caption text-muted-foreground"
          >
            <Loader2 aria-hidden="true" className="size-3.5 animate-spin motion-reduce:animate-none" />
            {t(($) => $.managed_connection.connect.verifying)}
          </div>
        ) : succeeded && items.length > 1 ? (
          <Select
            items={items.map((item) => ({
              value: item.id,
              label: item.name,
            }))}
            value={environmentId || null}
            onValueChange={(value) => setEnvironmentId(value ?? "")}
            disabled={pending}
          >
            <SelectTrigger
              className="w-full"
              aria-labelledby={id}
            >
              <SelectValue placeholder={t(($) => $.managed_connection.select_environment)} />
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              {items.map((item) => (
                <SelectItem key={item.id} value={item.id}>
                  {item.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : succeeded && items.length === 1 ? (
          <div className="flex h-9 items-center gap-2 rounded-lg border px-3 text-body">
            <span className="min-w-0 flex-1 truncate">
              {items[0]!.name}
            </span>
            <span className="inline-flex shrink-0 items-center gap-1 text-caption text-success">
              <CheckCircle2 aria-hidden="true" className="size-3.5" />
              {t(($) => $.managed_connection.connect.verified)}
            </span>
          </div>
        ) : (
          <div className="flex h-9 items-center rounded-lg border bg-muted/30 px-3 text-caption text-muted-foreground">
            {succeeded
              ? emptyCatalogLabel
              : t(($) => $.managed_connection.connect.environment_waiting)}
          </div>
        )}
      </div>}

      <div className="divide-y rounded-lg border">
        {extraOptions}
        <ConnectionDisclosure
          icon={Settings2}
          title={t(($) => $.managed_connection.execution)}
          summary={t(($) => $.managed_connection.connect.execution_summary, {
            concurrency: limits.maxConcurrency,
            timeout: limits.runTimeoutMinutes,
          })}
          open={showExecution}
          onToggle={() => setShowExecution((open) => !open)}
        >
          <div className="grid grid-cols-2 gap-3">
            <LimitsFields compact limits={limits} bounds={bounds} disabled={pending}
              onConcurrency={setMaxConcurrency} onTimeout={setRunTimeoutMinutes} />
          </div>
        </ConnectionDisclosure>
      </div>

      <div className="flex items-start gap-2 rounded-lg bg-muted/50 p-3 text-caption text-muted-foreground">
        <ShieldCheck aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
        <p className="leading-relaxed">
          {disclosure}{" "}
          {t(($) => $.managed_connection.shared_credentials_hint)}
        </p>
      </div>

      {error ? (
        <p role="alert" className="text-caption text-destructive">
          {error.message}
        </p>
      ) : null}

      <div className="mt-auto space-y-2">
        <Button type="submit" className="w-full" disabled={!canSubmit}>
          {pending ? (
            <Loader2 aria-hidden="true" className="size-4 animate-spin motion-reduce:animate-none" />
          ) : (
            <Plug aria-hidden="true" className="size-4" />
          )}
          {pending ? t(($) => $.managed_connection.working) : submitLabel}
        </Button>
      </div>
    </form>
  );
}
