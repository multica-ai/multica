"use client";

import { useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { SecondFactorCancelledError } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import {
  runVerificationOptions,
  useEndRunVerification,
  useSetRunVerification,
} from "@multica/core/run-verification";
import type { AgentRuntime } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Switch } from "@multica/ui/components/ui/switch";
import { wakeupIntervalLabel } from "../../chat/components/chat-wakeup-timing-editor";
import { useLocale, useT } from "../../i18n";
import { ObjectSection, ObjectSectionCard } from "../../layout/object-page";

const PRESETS_S = [3600, 14400, 28800];
const CUSTOM = "custom";
const MIN_MINUTES = 5;
const MAX_MINUTES = 24 * 60;

const ROW = "flex min-h-12 flex-wrap items-center justify-between gap-x-4 gap-y-2 px-3 py-3";

/**
 * A machine's two-step verification: whether people verify before their runs
 * start here, and how long one verification lasts. Its owner changes it, and
 * everyone else sees it only while it is on.
 */
export function RunVerificationSection({
  runtimes,
  currentUserId,
  now,
}: {
  runtimes: readonly AgentRuntime[];
  currentUserId?: string;
  now: number;
}) {
  const { t } = useT("runtimes");
  const locale = useLocale();
  const labelId = useId();
  const wsId = useWorkspaceId();
  const { data } = useQuery(runVerificationOptions(wsId));
  const save = useSetRunVerification(wsId);
  const end = useEndRunVerification(wsId);

  const owned = runtimes.find((runtime) => runtime.owner_id === currentUserId);
  const policy = data?.machines.find((machine) =>
    owned ? machine.runtime_id === owned.id : runtimes.some((runtime) => runtime.id === machine.runtime_id),
  );
  if (!data?.available || (!owned && !policy)) return null;

  const change = async (windowSeconds: number | null) => {
    if (!owned) return;
    try {
      await save.mutateAsync({ runtimeId: owned.id, windowSeconds });
    } catch (err) {
      if (!(err instanceof SecondFactorCancelledError)) toast.error(t(($) => $.run_verification.save_failed));
    }
  };
  const verifiedUntil = policy?.verified_until ? Date.parse(policy.verified_until) : 0;

  return (
    <ObjectSection title={t(($) => $.run_verification.title)}>
      <ObjectSectionCard>
        {owned ? (
          <div className={ROW}>
            <div className="min-w-48 flex-1">
              <p id={labelId} className="text-label font-medium text-foreground">
                {t(($) => $.run_verification.require)}
              </p>
              <p className="mt-0.5 text-caption text-pretty text-muted-foreground">
                {t(($) => $.run_verification.scope)}
              </p>
            </div>
            <Switch
              aria-labelledby={labelId}
              checked={Boolean(policy)}
              disabled={save.isPending}
              // The off track alone barely shows on a light card.
              className="data-unchecked:border-muted-foreground"
              onCheckedChange={(on) => void change(on ? PRESETS_S[0]! : null)}
            />
          </div>
        ) : (
          <div className={ROW}>
            <p className="text-label text-foreground">{t(($) => $.run_verification.required)}</p>
          </div>
        )}
        {policy ? (
          <div className={ROW}>
            <p className="text-label font-medium text-foreground">{t(($) => $.run_verification.window)}</p>
            {owned ? (
              <WindowPicker
                key={policy.window_seconds}
                seconds={policy.window_seconds}
                disabled={save.isPending}
                onChange={change}
              />
            ) : (
              <p className="text-label text-muted-foreground tabular-nums">
                {wakeupIntervalLabel(locale, policy.window_seconds)}
              </p>
            )}
          </div>
        ) : null}
        {policy && verifiedUntil > now ? (
          <div className={ROW}>
            <p className="text-label text-muted-foreground tabular-nums">
              {t(($) => $.run_verification.verified_until, {
                time: new Intl.DateTimeFormat(locale, { dateStyle: "short", timeStyle: "short" }).format(verifiedUntil),
              })}
            </p>
            <Button
              variant="outline"
              size="sm"
              disabled={end.isPending}
              onClick={() =>
                end
                  .mutateAsync(policy.runtime_id)
                  .catch(() => toast.error(t(($) => $.run_verification.end_failed)))
              }
            >
              {t(($) => $.run_verification.end_now)}
            </Button>
          </div>
        ) : null}
      </ObjectSectionCard>
    </ObjectSection>
  );
}

function WindowPicker({
  seconds,
  disabled,
  onChange,
}: {
  seconds: number;
  disabled: boolean;
  onChange: (seconds: number) => Promise<void>;
}) {
  const { t } = useT("runtimes");
  const locale = useLocale();
  const [custom, setCustom] = useState<string | null>(null);

  const options = [...new Set([...PRESETS_S, seconds])].sort((a, b) => a - b);
  const items = [
    ...options.map((value) => ({ value: String(value), label: wakeupIntervalLabel(locale, value) })),
    { value: CUSTOM, label: t(($) => $.run_verification.custom) },
  ];
  const minutes = Number(custom);
  const valid = Number.isInteger(minutes) && minutes >= MIN_MINUTES && minutes <= MAX_MINUTES;
  const commit = () => {
    if (custom === null || !valid || disabled) return;
    if (minutes * 60 === seconds) setCustom(null);
    // Back to the saved value when it was refused or called off.
    else void onChange(minutes * 60).finally(() => setCustom(null));
  };

  return (
    <div className="flex flex-wrap items-center justify-end gap-2">
      {custom !== null ? (
        <Input
          type="number"
          inputMode="numeric"
          autoFocus
          min={MIN_MINUTES}
          max={MAX_MINUTES}
          value={custom}
          disabled={disabled}
          aria-label={t(($) => $.run_verification.custom_label, { min: MIN_MINUTES, max: MAX_MINUTES })}
          aria-invalid={custom !== "" && !valid}
          placeholder={t(($) => $.run_verification.custom_label, { min: MIN_MINUTES, max: MAX_MINUTES })}
          className="h-8 w-44 tabular-nums"
          onChange={(event) => setCustom(event.target.value)}
          onBlur={commit}
          onKeyDown={(event) => {
            if (event.key === "Enter") commit();
            if (event.key === "Escape") setCustom(null);
          }}
        />
      ) : null}
      <Select
        items={items}
        value={custom === null ? String(seconds) : CUSTOM}
        disabled={disabled}
        onValueChange={(value) => {
          if (value === CUSTOM) {
            setCustom("");
            return;
          }
          setCustom(null);
          if (value !== null && Number(value) !== seconds) void onChange(Number(value));
        }}
      >
        <SelectTrigger aria-label={t(($) => $.run_verification.window)} className="min-w-32">
          <SelectValue />
        </SelectTrigger>
        <SelectContent align="end">
          {items.map((item) => (
            <SelectItem key={item.value} value={item.value}>
              {item.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}
