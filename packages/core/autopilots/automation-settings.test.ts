import { describe, expect, it } from "vitest";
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
