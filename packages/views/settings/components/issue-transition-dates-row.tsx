"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import type { Workspace } from "@multica/core/types";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { Switch } from "@multica/ui/components/ui/switch";
import { browserTimezone } from "../../common/timezone-select";
import { useT } from "../../i18n";
import { SettingsRow } from "./settings-layout";

export function IssueTransitionDatesRow({ canManage }: { canManage: boolean }) {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const timezone = useAuthStore((s) => s.user?.timezone) || browserTimezone();
  const queryClient = useQueryClient();
  const [saving, setSaving] = useState(false);
  const stored = workspace?.settings?.issue_transition_date_timezone;
  const zone = typeof stored === "string" && stored !== "Local" ? stored : "";

  async function save(enabled: boolean) {
    if (!canManage || !workspace || saving) return;
    setSaving(true);
    try {
      const updated = await api.setIssueTransitionDateTimezone(workspace.id, enabled ? timezone : "");
      if (!updated) {
        toast.error(t(($) => $.auto_save.failed));
        return;
      }
      queryClient.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? { ...ws, settings: updated.settings } : ws)),
      );
    } catch (error) {
      toast.error(error instanceof Error ? error.message : t(($) => $.auto_save.failed));
    } finally {
      setSaving(false);
    }
  }

  const label = t(($) => $.issue_statuses.transition_dates);
  return (
    <SettingsRow
      label={label}
      description={t(($) => $.issue_statuses.transition_dates_hint, { timezone: zone || timezone })}
    >
      <Switch
        aria-label={label}
        checked={Boolean(zone)}
        disabled={!canManage || !workspace || saving}
        onCheckedChange={save}
      />
    </SettingsRow>
  );
}
