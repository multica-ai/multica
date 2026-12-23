"use client";

import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowUpRight, ExternalLink, Link2, MoreHorizontal, Pause, Play, Sparkles, Unplug } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from "@multica/ui/components/ui/alert-dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useConfigStore } from "@multica/core/config";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { deriveGitHubSettings, githubInstallationsOptions, type AgentGitIdentityMode } from "@multica/core/github";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import type { Workspace } from "@multica/core/types";
import { useComposioAvailable } from "../../common/use-composio-available";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";
import { openExternal } from "../../platform";
import {
  SettingsCard,
  SettingsInfoNote,
  SettingsReadOnlyNotice,
  SettingsRow,
  SettingsSection,
  SettingsTab,
} from "./settings-layout";
import { GitHubMark } from "./github-mark";
import { VCSConnectionRows } from "./code-vcs";
import { HostMark, HostStatus } from "./code-host";
import { RepositoriesSection } from "./repositories-section";
import { useConnectGitHub } from "./use-connect-github";
import { PRMergeStatusRow } from "./pr-merge-status-row";

type GitHubSettingsKey =
  | "github_enabled"
  | "github_pr_sidebar_enabled"
  | "co_authored_by_enabled"
  | "github_auto_link_prs_enabled";

/**
 * Everything about code: which hosts are connected, which repositories agents
 * work in, and how pull requests link back to issues. One page, so connecting
 * GitHub and picking its repositories no longer spans two tabs.
 */
