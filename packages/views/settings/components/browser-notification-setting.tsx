"use client";

import { useBrowserPush } from "@multica/core/platform";
import { Button } from "@multica/ui/components/ui/button";
import { useT } from "../../i18n";
import { isDesktopShell } from "../../platform";
import { SettingsCard, SettingsRow } from "./settings-layout";

// Keep the row searchable even when a phone needs installation instructions.
export function browserNotificationSettingAvailable(): boolean {
  return !isDesktopShell();
}

// Reserve the larger translation so toggling push cannot move the bottom
// of the settings page or the button under the pointer.
function ToggleText({ text, alternate }: { text: string; alternate?: string }) {
  return (
    <span className="grid">
      <span className="col-start-1 row-start-1">{text}</span>
      {alternate && (
        <span aria-hidden className="invisible col-start-1 row-start-1">{alternate}</span>
      )}
    </span>
  );
}

export function BrowserNotificationSetting() {
  const { t } = useT("settings");
  const { mode, busy, toggle } = useBrowserPush();
  if (!browserNotificationSettingAvailable()) return null;

  const other = mode === "active" ? "available" : mode === "available" ? "active" : null;
  const start = t(($) => $.notifications.browser.start);
  const stop = t(($) => $.notifications.browser.stop);
  const button = mode === "active" ? stop : mode === "available" ? start
    : mode === "failed" ? t(($) => $.notifications.browser.retry)
    : t(($) => $.notifications.browser.enable);

  return (
    <SettingsCard>
      <SettingsRow
        anchor="browser"
        label={t(($) => $.notifications.browser.label)}
        description={
          <span className="block min-h-4 text-pretty" aria-live="polite">
            <ToggleText
              text={mode === "loading" ? "" : t(($) => $.notifications.browser[mode])}
              alternate={other ? t(($) => $.notifications.browser[other]) : undefined}
            />
          </span>
        }
      >
        {toggle && (
          <Button
            size="sm"
            variant="outline"
            disabled={busy}
            aria-busy={busy}
            onClick={() => void toggle()}
          >
            <ToggleText text={button} alternate={other ? (mode === "active" ? start : stop) : undefined} />
          </Button>
        )}
      </SettingsRow>
    </SettingsCard>
  );
}
