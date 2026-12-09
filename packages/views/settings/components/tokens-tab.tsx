"use client";

import { useEffect, useState, useCallback, useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Trash2, Info } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import type {
  CreatePersonalAccessTokenResponse,
  PersonalAccessToken,
  PersonalAccessTokenScope,
} from "@multica/core/types";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { Alert, AlertDescription } from "@multica/ui/components/ui/alert";
import { Badge } from "@multica/ui/components/ui/badge";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Input } from "@multica/ui/components/ui/input";
import { Button } from "@multica/ui/components/ui/button";
import { Card, CardContent } from "@multica/ui/components/ui/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@multica/ui/components/ui/tabs";
import {
  Select,
  SelectTrigger,
  SelectValue,
  SelectContent,
  SelectItem,
} from "@multica/ui/components/ui/select";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogFooter,
} from "@multica/ui/components/ui/dialog";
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
import { SettingsSection, SettingsTab } from "./settings-layout";

const EXPIRY_KEYS = ["30", "90", "365", "never"] as const;
const SCOPE_PRESET_KEYS = ["full", "mcp_rw", "mcp_ro"] as const;
type ScopePreset = (typeof SCOPE_PRESET_KEYS)[number];
type SetupClientTab = "claude" | "codex" | "cursor" | "cli";

const ALL_WORKSPACES_VALUE = "__all__";

function scopesForPreset(preset: ScopePreset): PersonalAccessTokenScope[] {
  switch (preset) {
    case "mcp_rw":
      return ["mcp:read", "mcp:write"];
    case "mcp_ro":
      return ["mcp:read"];
    default:
      return ["full"];
  }
}

function scopePresetOf(scopes?: PersonalAccessTokenScope[]): ScopePreset {
  if (!scopes || scopes.length === 0 || scopes.includes("full")) {
    return "full";
  }
  if (scopes.includes("mcp:write")) {
    return "mcp_rw";
  }
  return "mcp_ro";
}

function buildMCPEndpointURL(workspaceSlug?: string | null): string {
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

function buildSetupSnippet(
  client: SetupClientTab,
  token: string,
  preset: ScopePreset,
  workspaceSlug?: string | null,
): string {
  const mcpUrl = buildMCPEndpointURL(workspaceSlug);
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
      if (preset === "full") {
        return `multica login --token ${token}`;
      }
      return workspaceSlug
        ? `MULTICA_TOKEN=${token} multica mcp --workspace ${workspaceSlug}`
        : `MULTICA_TOKEN=${token} multica mcp`;
  }
}

