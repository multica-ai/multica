"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ChevronDown,
  ChevronRight,
  ExternalLink,
  Loader2,
  RefreshCw,
} from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import type {
  McpAuditLogCursor,
  McpAuditLogItem,
  McpAuditLogScope,
  McpAuditLogStatus,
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
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useLocale, useT } from "../../i18n";
import {
  SettingsCard,
  SettingsSection,
  SettingsTab,
  SettingsViewTabs,
} from "./settings-layout";
import { isMcpOnlyToken } from "./tokens-tab";

type McpViewTab = "connect" | "audit";
type ClientTab = "json" | "claude" | "codex" | "cursor" | "cli";
type McpAccess = "rw" | "ro";
type StatusFilter = "all" | McpAuditLogStatus;

const CLIENT_TABS: readonly ClientTab[] = [
  "json",
  "claude",
  "codex",
  "cursor",
  "cli",
];

const ACCESS_OPTIONS: readonly McpAccess[] = ["rw", "ro"];
const AUDIT_PAGE_SIZE = 50;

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

function formatAuditTime(iso: string, locale: string): string {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  return date.toLocaleString(locale, {
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
}

export function MulticaMcpTab() {
  const { t } = useT("settings");
  const locale = useLocale();
  const workspace = useCurrentWorkspace();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());

  const [view, setView] = useState<McpViewTab>("connect");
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
  const currentWorkspaceId = workspace?.id ?? null;

  // Audit log state (scoped to currentWorkspaceId so switching workspaces
  // resets scope/filters synchronously without issuing a stale-scope fetch)
  const [auditFilters, setAuditFilters] = useState<{
    workspaceId: string | null;
    scope: McpAuditLogScope;
    client: string;
    status: StatusFilter;
  }>({
    workspaceId: currentWorkspaceId,
    scope: "me",
    client: "all",
    status: "all",
  });
  const auditScope: McpAuditLogScope =
    auditFilters.workspaceId === currentWorkspaceId ? auditFilters.scope : "me";
  const auditClientFilter =
    auditFilters.workspaceId === currentWorkspaceId ? auditFilters.client : "all";
  const auditStatusFilter: StatusFilter =
    auditFilters.workspaceId === currentWorkspaceId ? auditFilters.status : "all";
  const [auditItems, setAuditItems] = useState<McpAuditLogItem[]>([]);
  const [auditTotal, setAuditTotal] = useState<number | undefined>(undefined);
  const [auditHasMore, setAuditHasMore] = useState(false);
  const [auditNextCursor, setAuditNextCursor] = useState<McpAuditLogCursor | null>(null);
  const [auditClients, setAuditClients] = useState<string[]>([]);
  const [canViewWorkspaceAudit, setCanViewWorkspaceAudit] = useState(false);
  const [auditRetentionDays, setAuditRetentionDays] = useState(30);
  const [auditLoading, setAuditLoading] = useState(false);
  const [auditLoadingMore, setAuditLoadingMore] = useState(false);
  const [auditFailed, setAuditFailed] = useState(false);
  const [expandedAuditId, setExpandedAuditId] = useState<string | null>(null);
  const auditRequestSeqRef = useRef(0);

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

  const loadAuditLogs = useCallback(
    async (opts?: { append?: boolean; cursor?: McpAuditLogCursor | null }) => {
      if (!currentWorkspaceId) return;
      const append = opts?.append ?? false;
      const seq = ++auditRequestSeqRef.current;
      if (append) {
        setAuditLoadingMore(true);
      } else {
        setAuditLoading(true);
      }
      try {
        const res = await api.listMcpAuditLogs({
          scope: auditScope,
          client: auditClientFilter === "all" ? undefined : auditClientFilter,
          status: auditStatusFilter === "all" ? undefined : auditStatusFilter,
          limit: AUDIT_PAGE_SIZE,
          before_created_at: opts?.cursor?.before_created_at,
          before_id: opts?.cursor?.before_id,
        });
        if (seq !== auditRequestSeqRef.current) return;
        setAuditItems((prev) => (append ? [...prev, ...res.items] : res.items));
        setAuditTotal(res.total);
        setAuditHasMore(res.has_more);
        setAuditNextCursor(res.next_cursor ?? null);
        setAuditClients(res.clients);
        setCanViewWorkspaceAudit(res.can_view_workspace);
        if (!res.can_view_workspace && auditScope === "workspace") {
          setAuditFilters({
            workspaceId: currentWorkspaceId,
            scope: "me",
            client: auditClientFilter,
            status: auditStatusFilter,
          });
        }
        setAuditRetentionDays(res.retention_days || 30);
        setAuditFailed(false);
      } catch {
        if (seq !== auditRequestSeqRef.current) return;
        if (!append) {
          setAuditFailed(true);
        }
      } finally {
        if (seq === auditRequestSeqRef.current) {
          setAuditLoading(false);
          setAuditLoadingMore(false);
        }
      }
    },
    [currentWorkspaceId, auditScope, auditClientFilter, auditStatusFilter],
  );

  // Fetch initial count & workspace capability once workspace is ready, and
  // re-fetch whenever filters or scope change.
  useEffect(() => {
    if (!currentWorkspaceId) return;
    void loadAuditLogs();
  }, [currentWorkspaceId, loadAuditLogs]);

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
  const isMultilineOAuth =
    client === "json" || client === "codex" || client === "cursor";

  const viewTabs = useMemo(
    () => [
      {
        value: "connect" as const,
        label: t(($) => $.multica_mcp.view_tabs.connect),
      },
      {
        value: "audit" as const,
        label: t(($) => $.multica_mcp.view_tabs.audit),
        count: auditTotal,
      },
    ],
    [t, auditTotal],
  );

  const auditClientOptions = useMemo(() => {
    const base = [
      { value: "all", label: t(($) => $.multica_mcp.audit.filter_client_all) },
    ];
    const seen = new Set<string>();
    for (const name of auditClients) {
      if (!name || seen.has(name)) continue;
      seen.add(name);
      base.push({ value: name, label: name });
    }
    if (auditClientFilter !== "all" && !seen.has(auditClientFilter)) {
      base.push({ value: auditClientFilter, label: auditClientFilter });
    }
    return base;
  }, [auditClients, auditClientFilter, t]);

  const auditStatusOptions = useMemo(
    () => [
      { value: "all", label: t(($) => $.multica_mcp.audit.filter_status_all) },
      { value: "ok", label: t(($) => $.multica_mcp.audit.status.ok) },
      {
        value: "scope_denied",
        label: t(($) => $.multica_mcp.audit.status.scope_denied),
      },
      { value: "error", label: t(($) => $.multica_mcp.audit.status.error) },
    ],
    [t],
  );

  const hasActiveAuditFilter =
    auditClientFilter !== "all" || auditStatusFilter !== "all";

  return (
    <SettingsTab
      title={t(($) => $.page.tabs.multica_mcp)}
      description={t(($) => $.multica_mcp.description)}
      scope={workspace ? "workspace-only" : "account"}
    >
      {workspace ? (
        <SettingsViewTabs
          label={t(($) => $.multica_mcp.view_tabs.aria_label)}
          items={viewTabs}
          value={view}
          onChange={setView}
        />
      ) : null}

      {view === "connect" || !workspace ? (
        <>
          <SettingsSection
            title={t(($) => $.multica_mcp.endpoint_title)}
            description={t(($) => $.multica_mcp.connect_description)}
          >
            <SettingsCard>
              {/* Primary anchor: universal Streamable HTTP + OAuth 2.1 endpoint URL */}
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

              {/* Secondary block: lightweight client quick-setup snippets */}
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
                            <ExternalLink
                              className="size-3.5"
                              aria-hidden="true"
                            />
                            {t(($) => $.multica_mcp.add_to_cursor)}
                          </a>
                        ) : null}
                        <Button
                          type="button"
                          size="sm"
                          variant="outline"
                          onClick={() =>
                            void markCopied(`oauth:${client}`, oauthSnippet)
                          }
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
                        onClick={() =>
                          void markCopied(`oauth:${client}`, oauthSnippet)
                        }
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
                      <span>
                        {t(($) => $.multica_mcp.static_fallback_toggle)}
                      </span>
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
                                    <ExternalLink
                                      className="size-3.5"
                                      aria-hidden="true"
                                    />
                                    {t(($) => $.multica_mcp.add_to_cursor)}
                                  </a>
                                ) : null}
                                <Button
                                  type="button"
                                  size="sm"
                                  onClick={() =>
                                    void markCopied(
                                      `snippet:${client}`,
                                      staticSnippet,
                                    )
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
                      ? (workspaceNameById.get(item.workspaceId) ??
                        item.workspaceName)
                      : t(($) => $.multica_mcp.all_workspaces);
                    const lastUsedLabel = item.lastUsedAt
                      ? t(($) => $.multica_mcp.last_used_with_date, {
                          date: new Date(item.lastUsedAt).toLocaleDateString(
                            locale,
                          ),
                        })
                      : t(($) => $.multica_mcp.last_used_never);
                    const metaParts = [
                      accessLabel,
                      workspaceLabel,
                      lastUsedLabel,
                    ].filter(Boolean);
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
      ) : (
        <SettingsSection
          title={t(($) => $.multica_mcp.audit.title)}
          description={t(($) => $.multica_mcp.audit.description)}
        >
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-2">
              {canViewWorkspaceAudit ? (
                <div
                  role="group"
                  aria-label={t(($) => $.multica_mcp.audit.scope_label)}
                  className="inline-flex items-center gap-0.5 rounded-lg bg-muted p-0.5"
                >
                  {(["me", "workspace"] as const).map((scopeKey) => {
                    const active = auditScope === scopeKey;
                    return (
                      <button
                        key={scopeKey}
                        type="button"
                        aria-pressed={active}
                        onClick={() => {
                          setAuditFilters({
                            workspaceId: currentWorkspaceId,
                            scope: scopeKey,
                            client: "all",
                            status: auditStatusFilter,
                          });
                          setExpandedAuditId(null);
                        }}
                        className={cn(
                          "inline-flex h-7 items-center rounded-md px-2.5 text-label font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring",
                          active
                            ? "bg-background text-foreground shadow-surface"
                            : "text-muted-foreground hover:text-foreground",
                        )}
                      >
                        {scopeKey === "me"
                          ? t(($) => $.multica_mcp.audit.scope_me)
                          : t(($) => $.multica_mcp.audit.scope_workspace)}
                      </button>
                    );
                  })}
                </div>
              ) : null}

              <Select
                value={auditClientFilter}
                onValueChange={(value) => {
                  if (value) {
                    setAuditFilters({
                      workspaceId: currentWorkspaceId,
                      scope: auditScope,
                      client: value,
                      status: auditStatusFilter,
                    });
                    setExpandedAuditId(null);
                  }
                }}
                items={auditClientOptions}
              >
                <SelectTrigger
                  className="h-8 w-auto min-w-36"
                  aria-label={t(($) => $.multica_mcp.audit.filter_client_label)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {auditClientOptions.map((opt) => (
                    <SelectItem key={opt.value} value={opt.value}>
                      {opt.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>

              <Select
                value={auditStatusFilter}
                onValueChange={(value) => {
                  if (
                    value === "all" ||
                    value === "ok" ||
                    value === "error" ||
                    value === "scope_denied"
                  ) {
                    setAuditFilters({
                      workspaceId: currentWorkspaceId,
                      scope: auditScope,
                      client: auditClientFilter,
                      status: value,
                    });
                    setExpandedAuditId(null);
                  }
                }}
                items={auditStatusOptions}
              >
                <SelectTrigger
                  className="h-8 w-auto min-w-32"
                  aria-label={t(($) => $.multica_mcp.audit.filter_status_label)}
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {auditStatusOptions.map((opt) => (
                    <SelectItem key={opt.value} value={opt.value}>
                      {opt.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>

            <div className="flex items-center gap-3">
              <span className="text-caption text-muted-foreground">
                {t(($) => $.multica_mcp.audit.retention, {
                  days: auditRetentionDays,
                })}
              </span>
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={auditLoading}
                onClick={() => void loadAuditLogs()}
              >
                <RefreshCw
                  aria-hidden="true"
                  className={cn(
                    "size-3.5",
                    auditLoading && "animate-spin motion-reduce:animate-none",
                  )}
                />
                {t(($) => $.multica_mcp.audit.refresh)}
              </Button>
            </div>
          </div>

          <SettingsCard>
            {auditLoading && auditItems.length === 0 ? (
              <div className="space-y-3 p-4">
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
                <Skeleton className="h-9 w-full" />
              </div>
            ) : auditFailed ? (
              <div className="px-4 py-8 text-center text-body text-muted-foreground">
                {t(($) => $.multica_mcp.audit.load_failed)}
              </div>
            ) : auditItems.length === 0 ? (
              <div className="px-4 py-8 text-center text-body text-muted-foreground">
                {hasActiveAuditFilter
                  ? t(($) => $.multica_mcp.audit.empty_filtered)
                  : t(($) => $.multica_mcp.audit.empty)}
              </div>
            ) : (
              <>
                <div className="overflow-x-auto">
                  <div className="min-w-[640px] divide-y divide-surface-border">
                    <div className="grid grid-cols-[112px_minmax(105px,130px)_minmax(190px,1fr)_84px_56px_96px] items-center gap-3 bg-muted/30 px-4 py-2 text-micro font-medium text-muted-foreground">
                      <span>{t(($) => $.multica_mcp.audit.columns.time)}</span>
                      <span>
                        {t(($) => $.multica_mcp.audit.columns.client)}
                      </span>
                      <span>
                        {t(($) => $.multica_mcp.audit.columns.action)}
                      </span>
                      <span>{t(($) => $.multica_mcp.audit.columns.auth)}</span>
                      <span className="text-right">
                        {t(($) => $.multica_mcp.audit.columns.latency)}
                      </span>
                      <span className="text-right">
                        {t(($) => $.multica_mcp.audit.columns.status)}
                      </span>
                    </div>

                    {auditItems.map((item) => {
                      const expanded = expandedAuditId === item.id;
                      const displayClient =
                        item.client_name ||
                        t(($) => $.multica_mcp.audit.unknown_client);
                      const authLabel =
                        item.auth_type === "oauth"
                          ? t(($) => $.multica_mcp.auth_type.oauth)
                          : t(($) => $.multica_mcp.auth_type.pat);
                      const statusLabel =
                        item.status === "ok"
                          ? t(($) => $.multica_mcp.audit.status.ok)
                          : item.status === "scope_denied"
                            ? t(($) => $.multica_mcp.audit.status.scope_denied)
                            : t(($) => $.multica_mcp.audit.status.error);
                      const statusDotClass =
                        item.status === "ok"
                          ? "bg-success"
                          : item.status === "scope_denied"
                            ? "bg-warning"
                            : "bg-destructive";
                      const statusTextClass =
                        item.status === "ok"
                          ? "text-muted-foreground"
                          : item.status === "scope_denied"
                            ? "text-warning"
                            : "text-destructive";
                      const actionPrimary = item.target || item.method;
                      return (
                        <div key={item.id}>
                          <button
                            type="button"
                            aria-expanded={expanded}
                            onClick={() =>
                              setExpandedAuditId((cur) =>
                                cur === item.id ? null : item.id,
                              )
                            }
                            className="grid w-full grid-cols-[112px_minmax(105px,130px)_minmax(190px,1fr)_84px_56px_96px] items-center gap-3 px-4 py-2.5 text-left transition-colors hover:bg-muted/40 focus-visible:outline-2 focus-visible:outline-ring"
                          >
                            <span className="flex items-center gap-1.5 font-mono text-caption tabular-nums text-muted-foreground">
                              {expanded ? (
                                <ChevronDown
                                  aria-hidden="true"
                                  className="size-3 shrink-0"
                                />
                              ) : (
                                <ChevronRight
                                  aria-hidden="true"
                                  className="size-3 shrink-0"
                                />
                              )}
                              <span className="truncate">
                                {formatAuditTime(item.created_at, locale)}
                              </span>
                            </span>

                            <span className="min-w-0">
                              <span className="block truncate text-body font-medium text-foreground">
                                {displayClient}
                              </span>
                              {auditScope === "workspace" && item.user_name ? (
                                <span className="block truncate text-micro text-muted-foreground">
                                  {item.user_name}
                                </span>
                              ) : null}
                            </span>

                            <span className="min-w-0">
                              <span className="block truncate font-mono text-caption text-foreground">
                                {actionPrimary}
                              </span>
                              {item.target ? (
                                <span className="block truncate font-mono text-micro text-muted-foreground">
                                  {item.method}
                                </span>
                              ) : null}
                            </span>

                            <span>
                              <span className="inline-flex h-5 items-center rounded-sm bg-muted px-1.5 text-micro font-medium text-muted-foreground">
                                {authLabel}
                              </span>
                            </span>

                            <span className="text-right font-mono text-caption tabular-nums text-muted-foreground">
                              {t(($) => $.multica_mcp.audit.latency_ms, {
                                ms: item.duration_ms,
                              })}
                            </span>

                            <span
                              className={cn(
                                "inline-flex items-center justify-end gap-1.5 text-caption font-medium",
                                statusTextClass,
                              )}
                            >
                              <span
                                aria-hidden="true"
                                className={cn(
                                  "size-1.5 shrink-0 rounded-full",
                                  statusDotClass,
                                )}
                              />
                              <span className="truncate">{statusLabel}</span>
                            </span>
                          </button>

                          {expanded ? (
                            <div
                              data-slot="mcp-audit-detail"
                              className="space-y-2 border-t border-surface-border bg-muted/30 px-4 py-3 text-caption"
                            >
                              <div className="grid grid-cols-1 gap-x-6 gap-y-1.5 sm:grid-cols-2">
                                <div className="flex items-baseline gap-2">
                                  <span className="shrink-0 text-muted-foreground">
                                    {t(($) => $.multica_mcp.audit.detail.method)}
                                  </span>
                                  <code className="truncate font-mono text-foreground">
                                    {item.method}
                                  </code>
                                </div>
                                <div className="flex items-baseline gap-2">
                                  <span className="shrink-0 text-muted-foreground">
                                    {t(($) => $.multica_mcp.audit.detail.target)}
                                  </span>
                                  <code className="truncate font-mono text-foreground">
                                    {item.target || "—"}
                                  </code>
                                </div>
                                <div className="flex items-baseline gap-2">
                                  <span className="shrink-0 text-muted-foreground">
                                    {t(($) => $.multica_mcp.audit.detail.client)}
                                  </span>
                                  <span className="truncate text-foreground">
                                    {displayClient}
                                  </span>
                                </div>
                                <div className="flex items-baseline gap-2">
                                  <span className="shrink-0 text-muted-foreground">
                                    {t(($) => $.multica_mcp.audit.detail.auth)}
                                  </span>
                                  <span className="text-foreground">
                                    {authLabel}
                                  </span>
                                </div>
                                {item.user_name ? (
                                  <div className="flex items-baseline gap-2">
                                    <span className="shrink-0 text-muted-foreground">
                                      {t(
                                        ($) => $.multica_mcp.audit.detail.caller,
                                      )}
                                    </span>
                                    <span className="truncate text-foreground">
                                      {item.user_name}
                                    </span>
                                  </div>
                                ) : null}
                                <div className="flex items-baseline gap-2">
                                  <span className="shrink-0 text-muted-foreground">
                                    {t(
                                      ($) =>
                                        $.multica_mcp.audit.detail.timestamp,
                                    )}
                                  </span>
                                  <code className="truncate font-mono text-foreground">
                                    {item.created_at}
                                  </code>
                                </div>
                              </div>

                              {item.error_code || item.error_message ? (
                                <div className="rounded-md border border-surface-border bg-background px-3 py-2">
                                  {item.error_code ? (
                                    <div className="flex items-baseline gap-2">
                                      <span className="text-muted-foreground">
                                        {t(
                                          ($) =>
                                            $.multica_mcp.audit.detail
                                              .error_code,
                                        )}
                                      </span>
                                      <code className="font-mono text-destructive">
                                        {item.error_code}
                                      </code>
                                    </div>
                                  ) : null}
                                  {item.error_message ? (
                                    <div className="mt-1 flex items-baseline gap-2">
                                      <span className="shrink-0 text-muted-foreground">
                                        {t(
                                          ($) =>
                                            $.multica_mcp.audit.detail
                                              .error_summary,
                                        )}
                                      </span>
                                      <span className="break-words text-foreground">
                                        {item.error_message}
                                      </span>
                                    </div>
                                  ) : null}
                                </div>
                              ) : null}

                              <p className="text-micro text-muted-foreground">
                                {t(
                                  ($) =>
                                    $.multica_mcp.audit.detail.no_payload_note,
                                )}
                              </p>
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                </div>

                {auditHasMore && auditNextCursor ? (
                  <div className="flex justify-center px-4 py-3">
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={auditLoadingMore}
                      onClick={() =>
                        void loadAuditLogs({
                          append: true,
                          cursor: auditNextCursor,
                        })
                      }
                    >
                      {auditLoadingMore ? (
                        <>
                          <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                          {t(($) => $.multica_mcp.audit.loading_more)}
                        </>
                      ) : (
                        t(($) => $.multica_mcp.audit.load_more)
                      )}
                    </Button>
                  </div>
                ) : null}
              </>
            )}
          </SettingsCard>
        </SettingsSection>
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
    </SettingsTab>
  );
}
