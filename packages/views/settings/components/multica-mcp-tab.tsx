"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { ChevronDown, ChevronRight, ExternalLink, Loader2 } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import type {
  McpOAuthGrant,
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
import { useOptionalNavigation } from "../../navigation";
import {
  SettingsCard,
  SettingsSection,
  SettingsTab,
  SettingsViewTabs,
} from "./settings-layout";
import { MulticaMcpLogs } from "./multica-mcp-logs";
import { isMcpOnlyToken } from "./tokens-tab";

type McpSettingsView = "connect" | "logs";

type ClientTab = "json" | "claude" | "codex" | "cursor" | "cli";
type McpAccess = "rw" | "ro";

const CLIENT_TABS: readonly ClientTab[] = [
  "json",
  "claude",
  "codex",
  "cursor",
  "cli",
];

const ACCESS_OPTIONS: readonly McpAccess[] = ["rw", "ro"];

interface ProvisionedConnection {
  id: string;
  token: string;
  access: McpAccess;
  workspaceId: string | null;
}

interface UnifiedMcpConnection {
  id: string;
  kind: "oauth" | "pat";
  name: string;
  scopes?: PersonalAccessTokenScope[];
  workspaceId?: string | null;
  workspaceName?: string | null;
  lastUsedAt: string | null;
  createdAt: string;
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

export function buildOAuthClientSnippet(
  client: ClientTab,
  mcpUrl: string,
  workspaceSlug?: string | null,
): string {
  switch (client) {
    case "json":
    case "cursor":
      return JSON.stringify(
        {
          mcpServers: {
            multica: {
              url: mcpUrl,
            },
          },
        },
        null,
        2,
      );
    case "claude":
      return `claude mcp add --transport http multica ${mcpUrl}`;
    case "codex":
      return ["[mcp_servers.multica]", `url = "${mcpUrl}"`].join("\n");
    case "cli":
      return workspaceSlug
        ? `multica mcp --workspace ${workspaceSlug}`
        : "multica mcp";
  }
}

export function buildClientSnippet(
  client: ClientTab,
  mcpUrl: string,
  token: string,
  workspaceSlug?: string | null,
): string {
  switch (client) {
    case "json":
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
    case "claude":
      return `claude mcp add --transport http multica ${mcpUrl} --header "Authorization: Bearer ${token}"`;
    case "codex":
      return [
        "[mcp_servers.multica]",
        `url = "${mcpUrl}"`,
        `http_headers = { Authorization = "Bearer ${token}" }`,
      ].join("\n");
    case "cli":
      return workspaceSlug
        ? `multica mcp --workspace ${workspaceSlug}`
        : "multica mcp";
  }
}

export function buildCursorDeepLink(mcpUrl: string, token?: string): string {
  const payload = JSON.stringify(
    token
      ? { url: mcpUrl, headers: { Authorization: `Bearer ${token}` } }
      : { url: mcpUrl },
  );
  const encoded = typeof btoa === "function" ? btoa(payload) : "";
  return `cursor://anysphere.cursor-deeplink/mcp/install?name=multica&config=${encodeURIComponent(encoded)}`;
}

function scopesForAccess(access: McpAccess): PersonalAccessTokenScope[] {
  return access === "ro" ? ["mcp:read"] : ["mcp:read", "mcp:write"];
}

function accessOf(scopes?: PersonalAccessTokenScope[]): McpAccess {
  return scopes?.includes("mcp:write") ? "rw" : "ro";
}

function clientInitials(name: string): string {
  const words = name.trim().split(/[\s._·-]+/).filter(Boolean);
  if (words.length >= 2) {
    return `${words[0]![0]}${words[1]![0]}`.toUpperCase();
  }
  const compact = name.replace(/[^a-zA-Z0-9\u4e00-\u9fff]/g, "");
  return (compact.slice(0, 2) || "MC").toUpperCase();
}

function toUnifiedConnections(
  grants: McpOAuthGrant[],
  pats: PersonalAccessToken[],
): UnifiedMcpConnection[] {
  const items: UnifiedMcpConnection[] = [
    ...grants.map((g) => ({
      id: g.id,
      kind: "oauth" as const,
      name: g.client_name,
      scopes: g.scopes,
      workspaceId: g.workspace_id,
      workspaceName: g.workspace_name,
      lastUsedAt: g.last_used_at,
      createdAt: g.created_at,
    })),
    ...pats.map((p) => ({
      id: p.id,
      kind: "pat" as const,
      name: p.name,
      scopes: p.scopes,
      workspaceId: p.workspace_id,
      workspaceName: p.workspace_name,
      lastUsedAt: p.last_used_at,
      createdAt: p.created_at,
    })),
  ];
  return items.sort((a, b) => {
    const aTime = new Date(a.lastUsedAt ?? a.createdAt).getTime();
    const bTime = new Date(b.lastUsedAt ?? b.createdAt).getTime();
    return bTime - aTime;
  });
}

export function MulticaMcpTab({
  embeddedView,
}: {
  embeddedView?: McpSettingsView;
} = {}) {
  const { t } = useT("settings");
  const locale = useLocale();
  const workspace = useCurrentWorkspace();
  const navigation = useOptionalNavigation();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());

