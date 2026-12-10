"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ExternalLink, Loader2 } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import type {
  PersonalAccessToken,
  PersonalAccessTokenScope,
} from "@multica/core/types";
import { useCurrentWorkspace } from "@multica/core/paths";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { Tabs, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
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
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { copyText } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useLocale, useT } from "../../i18n";
import { SettingsCard, SettingsSection, SettingsTab } from "./settings-layout";
import { isMcpOnlyToken } from "./tokens-tab";

type ClientTab = "claude" | "codex" | "cursor" | "cli" | "http";
type McpAccess = "rw" | "ro";

const CLIENT_TABS: readonly ClientTab[] = [
  "claude",
  "codex",
  "cursor",
  "cli",
  "http",
];

const ACCESS_OPTIONS: readonly McpAccess[] = ["rw", "ro"];

interface ProvisionedConnection {
  id: string;
  token: string;
  access: McpAccess;
  workspaceId: string | null;
}

export function buildMCPEndpointURL(workspaceSlug?: string | null): string {
  let base = api.getBaseUrl().trim().replace(/\/+$/, "");
  if (!base && typeof window !== "undefined" && window.location?.origin) {
    base = window.location.origin.replace(/\/+$/, "");
  }
  if (!base) {
    base = "https://api.multica.ai";
  }
  if (workspaceSlug) {
    return `${base}/w/${encodeURIComponent(workspaceSlug)}/mcp`;
  }
  return `${base}/mcp`;
}

export function buildClientSnippet(
  client: ClientTab,
  mcpUrl: string,
  token: string,
  workspaceSlug?: string | null,
): string {
  switch (client) {
    case "claude":
      return `claude mcp add --transport http multica ${mcpUrl} --header "Authorization: Bearer ${token}"`;
    case "codex":
      return [
        "[mcp_servers.multica]",
        `url = "${mcpUrl}"`,
        `http_headers = { Authorization = "Bearer ${token}" }`,
      ].join("\n");
    case "cursor":
      return JSON.stringify(
        {
          mcpServers: {
            multica: {
              url: mcpUrl,
              headers: {
                Authorization: `Bearer ${token}`,
              },
            },
          },
        },
        null,
        2,
      );
    case "cli":
      return workspaceSlug
        ? `multica mcp --workspace ${workspaceSlug}`
        : "multica mcp";
    case "http":
      return `URL: ${mcpUrl}\nAuthorization: Bearer ${token}`;
  }
}

export function buildCursorDeepLink(mcpUrl: string, token: string): string {
  const payload = JSON.stringify({
    url: mcpUrl,
    headers: { Authorization: `Bearer ${token}` },
  });
  const encoded = typeof btoa === "function" ? btoa(payload) : "";
  return `cursor://anysphere.cursor-deeplink/mcp/install?name=multica&config=${encodeURIComponent(encoded)}`;
}

function scopesForAccess(access: McpAccess): PersonalAccessTokenScope[] {
  return access === "ro" ? ["mcp:read"] : ["mcp:read", "mcp:write"];
}

function accessOf(scopes?: PersonalAccessTokenScope[]): McpAccess {
  return scopes?.includes("mcp:write") ? "rw" : "ro";
}

