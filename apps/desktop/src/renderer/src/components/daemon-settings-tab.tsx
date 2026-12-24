import { useState, useEffect, useCallback, type ReactNode } from "react";
import { AlertCircle, ChevronRight, Info, LogIn } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { Switch } from "@multica/ui/components/ui/switch";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { toast } from "sonner";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "@multica/views/settings";
import { useT } from "@multica/views/i18n";
import { reauthenticateDaemon } from "../platform/daemon-reauth";
import type { CodexHookSetting, DaemonPrefs, DaemonStatus } from "../../../shared/daemon-types";
import {
  DAEMON_STATE_COLORS,
  formatUptime,
} from "../../../shared/daemon-types";
import { daemonStateLabel } from "./daemon-i18n";

// One row inside the diagnostics block. Values that are likely to be
// long IDs / URLs render as monospaced + truncated with a tooltip.
function DiagnosticsRow({
  label,
  value,
  mono,
}: {
  label: string;
  value: ReactNode;
  mono?: boolean;
}) {
  return (
    <div className="grid grid-cols-[140px_minmax(0,1fr)] items-baseline gap-3 py-1.5">
      <span className="text-caption text-muted-foreground">{label}</span>
      <TruncatedTooltip content={typeof value === "string" ? value : undefined} focusable>
        <span
          className={cn(
            "min-w-0 truncate text-body",
            mono && "font-mono text-caption",
          )}
        >
          {value}
        </span>
      </TruncatedTooltip>
    </div>
  );
}

function CodexHooksRow({ status }: { status: DaemonStatus }) {
  const { t } = useT("settings");
  const [setting, setSetting] = useState<CodexHookSetting>();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const { profile, externallyManaged, codexInheritUserHooks: active, codexHooksEnvOverride } = status;
  const running = status.state === "running";
  const unsupported = running && active === undefined;
  const pending = running && setting && !setting.managed && setting.enabled !== active;
  useEffect(() => {
    if (!profile || externallyManaged || unsupported) return;
    let cancelled = false;
    setFailed(false);
    window.daemonAPI.codexHooks(profile).then(
      (value) => { if (!cancelled) setSetting(value); },
      () => { if (!cancelled) setFailed(true); },
    );
    return () => { cancelled = true; };
  }, [profile, externallyManaged, unsupported, active, codexHooksEnvOverride]);

  const save = async (enabled: boolean) => {
    if (!profile) return;
    setBusy(true);
    try {
      setSetting(await window.daemonAPI.codexHooks(profile, enabled));
      toast.success(t(($) => $.desktop.daemon.settings_saved));
    } catch {
      toast.error(t(($) => $.desktop.daemon.settings_save_failed));
    } finally {
      setBusy(false);
    }
  };

  const title = t(($) => $.desktop.daemon.codex_hooks);
  return (
    <SettingsRow label={title} description={
      <span className="flex flex-col gap-1">
        <span>{t(($) => $.desktop.daemon.codex_hooks_description)}</span>
        {externallyManaged ? (
          <span>{t(($) => $.desktop.daemon.codex_hooks_external)} <code>multica config set codex_inherit_user_hooks true --profile {profile}</code></span>
        ) : unsupported || failed ? (
          <span>{t(($) => $.desktop.daemon.codex_hooks_unavailable)}</span>
        ) : setting?.managed ? (
          <span>{t(($) => $.desktop.daemon.codex_hooks_override)} <code>MULTICA_CODEX_INHERIT_USER_HOOKS</code></span>
        ) : pending ? (
          <span role="status">{t(($) => $.desktop.daemon.codex_hooks_pending)}</span>
        ) : null}
      </span>
    }>
      <Switch
        aria-label={title}
        checked={setting?.enabled ?? active ?? false}
        onCheckedChange={save}
        disabled={!profile || !setting || busy || failed || externallyManaged || unsupported || setting.managed}
      />
    </SettingsRow>
  );
}