export function TokensTab() {
  const { t } = useT("settings");
  const locale = useLocale();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());

  const expiryItems = EXPIRY_KEYS.map((value) => ({
    value,
    label: t(($) => $.tokens.expiry[value]),
  }));
  const scopeItems = SCOPE_PRESET_KEYS.map((value) => ({
    value,
    label: t(($) => $.tokens.scopes[value]),
  }));
  const workspaceItems = useMemo(
    () => [
      { value: ALL_WORKSPACES_VALUE, label: t(($) => $.tokens.all_workspaces) },
      ...workspaces.map((ws) => ({ value: ws.id, label: ws.name })),
    ],
    [t, workspaces],
  );

  const [tokens, setTokens] = useState<PersonalAccessToken[]>([]);
  const [tokenName, setTokenName] = useState("");
  const [tokenExpiry, setTokenExpiry] = useState("90");
  const [tokenScope, setTokenScope] = useState<ScopePreset>("full");
  const [tokenWorkspaceId, setTokenWorkspaceId] = useState<string>(ALL_WORKSPACES_VALUE);
  const [tokenCreating, setTokenCreating] = useState(false);
  const [createdToken, setCreatedToken] = useState<CreatePersonalAccessTokenResponse | null>(null);
  const [setupTab, setSetupTab] = useState<SetupClientTab>("claude");
  const [tokenCopied, setTokenCopied] = useState(false);
  const [snippetCopied, setSnippetCopied] = useState(false);
  const [storedConfirmed, setStoredConfirmed] = useState(false);
  const [tokenRevoking, setTokenRevoking] = useState<string | null>(null);
  const [revokeConfirmId, setRevokeConfirmId] = useState<string | null>(null);
  const [tokensLoading, setTokensLoading] = useState(true);
  const [tokensLoadFailed, setTokensLoadFailed] = useState(false);

  const loadTokens = useCallback(async () => {
    try {
      const list = await api.listPersonalAccessTokens();
      setTokens(list);
      setTokensLoadFailed(false);
    } catch (e) {
      setTokensLoadFailed(true);
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_load_failed));
    } finally {
      setTokensLoading(false);
    }
  }, [t]);

  useEffect(() => {
    loadTokens();
  }, [loadTokens]);

  const handleCreateToken = async () => {
    setTokenCreating(true);
    try {
      const expiresInDays = tokenExpiry === "never" ? undefined : Number(tokenExpiry);
      const scopes = scopesForPreset(tokenScope);
      const workspaceId = tokenWorkspaceId === ALL_WORKSPACES_VALUE ? undefined : tokenWorkspaceId;
      const result = await api.createPersonalAccessToken({
        name: tokenName,
        expires_in_days: expiresInDays,
        scopes,
        workspace_id: workspaceId,
      });
      setCreatedToken(result);
      setSetupTab(tokenScope === "full" ? "cli" : "claude");
      setTokenName("");
      setTokenExpiry("90");
      setTokenScope("full");
      setTokenWorkspaceId(ALL_WORKSPACES_VALUE);
      await loadTokens();
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_create_failed));
    } finally {
      setTokenCreating(false);
    }
  };

  const handleRevokeToken = async (id: string) => {
    setTokenRevoking(id);
    try {
      await api.revokePersonalAccessToken(id);
      await loadTokens();
      toast.success(t(($) => $.tokens.toast_revoked));
    } catch (e) {
      toast.error(e instanceof Error ? e.message : t(($) => $.tokens.toast_revoke_failed));
    } finally {
      setTokenRevoking(null);
    }
  };

  const handleCopyToken = async () => {
    if (!createdToken) return;
    if (await copyText(createdToken.token)) {
      setTokenCopied(true);
      setTimeout(() => setTokenCopied(false), 2000);
    }
  };

  const createdPreset = createdToken ? scopePresetOf(createdToken.scopes) : "full";
  const activeSnippet = createdToken
    ? buildSetupSnippet(setupTab, createdToken.token, createdPreset, createdToken.workspace_slug)
    : "";

  const handleCopySnippet = async () => {
    if (!activeSnippet) return;
    if (await copyText(activeSnippet)) {
      setSnippetCopied(true);
      setTimeout(() => setSnippetCopied(false), 2000);
    }
  };

  const closeCreatedDialog = () => {
    setCreatedToken(null);
    setTokenCopied(false);
    setSnippetCopied(false);
    setStoredConfirmed(false);
  };

  return (
    <SettingsTab title={t(($) => $.tokens.title)} description={t(($) => $.tokens.purpose)} scope="account">
      <SettingsSection description={t(($) => $.tokens.security_note)}>
        <details className="text-caption text-muted-foreground">
          <summary className="cursor-pointer rounded-sm py-2 focus-visible:outline-2 focus-visible:outline-ring">
            {t(($) => $.tokens.usage_help)}
          </summary>
          <p className="mt-1">{t(($) => $.tokens.description)}</p>
        </details>
        <Card>
          <CardContent className="space-y-3">
            <div className="grid gap-3 sm:grid-cols-[1fr_120px_auto]">
              <Input
                type="text"
                name="token-name"
                autoComplete="off"
                aria-label={t(($) => $.tokens.name_placeholder)}
                value={tokenName}
                onChange={(e) => setTokenName(e.target.value)}
                placeholder={t(($) => $.tokens.name_placeholder)}
              />
              <Select
                items={expiryItems}
                value={tokenExpiry}
                onValueChange={(v) => {
                  if (v) setTokenExpiry(v);
                }}
              >
                <SelectTrigger size="sm" aria-label={t(($) => $.tokens.title)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {expiryItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button onClick={handleCreateToken} disabled={tokenCreating || !tokenName.trim()}>
                {tokenCreating ? t(($) => $.tokens.creating) : t(($) => $.tokens.create)}
              </Button>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <Select
                items={scopeItems}
                value={tokenScope}
                onValueChange={(v) => {
                  if (v) setTokenScope(v as ScopePreset);
                }}
              >
                <SelectTrigger size="sm" aria-label={t(($) => $.tokens.scope_label)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {scopeItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Select
                items={workspaceItems}
                value={tokenWorkspaceId}
                onValueChange={(v) => {
                  if (v) setTokenWorkspaceId(v);
                }}
              >
                <SelectTrigger size="sm" aria-label={t(($) => $.tokens.workspace_label)}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {workspaceItems.map((item) => (
                    <SelectItem key={item.value} value={item.value}>
                      {item.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </CardContent>
        </Card>

        {tokensLoading ? (
          <div className="space-y-2">
            {Array.from({ length: 2 }).map((_, i) => (
              <Card key={i}>
                <CardContent className="flex items-center gap-3">
                  <div className="flex-1 space-y-1.5">
                    <Skeleton className="h-4 w-32" />
                    <Skeleton className="h-3 w-48" />
                  </div>
                  <Skeleton className="h-8 w-8 rounded-xs" />
                </CardContent>
              </Card>
            ))}
          </div>
        ) : tokens.length === 0 ? (
          <Card>
            <CardContent>
              <p className="text-caption text-muted-foreground">
                {tokensLoadFailed ? t(($) => $.tokens.load_failed) : t(($) => $.tokens.empty)}
              </p>
            </CardContent>
          </Card>
        ) : (
          <div className="space-y-2">
            {tokens.map((token) => {
              const preset = scopePresetOf(token.scopes);
              return (
                <Card key={token.id}>
                  <CardContent className="flex items-center gap-3">
                    <div className="min-w-0 flex-1 space-y-1">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="truncate text-body font-medium">{token.name}</span>
                        <Badge variant="secondary">
                          {t(($) => $.tokens.scope_badges[preset])}
                        </Badge>
                        {token.workspace_name && (
                          <Badge variant="outline">{token.workspace_name}</Badge>
                        )}
                      </div>
                      <div className="text-caption text-muted-foreground">
                        {t(($) => $.tokens.metadata_prefix, {
                          prefix: token.token_prefix,
                          created: new Date(token.created_at).toLocaleDateString(locale),
                          lastUsed: token.last_used_at
                            ? t(($) => $.tokens.last_used_with_date, {
                                date: new Date(token.last_used_at!).toLocaleDateString(locale),
                              })
                            : t(($) => $.tokens.last_used_never),
                        })}
                        {token.expires_at &&
                          t(($) => $.tokens.expires_with_date, {
                            date: new Date(token.expires_at!).toLocaleDateString(locale),
                          })}
                      </div>
                    </div>
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            onClick={() => setRevokeConfirmId(token.id)}
                            disabled={tokenRevoking === token.id}
                            aria-label={t(($) => $.tokens.revoke_aria, { name: token.name })}
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </Button>
                        }
                      />
                      <TooltipContent>{t(($) => $.tokens.revoke_tooltip)}</TooltipContent>
                    </Tooltip>
                  </CardContent>
                </Card>
              );
            })}
          </div>
        )}
      </SettingsSection>

      <AlertDialog
        open={!!revokeConfirmId}
        onOpenChange={(v) => {
          if (!v) setRevokeConfirmId(null);
        }}
      >
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.tokens.revoke_dialog.title)}</AlertDialogTitle>
            <AlertDialogDescription>
              {t(($) => $.tokens.revoke_dialog.description)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.tokens.revoke_dialog.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={async () => {
                if (revokeConfirmId) await handleRevokeToken(revokeConfirmId);
                setRevokeConfirmId(null);
              }}
            >
              {t(($) => $.tokens.revoke_dialog.confirm)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <Dialog
        open={!!createdToken}
        onOpenChange={(v) => {
          if (!v) closeCreatedDialog();
        }}
      >
        <DialogContent className="sm:max-w-xl">
          <DialogHeader>
            <DialogTitle>{t(($) => $.tokens.created_dialog.title)}</DialogTitle>
          </DialogHeader>
          <Alert>
            <Info />
            <AlertDescription>
              {t(($) => $.tokens.created_dialog.warning_prefix)}
              <span className="font-medium text-foreground">
                {t(($) => $.tokens.created_dialog.warning_emphasis)}
              </span>
              {t(($) => $.tokens.created_dialog.warning_suffix)}
            </AlertDescription>
          </Alert>
          <div className="flex min-w-0 items-center gap-2">
            <code className="min-w-0 flex-1 truncate rounded-md border bg-muted/50 px-3 py-2 text-body select-all">
              {createdToken?.token}
            </code>
            <Tooltip>
              <TooltipTrigger
                render={
                  <Button
                    variant="outline"
                    size="icon"
                    onClick={handleCopyToken}
                    aria-label={t(($) => $.tokens.created_dialog.copy_tooltip)}
                  >
                    <CopyCheckIcon copied={tokenCopied} className="size-4" />
                  </Button>
                }
              />
              <TooltipContent>{t(($) => $.tokens.created_dialog.copy_tooltip)}</TooltipContent>
            </Tooltip>
          </div>
          <div className="min-w-0 space-y-2">
            <p className="text-caption text-muted-foreground">
              {t(($) => $.tokens.created_dialog.mcp_setup_hint)}
            </p>
            <Tabs
              value={setupTab}
              onValueChange={(v) => {
                setSetupTab(v as SetupClientTab);
                setSnippetCopied(false);
              }}
            >
              <TabsList>
                <TabsTrigger value="claude">
                  {t(($) => $.tokens.created_dialog.clients.claude)}
                </TabsTrigger>
                <TabsTrigger value="codex">
                  {t(($) => $.tokens.created_dialog.clients.codex)}
                </TabsTrigger>
                <TabsTrigger value="cursor">
                  {t(($) => $.tokens.created_dialog.clients.cursor)}
                </TabsTrigger>
                <TabsTrigger value="cli">
                  {t(($) => $.tokens.created_dialog.clients.cli)}
                </TabsTrigger>
              </TabsList>
              {(["claude", "codex", "cursor", "cli"] as const).map((tabKey) => (
                <TabsContent key={tabKey} value={tabKey}>
                  <div className="flex min-w-0 items-start gap-2">
                    <pre className="max-h-48 min-w-0 flex-1 overflow-x-auto rounded-md border bg-muted/50 px-3 py-2 text-caption select-all">
                      <code>{activeSnippet}</code>
                    </pre>
                    <Tooltip>
                      <TooltipTrigger
                        render={
                          <Button
                            variant="outline"
                            size="icon"
                            onClick={handleCopySnippet}
                            aria-label={t(($) => $.tokens.created_dialog.copy_command_tooltip)}
                          >
                            <CopyCheckIcon copied={snippetCopied} className="size-4" />
                          </Button>
                        }
                      />
                      <TooltipContent>
                        {t(($) => $.tokens.created_dialog.copy_command_tooltip)}
                      </TooltipContent>
                    </Tooltip>
                  </div>
                </TabsContent>
              ))}
            </Tabs>
          </div>
          <DialogFooter className="items-center sm:justify-between">
            <label className="flex items-center gap-2 text-body">
              <Checkbox
                checked={storedConfirmed}
                onCheckedChange={(v) => setStoredConfirmed(v === true)}
              />
              {t(($) => $.tokens.created_dialog.confirm_stored)}
            </label>
            <Button disabled={!storedConfirmed} onClick={closeCreatedDialog}>
              {t(($) => $.tokens.created_dialog.done)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingsTab>
  );
}