  const urlView: McpSettingsView =
    navigation?.searchParams.get("view") === "logs" ? "logs" : "connect";
  const urlFocusedComment = navigation?.searchParams.get("comment") ?? null;
  const [localView, setLocalView] = useState<McpSettingsView>(urlView);
  const [localFocusedComment, setLocalFocusedComment] = useState<string | null>(
    urlFocusedComment,
  );
  const activeView: McpSettingsView =
    embeddedView ?? (navigation ? urlView : localView);
  const focusedCommentId: string | null = navigation
    ? urlFocusedComment
    : localFocusedComment;

  const setActiveView = useCallback(
    (next: McpSettingsView) => {
      setLocalView(next);
      if (next !== "logs") setLocalFocusedComment(null);
      if (!navigation) return;
      const params = new URLSearchParams(navigation.searchParams);
      if (next === "logs") {
        params.set("view", "logs");
      } else {
        params.delete("view");
        params.delete("comment");
      }
      const qs = params.toString();
      navigation.replace(qs ? `${navigation.pathname}?${qs}` : navigation.pathname);
    },
    [navigation],
  );

  const clearFocusedComment = useCallback(() => {
    setLocalFocusedComment(null);
    if (!navigation) return;
    const params = new URLSearchParams(navigation.searchParams);
    params.delete("comment");
    const qs = params.toString();
    navigation.replace(qs ? `${navigation.pathname}?${qs}` : navigation.pathname);
  }, [navigation]);