export function DaemonSettingsTab() {
  const { t } = useT("settings");
  const [prefs, setPrefs] = useState<DaemonPrefs>({
    autoStart: true,
    autoStop: false,
    confirmQuitWhenIdle: true,
    showTrayTaskCount: false,
  });
  const [cliInstalled, setCliInstalled] = useState<boolean | null>(null);
  const [saving, setSaving] = useState(false);
  const [status, setStatus] = useState<DaemonStatus>({ state: "stopped" });
  const [reauthLoading, setReauthLoading] = useState(false);
  const [diagCopied, setDiagCopied] = useState(false);

  const handleCopyDiagnostics = useCallback(async () => {
    const lines = [
      `State: ${status.state}`,
      `Uptime: ${status.uptime ? formatUptime(status.uptime) : "—"}`,
      `PID: ${status.pid ?? "—"}`,
      `Daemon ID: ${status.daemonId ?? "—"}`,
      `Profile: ${status.profile || "default"}`,
      `Server URL: ${status.serverUrl ?? "—"}`,
      `Device: ${status.deviceName ?? "—"}`,
      `Workspaces: ${typeof status.workspaceCount === "number" ? status.workspaceCount : "—"}`,
    ].join("\n");
    if (await copyText(lines)) {
      setDiagCopied(true);
      setTimeout(() => setDiagCopied(false), 1800);
    }
  }, [status]);

  useEffect(() => {
    window.daemonAPI.getPrefs().then(setPrefs);
    window.daemonAPI.isCliInstalled().then(setCliInstalled);
    window.daemonAPI.getStatus().then(setStatus);
    return window.daemonAPI.onStatusChange(setStatus);
  }, []);

  const handleReauth = useCallback(async () => {
    setReauthLoading(true);
    await reauthenticateDaemon(t);
    setReauthLoading(false);
  }, [t]);

  const updatePref = useCallback(
    async (key: keyof DaemonPrefs, value: boolean) => {
      setSaving(true);
      try {
        const updated = await window.daemonAPI.setPrefs({ [key]: value });
        setPrefs(updated);
        toast.success(t(($) => $.desktop.daemon.settings_saved), {
          id: "settings-auto-save",
        });
      } catch (error) {
        toast.error(
          error instanceof Error
            ? error.message
            : t(($) => $.desktop.daemon.settings_save_failed),
        );
      } finally {
        setSaving(false);
      }
    },
    [t],
  );

  // The daemon runs somewhere the app can't drive (e.g. inside WSL2 behind a
  // Windows desktop): /health is reachable but the lifecycle CLI can't reach
  // its process. Auto-start/auto-stop can't work, so disable them and say why
  // rather than letting the toggles silently no-op. See #3916.
  const externallyManaged = status.externallyManaged === true;

  return (
    <SettingsTab
      title={t(($) => $.desktop.daemon.title)}
      scope="device"
    >

      {status.state === "auth_expired" && (
        <div className="mt-4 flex items-start gap-3 rounded-lg border border-destructive/40 bg-destructive/5 px-4 py-3">
          <AlertCircle className="mt-0.5 size-4 shrink-0 text-destructive" />
          <div className="min-w-0 flex-1">
            <p className="text-body font-medium text-destructive">
              {t(($) => $.desktop.daemon.signin_expired)}
            </p>
            <p className="mt-0.5 text-body text-muted-foreground">
              {t(($) => $.desktop.daemon.signin_expired_description)}
            </p>
          </div>
          <Button
            size="sm"
            className="shrink-0"
            onClick={handleReauth}
            disabled={reauthLoading}
          >
            <LogIn className="size-3.5 mr-1.5" />
            {t(($) => $.desktop.daemon.signin_again)}
          </Button>
        </div>
      )}

      {externallyManaged && (
        <div className="mt-4 flex items-start gap-3 rounded-lg border bg-muted/30 px-4 py-3">
          <Info className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
          <p className="min-w-0 text-body text-muted-foreground">
            {t(($) => $.desktop.daemon.external_description_before)}{" "}
            <code className="font-mono text-caption">multica daemon start</code> /{" "}
            <code className="font-mono text-caption">multica daemon stop</code>
            {t(($) => $.desktop.daemon.external_description_after)}
          </p>
        </div>
      )}

      <SettingsCard>
        <SettingsRow label={t(($) => $.desktop.daemon.auto_start_title)}>
          <Switch
            checked={prefs.autoStart}
            onCheckedChange={(checked) => updatePref("autoStart", checked)}
            disabled={saving || externallyManaged}
          />
        </SettingsRow>

        <SettingsRow label={t(($) => $.desktop.daemon.auto_stop_title)}>
          <Switch
            checked={prefs.autoStop}
            onCheckedChange={(checked) => updatePref("autoStop", checked)}
            disabled={saving || externallyManaged}
          />
        </SettingsRow>

        <SettingsRow
          label={t(($) => $.desktop.daemon.confirm_quit_idle_title)}
          description={t(($) => $.desktop.daemon.confirm_quit_idle_description)}
        >
          <Switch
            aria-label={t(($) => $.desktop.daemon.confirm_quit_idle_title)}
            checked={prefs.confirmQuitWhenIdle !== false}
            onCheckedChange={(checked) => updatePref("confirmQuitWhenIdle", checked)}
            disabled={saving}
          />
        </SettingsRow>

        {window.desktopAPI?.appInfo?.os === "macos" && (
          <SettingsRow
            label={t(($) => $.desktop.daemon.show_tray_task_count_title)}
            description={t(($) => $.desktop.daemon.show_tray_task_count_description)}
          >
            <Switch
              checked={Boolean(prefs.showTrayTaskCount)}
              onCheckedChange={(checked) => updatePref("showTrayTaskCount", checked)}
              disabled={saving}
            />
          </SettingsRow>
        )}

        <CodexHooksRow key={status.profile} status={status} />

        <SettingsRow
          label={t(($) => $.desktop.daemon.cli_status)}
          description={
            cliInstalled === null
              ? t(($) => $.desktop.daemon.cli_checking)
              : cliInstalled
                ? t(($) => $.desktop.daemon.cli_installed)
                : t(($) => $.desktop.daemon.cli_missing)
          }
        >
          {cliInstalled === false ? (
            <Button
              variant="outline"
              size="sm"
              onClick={() =>
                window.desktopAPI.openExternal(
                  "https://github.com/multica-ai/multica#cli-installation",
                )
              }
            >
              {t(($) => $.desktop.daemon.installation_guide)}
            </Button>
          ) : cliInstalled === true ? (
            <span className="inline-flex h-5 items-center gap-1.5 rounded-full bg-success/10 px-2.5 text-caption font-medium text-success">
              <span aria-hidden="true" className="size-1.5 rounded-full bg-success" />
              {t(($) => $.appearance.store.installed)}
            </span>
          ) : (
            <span />
          )}
        </SettingsRow>
      </SettingsCard>

      {/* Diagnostics — collapsed by default so everyday toggles stay clean. */}
      <SettingsSection>
        <Collapsible>
          <div className="flex items-center justify-between gap-3">
            <CollapsibleTrigger className="group inline-flex cursor-pointer items-center gap-1.5 rounded-sm py-1 text-label font-medium text-muted-foreground transition-colors duration-100 ease-ui-out hover:text-foreground outline-none focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring motion-reduce:transition-none">
              <ChevronRight
                aria-hidden="true"
                className="size-3.5 shrink-0 transition-transform duration-200 ease-ui-out group-aria-expanded:rotate-90 motion-reduce:transition-none"
              />
              <span>{t(($) => $.desktop.daemon.diagnostics_title)}</span>
            </CollapsibleTrigger>
            <Button
              type="button"
              variant="outline"
              size="sm"
              onClick={() => void handleCopyDiagnostics()}
            >
              <CopyCheckIcon copied={diagCopied} className="size-3.5" />
              <span>{t(($) => $.desktop.daemon.copy_diagnostics)}</span>
            </Button>
          </div>
          <CollapsibleContent>
            <SettingsCard className="mt-2">
              <div className="px-4 py-2">
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.state)}
                  value={
                    <span className="inline-flex items-center gap-1.5">
                      <span
                        className={cn(
                          "size-1.5 rounded-full",
                          DAEMON_STATE_COLORS[status.state],
                        )}
                      />
                      {daemonStateLabel(status.state, t)}
                    </span>
                  }
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.uptime)}
                  value={status.uptime ? formatUptime(status.uptime) : "—"}
                />
                <DiagnosticsRow
                  label="PID"
                  value={status.pid ?? "—"}
                  mono={!!status.pid}
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.daemon_id)}
                  value={status.daemonId ?? "—"}
                  mono={!!status.daemonId}
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.profile)}
                  value={status.profile || "default"}
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.server_url)}
                  value={status.serverUrl ?? "—"}
                  mono={!!status.serverUrl}
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.device_name)}
                  value={status.deviceName ?? "—"}
                />
                <DiagnosticsRow
                  label={t(($) => $.desktop.daemon.workspaces)}
                  value={
                    typeof status.workspaceCount === "number"
                      ? status.workspaceCount
                      : "—"
                  }
                />
              </div>
            </SettingsCard>
          </CollapsibleContent>
        </Collapsible>
      </SettingsSection>
    </SettingsTab>
  );
}
