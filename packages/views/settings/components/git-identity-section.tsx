"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, Pencil, RefreshCw, Unplug } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { toast } from "sonner";
import { useAuthStore } from "@multica/core/auth";
import { api } from "@multica/core/api";
import { isDesktopShell, openExternal } from "../../platform";
import { useT } from "../../i18n";
import { GitHubMark } from "./github-mark";
import { HostMark, HostStatus } from "./code-host";
import {
  SettingsCard,
  SettingsRow,
  SettingsSaveState,
  SettingsSection,
} from "./settings-layout";
import { useAutoSave } from "./use-auto-save";

interface GitIdentityDraft {
  gitName: string;
  gitEmail: string;
}

function draftsEqual(left: GitIdentityDraft, right: GitIdentityDraft) {
  return left.gitName === right.gitName && left.gitEmail === right.gitEmail;
}

export function GitIdentitySection() {
  const { t } = useT("settings");
  const user = useAuthStore((s) => s.user);
  const setUser = useAuthStore((s) => s.setUser);

  const githubLogin = user?.github_login ?? null;
  const githubNoreply = user?.github_noreply_email ?? null;
  const savedGitName = user?.git_name ?? "";
  const savedGitEmail = user?.git_email ?? "";

  const [gitName, setGitName] = useState(savedGitName);
  const [gitEmail, setGitEmail] = useState(savedGitEmail);
  const [editingManual, setEditingManual] = useState(
    Boolean(savedGitName || savedGitEmail),
  );
  const [connecting, setConnecting] = useState(false);
  const [disconnecting, setDisconnecting] = useState(false);
  const [awaitingDesktopSync, setAwaitingDesktopSync] = useState(false);
  const handledCallbackRef = useRef(false);

  useEffect(() => {
    setGitName(user?.git_name ?? "");
    setGitEmail(user?.git_email ?? "");
    if (user?.git_name || user?.git_email) {
      setEditingManual(true);
    }
    // Reset only when switching accounts so active edits are preserved across auto-save.
    // eslint-disable-next-line react-hooks/exhaustive-deps -- keyed on user identity
  }, [user?.id]);

  // Refresh profile and notify once when returning from the personal GitHub OAuth callback.
  useEffect(() => {
    if (handledCallbackRef.current || typeof window === "undefined") return;
    const params = new URLSearchParams(window.location.search);
    const linked = params.get("github_linked") === "1";
    const errorCode = params.get("github_error");
    if (!linked && !errorCode) return;
    handledCallbackRef.current = true;

    params.delete("github_linked");
    params.delete("github_error");
    const nextSearch = params.toString();
    const nextUrl = nextSearch
      ? `${window.location.pathname}?${nextSearch}`
      : window.location.pathname;
    window.history.replaceState(null, "", nextUrl);

    if (linked) {
      api
        .getMe()
        .then((fresh) => {
          setUser(fresh);
          toast.success(t(($) => $.account.git_identity.toast_connected));
        })
        .catch(() => {
          toast.success(t(($) => $.account.git_identity.toast_connected));
        });
    } else if (errorCode) {
      toast.error(t(($) => $.account.git_identity.toast_connect_failed));
    }
  }, [setUser, t]);

  // On Desktop, OAuth completes in the external browser and returns a static
  // confirmation page rather than redirecting the app window. Refresh /api/me
  // when the user returns to Multica so the linked handle appears immediately.
  useEffect(() => {
    if (!awaitingDesktopSync || typeof window === "undefined") return;
    let active = true;
    const refresh = () => {
      if (typeof document !== "undefined" && document.visibilityState === "hidden") return;
      api
        .getMe()
        .then((fresh) => {
          if (!active) return;
          setUser(fresh);
          if (fresh.github_login) {
            setAwaitingDesktopSync(false);
            toast.success(t(($) => $.account.git_identity.toast_connected));
          }
        })
        .catch(() => {});
    };
    window.addEventListener("focus", refresh);
    document.addEventListener("visibilitychange", refresh);
    return () => {
      active = false;
      window.removeEventListener("focus", refresh);
      document.removeEventListener("visibilitychange", refresh);
    };
  }, [awaitingDesktopSync, setUser, t]);

  const draft = useMemo(
    () => ({ gitName, gitEmail }),
    [gitName, gitEmail],
  );
  const savedDraft = useMemo(
    () => ({ gitName: savedGitName, gitEmail: savedGitEmail }),
    [savedGitName, savedGitEmail],
  );
  const saveGitIdentity = useCallback(
    async (next: GitIdentityDraft) => {
      const updated = await api.updateMe({
        git_name: next.gitName.trim(),
        git_email: next.gitEmail.trim(),
      });
      setUser(updated);
    },
    [setUser],
  );
  const autoSave = useAutoSave({
    value: draft,
    savedValue: savedDraft,
    onSave: saveGitIdentity,
    onError: (error) =>
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.account.git_identity.toast_save_failed),
      ),
    enabled: !!user,
    isEqual: draftsEqual,
  });

  async function handleConnectGitHub() {
    if (connecting) return;
    setConnecting(true);
    try {
      const response = await api.getMyGitHubConnectURL({
        desktop: isDesktopShell(),
      });
      if (!response.configured || !response.url) {
        toast.error(t(($) => $.account.git_identity.toast_not_configured));
        return;
      }
      if (isDesktopShell()) {
        setAwaitingDesktopSync(true);
      }
      openExternal(response.url, { webTarget: "same-tab" });
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.account.git_identity.toast_connect_failed),
      );
    } finally {
      setConnecting(false);
    }
  }

  async function handleDisconnectGitHub() {
    if (disconnecting) return;
    setDisconnecting(true);
    try {
      const updated = await api.disconnectMyGitHub();
      setUser(updated);
      toast.success(t(($) => $.account.git_identity.toast_disconnected));
    } catch (error) {
      toast.error(
        error instanceof Error
          ? error.message
          : t(($) => $.account.git_identity.toast_disconnect_failed),
      );
    } finally {
      setDisconnecting(false);
    }
  }

  const effectiveEmail = gitEmail.trim() || githubNoreply || "";
  const effectiveName = gitName.trim() || user?.name?.trim() || githubLogin || "";
  const trailerPreview =
    effectiveEmail && effectiveName
      ? `Co-authored-by: ${effectiveName} <${effectiveEmail}>`
      : null;

  return (
    <SettingsSection
      anchor="git-identity"
      title={t(($) => $.account.git_identity.section_title)}
      description={t(($) => $.account.git_identity.section_description)}
      action={
        <SettingsSaveState
          status={autoSave.status}
          savingLabel={t(($) => $.auto_save.saving)}
          savedLabel={t(($) => $.auto_save.saved)}
          errorLabel={t(($) => $.auto_save.failed)}
        />
      }
    >
      <SettingsCard>
        <SettingsRow
          size="none"
          label={
            <span className="flex min-w-0 items-center gap-3">
              <HostMark>
                <GitHubMark className="size-4" />
              </HostMark>
              <span className="flex min-w-0 flex-wrap items-center gap-x-2">
                {t(($) => $.account.git_identity.github_label)}
                <HostStatus
                  tone={githubLogin ? "success" : "muted"}
                  label={
                    githubLogin
                      ? t(($) => $.account.git_identity.status_connected)
                      : t(($) => $.account.git_identity.status_not_connected)
                  }
                />
              </span>
            </span>
          }
          description={
            <span className="block pl-12">
              {githubLogin
                ? `@${githubLogin}${githubNoreply ? ` · ${githubNoreply}` : ""}`
                : t(($) => $.account.git_identity.github_connect_hint)}
            </span>
          }
        >
          {githubLogin ? (
            <span className="flex items-center gap-1">
              <Button
                variant="ghost"
                size="sm"
                onClick={handleConnectGitHub}
                disabled={connecting || disconnecting}
              >
                <RefreshCw className="size-3.5" aria-hidden="true" />
                {t(($) => $.account.git_identity.github_sync)}
              </Button>
              <Button
                variant="ghost"
                size="sm"
                onClick={handleDisconnectGitHub}
                disabled={disconnecting || connecting}
              >
                <Unplug className="size-3.5" aria-hidden="true" />
                {disconnecting
                  ? t(($) => $.account.git_identity.github_disconnecting)
                  : t(($) => $.account.git_identity.github_disconnect)}
              </Button>
            </span>
          ) : (
            <Button
              variant="outline"
              size="sm"
              onClick={handleConnectGitHub}
              disabled={connecting}
              aria-busy={connecting || undefined}
            >
              {connecting
                ? t(($) => $.account.git_identity.github_connecting)
                : t(($) => $.account.git_identity.github_connect)}
            </Button>
          )}
        </SettingsRow>

        {!editingManual && githubLogin && trailerPreview ? (
          <SettingsRow
            label={t(($) => $.account.git_identity.co_author_label)}
            description={
              <code className="mt-1 inline-block rounded-md border border-surface-border bg-muted px-2 py-1 font-mono text-micro text-foreground">
                {trailerPreview}
              </code>
            }
          >
            <Button
              variant="outline"
              size="sm"
              onClick={() => setEditingManual(true)}
            >
              <Pencil className="size-3" aria-hidden="true" />
              {t(($) => $.account.git_identity.customize)}
            </Button>
          </SettingsRow>
        ) : !editingManual ? (
          <SettingsRow
            label={t(($) => $.account.git_identity.manual_label)}
            description={t(($) => $.account.git_identity.manual_hint)}
          >
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setEditingManual(true)}
            >
              {t(($) => $.account.git_identity.manual_action)}
              <ChevronRight className="size-3.5" aria-hidden="true" />
            </Button>
          </SettingsRow>
        ) : (
          <>
            <SettingsRow
              label={t(($) => $.account.git_identity.git_name_label)}
              description={t(($) => $.account.git_identity.git_name_hint)}
              size="text"
            >
              <Input
                type="text"
                name="git-name"
                autoComplete="off"
                aria-label={t(($) => $.account.git_identity.git_name_label)}
                placeholder={t(($) => $.account.git_identity.git_name_placeholder)}
                value={gitName}
                onChange={(event) => setGitName(event.target.value)}
                onBlur={autoSave.flush}
              />
            </SettingsRow>

            <SettingsRow
              label={t(($) => $.account.git_identity.git_email_label)}
              description={t(($) => $.account.git_identity.git_email_hint)}
              size="text"
            >
              <Input
                type="email"
                name="git-email"
                autoComplete="off"
                aria-label={t(($) => $.account.git_identity.git_email_label)}
                placeholder={t(($) => $.account.git_identity.git_email_placeholder)}
                value={gitEmail}
                onChange={(event) => setGitEmail(event.target.value)}
                onBlur={autoSave.flush}
              />
            </SettingsRow>

            {trailerPreview ? (
              <SettingsRow
                label={t(($) => $.account.git_identity.preview_label)}
                description={
                  <code className="mt-1 inline-block rounded-md border border-surface-border bg-muted px-2 py-1 font-mono text-micro text-foreground">
                    {trailerPreview}
                  </code>
                }
              >
                {githubLogin && !gitName.trim() && !gitEmail.trim() ? (
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => setEditingManual(false)}
                  >
                    {t(($) => $.account.git_identity.done_customizing)}
                  </Button>
                ) : null}
              </SettingsRow>
            ) : null}
          </>
        )}
      </SettingsCard>
    </SettingsSection>
  );
}