  const [client, setClient] = useState<ClientTab>("json");
  const [showStaticFallback, setShowStaticFallback] = useState(false);
  const [access, setAccess] = useState<McpAccess>("rw");
  const [oauthGrants, setOauthGrants] = useState<McpOAuthGrant[]>([]);
  const [patConnections, setPatConnections] = useState<PersonalAccessToken[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [connecting, setConnecting] = useState(false);
  const [provisioned, setProvisioned] = useState<
    Partial<Record<ClientTab, ProvisionedConnection>>
  >({});
  const [disconnectingId, setDisconnectingId] = useState<string | null>(null);
  const [confirmDisconnect, setConfirmDisconnect] =
    useState<UnifiedMcpConnection | null>(null);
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
      const [grantsResult, patsResult] = await Promise.allSettled([
        api.listMcpOAuthGrants(),
        api.listPersonalAccessTokens(),
      ]);
      const grantsOk = grantsResult.status === "fulfilled";
      const patsOk = patsResult.status === "fulfilled";
      if (!grantsOk && !patsOk) {
        setLoadFailed(true);
        const err = grantsResult.reason;
        toast.error(
          err instanceof Error
            ? err.message
            : t(($) => $.multica_mcp.toast_load_failed),
        );
        return;
      }
      if (grantsOk) {
        setOauthGrants(grantsResult.value);
      }
      if (patsOk) {
        setPatConnections(patsResult.value.filter(isMcpOnlyToken));
      }
      setLoadFailed(false);
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    void loadConnections();
  }, [loadConnections]);

  const connections = useMemo(
    () => toUnifiedConnections(oauthGrants, patConnections),
    [oauthGrants, patConnections],
  );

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

  const handleGenerateStaticToken = async () => {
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
      setPatConnections((prev) => [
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

  const handleDisconnect = async (conn: UnifiedMcpConnection) => {
    setDisconnectingId(conn.id);
    try {
      if (conn.kind === "oauth") {
        await api.revokeMcpOAuthGrant(conn.id);
        setOauthGrants((prev) => prev.filter((item) => item.id !== conn.id));
      } else {
        await api.revokePersonalAccessToken(conn.id);
        setPatConnections((prev) => prev.filter((item) => item.id !== conn.id));
        setProvisioned((prev) => {
          const next = { ...prev };
          for (const key of CLIENT_TABS) {
            if (next[key]?.id === conn.id) {
              delete next[key];
            }
          }
          return next;
        });
      }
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

  const oauthSnippet = buildOAuthClientSnippet(client, mcpUrl, workspace?.slug);
  const staticSnippet = hasMatchingProvisioned
    ? buildClientSnippet(client, mcpUrl, currentProvisioned.token, workspace?.slug)
    : null;
  const isMultilineOAuth = client === "json" || client === "codex" || client === "cursor";

  const body = (
    <div className="space-y-7">
      {workspace && !embeddedView ? (
        <SettingsViewTabs
          label={t(($) => $.page.tabs.multica_mcp)}
          items={[
            {
              value: "connect",
              label: t(($) => $.multica_mcp.views.connect),
              count: loading ? undefined : connections.length,
            },
            {
              value: "logs",
              label: t(($) => $.multica_mcp.views.logs),
            },
          ]}
          value={activeView}
          onChange={setActiveView}
        />
      ) : null}

      {activeView === "logs" && workspace ? (
        <MulticaMcpLogs
          key={workspace.id}
          focusedCommentId={focusedCommentId}
          onClearFocusedComment={clearFocusedComment}
        />
      ) : (
        <>
      <SettingsSection
        title={t(($) => $.multica_mcp.endpoint_title)}
        description={t(($) => $.multica_mcp.connect_description)}
      >
        <SettingsCard>
          <div className="space-y-3 px-4 py-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-label font-medium text-foreground">
                {t(($) => $.multica_mcp.endpoint_label)}
              </span>
              <span className="inline-flex items-center gap-1.5 text-caption text-muted-foreground">
                <span
                  aria-hidden="true"
                  className="size-1.5 rounded-full bg-success"
                />
                {t(($) => $.multica_mcp.endpoint_badge)}
              </span>
            </div>

            <div className="flex min-w-0 items-center gap-2">
              <code
                data-slot="mcp-endpoint-url"
                className="min-w-0 flex-1 truncate rounded-md border border-surface-border bg-muted/50 px-3 py-2 font-mono text-caption select-all"
              >
                {mcpUrl}
              </code>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => void markCopied("endpoint-url", mcpUrl)}
              >
                <CopyCheckIcon
                  copied={copiedKey === "endpoint-url"}
                  className="size-3.5"
                />
                {copiedKey === "endpoint-url"
                  ? t(($) => $.multica_mcp.copied)
                  : t(($) => $.multica_mcp.copy_url)}
              </Button>
            </div>

            <p className="text-caption leading-5 text-muted-foreground">
              {t(($) => $.multica_mcp.endpoint_hint)}
            </p>
          </div>

          <div className="space-y-3 px-4 py-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <span className="text-label font-medium text-foreground">
                {t(($) => $.multica_mcp.quick_setup_title)}
              </span>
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
            </div>

            {isMultilineOAuth ? (
              <>
                <pre
                  data-slot="mcp-oauth-snippet"
                  className="overflow-x-auto whitespace-pre-wrap break-all rounded-md border border-surface-border bg-muted/50 px-3 py-2.5 font-mono text-caption leading-5 select-all"
                >
                  {oauthSnippet}
                </pre>
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="text-caption text-muted-foreground">
                    {client === "json"
                      ? t(($) => $.multica_mcp.oauth_hint.json)
                      : client === "cursor"
                        ? t(($) => $.multica_mcp.oauth_hint.cursor)
                        : t(($) => $.multica_mcp.oauth_hint.codex)}
                  </span>
                  <div className="flex items-center gap-2">
                    {client === "cursor" ? (
                      <a
                        href={buildCursorDeepLink(mcpUrl)}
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
                      variant="outline"
                      onClick={() => void markCopied(`oauth:${client}`, oauthSnippet)}
                    >
                      <CopyCheckIcon
                        copied={copiedKey === `oauth:${client}`}
                        className="size-3.5"
                      />
                      {copiedKey === `oauth:${client}`
                        ? t(($) => $.multica_mcp.copied)
                        : t(($) => $.multica_mcp.copy)}
                    </Button>
                  </div>
                </div>
              </>
            ) : (
              <>
                <div className="flex min-w-0 items-center gap-2">
                  <code
                    data-slot="mcp-oauth-snippet"
                    className="min-w-0 flex-1 truncate rounded-md border border-surface-border bg-muted/50 px-3 py-2 font-mono text-caption select-all"
                  >
                    {oauthSnippet}
                  </code>
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={() => void markCopied(`oauth:${client}`, oauthSnippet)}
                  >
                    <CopyCheckIcon
                      copied={copiedKey === `oauth:${client}`}
                      className="size-3.5"
                    />
                    {copiedKey === `oauth:${client}`
                      ? t(($) => $.multica_mcp.copied)
                      : t(($) => $.multica_mcp.copy)}
                  </Button>
                </div>
                <p className="text-caption text-muted-foreground">
                  {client === "cli"
                    ? t(($) => $.multica_mcp.cli_note)
                    : t(($) => $.multica_mcp.oauth_hint.claude)}
                </p>
              </>
            )}

            {client !== "cli" ? (
              <div className="border-t border-surface-border pt-3">
                <button
                  type="button"
                  onClick={() => setShowStaticFallback((v) => !v)}
                  className="inline-flex items-center gap-1 rounded-sm text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
                >
                  {showStaticFallback ? (
                    <ChevronDown className="size-3.5" aria-hidden="true" />
                  ) : (
                    <ChevronRight className="size-3.5" aria-hidden="true" />
                  )}
                  <span>{t(($) => $.multica_mcp.static_fallback_toggle)}</span>
                </button>

                {showStaticFallback ? (
                  <div className="mt-3 space-y-3 rounded-lg border border-surface-border bg-muted/30 p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <span className="text-caption text-muted-foreground">
                        {t(($) => $.multica_mcp.static_fallback_note)}
                      </span>
                      <div className="flex items-center gap-2">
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
                            className="h-8 w-auto min-w-32"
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

                        <Button
                          type="button"
                          size="sm"
                          disabled={connecting}
                          onClick={() => void handleGenerateStaticToken()}
                        >
                          {connecting ? (
                            <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                          ) : null}
                          {t(($) => $.multica_mcp.connect_action)}
                        </Button>
                      </div>
                    </div>

                    {staticSnippet && currentProvisioned ? (
                      <>
                        <pre
                          data-slot="mcp-setup-snippet"
                          className="overflow-x-auto whitespace-pre-wrap break-all rounded-md border border-surface-border bg-background px-3 py-2.5 font-mono text-caption leading-5 select-all"
                        >
                          {staticSnippet}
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
                                void markCopied(`snippet:${client}`, staticSnippet)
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
                    ) : null}
                  </div>
                ) : null}
              </div>
            ) : null}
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
                const workspaceLabel = item.workspaceId
                  ? (workspaceNameById.get(item.workspaceId) ?? item.workspaceName)
                  : t(($) => $.multica_mcp.all_workspaces);
                const lastUsedLabel = item.lastUsedAt
                  ? t(($) => $.multica_mcp.last_used_with_date, {
                      date: new Date(item.lastUsedAt).toLocaleDateString(locale),
                    })
                  : t(($) => $.multica_mcp.last_used_never);
                const metaParts = [accessLabel, workspaceLabel, lastUsedLabel].filter(
                  Boolean,
                );
                const authTag =
                  item.kind === "oauth"
                    ? t(($) => $.multica_mcp.auth_type.oauth)
                    : t(($) => $.multica_mcp.auth_type.pat);
                return (
                  <li
                    key={`${item.kind}:${item.id}`}
                    className="flex items-center justify-between gap-3 px-4 py-3"
                  >
                    <div className="flex min-w-0 flex-1 items-center gap-3">
                      <div
                        aria-hidden="true"
                        className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-surface-border bg-muted text-caption font-semibold text-foreground"
                      >
                        {clientInitials(item.name)}
                      </div>
                      <div className="min-w-0 flex-1">
                        <div className="flex items-center gap-2">
                          <span className="truncate text-body font-medium">
                            {item.name}
                          </span>
                          <span className="inline-flex h-4.5 shrink-0 items-center rounded-sm bg-muted px-1.5 text-micro font-medium text-muted-foreground">
                            {authTag}
                          </span>
                        </div>
                        <div className="truncate text-caption text-muted-foreground">
                          {metaParts.join(" · ")}
                        </div>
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
        </>
      )}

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
                  void handleDisconnect(confirmDisconnect);
                }
              }}
            >
              {t(($) => $.multica_mcp.disconnect_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );

  if (embeddedView) return body;

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.multica_mcp)}
      description={t(($) => $.multica_mcp.description)}
      scope={workspace ? "workspace-only" : "account"}
    >
      {body}
    </SettingsTab>
  );
}
