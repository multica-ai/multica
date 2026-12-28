import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { api } from "../api";
import type { CheckinQuietHours, Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { autopilotKeys } from "./queries";

export const AUTOMATION_QUIET_HOURS_KEY = "automation_quiet_hours";
export const AUTOMATION_SILENT_ON_SELF_HANDLED_KEY = "automation_silent_on_self_handled";
export const AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY = "automation_checkin_dedupe_inbox";
export const AUTOMATION_EXTERNAL_CHANNEL_SILENCE_KEY = "automation_external_channel_silence";

export interface WorkspaceAutomationSettings {
  quietHours: CheckinQuietHours | null;
  silentOnSelfHandled: boolean;
  checkinDedupeInbox: boolean;
  externalChannelSilence: boolean;
}

export interface WorkspaceAutomationSettingsPatch {
  quietHours?: CheckinQuietHours | null;
  silentOnSelfHandled?: boolean;
  checkinDedupeInbox?: boolean;
  externalChannelSilence?: boolean;
}

function isValidQuietHours(value: unknown): value is CheckinQuietHours {
  if (!value || typeof value !== "object") return false;
  const candidate = value as Partial<CheckinQuietHours>;
  return (
    typeof candidate.enabled === "boolean" &&
    typeof candidate.start === "string" &&
    typeof candidate.end === "string" &&
    typeof candidate.timezone === "string" &&
    candidate.start.length === 5 &&
    candidate.end.length === 5 &&
    candidate.start !== candidate.end &&
    candidate.timezone.length > 0
  );
}

/**
 * Extracts workspace-level Multica 1.0 Automation guardrails from
 * `workspace.settings`. Silence guardrails default to `true` when omitted;
 * workspace default quiet hours stay `null` until configured.
 */
export function parseWorkspaceAutomationSettings(
  settings: Record<string, unknown> | null | undefined,
): WorkspaceAutomationSettings {
  const raw = settings ?? {};
  const q = raw[AUTOMATION_QUIET_HOURS_KEY];
  return {
    quietHours: isValidQuietHours(q) ? q : null,
    silentOnSelfHandled:
      typeof raw[AUTOMATION_SILENT_ON_SELF_HANDLED_KEY] === "boolean"
        ? (raw[AUTOMATION_SILENT_ON_SELF_HANDLED_KEY] as boolean)
        : true,
    checkinDedupeInbox:
      typeof raw[AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY] === "boolean"
        ? (raw[AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY] as boolean)
        : true,
    externalChannelSilence:
      typeof raw[AUTOMATION_EXTERNAL_CHANNEL_SILENCE_KEY] === "boolean"
        ? (raw[AUTOMATION_EXTERNAL_CHANNEL_SILENCE_KEY] as boolean)
        : true,
  };
}

/**
 * Resolves an item's effective quiet hours against the workspace default.
 * An explicit non-null override (even `enabled: false`) takes precedence so an
 * individual routine can opt out to 24/7 operation.
 */
export function resolveEffectiveQuietHours(
  override: CheckinQuietHours | null | undefined,
  workspaceDefault: CheckinQuietHours | null | undefined,
): { hours: CheckinQuietHours | null; inherited: boolean } {
  if (override && isValidQuietHours(override)) {
    return { hours: override, inherited: false };
  }
  if (workspaceDefault && workspaceDefault.enabled && isValidQuietHours(workspaceDefault)) {
    return { hours: workspaceDefault, inherited: true };
  }
  return { hours: null, inherited: false };
}

/**
 * Invalidates the workspace's autopilot list and detail queries after a
 * workspace-level quiet-hours change so inherited routines immediately display
 * their recomputed `next_run_at` without requiring a page reload.
 */
export function invalidateAutopilotSchedules(qc: QueryClient, wsId: string): void {
  void qc.invalidateQueries({ queryKey: autopilotKeys.list(wsId) });
  void qc.invalidateQueries({ queryKey: [...autopilotKeys.all(wsId), "detail"] });
}

export function useUpdateWorkspaceAutomationSettings(workspace: Workspace | null | undefined) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (patch: WorkspaceAutomationSettingsPatch) => {
      if (!workspace) throw new Error("No active workspace");
      const merged: Record<string, unknown> = {
        ...((workspace.settings as Record<string, unknown>) ?? {}),
      };
      if ("quietHours" in patch) {
        merged[AUTOMATION_QUIET_HOURS_KEY] = patch.quietHours ?? null;
      }
      if (patch.silentOnSelfHandled !== undefined) {
        merged[AUTOMATION_SILENT_ON_SELF_HANDLED_KEY] = patch.silentOnSelfHandled;
      }
      if (patch.checkinDedupeInbox !== undefined) {
        merged[AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY] = patch.checkinDedupeInbox;
      }
      if (patch.externalChannelSilence !== undefined) {
        merged[AUTOMATION_EXTERNAL_CHANNEL_SILENCE_KEY] = patch.externalChannelSilence;
      }
      return api.updateWorkspace(workspace.id, { settings: merged });
    },
    onSuccess: (updated) => {
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      invalidateAutopilotSchedules(qc, updated.id);
    },
  });
}
