"use client";

import { useId, useState } from "react";
import { Pencil, Loader2 } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@multica/ui/components/ui/dialog";
import { ConnectionSection } from "./connection-section";
import { useT } from "../../i18n";

interface Limits { maxConcurrency: number; runTimeoutMinutes: number }
interface Bounds { maxConcurrency: number; minTimeout: number; maxTimeout: number }

export function validLimits(limits: Limits, bounds: Bounds) {
  return validInteger(limits.maxConcurrency, 1, bounds.maxConcurrency) &&
    validInteger(limits.runTimeoutMinutes, bounds.minTimeout, bounds.maxTimeout);
}

function validInteger(value: number, min: number, max: number) {
  return Number.isInteger(value) && value >= min && value <= max;
}

export function LimitsFields({
  bounds, limits, disabled, onConcurrency, onTimeout, compact,
}: {
  bounds: Bounds; limits: Limits; disabled: boolean; compact?: boolean;
  onConcurrency: (value: number) => void; onTimeout: (value: number) => void;
}) {
  const { t } = useT("runtimes");
  const concurrencyRangeId = useId();
  const timeoutRangeId = useId();
  const concurrencyValid = validInteger(limits.maxConcurrency, 1, bounds.maxConcurrency);
  const timeoutValid = validInteger(limits.runTimeoutMinutes, bounds.minTimeout, bounds.maxTimeout);
  return (
    <>
      <label className="block space-y-1.5 text-caption">
        <span id={`${concurrencyRangeId}-label`} className="block font-medium">{t(($) => $.managed_connection.concurrency)}</span>
        <Input type="number" inputMode="numeric" min={1} max={bounds.maxConcurrency} step={1}
          required={!compact} value={limits.maxConcurrency} disabled={disabled}
          aria-invalid={!concurrencyValid}
          aria-labelledby={`${concurrencyRangeId}-label`}
          aria-describedby={concurrencyRangeId}
          onChange={(e) => onConcurrency(e.target.valueAsNumber || 0)} />
        {!compact && !concurrencyValid ? (
          <span id={concurrencyRangeId} role="alert" className="block text-destructive">
            {t(($) => $.managed_connection.concurrency_invalid, { min: 1, max: bounds.maxConcurrency })}
          </span>
        ) : (
          <span id={concurrencyRangeId} className="block text-muted-foreground">{`1–${bounds.maxConcurrency}`}</span>
        )}
        {!compact && concurrencyValid && <span className="block text-muted-foreground">{t(($) => $.managed_connection.concurrency_hint)}</span>}
      </label>
      <label className="block space-y-1.5 text-caption">
        <span id={`${timeoutRangeId}-label`} className="block font-medium">{t(($) => $.managed_connection.run_timeout)}</span>
        <Input type="number" inputMode="numeric" min={bounds.minTimeout} max={bounds.maxTimeout} step={1}
          required={!compact} value={limits.runTimeoutMinutes} disabled={disabled}
          aria-invalid={!timeoutValid} aria-labelledby={`${timeoutRangeId}-label`} aria-describedby={timeoutRangeId}
          onChange={(e) => onTimeout(e.target.valueAsNumber || 0)} />
        <span id={timeoutRangeId} className="block text-muted-foreground">{bounds.minTimeout}–{bounds.maxTimeout}</span>
        {!compact && <span className="block text-muted-foreground">{t(($) => $.managed_connection.run_timeout_hint)}</span>}
      </label>
    </>
  );
}

interface LimitsCardProps {
  data: Limits; bounds: Bounds; canManage: boolean;
  pending: boolean; error: Error | null; reset: () => void; save: (limits: Limits) => Promise<unknown>;
}

export function ConnectionLimitsCard(props: LimitsCardProps) {
  const { t } = useT("runtimes");
  const { data, canManage } = props;
  const [editing, setEditing] = useState(false);
  return (
    <ConnectionSection
      title={t(($) => $.managed_connection.execution)}
      actions={
        canManage ? (
          <IconButton
            label={t(($) => $.managed_connection.page.edit_limits)}
            className="text-muted-foreground"
            onClick={() => { props.reset(); setEditing(true); }}
          >
            <Pencil aria-hidden="true" />
          </IconButton>
        ) : null
      }
    >
      <dl className="divide-y text-body">
        <div className="flex items-center gap-3 px-4 py-2.5">
          <dt className="flex-1 text-muted-foreground">
            {t(($) => $.managed_connection.concurrency)}
          </dt>
          <dd className="tabular-nums">{data.maxConcurrency}</dd>
        </div>
        <div className="flex items-center gap-3 px-4 py-2.5">
          <dt className="flex-1 text-muted-foreground">
            {t(($) => $.managed_connection.page.run_timeout)}
          </dt>
          <dd className="tabular-nums">
            {t(($) => $.managed_connection.page.minutes, { count: data.runTimeoutMinutes })}
          </dd>
        </div>
      </dl>
      {editing && (
        <LimitsDialog {...props} onClose={() => setEditing(false)} />
      )}
    </ConnectionSection>
  );
}

function LimitsDialog({
  data, bounds, pending, error, save, onClose,
}: LimitsCardProps & { onClose: () => void }) {
  const { t } = useT("runtimes");
  const [maxConcurrency, setMaxConcurrency] = useState(data.maxConcurrency);
  const [runTimeoutMinutes, setRunTimeoutMinutes] = useState(
    data.runTimeoutMinutes,
  );
  const limits = { maxConcurrency, runTimeoutMinutes };
  const valid = validLimits(limits, bounds);
  const submit = async () => {
    if (!valid || pending) return;
    try {
      await save(limits);
      onClose();
    } catch {
      /* The error is rendered in the dialog. */
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>{t(($) => $.managed_connection.page.edit_limits)}</DialogTitle>
        </DialogHeader>
        <form
          className="space-y-4"
          onSubmit={(event) => {
            event.preventDefault();
            void submit();
          }}
        >
          <LimitsFields bounds={bounds} limits={limits} disabled={pending}
            onConcurrency={setMaxConcurrency} onTimeout={setRunTimeoutMinutes} />
          {error && (
            <p role="alert" className="text-caption text-destructive">
              {error.message}
            </p>
          )}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              disabled={pending}
              onClick={onClose}
            >
              {t(($) => $.managed_connection.cancel)}
            </Button>
            <Button
              type="submit"
              disabled={!valid || pending}
              aria-busy={pending}
            >
              {pending && (
                <Loader2 aria-hidden="true" className="animate-spin motion-reduce:animate-none" />
              )}
              {t(($) => $.managed_connection.page.save)}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
