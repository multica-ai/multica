"use client";

import { useEffect, useId, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import { GoogleDriveSharingSchema, type GoogleDriveSharingMode, type GoogleDriveSharingResult } from "@multica/core/api/schemas";
import { useWorkspaceId } from "@multica/core/hooks";
import { canUpdateWorkspaceSettings, useCurrentMember } from "@multica/core/permissions";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@multica/ui/components/ui/select";
import { ArrowUpRight, Eye, EyeOff, FolderOpen } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { isDesktopShell } from "../../platform/local-directory";
import { openExternal } from "../../platform/open-external";
import { HostMark, HostStatus } from "./code-host";
import { SettingsCard, SettingsRow, SettingsSection } from "./settings-layout";

type SharingReport = {
  workspaceId: string;
  rootFolderId: string;
  mode: GoogleDriveSharingMode;
  result: GoogleDriveSharingResult | null;
};

export function GoogleDriveTab() {
  const { t } = useT("settings");
  const { t: tCommon } = useT("common");
  const navigation = useNavigation();
  const authorizationPath = `${navigation.pathname}?tab=google-drive`;
  const desktop = isDesktopShell();
  const driveTitle = t(($) => $.google_drive.title);
  const workspaceId = useWorkspaceId();
  const canManage = canUpdateWorkspaceSettings(useCurrentMember(workspaceId)).allowed;
  const folderInput = useId();
  const sharingInput = useId();
  const [folder, setFolder] = useState<string | null>(null);
  const [revealedFolder, setRevealedFolder] = useState<string | null>(null);
  const [sharingChoice, setSharing] = useState<GoogleDriveSharingMode | "keep" | null>(null);
  const [sharingReport, setSharingReport] = useState<SharingReport | null>(null);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");
  const status = useQuery({
    queryKey: ["google-drive", workspaceId],
    queryFn: () => api.googleDriveStatus(workspaceId),
    enabled: Boolean(workspaceId),
  });
  const rootFolderId = status.data?.root_folder_id;
  const connected = status.data?.connected === true;
  const sharing = sharingChoice ?? (rootFolderId ? "keep" : "link");
  const needsReconnection = Boolean(rootFolderId) && !status.data?.connected;
  const folderToConnect = folder ?? rootFolderId ?? "";
  const editingFolder = !rootFolderId || folder !== null;
  const changingFolder = Boolean(rootFolderId) && editingFolder;
  const revealKey = editingFolder ? "draft" : `saved:${rootFolderId}`;
  const folderVisible = revealedFolder === revealKey;

  function editFolder(value: string | null) {
    setFolder(value);
    setRevealedFolder(null);
    setError("");
  }

  useEffect(() => {
    if (!canManage || !workspaceId) return;
    const key = `multica.google-drive.sharing.${workspaceId}`;
    try {
      const raw = sessionStorage.getItem(key);
      if (!raw) return;
      sessionStorage.removeItem(key);
      const value = JSON.parse(raw);
      if (typeof value?.rootFolderId === "string" && (value.mode === "members" || value.mode === "link")) {
        const result = GoogleDriveSharingSchema.safeParse(value.result);
        setSharingReport({ workspaceId, rootFolderId: value.rootFolderId, mode: value.mode, result: result.success ? result.data : null });
      }
    } catch {
      // The connection remains usable when browser storage is unavailable.
    }
  }, [canManage, workspaceId]);

  async function connect() {
    if (!canManage || pending || !folderToConnect.trim()) return;
    setPending(true);
    setError("");
    try {
      const result = await api.beginGoogleDriveConnection(workspaceId, folderToConnect.trim());
      const url = result.authorization_url ? new URL(result.authorization_url) : null;
      const state = url?.searchParams.get("state");
      if (!url || url.origin !== "https://accounts.google.com" || !state) {
        setError(t(($) => $.google_drive.error));
        setPending(false);
        return;
      }
      sessionStorage.setItem("multica.google-drive", JSON.stringify({
        state,
        workspaceId,
        sharing: connected ? "keep" : sharing,
        returnTo: authorizationPath,
      }));
      openExternal(url.href, { webTarget: "same-tab" });
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t(($) => $.google_drive.error));
      setPending(false);
    }
  }

  async function disconnect() {
    setPending(true);
    setError("");
    try {
      await api.disconnectGoogleDrive(workspaceId);
      editFolder(null);
      setSharing(null);
      setSharingReport(null);
      await status.refetch();
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : t(($) => $.google_drive.error));
    } finally {
      setPending(false);
    }
  }

  async function applySharing() {
    if (!canManage || pending || changingFolder || !rootFolderId || sharing === "keep") return;
    setPending(true);
    setSharingReport(null);
    try {
      const result = await api.applyGoogleDriveSharing(workspaceId, rootFolderId, sharing);
      setSharingReport({ workspaceId, rootFolderId, mode: sharing, result });
    } catch {
      setSharingReport({ workspaceId, rootFolderId, mode: sharing, result: null });
    } finally {
      setPending(false);
    }
  }

  const sharingItems = [
    { value: "keep" as const, label: t(($) => $.google_drive.sharing_keep) },
    { value: "members" as const, label: t(($) => $.google_drive.sharing_members) },
    { value: "link" as const, label: t(($) => $.google_drive.sharing_link) },
  ];
  const sharingField = (
    <div className="space-y-2">
      <Select items={sharingItems} value={sharing} onValueChange={(value) => value && setSharing(value)} disabled={pending || (connected && changingFolder)}>
        <SelectTrigger
          id={sharingInput}
          aria-label={t(($) => $.google_drive.sharing_title)}
          aria-describedby={sharing === "keep" ? undefined : `${sharingInput}-detail`}
          className="w-full"
        >
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {sharingItems.map(({ value, label }) => <SelectItem key={value} value={value}>{label}</SelectItem>)}
        </SelectContent>
      </Select>
      {sharing !== "keep" && (
        <p id={`${sharingInput}-detail`} className="text-caption text-muted-foreground">
          {sharing === "members"
            ? t(($) => $.google_drive.sharing_members_detail)
            : t(($) => $.google_drive.sharing_link_detail)}
        </p>
      )}
    </div>
  );
  const activeReport = sharingReport?.workspaceId === workspaceId && sharingReport.rootFolderId === rootFolderId
    ? sharingReport : null;

  const connection = (
    <SettingsCard>
      <SettingsRow
        label={
          <span className="flex min-w-0 items-center gap-3">
            <HostMark><FolderOpen className="size-4" /></HostMark>
            <span className="flex min-w-0 flex-wrap items-center gap-x-2">
              {driveTitle}
              {status.data?.available && !needsReconnection && (
                <HostStatus
                  tone={status.data.connected ? "success" : "muted"}
                  label={status.data.connected
                    ? t(($) => $.integrations.status_connected)
                    : t(($) => $.integrations.status_not_connected)}
                />
              )}
            </span>
          </span>
        }
        size="text"
        align={canManage && status.data?.available ? "start" : "center"}
      >
        {status.isPending ? (
          <p role="status" className="text-caption text-muted-foreground">{t(($) => $.integrations.status_loading)}</p>
        ) : status.isError ? (
          <p role="alert" className="text-caption text-destructive">{t(($) => $.google_drive.error)}</p>
        ) : !status.data?.available ? (
          <p className="text-caption text-muted-foreground">{t(($) => $.google_drive.unavailable)}</p>
        ) : (
          <div className="space-y-3">
            {rootFolderId && (
              <div className="flex min-w-0 items-center justify-between gap-3">
                <a
                  className="inline-flex min-w-0 items-center gap-1 rounded-xs text-body font-medium hover:underline focus-visible:outline-2 focus-visible:outline-ring"
                  href={`https://drive.google.com/drive/folders/${encodeURIComponent(rootFolderId)}`}
                  target="_blank"
                  rel="noreferrer"
                  title={status.data.root_folder_name || driveTitle}
                >
                  <span className="truncate">{status.data.root_folder_name || driveTitle}</span>
                  <ArrowUpRight aria-hidden="true" className="size-3 shrink-0 text-muted-foreground" />
                </a>
                {canManage && (
                  <Button size="sm" variant="outline" disabled={pending} onClick={() => void disconnect()}>
                    {t(($) => $.vcs.disconnect)}
                  </Button>
                )}
              </div>
            )}
            {needsReconnection && (
              <p role="status" className="text-caption text-muted-foreground">{t(($) => $.google_drive.reauthorize)}</p>
            )}
            {connected && status.data.account_email && (
              <p className="break-all text-caption text-muted-foreground">
                {t(($) => $.vcs.connected_as, { login: status.data.account_email })}
              </p>
            )}
            {canManage && (desktop ? (
              <Button size="sm" onClick={() => openExternal(navigation.getShareableUrl(authorizationPath))}>
                {t(($) => $.google_drive.manage_in_browser)}
              </Button>
            ) : (
              <form
                className="space-y-2"
                onSubmit={(event) => {
                  event.preventDefault();
                  if (editingFolder) void connect();
                }}
              >
                <Label htmlFor={folderInput}>{t(($) => $.google_drive.folder)}</Label>
                <div className="relative">
                  <Input
                    id={folderInput}
                    className="pe-9 [&::-ms-reveal]:hidden"
                    type={editingFolder && !folderVisible ? "password" : "text"}
                    value={editingFolder || folderVisible ? folderToConnect : "••••••••••••"}
                    readOnly={!editingFolder}
                    disabled={pending}
                    autoComplete="off"
                    spellCheck={false}
                    onChange={(event) => setFolder(event.target.value)}
                  />
                  <IconButton
                    type="button"
                    className="absolute top-1/2 right-0.5 -translate-y-1/2"
                    aria-controls={folderInput}
                    label={folderVisible ? t(($) => $.google_drive.hide_folder) : t(($) => $.google_drive.show_folder)}
                    onClick={() => setRevealedFolder(folderVisible ? null : revealKey)}
                  >
                    {folderVisible ? <EyeOff /> : <Eye />}
                  </IconButton>
                </div>
                {!connected && (
                  <div className="space-y-2">
                    <Label htmlFor={sharingInput}>{t(($) => $.google_drive.sharing_title)}</Label>
                    {sharingField}
                  </div>
                )}
                <div className="flex flex-wrap gap-2">
                  {editingFolder ? (
                    <Button type="submit" size="sm" disabled={pending || !folderToConnect.trim()} aria-busy={pending}>
                      {t(($) => $.google_drive.connect)}
                    </Button>
                  ) : (
                    <Button type="button" size="sm" disabled={pending} aria-busy={pending} onClick={() => void connect()}>
                      {t(($) => $.google_drive.reconnect)}
                    </Button>
                  )}
                  {rootFolderId && (
                    <Button type="button" size="sm" variant="outline" disabled={pending} onClick={() => editFolder(changingFolder ? null : "")}>
                      {changingFolder ? tCommon(($) => $.cancel) : t(($) => $.google_drive.change_folder)}
                    </Button>
                  )}
                </div>
              </form>
            ))}
            {error && <p role="alert" className="break-words text-caption text-destructive">{error}</p>}
          </div>
        )}
      </SettingsRow>
      {canManage && connected && rootFolderId && (
        <SettingsRow label={t(($) => $.google_drive.sharing_title)} size="text" align="start">
          <div className="space-y-2">
            {sharingField}
            <Button size="sm" variant="outline" disabled={pending || changingFolder || sharing === "keep"} aria-busy={pending} onClick={() => void applySharing()}>
              {t(($) => $.google_drive.sharing_apply)}
            </Button>
            {activeReport && (activeReport.result ? (
              <div role="status" className="space-y-1 text-caption text-muted-foreground">
                {activeReport.mode === "link"
                  ? t(($) => $.google_drive.sharing_link_done)
                  : t(($) => $.google_drive.sharing_members_done, {
                    granted: activeReport.result.granted,
                    unchanged: activeReport.result.unchanged,
                  })}
                {activeReport.result.failed.length > 0 && (
                  <p className="break-words text-destructive">
                    {t(($) => $.google_drive.sharing_failed_members, { emails: activeReport.result.failed.join(", ") })}
                  </p>
                )}
              </div>
            ) : (
              <p role="alert" className="text-caption text-destructive">{t(($) => $.google_drive.sharing_failed)}</p>
            ))}
          </div>
        </SettingsRow>
      )}
    </SettingsCard>
  );

  return (
    <div className="space-y-8">
      {connection}
      <SettingsSection title={t(($) => $.channels.permissions_title)}>
        <SettingsCard>
          <div className="flex flex-wrap justify-between gap-2 px-4 py-3 text-caption">
            <span>{driveTitle}</span>
            <span className="text-muted-foreground">{t(($) => $.google_drive.connect_roles)}</span>
          </div>
        </SettingsCard>
      </SettingsSection>
      <SettingsSection title={t(($) => $.google_drive.after_connect_title)}>
        <SettingsCard>
          <p className="max-w-2xl px-4 py-3 text-caption leading-5 text-muted-foreground">
            {t(($) => $.google_drive.after_connect_detail)}
          </p>
        </SettingsCard>
      </SettingsSection>
    </div>
  );
}
