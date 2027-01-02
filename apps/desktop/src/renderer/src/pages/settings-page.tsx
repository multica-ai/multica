import { useMemo, type ReactNode } from "react";
import {
  SettingsPage,
  useDesktopDeviceSettingsTabs,
  type DesktopSettingsTabValue,
  type ExtraSettingsTab,
} from "@multica/views/settings";
import { GeneralSettingsTab } from "../components/general-settings-tab";
import { DaemonSettingsTab } from "../components/daemon-settings-tab";
import { StorageSettingsTab } from "../components/storage-settings-tab";
import { UpdatesSettingsTab } from "../components/updates-settings-tab";

const DESKTOP_TAB_CONTENT: Record<DesktopSettingsTabValue, ReactNode> = {
  general: <GeneralSettingsTab />,
  daemon: <DaemonSettingsTab />,
  storage: <StorageSettingsTab />,
  updates: <UpdatesSettingsTab />,
};

/**
 * Wraps `SettingsPage` and attaches desktop tab panels to the shared device
 * tab metadata so `SettingsPage` and `⌘K` stay in lockstep. Lives in its own
 * module so the route table can load it lazily together with the settings views.
 */
export function DesktopSettingsRoute() {
  const deviceTabs = useDesktopDeviceSettingsTabs();
  const extraDeviceTabs = useMemo<ExtraSettingsTab[]>(
    () =>
      deviceTabs.map((tab) => ({
        ...tab,
        content: DESKTOP_TAB_CONTENT[tab.value],
      })),
    [deviceTabs],
  );
  return <SettingsPage extraDeviceTabs={extraDeviceTabs} />;
}
