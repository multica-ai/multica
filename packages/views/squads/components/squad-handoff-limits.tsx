"use client";

// Configurable direct handoff guards. A squad's own value overrides the
// workspace setting, which overrides the defaults.

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useCurrentWorkspace } from "@multica/core/paths";
import { isImeComposing } from "@multica/core/utils";
import {
  SQUAD_HANDOFF_DAILY_LIMIT,
  SQUAD_HANDOFF_ROUND_LIMIT,
  WORKSPACE_SQUAD_HANDOFF_DAILY_LIMIT_KEY,
  WORKSPACE_SQUAD_HANDOFF_ROUND_LIMIT_KEY,
  workspaceSquadHandoffLimits,
  type Squad,
  type Workspace,
} from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { withWorkspaceSetting } from "@multica/core/workspace/workspace-settings-cache";
import { Input } from "@multica/ui/components/ui/input";
import { useT } from "../../i18n";
import { SettingsCard, SettingsRow, SettingsSection } from "../../settings/components/settings-layout";

/** Parses the field: "" → null (inherit), a whole number >= 1 → n, else undefined. */
export function parseHandoffLimitDraft(draft: string): number | null | undefined {
  const trimmed = draft.trim();
  if (trimmed === "") return null;
  if (!/^\d+$/.test(trimmed)) return undefined;
  const n = Number(trimmed);
  return Number.isSafeInteger(n) && n >= 1 && n <= 2147483647 ? n : undefined;
}

/**
 * A number field that saves on blur or Enter. Empty means "inherit", shown as
 * the inherited value in the placeholder. While its save is in flight the
 * field is read-only, so the next edit is compared against the value that
 * save stored, never skipped against a stale one.
 */
export function HandoffLimitInput({
  label,
  value,
  inherited,
  disabled,
  onCommit,
}: {
  label: string;
  value: number | null;
  inherited: number;
  disabled: boolean;
  onCommit: (next: number | null) => Promise<unknown>;
}) {
  const { t } = useT("squads");
  const stored = value == null ? "" : String(value);
  const [draft, setDraft] = useState(stored);
  const [invalid, setInvalid] = useState(false);
  const [saving, setSaving] = useState(false);
  useEffect(() => {
    setDraft(stored);
    setInvalid(false);
  }, [stored]);

  const commit = () => {
    if (saving) return;
    const next = parseHandoffLimitDraft(draft);
    if (next === undefined) {
      setInvalid(true);
      toast.error(t(($) => $.handoff.limit_invalid));
      return;
    }
    setInvalid(false);
    if (next === value) return;
    setSaving(true);
    onCommit(next)
      .catch(() => setDraft(stored))
      .finally(() => setSaving(false));
  };

  return (
    <Input
      inputMode="numeric"
      aria-label={label}
      aria-invalid={invalid || undefined}
      className="w-28 text-right"
      value={draft}
      placeholder={String(inherited)}
      disabled={disabled}
      readOnly={saving}
      aria-busy={saving || undefined}
      onChange={(e) => setDraft(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (isImeComposing(e)) return;
        if (e.key === "Enter") e.currentTarget.blur();
        if (e.key === "Escape") {
          setDraft(stored);
          setInvalid(false);
        }
      }}
    />
  );
}

/** The squad's own guard values, under the direct mode option. */
export function SquadHandoffLimitsFields({
  squad,
  canManage,
  onSave,
}: {
  squad: Squad;
  canManage: boolean;
  onSave: (patch: { handoff_round_limit?: number | null; handoff_daily_limit?: number | null }) => Promise<unknown>;
}) {
  const { t } = useT("squads");
  const workspace = useCurrentWorkspace();
  const inherited = workspaceSquadHandoffLimits(workspace?.settings);
  const rows = [
    {
      label: t(($) => $.handoff.limit_rounds_label),
      value: squad.handoff_round_limit ?? null,
      inherited: inherited.round,
      save: (n: number | null) => onSave({ handoff_round_limit: n }),
    },
    {
      label: t(($) => $.handoff.limit_daily_label),
      value: squad.handoff_daily_limit ?? null,
      inherited: inherited.daily,
      save: (n: number | null) => onSave({ handoff_daily_limit: n }),
    },
  ];
  return (
    <div className="border-t px-3 py-2.5">
      <div className="text-body font-medium">{t(($) => $.handoff.limits_title)}</div>
      <p className="mt-0.5 text-caption text-muted-foreground">
        {t(($) => $.handoff.limits_squad_hint, { rounds: inherited.round, daily: inherited.daily })}
      </p>
      <div className="mt-2 space-y-2">
        {rows.map((row) => (
          <label key={row.label} className="flex items-center justify-between gap-4">
            <span className="text-body">{row.label}</span>
            <HandoffLimitInput
              label={row.label}
              value={row.value}
              inherited={row.inherited}
              disabled={!canManage}
              onCommit={row.save}
            />
          </label>
        ))}
      </div>
    </div>
  );
}

