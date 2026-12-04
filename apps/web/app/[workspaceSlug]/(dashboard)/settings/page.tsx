"use client";

import { useSyncExternalStore } from "react";
import { Info } from "@multica/ui/icons";
import { useT } from "@multica/views/i18n";
import { SettingsCard, SettingsPage, SettingsRow, SettingsTab } from "@multica/views/settings";

declare global {
  interface Window {
    multicaLocalApp?: Readonly<{ version: string; build: string; database: string }>;
  }
}

// The native shell sets this once, before the document runs. It is absent on the web.
const subscribe = () => () => {};
const readBundle = () => window.multicaLocalApp;
const noBundle = () => undefined;

function PersonalSettings() {
  const bundle = useSyncExternalStore(subscribe, readBundle, noBundle);
  const { t } = useT("settings");
  if (!bundle) return <SettingsPage />;

  const title = t(($) => $.local_app.title);
  return (
    <SettingsPage extraDeviceTabs={[{
      value: "about",
      label: title,
      icon: Info,
      content: (
        <SettingsTab title={title}>
          <SettingsCard>
            <SettingsRow anchor="version" label={t(($) => $.desktop.updates.current_version)}>
              <span className="font-mono tabular-nums">{bundle.version}</span>
            </SettingsRow>
            <SettingsRow anchor="build" label={t(($) => $.local_app.build)}>
              <span className="font-mono tabular-nums">{bundle.build}</span>
            </SettingsRow>
            <SettingsRow label={t(($) => $.local_app.edition)}>
              {t(($) => $.local_app.standalone)}
            </SettingsRow>
            <SettingsRow label={t(($) => $.local_app.database)}>{bundle.database}</SettingsRow>
          </SettingsCard>
        </SettingsTab>
      ),
    }]} />
  );
}

export default function Page() {
  return globalThis.MULTICA_PERSONAL_BUILD ? <PersonalSettings /> : <SettingsPage />;
}
