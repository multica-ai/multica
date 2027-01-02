import { useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, Info } from "@multica/ui/icons";
import { Switch } from "@multica/ui/components/ui/switch";
import { useT } from "@multica/views/i18n";
import {
  SettingsCard,
  SettingsInfoNote,
  SettingsRow,
  SettingsSkeleton,
  SettingsSkeletonControl,
  SettingsSkeletonRow,
  SettingsTab,
} from "@multica/views/settings";
import { toast } from "sonner";
import type { LoginItemState, LoginItemUpdate } from "../../../shared/login-item";

const UNAVAILABLE_STATE: LoginItemState = {
  openAtLogin: false,
  openAsHidden: false,
  status: "unavailable",
  supported: false,
  silentLaunchSupport: "unsupported",
};

export function GeneralSettingsTab() {
  const { t } = useT("settings");
  const [state, setState] = useState<LoginItemState | null>(null);
  const [saving, setSaving] = useState(false);
  const mountedRef = useRef(true);

  const loadState = useCallback(async () => {
    const getter = window.desktopAPI?.getLoginItemSettings;
    if (typeof getter !== "function") {
      if (mountedRef.current) setState(UNAVAILABLE_STATE);
      return;
    }
    try {
      const next = await getter();
      if (mountedRef.current) setState(next);
    } catch {
      if (mountedRef.current) setState(UNAVAILABLE_STATE);
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    void loadState();

    // Refresh when the window returns to the foreground so changes made in
    // OS settings / Task Manager show up immediately.
    const unsubscribe = window.desktopAPI?.onWindowForegroundChanged?.(
      (foreground) => {
        if (foreground) void loadState();
      },
    );

    return () => {
      mountedRef.current = false;
      unsubscribe?.();
    };
  }, [loadState]);

  const applyUpdate = useCallback(
    async (update: LoginItemUpdate) => {
      const setter = window.desktopAPI?.setLoginItemSettings;
      if (typeof setter !== "function") {
        toast.error(t(($) => $.desktop.general.save_failed));
        return;
      }
      setSaving(true);
      try {
        const next = await setter(update);
        if (mountedRef.current) setState(next);
        toast.success(t(($) => $.auto_save.toast_saved), {
          id: "settings-auto-save",
        });
      } catch {
        toast.error(t(($) => $.desktop.general.save_failed));
        void loadState();
      } finally {
        if (mountedRef.current) setSaving(false);
      }
    },
    [loadState, t],
  );

  const title = t(($) => $.desktop.general.title);
  const launchAtLoginLabel = t(($) => $.desktop.general.launch_at_login_title);
  const launchAtLoginDescription = t(
    ($) => $.desktop.general.launch_at_login_description,
  );
  const launchSilentlyLabel = t(
    ($) => $.desktop.general.launch_silently_title,
  );
  const launchSilentlyDescription =
    state?.silentLaunchSupport === "minimize"
      ? t(($) => $.desktop.general.launch_silently_minimize_description)
      : t(($) => $.desktop.general.launch_silently_description);

  const statusNotice =
    !state
      ? null
      : state.status === "requires-approval"
        ? {
            icon: (
              <AlertTriangle
                aria-hidden="true"
                className="size-3.5 shrink-0 text-warning"
              />
            ),
            text: t(($) => $.desktop.general.status_requires_approval),
          }
        : state.status === "disabled-by-system"
          ? {
              icon: (
                <AlertTriangle
                  aria-hidden="true"
                  className="size-3.5 shrink-0 text-warning"
                />
              ),
              text: t(($) => $.desktop.general.status_disabled_by_system),
            }
          : state.status === "unmanaged-conflict"
            ? {
                icon: (
                  <AlertTriangle
                    aria-hidden="true"
                    className="size-3.5 shrink-0 text-warning"
                  />
                ),
                text: t(($) => $.desktop.general.status_unmanaged_conflict),
              }
            : state.status === "unavailable"
              ? {
                  icon: (
                    <Info
                      aria-hidden="true"
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                  ),
                  text: t(($) => $.desktop.general.status_unavailable),
                }
              : null;

  return (
    <SettingsTab title={title} scope="device">
      {!state ? (
        <SettingsSkeleton label={title}>
          <SettingsSkeletonRow
            title={launchAtLoginLabel}
            description={launchAtLoginDescription}
            control={<SettingsSkeletonControl kind="switch" />}
          />
          <SettingsSkeletonRow
            title={launchSilentlyLabel}
            description={launchSilentlyDescription}
            control={<SettingsSkeletonControl kind="switch" />}
          />
        </SettingsSkeleton>
      ) : (
        <>
          <SettingsCard>
            <SettingsRow
              anchor="launch-at-login"
              label={launchAtLoginLabel}
              description={launchAtLoginDescription}
            >
              <Switch
                checked={state.openAtLogin && state.status !== "disabled-by-system"}
                disabled={
                  !state.supported ||
                  state.status === "unmanaged-conflict" ||
                  saving
                }
                aria-busy={saving || undefined}
                aria-label={launchAtLoginLabel}
                onCheckedChange={(checked) =>
                  void applyUpdate({ openAtLogin: checked })
                }
              />
            </SettingsRow>

            <SettingsRow
              anchor="launch-silently"
              label={launchSilentlyLabel}
              description={launchSilentlyDescription}
            >
              <Switch
                checked={state.openAsHidden}
                disabled={
                  !state.supported ||
                  !state.openAtLogin ||
                  state.status === "disabled-by-system" ||
                  state.status === "unmanaged-conflict" ||
                  state.silentLaunchSupport === "unsupported" ||
                  saving
                }
                aria-busy={saving || undefined}
                aria-label={launchSilentlyLabel}
                onCheckedChange={(checked) =>
                  void applyUpdate({ openAsHidden: checked })
                }
              />
            </SettingsRow>
          </SettingsCard>

          {statusNotice ? (
            <SettingsInfoNote icon={statusNotice.icon}>
              {statusNotice.text}
            </SettingsInfoNote>
          ) : null}
        </>
      )}
    </SettingsTab>
  );
}