/** Workspace-wide defaults, on the workspace settings page. */
export function WorkspaceSquadHandoffLimitsSection({ canManage }: { canManage: boolean }) {
  const { t } = useT("squads");
  const workspace = useCurrentWorkspace();
  const qc = useQueryClient();
  // Per field, the latest save issued; and how many saves are in flight.
  const latestSave = useRef<Record<string, number>>({});
  const inFlight = useRef(0);
  if (!workspace) return null;
  const settings = (workspace.settings as Record<string, unknown>) ?? {};
  const stored = (key: string): number | null => {
    const v = settings[key];
    return typeof v === "number" && Number.isInteger(v) && v >= 1 ? v : null;
  };

  // Sends only the changed field; the server merges it into the current
  // settings, so saving the other field (or any other setting) at the same
  // time is not overwritten by this snapshot. Each response updates only its
  // own field, and only if no later save of that field was issued, so a
  // response arriving out of order cannot roll the other field or a newer
  // value back. Once the last save settles the list is refetched, so the
  // cache ends on the stored settings whatever order the server applied them.
  const persist = async (field: "round_limit" | "daily_limit", key: string, next: number | null) => {
    const seq = (latestSave.current[field] ?? 0) + 1;
    latestSave.current[field] = seq;
    inFlight.current += 1;
    try {
      const updated = await api.updateWorkspaceSquadHandoffLimits(workspace.id, { [field]: next });
      if (updated && latestSave.current[field] === seq) {
        qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
          old?.map((ws) => (ws.id === updated.id ? withWorkspaceSetting(ws, key, updated.settings[key]) : ws)),
        );
      }
      toast.success(t(($) => $.handoff.limits_saved));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.handoff.limit_invalid));
      throw e;
    } finally {
      inFlight.current -= 1;
      if (inFlight.current === 0) void qc.invalidateQueries({ queryKey: workspaceKeys.list() });
    }
  };

  const rows = [
    {
      anchor: "squad-handoff-round-limit",
      key: WORKSPACE_SQUAD_HANDOFF_ROUND_LIMIT_KEY,
      field: "round_limit" as const,
      label: t(($) => $.handoff.limit_rounds_label),
      fallback: SQUAD_HANDOFF_ROUND_LIMIT,
    },
    {
      anchor: "squad-handoff-daily-limit",
      key: WORKSPACE_SQUAD_HANDOFF_DAILY_LIMIT_KEY,
      field: "daily_limit" as const,
      label: t(($) => $.handoff.limit_daily_label),
      fallback: SQUAD_HANDOFF_DAILY_LIMIT,
    },
  ];

  return (
    <SettingsSection
      title={t(($) => $.handoff.limits_workspace_title)}
      description={t(($) => $.handoff.limits_workspace_hint, {
        rounds: SQUAD_HANDOFF_ROUND_LIMIT,
        daily: SQUAD_HANDOFF_DAILY_LIMIT,
      })}
    >
      <SettingsCard>
        {rows.map((row) => (
          <SettingsRow key={row.key} anchor={row.anchor} label={row.label}>
            <HandoffLimitInput
              label={row.label}
              value={stored(row.key)}
              inherited={row.fallback}
              disabled={!canManage}
              onCommit={(next) => persist(row.field, row.key, next)}
            />
          </SettingsRow>
        ))}
      </SettingsCard>
    </SettingsSection>
  );
}
