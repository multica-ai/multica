import { useT } from "@multica/views/i18n";
import { SettingsPage } from "@multica/views/settings";
import { Download, HardDrive, Server } from "@multica/ui/icons";
import { DaemonSettingsTab } from "../components/daemon-settings-tab";
import { StorageSettingsTab } from "../components/storage-settings-tab";
import { UpdatesSettingsTab } from "../components/updates-settings-tab";

/**
 * Wraps `SettingsPage` so the desktop-only extra tabs can pull their labels
 * from i18n. The route element has to be a component (not a literal JSX
 * value) for `useT` to run. Lives in its own module so the route table can
 * load it lazily together with the settings views.
 */
export function DesktopSettingsRoute() {
  const { t } = useT("settings");
  return (
    <SettingsPage
      extraDeviceTabs={[
        {
          value: "daemon",
          label: t(($) => $.desktop.daemon.title),
          icon: Server,
          content: <DaemonSettingsTab />,
        },
        {
          value: "storage",
          label: t(($) => $.desktop.storage.title),
          icon: HardDrive,
          content: <StorageSettingsTab />,
        },
        {
          value: "updates",
          label: t(($) => $.desktop.tabs.updates),
          icon: Download,
          content: <UpdatesSettingsTab />,
        },
      ]}
    />
  );
}