export function CodeTab() {
  const { t } = useT("settings");
  const workspace = useCurrentWorkspace();
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const appsAvailable = useComposioAvailable();
  const qc = useQueryClient();
  const { role, member } = useCurrentMember(wsId);
  const isManager = role === "owner" || role === "admin";
  const vcsAvailable = useConfigStore((s) => s.vcsIntegrationAvailable);

  // Every member can see the installation list (MUL-2413); connect and
  // disconnect follow the backend's `can_manage` so the UI never offers what
  // the server would reject.
  const { data: installationData } = useQuery({
    ...githubInstallationsOptions(wsId),
    enabled: !!wsId && !!member,
  });
  const installations = installationData?.installations ?? [];
  const configured = installationData?.configured ?? false;
  const canManageGitHub = installationData?.can_manage === true;
  const connected = installations.length > 0;

  const flags = deriveGitHubSettings(workspace);
  const [savingKey, setSavingKey] = useState<GitHubSettingsKey | "agent_git_identity_mode" | null>(null);
  const githubConnection = useConnectGitHub(wsId);
  const {
    connecting,
    connect: handleConnect,
    connectExisting: handleConnectExisting,
    connectNewInstall: handleConnectNewInstall,
  } = githubConnection;
  const [disconnectOpen, setDisconnectOpen] = useState(false);
  // Retain the last target while the dialog animates out.
  const [disconnectTarget, setDisconnectTarget] = useState<(typeof installations)[number] | null>(null);
  const [disconnecting, setDisconnecting] = useState(false);

  async function persistSetting(key: GitHubSettingsKey, next: boolean) {
    if (!workspace || savingKey) return;
    setSavingKey(key);
    try {
      const merged = {
        ...((workspace.settings as Record<string, unknown>) ?? {}),
        [key]: next,
      };
      const updated = await api.updateWorkspace(workspace.id, { settings: merged });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.github.toast_failed));
    } finally {
      setSavingKey(null);
    }
  }

  async function persistAgentGitIdentityMode(mode: AgentGitIdentityMode) {
    if (!workspace || savingKey || flags.agentGitIdentityMode === mode) return;
    setSavingKey("agent_git_identity_mode");
    try {
      const merged = {
        ...((workspace.settings as Record<string, unknown>) ?? {}),
        agent_git_identity_mode: mode,
      };
      const updated = await api.updateWorkspace(workspace.id, { settings: merged });
      qc.setQueryData(workspaceKeys.list(), (old: Workspace[] | undefined) =>
        old?.map((ws) => (ws.id === updated.id ? updated : ws)),
      );
      await qc.invalidateQueries({ queryKey: ["github", wsId] });
      toast.success(t(($) => $.code.agent_git_identity.toast_updated));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.code.agent_git_identity.toast_failed));
    } finally {
      setSavingKey(null);
    }
  }

  async function handleDisconnect() {
    if (!disconnectTarget || disconnecting) return;
    setDisconnecting(true);
    try {
      await api.deleteGitHubInstallation(wsId, disconnectTarget.id);
      await qc.invalidateQueries({ queryKey: ["github", wsId] });
      toast.success(t(($) => $.github.toast_disconnected));
      setDisconnectOpen(false);
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.github.toast_disconnect_failed));
    } finally {
      setDisconnecting(false);
    }
  }

  if (!workspace) return null;

  const githubStatus = !connected
    ? { tone: "muted" as const, label: t(($) => $.integrations.status_not_connected) }
    : flags.enabled
      ? { tone: "success" as const, label: t(($) => $.integrations.status_connected) }
      : { tone: "muted" as const, label: t(($) => $.github.status_paused) };

  // Pausing is a workspace setting, not part of the installation: it outlives
  // a disconnect, so the note shows whether or not an App is connected.
  const pausedNote = !flags.enabled ? (
    <span className="block">{t(($) => $.github.master_description_off)}</span>
  ) : null;
  const githubDetail = connected ? pausedNote : !canManageGitHub ? (
    <>
      {t(($) => $.github.contact_admin_to_connect)}
      {pausedNote}
    </>
  ) : !configured ? (
    <>
      <details className="group">
        <summary className="cursor-pointer list-none text-caption text-muted-foreground [&::-webkit-details-marker]:hidden">
          <span>{t(($) => $.github.not_configured)}</span>
        </summary>
        <span className="mt-1.5 flex flex-wrap gap-1">
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_APP_SLUG</code>
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_WEBHOOK_SECRET</code>
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_APP_CLIENT_ID</code>
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_APP_CLIENT_SECRET</code>
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_APP_ID</code>
          <code className="rounded-xs bg-muted px-1 py-0.5 text-micro">GITHUB_APP_PRIVATE_KEY</code>
        </span>
      </details>
      {pausedNote}
    </>
  ) : (
    pausedNote
  );

  const featureDisabled = (key: GitHubSettingsKey) =>
    !canManageGitHub || !flags.enabled || savingKey === key;

  return (
    <SettingsTab title={t(($) => $.page.tabs.code)} scope="workspace">
      {member && !isManager ? <SettingsReadOnlyNotice wsId={wsId} /> : null}
      {appsAvailable ? (
        <SettingsInfoNote
          action={
            <AppLink
              href={paths.apps()}
              className="inline-flex items-center gap-1 font-medium text-foreground transition-colors duration-100 ease-ui-out hover:text-foreground/80 motion-reduce:transition-none"
            >
              <span>{t(($) => $.code.apps_pointer_action)}</span>
              <ArrowUpRight className="size-3.5" aria-hidden="true" />
            </AppLink>
          }
        >
          {t(($) => $.code.apps_pointer_text)}
        </SettingsInfoNote>
      ) : null}

      <SettingsSection title={t(($) => $.code.hosting_title)} anchor="code-hosting">
        <SettingsCard>
          <SettingsRow
            anchor="github"
            size="none"
            label={
              <span className="flex min-w-0 items-center gap-3">
                <HostMark>
                  <GitHubMark className="size-4" />
                </HostMark>
                <span className="flex min-w-0 flex-wrap items-center gap-x-2">
                  {t(($) => $.page.tabs.github)}
                  <HostStatus tone={githubStatus.tone} label={githubStatus.label} />
                </span>
              </span>
            }
            description={githubDetail ? <span className="block pl-12">{githubDetail}</span> : undefined}
          >
            {canManageGitHub ? (
              <span className="flex items-center gap-1">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={handleConnect}
                  disabled={connecting || !configured}
                  aria-busy={connecting || undefined}
                >
                  {connecting
                    ? t(($) => $.github.connect_opening)
                    : connected
                      ? t(($) => $.github.add_account)
                      : t(($) => $.github.connect_github)}
                </Button>
                {/* Always expose Pause/Resume GitHub features for workspace
                    admins — even with zero installations or without an App
                    configured — so local gh PR sync/polling can be paused too.
                    When 0 installations are connected, the primary button
                    already auto-detects existing installations (#6280), so the
                    overflow menu offers a direct install path onto another
                    account/organization; once connected, the menu offers
                    binding another existing installation. */}
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <IconButton
                        variant="ghost"
                        size="icon-sm"
                        label={t(($) => $.code.github_actions)}
                      />
                    }
                  >
                    <MoreHorizontal />
                  </DropdownMenuTrigger>
                  <DropdownMenuContent align="end" className="w-auto">
                    {configured ? (
                      connected ? (
                        <DropdownMenuItem
                          disabled={connecting}
                          onClick={handleConnectExisting}
                        >
                          <Link2 />
                          {t(($) => $.github.connect_existing)}
                        </DropdownMenuItem>
                      ) : (
                        <DropdownMenuItem
                          disabled={connecting}
                          onClick={handleConnectNewInstall}
                        >
                          <ExternalLink />
                          {t(($) => $.github.install_new)}
                        </DropdownMenuItem>
                      )
                    ) : null}
                    <DropdownMenuItem
                      disabled={savingKey === "github_enabled"}
                      onClick={() => persistSetting("github_enabled", !flags.enabled)}
                    >
                      {flags.enabled ? <Pause /> : <Play />}
                      {flags.enabled
                        ? t(($) => $.github.pause)
                        : t(($) => $.github.resume)}
                    </DropdownMenuItem>
                  </DropdownMenuContent>
                </DropdownMenu>
              </span>
            ) : null}
          </SettingsRow>
          {installations.map((installation) => {
            const missingPermissions = Array.isArray(installation.missing_permissions)
              ? installation.missing_permissions
              : [];
            const hasMissingPermissions = missingPermissions.length > 0;
            const permissionDetail = hasMissingPermissions
              ? missingPermissions.length === 1 && missingPermissions[0] === "workflows"
                ? t(($) => $.github.permissions_missing_workflows)
                : t(($) => $.github.permissions_missing_list, {
                    permissions: missingPermissions
                      .map((perm) => {
                        switch (perm) {
                          case "contents":
                            return t(($) => $.github.permission_labels.contents);
                          case "pull_requests":
                            return t(($) => $.github.permission_labels.pull_requests);
                          case "workflows":
                            return t(($) => $.github.permission_labels.workflows);
                          case "actions":
                            return t(($) => $.github.permission_labels.actions);
                          case "issues":
                            return t(($) => $.github.permission_labels.issues);
                          case "checks":
                            return t(($) => $.github.permission_labels.checks);
                          case "statuses":
                            return t(($) => $.github.permission_labels.statuses);
                          default:
                            return perm;
                        }
                      })
                      .join(", "),
                  })
              : null;
            const descriptionParts = [
              installation.connected_by
                ? t(($) => $.github.connected_by, { name: installation.connected_by })
                : null,
              permissionDetail,
            ].filter(Boolean);

            return (
              <SettingsRow
                key={installation.id}
                className="pl-16"
                label={
                  <span className="flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1">
                    <span className="break-words">
                      {t(($) => $.github.connected_to, { login: installation.account_login })}
                    </span>
                    {hasMissingPermissions ? (
                      <span className="inline-flex items-center gap-1.5 text-caption font-normal text-muted-foreground">
                        <span aria-hidden="true" className="size-1.5 rounded-full bg-warning" />
                        {t(($) => $.github.permissions_update_needed)}
                      </span>
                    ) : null}
                  </span>
                }
                description={descriptionParts.length > 0 ? descriptionParts.join(" · ") : undefined}
              >
                {canManageGitHub ? (
                  <span className="flex items-center gap-1.5">
                    {hasMissingPermissions && installation.permissions_url ? (
                      <Button
                        variant="outline"
                        size="sm"
                        onClick={() => openExternal(installation.permissions_url!)}
                      >
                        {t(($) => $.github.permissions_update_action)}
                        <ExternalLink className="text-muted-foreground" />
                      </Button>
                    ) : null}
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={t(($) => $.github.disconnect_account, { login: installation.account_login })}
                      onClick={() => {
                        setDisconnectTarget(installation);
                        setDisconnectOpen(true);
                      }}
                    >
                      <Unplug />
                      {t(($) => $.github.disconnect)}
                    </Button>
                  </span>
                ) : null}
              </SettingsRow>
            );
          })}
          {vcsAvailable ? <VCSConnectionRows /> : null}
        </SettingsCard>
      </SettingsSection>

      <SettingsSection
        title={t(($) => $.code.agent_git_identity.section_title)}
        description={t(($) => $.code.agent_git_identity.section_description)}
        anchor="agent-git-identity"
      >
        <SettingsCard>
          <div
            role="radiogroup"
            aria-label={t(($) => $.code.agent_git_identity.section_title)}
            className="divide-y divide-surface-border"
          >
            {(
              [
                {
                  mode: "bot" as const,
                  label: t(($) => $.code.agent_git_identity.bot_label),
                  badge: t(($) => $.code.agent_git_identity.bot_badge),
                  badgeTone: "success" as const,
                  description: t(($) => $.code.agent_git_identity.bot_description),
                },
                {
                  mode: "host" as const,
                  label: t(($) => $.code.agent_git_identity.host_label),
                  badge: t(($) => $.code.agent_git_identity.host_badge),
                  badgeTone: "muted" as const,
                  description: t(($) => $.code.agent_git_identity.host_description),
                },
              ] as const
            ).map((option) => {
              const selected = flags.agentGitIdentityMode === option.mode;
              const disabled = !isManager || savingKey === "agent_git_identity_mode";
              return (
                <button
                  key={option.mode}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  disabled={disabled}
                  onClick={() => persistAgentGitIdentityMode(option.mode)}
                  className={cn(
                    "flex w-full items-start gap-3 px-4 py-3.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-ring",
                    selected ? "bg-surface-selected/40" : "hover:bg-surface-hover/50",
                    disabled && "cursor-not-allowed opacity-70",
                  )}
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      "mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border",
                      selected
                        ? "border-primary bg-primary"
                        : "border-input bg-surface",
                    )}
                  >
                    {selected ? (
                      <span className="size-1.5 rounded-full bg-primary-foreground" />
                    ) : null}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="flex flex-wrap items-center gap-2 text-body font-medium text-foreground">
                      <span>{option.label}</span>
                      <span
                        className={cn(
                          "inline-flex h-5 items-center rounded-full px-2 text-micro font-medium",
                          option.badgeTone === "success"
                            ? "bg-success/10 text-success"
                            : "bg-muted text-muted-foreground",
                        )}
                      >
                        {option.badge}
                      </span>
                    </span>
                    <span className="mt-0.5 block text-caption leading-5 text-muted-foreground">
                      {option.description}
                    </span>
                  </span>
                </button>
              );
            })}
          </div>
          {connected && flags.agentGitIdentityMode === "host" && isManager ? (
            <div className="flex flex-col gap-3 bg-muted/40 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
              <div className="flex min-w-0 items-start gap-2.5">
                <Sparkles
                  className="mt-0.5 size-4 shrink-0 text-muted-foreground"
                  aria-hidden="true"
                />
                <div className="min-w-0 text-caption leading-5 text-muted-foreground">
                  <span className="font-medium text-foreground">
                    {t(($) => $.code.agent_git_identity.upgrade_title)}
                  </span>{" "}
                  — {t(($) => $.code.agent_git_identity.upgrade_description)}
                </div>
              </div>
              <Button
                variant="outline"
                size="sm"
                className="shrink-0 self-start sm:self-center"
                disabled={savingKey === "agent_git_identity_mode"}
                onClick={() => persistAgentGitIdentityMode("bot")}
              >
                {t(($) => $.code.agent_git_identity.upgrade_action)}
              </Button>
            </div>
          ) : null}
        </SettingsCard>
      </SettingsSection>

      <RepositoriesSection connection={githubConnection} />

      <SettingsSection
        title={t(($) => $.code.pr_linking_title)}
        anchor="pr-linking"
      >
        <SettingsCard>
          <SettingsRow
            anchor="pr-sidebar"
            label={t(($) => $.github.feature_pr_sidebar_label)}
            description={t(($) => $.github.feature_pr_sidebar_description)}
          >
            <Switch
              checked={flags.prSidebar}
              disabled={featureDisabled("github_pr_sidebar_enabled")}
              onCheckedChange={(v) => persistSetting("github_pr_sidebar_enabled", v)}
              aria-label={t(($) => $.github.feature_pr_sidebar_label)}
            />
          </SettingsRow>
          <SettingsRow
            anchor="auto-link"
            label={t(($) => $.github.feature_auto_link_label)}
            description={t(($) => $.github.feature_auto_link_description, {
              example: `${workspace.issue_prefix || "MUL"}-123`,
            })}
          >
            <Switch
              checked={flags.autoLinkPRs}
              disabled={featureDisabled("github_auto_link_prs_enabled")}
              onCheckedChange={(v) => persistSetting("github_auto_link_prs_enabled", v)}
              aria-label={t(($) => $.github.feature_auto_link_label)}
            />
          </SettingsRow>
          <SettingsRow
            anchor="co-author"
            label={t(($) => $.github.feature_co_author_label)}
            description={
              <>
                <span className="block">
                  {t(($) => $.github.feature_co_author_description_prefix)}{" "}
                  <code className="rounded-xs bg-muted px-1 py-0.5 text-caption">
                    {"Co-authored-by: multica-agent <github@multica.ai>"}
                  </code>
                  {t(($) => $.github.feature_co_author_description_suffix)}
                </span>
                {flags.agentGitIdentityMode === "bot" ? (
                  <span className="mt-1 block">
                    {t(($) => $.github.feature_co_author_bot_description)}
                  </span>
                ) : null}
              </>
            }
          >
            <Switch
              checked={flags.coAuthor}
              disabled={featureDisabled("co_authored_by_enabled")}
              onCheckedChange={(v) => persistSetting("co_authored_by_enabled", v)}
              aria-label={t(($) => $.github.feature_co_author_label)}
            />
          </SettingsRow>
          <PRMergeStatusRow canManage={isManager} />
        </SettingsCard>
      </SettingsSection>

      <AlertDialog
        open={disconnectOpen}
        onOpenChange={(v) => {
          if (!v && !disconnecting) setDisconnectOpen(false);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.github.disconnect_confirm_title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.github.disconnect_confirm_description, { login: disconnectTarget?.account_login ?? "" })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={disconnecting}>
              {t(($) => $.github.disconnect_confirm_cancel)}
            </AlertDialogCancel>
            <AlertDialogAction onClick={handleDisconnect} disabled={disconnecting}>
              {disconnecting
                ? t(($) => $.github.disconnecting)
                : t(($) => $.github.disconnect_confirm_action)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