export function MulticaMcpTab() {
  const { t } = useT("settings");
  const locale = useLocale();
  const workspace = useCurrentWorkspace();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());

  const [client, setClient] = useState<ClientTab>("claude");
  const [access, setAccess] = useState<McpAccess>("rw");
  const [connections, setConnections] = useState<PersonalAccessToken[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [provisioned, setProvisioned] = useState<
    Partial<Record<ClientTab, ProvisionedConnection>>
  >({});
  const [disconnectingId, setDisconnectingId] = useState<string | null>(null);
  const [confirmDisconnect, setConfirmDisconnect] =
    useState<PersonalAccessToken | null>(null);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const workspaceNameById = useMemo(
    () => new Map(workspaces.map((ws) => [ws.id, ws.name])),
    [workspaces],
  );

  const mcpUrl = buildMCPEndpointURL(workspace?.slug);

  const clearCopyTimer = useCallback(() => {
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  useEffect(() => clearCopyTimer, [clearCopyTimer]);

  const loadConnections = useCallback(async () => {
    try {
      const list = await api.listPersonalAccessTokens();
      setConnections(list.filter(isMcpOnlyToken));
      setLoadFailed(false);
    } catch (e) {
      setLoadFailed(true);
      toast.error(
        e instanceof Error ? e.message : t(($) => $.multica_mcp.toast_load_failed),
      );
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadConnections();
  }, [loadConnections]);

  const markCopied = useCallback(
    async (key: string, text: string) => {
      if (!(await copyText(text))) return;
      clearCopyTimer();
      setCopiedKey(key);
      copyTimerRef.current = setTimeout(() => {
        copyTimerRef.current = null;
        setCopiedKey(null);
      }, 2000);
    },
    [clearCopyTimer],
  );

  const accessItems = ACCESS_OPTIONS.map((value) => ({
    value,
    label: t(($) => $.multica_mcp.access[value]),
  }));

  const currentWorkspaceId = workspace?.id ?? null;
  const currentProvisioned = provisioned[client];
  const hasMatchingProvisioned =
    currentProvisioned !== undefined &&
    currentProvisioned.access === access &&
    currentProvisioned.workspaceId === currentWorkspaceId;

  const handleConnect = async () => {
    if (connecting || client === "cli") return;
    setConnecting(true);
    try {
      const clientLabel = t(($) => $.multica_mcp.clients[client]);
      const name = workspace?.name
        ? `${clientLabel} · ${workspace.name}`
        : clientLabel;
      const result = await api.createPersonalAccessToken({
        name,
        scopes: scopesForAccess(access),
        workspace_id: workspace?.id,
      });
      const createdRecord: PersonalAccessToken = {
        id: result.id,
        name: result.name,
        token_prefix: result.token_prefix,
        scopes: result.scopes,
        workspace_id: result.workspace_id,
        expires_at: result.expires_at,
        last_used_at: result.last_used_at,
        created_at: result.created_at,
      };
      setProvisioned((prev) => ({
        ...prev,
        [client]: {
          id: result.id,
          token: result.token,
          access,
          workspaceId: currentWorkspaceId,
        },
      }));
      setConnections((prev) => [
        createdRecord,
        ...prev.filter((item) => item.id !== result.id),
      ]);
      void loadConnections();
    } catch (e) {
      toast.error(
        e instanceof Error
          ? e.message
          : t(($) => $.multica_mcp.toast_connect_failed),
      );
    } finally {
      setConnecting(false);
    }
  };

  const handleDisconnect = async (id: string) => {
    setDisconnectingId(id);
    try {
      await api.revokePersonalAccessToken(id);
      setConnections((prev) => prev.filter((item) => item.id !== id));
      setProvisioned((prev) => {
        const next = { ...prev };
        for (const key of CLIENT_TABS) {
          if (next[key]?.id === id) {
            delete next[key];
          }
        }
        return next;
      });
      toast.success(t(($) => $.multica_mcp.toast_disconnected));
    } catch (e) {
      toast.error(
        e instanceof Error
          ? e.message
          : t(($) => $.multica_mcp.toast_disconnect_failed),
      );
    } finally {
      setDisconnectingId(null);
      setConfirmDisconnect(null);
    }
  };

  const cliCommand = buildClientSnippet("cli", mcpUrl, "", workspace?.slug);
  const activeSnippet = hasMatchingProvisioned
    ? buildClientSnippet(client, mcpUrl, currentProvisioned.token, workspace?.slug)
    : null;

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.multica_mcp)}
      description={t(($) => $.multica_mcp.description)}
      scope={workspace ? "workspace-only" : "account"}
    >
      <SettingsSection title={t(($) => $.multica_mcp.connect_title)}>
        <SettingsCard>
          <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3">
            <Tabs
              value={client}
              onValueChange={(value) => setClient(value as ClientTab)}
            >
              <TabsList>
                {CLIENT_TABS.map((tabKey) => (
                  <TabsTrigger key={tabKey} value={tabKey}>
                    {t(($) => $.multica_mcp.clients[tabKey])}
                  </TabsTrigger>
                ))}
              </TabsList>
            </Tabs>

            {client !== "cli" ? (
              <Select
                value={access}
                onValueChange={(value) => {
                  if (value === "rw" || value === "ro") {
                    setAccess(value);
                  }
                }}
                items={accessItems}
              >
                <SelectTrigger
                  className="h-8 w-auto min-w-36"
                  aria-label={t(($) => $.multica_mcp.access_label)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {ACCESS_OPTIONS.map((value) => (
                    <SelectItem key={value} value={value}>
                      {t(($) => $.multica_mcp.access[value])}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            ) : null}
          </div>

          <div className="space-y-3 px-4 py-4">
            {client === "cli" ? (
              <>
                <div className="flex min-w-0 items-center gap-2">
                  <code className="min-w-0 flex-1 truncate rounded-md border border-surface-border bg-muted/50 px-3 py-2 font-mono text-label select-all">
                    {cliCommand}
                  </code>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void markCopied("cli", cliCommand)}
                  >
                    <CopyCheckIcon copied={copiedKey === "cli"} className="size-3.5" />
                    {copiedKey === "cli"
                      ? t(($) => $.multica_mcp.copied)
                      : t(($) => $.multica_mcp.copy)}
                  </Button>
                </div>
                <p className="text-caption text-muted-foreground">
                  {t(($) => $.multica_mcp.cli_note)}
                </p>
              </>
            ) : activeSnippet && currentProvisioned ? (
              <>
                <pre
                  data-slot="mcp-setup-snippet"
                  className="overflow-x-auto whitespace-pre-wrap break-all rounded-md border border-surface-border bg-muted/50 px-3 py-2.5 font-mono text-caption leading-5 select-all"
                >
                  {activeSnippet}
                </pre>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-caption text-muted-foreground">
                    {t(($) => $.multica_mcp.shown_once_note)}
                  </span>
                  <div className="flex items-center gap-2">
                    {client === "cursor" ? (
                      <a
                        href={buildCursorDeepLink(
                          mcpUrl,
                          currentProvisioned.token,
                        )}
                        className={buttonVariants({
                          variant: "outline",
                          size: "sm",
                        })}
                      >
                        <ExternalLink className="size-3.5" aria-hidden="true" />
                        {t(($) => $.multica_mcp.add_to_cursor)}
                      </a>
                    ) : null}
                    <Button
                      type="button"
                      size="sm"
                      onClick={() =>
                        void markCopied(`snippet:${client}`, activeSnippet)
                      }
                    >
                      <CopyCheckIcon
                        copied={copiedKey === `snippet:${client}`}
                        className="size-3.5"
                      />
                      {copiedKey === `snippet:${client}`
                        ? t(($) => $.multica_mcp.copied)
                        : t(($) => $.multica_mcp.copy)}
                    </Button>
                  </div>
                </div>
              </>
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <code className="min-w-0 flex-1 truncate rounded-md border border-surface-border bg-muted/50 px-3 py-1.5 font-mono text-label select-all">
                  {mcpUrl}
                </code>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => void markCopied("url", mcpUrl)}
                  aria-label={t(($) => $.multica_mcp.copy_url)}
                >
                  <CopyCheckIcon copied={copiedKey === "url"} className="size-3.5" />
                  {copiedKey === "url"
                    ? t(($) => $.multica_mcp.copied)
                    : t(($) => $.multica_mcp.copy_url)}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  disabled={connecting}
                  onClick={() => void handleConnect()}
                >
                  {connecting ? (
                    <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  ) : null}
                  {t(($) => $.multica_mcp.connect_action)}
                </Button>
              </div>
            )}
          </div>
        </SettingsCard>
      </SettingsSection>

      <SettingsSection title={t(($) => $.multica_mcp.connected_title)}>
        <SettingsCard>
          {loading ? (
            <div className="space-y-3 p-4">
              <Skeleton className="h-10 w-full" />
              <Skeleton className="h-10 w-full" />
            </div>
          ) : loadFailed ? (
            <div className="px-4 py-6 text-center text-body text-muted-foreground">
              {t(($) => $.multica_mcp.load_failed)}
            </div>
          ) : connections.length === 0 ? (
            <div className="px-4 py-6 text-center text-body text-muted-foreground">
              {t(($) => $.multica_mcp.empty)}
            </div>
          ) : (
            <ul className="divide-y divide-surface-border">
              {connections.map((item) => {
                const accessLabel = t(
                  ($) => $.multica_mcp.access[accessOf(item.scopes)],
                );
                const workspaceLabel = item.workspace_id
                  ? (workspaceNameById.get(item.workspace_id) ?? item.workspace_name)
                  : t(($) => $.multica_mcp.all_workspaces);
                const lastUsedLabel = item.last_used_at
                  ? t(($) => $.multica_mcp.last_used_with_date, {
                      date: new Date(item.last_used_at).toLocaleDateString(locale),
                    })
                  : t(($) => $.multica_mcp.last_used_never);
                const metaParts = [accessLabel, workspaceLabel, lastUsedLabel].filter(
                  Boolean,
                );
                return (
                  <li
                    key={item.id}
                    className="flex items-center justify-between gap-3 px-4 py-3"
                  >
                    <div className="min-w-0 flex-1">
                      <div className="truncate text-body font-medium">
                        {item.name}
                      </div>
                      <div className="truncate text-caption text-muted-foreground">
                        {metaParts.join(" · ")}
                      </div>
                    </div>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="shrink-0 text-muted-foreground hover:bg-destructive/10 hover:text-destructive"
                      disabled={disconnectingId === item.id}
                      onClick={() => setConfirmDisconnect(item)}
                    >
                      {t(($) => $.multica_mcp.disconnect)}
                    </Button>
                  </li>
                );
              })}
            </ul>
          )}
        </SettingsCard>
      </SettingsSection>

      <AlertDialog
        open={confirmDisconnect !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmDisconnect(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              {t(($) => $.multica_mcp.disconnect_dialog.title)}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.multica_mcp.disconnect_dialog.description, {
                name: confirmDisconnect?.name ?? "",
              })}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>
              {t(($) => $.multica_mcp.disconnect_dialog.cancel)}
            </AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if (confirmDisconnect) {
                  void handleDisconnect(confirmDisconnect.id);
                }
              }}
            >
              {t(($) => $.multica_mcp.disconnect_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </SettingsTab>
  );
}
