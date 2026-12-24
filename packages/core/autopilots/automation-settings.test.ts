import { describe, expect, it, vi } from "vitest";
import { QueryClient } from "@tanstack/react-query";
import { applyWorkspaceUpdatedToCache } from "../realtime/use-realtime-sync";
import type { Workspace } from "../types";
import { workspaceKeys } from "../workspace/queries";
import { autopilotKeys } from "./queries";
import {
  AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY,
  AUTOMATION_QUIET_HOURS_KEY,
  AUTOMATION_SILENT_ON_SELF_HANDLED_KEY,
  parseWorkspaceAutomationSettings,
  resolveEffectiveQuietHours,
} from "./automation-settings";

describe("parseWorkspaceAutomationSettings", () => {
  it("returns safe defaults when settings are empty", () => {
    const parsed = parseWorkspaceAutomationSettings(undefined);
    expect(parsed.quietHours).toBeNull();
    expect(parsed.silentOnSelfHandled).toBe(true);
    expect(parsed.checkinDedupeInbox).toBe(true);
    expect(parsed.externalChannelSilence).toBe(true);
  });

  it("reads explicit quiet hours and silence overrides", () => {
    const parsed = parseWorkspaceAutomationSettings({
      [AUTOMATION_QUIET_HOURS_KEY]: {
        enabled: true,
        start: "23:00",
        end: "08:00",
        timezone: "Asia/Shanghai",
      },
      [AUTOMATION_SILENT_ON_SELF_HANDLED_KEY]: false,
      [AUTOMATION_CHECKIN_DEDUPE_INBOX_KEY]: false,
    });
    expect(parsed.quietHours).toEqual({
      enabled: true,
      start: "23:00",
      end: "08:00",
      timezone: "Asia/Shanghai",
    });
    expect(parsed.silentOnSelfHandled).toBe(false);
    expect(parsed.checkinDedupeInbox).toBe(false);
    expect(parsed.externalChannelSilence).toBe(true);
  });
});

describe("resolveEffectiveQuietHours", () => {
  const wsDefault = {
    enabled: true,
    start: "23:00",
    end: "08:00",
    timezone: "Asia/Shanghai",
  };

  it("inherits workspace default when per-item override is null", () => {
    expect(resolveEffectiveQuietHours(null, wsDefault)).toEqual({
      hours: wsDefault,
      inherited: true,
    });
  });

  it("prefers explicit disabled override over workspace default", () => {
    const disabled = { ...wsDefault, enabled: false };
    expect(resolveEffectiveQuietHours(disabled, wsDefault)).toEqual({
      hours: disabled,
      inherited: false,
    });
  });
});

describe("applyWorkspaceUpdatedToCache automation quiet hours sync", () => {
  const baseWs: Workspace = {
    id: "ws-1",
    name: "Acme",
    slug: "acme",
    description: null,
    context: null,
    settings: {},
    repos: [],
    issue_prefix: "ACM",
    avatar_url: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };

  it("invalidates autopilot list and detail queries when automation_quiet_hours changes", () => {
    const qc = new QueryClient();
    qc.setQueryData(workspaceKeys.list(), [baseWs]);
    const spy = vi.spyOn(qc, "invalidateQueries");

    // Unrelated workspace rename should not invalidate autopilot schedules.
    applyWorkspaceUpdatedToCache(qc, { workspace: { ...baseWs, name: "Acme 2" } });
    expect(spy).not.toHaveBeenCalled();

    // Changing automation_quiet_hours invalidates both list and detail caches.
    applyWorkspaceUpdatedToCache(qc, {
      workspace: {
        ...baseWs,
        settings: {
          [AUTOMATION_QUIET_HOURS_KEY]: {
            enabled: true,
            start: "23:00",
            end: "08:00",
            timezone: "Asia/Shanghai",
          },
        },
      },
    });
    expect(spy).toHaveBeenCalledWith({ queryKey: autopilotKeys.list("ws-1") });
    expect(spy).toHaveBeenCalledWith({ queryKey: [...autopilotKeys.all("ws-1"), "detail"] });
  });
});
