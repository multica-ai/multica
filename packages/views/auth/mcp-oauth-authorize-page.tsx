"use client";

import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowLeftRight,
  Check,
  Loader2,
  Lock,
  Shield,
} from "@multica/ui/icons";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@multica/ui/components/ui/card";
import { Button } from "@multica/ui/components/ui/button";
import { Checkbox } from "@multica/ui/components/ui/checkbox";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import type { McpOAuthClientInfo, Workspace } from "@multica/core/types";
import { workspaceListOptions } from "@multica/core/workspace/queries";
import { useT } from "../i18n";

export interface McpOAuthAuthorizeParams {
  clientId: string;
  redirectUri: string;
  responseType: string;
  codeChallenge: string;
  codeChallengeMethod: string;
  state: string;
  scope: string;
  resource: string;
}

export interface McpOAuthAuthorizePageProps {
  email: string;
  params: McpOAuthAuthorizeParams;
  onSwitchAccount: () => void;
  onRedirect: (url: string) => void;
}

function clientInitials(name: string): string {
  const words = name.trim().split(/[\s._-]+/).filter(Boolean);
  if (words.length >= 2) {
    return `${words[0]![0]}${words[1]![0]}`.toUpperCase();
  }
  const compact = name.replace(/[^a-zA-Z0-9\u4e00-\u9fff]/g, "");
  return (compact.slice(0, 2) || "MC").toUpperCase();
}

export function buildDenyRedirectUrl(redirectUri: string, state: string): string {
  const url = new URL(redirectUri);
  url.searchParams.set("error", "access_denied");
  url.searchParams.set("error_description", "The user denied the authorization request");
  if (state) {
    url.searchParams.set("state", state);
  }
  return url.toString();
}

export function McpOAuthAuthorizePage({
  email,
  params,
  onSwitchAccount,
  onRedirect,
}: McpOAuthAuthorizePageProps) {
  const { t } = useT("auth");
  const { data: workspaces = [], isLoading: workspacesLoading } = useQuery(
    workspaceListOptions(),
  );

  const [clientInfo, setClientInfo] = useState<McpOAuthClientInfo | null>(null);
  const [clientLoading, setClientLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [selectedWorkspaceId, setSelectedWorkspaceId] = useState<string>("");
  const [selectedWorkspaceIds, setSelectedWorkspaceIds] = useState<string[]>([]);
  const [allWorkspaces, setAllWorkspaces] = useState(false);
  const [access, setAccess] = useState<"rw" | "ro">("rw");
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState<string | null>(null);

  const missingParamError = useMemo(() => {
    if (!params.clientId || !params.redirectUri) {
      return t(($) => $.mcp_oauth.errors.missing_params);
    }
    if (params.responseType && params.responseType !== "code") {
      return t(($) => $.mcp_oauth.errors.unsupported_response_type);
    }
    if (!params.codeChallenge || params.codeChallengeMethod !== "S256") {
      return t(($) => $.mcp_oauth.errors.pkce_required);
    }
    return null;
  }, [
    params.clientId,
    params.redirectUri,
    params.responseType,
    params.codeChallenge,
    params.codeChallengeMethod,
    t,
  ]);

  useEffect(() => {
    if (missingParamError) {
      setClientLoading(false);
      setLoadError(missingParamError);
      return;
    }

    let cancelled = false;
    setClientLoading(true);
    setLoadError(null);
    void api
      .getMcpOAuthClientInfo({
        client_id: params.clientId,
        redirect_uri: params.redirectUri,
        resource: params.resource || undefined,
        scope: params.scope || undefined,
      })
      .then((info) => {
        if (cancelled) return;
        setClientInfo(info);
        const onlyRead =
          info.requested_scopes.length > 0 &&
          !info.requested_scopes.includes("mcp:write");
        setAccess(onlyRead ? "ro" : "rw");
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setLoadError(
          err instanceof Error
            ? err.message
            : t(($) => $.mcp_oauth.errors.load_failed),
        );
      })
      .finally(() => {
        if (!cancelled) setClientLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [
    missingParamError,
    params.clientId,
    params.redirectUri,
    params.resource,
    params.scope,
    t,
  ]);

  const lockedWorkspace: Workspace | null = useMemo(() => {
    if (!clientInfo?.locked_workspace_slug) return null;
    return (
      workspaces.find(
        (ws) =>
          ws.slug.toLowerCase() ===
          clientInfo.locked_workspace_slug.toLowerCase(),
      ) ?? null
    );
  }, [clientInfo?.locked_workspace_slug, workspaces]);

  useEffect(() => {
    if (lockedWorkspace) {
      setSelectedWorkspaceId(lockedWorkspace.id);
      setSelectedWorkspaceIds([lockedWorkspace.id]);
      return;
    }
    if (workspaces.length > 0 && selectedWorkspaceIds.length === 0) {
      setSelectedWorkspaceId(workspaces[0]!.id);
      setSelectedWorkspaceIds([workspaces[0]!.id]);
    }
  }, [lockedWorkspace, workspaces, selectedWorkspaceIds.length]);

  const lockedMissing =
    Boolean(clientInfo?.locked_workspace_slug) &&
    !workspacesLoading &&
    !lockedWorkspace;

  const workspaceItems = useMemo(
    () => workspaces.map((ws) => ({ value: ws.id, label: ws.name })),
    [workspaces],
  );

  const handleApprove = async () => {
    const workspaceIds = lockedWorkspace
      ? [lockedWorkspace.id]
      : selectedWorkspaceIds;
    if (!clientInfo || workspaceIds.length === 0 || submitting) return;
    setSubmitting(true);
    setSubmitError(null);
    try {
      const res = await api.authorizeMcpOAuth({
        client_id: clientInfo.client_id,
        redirect_uri: clientInfo.redirect_uri,
        code_challenge: params.codeChallenge,
        code_challenge_method: params.codeChallengeMethod,
        state: params.state || undefined,
        ...(lockedWorkspace
          ? { workspace_id: workspaceIds[0] }
          : { workspace_ids: workspaceIds, all_workspaces: allWorkspaces }),
        access,
        resource: params.resource || undefined,
      });
      onRedirect(res.redirect_to);
    } catch (err: unknown) {
      setSubmitError(
        err instanceof Error
          ? err.message
          : t(($) => $.mcp_oauth.errors.authorize_failed),
      );
      setSubmitting(false);
    }
  };

  const handleDeny = () => {
    if (!clientInfo || submitting) return;
    onRedirect(buildDenyRedirectUrl(clientInfo.redirect_uri, params.state));
  };

  if (clientLoading || workspacesLoading) {
    return (
      <div className="flex min-h-svh items-center justify-center bg-background p-6">
        <Loader2 className="size-6 animate-spin text-muted-foreground motion-reduce:animate-none" />
      </div>
    );
  }

  if (loadError || !clientInfo) {
    return (
      <div className="flex min-h-svh items-center justify-center bg-background p-6">
        <Card className="w-full max-w-md shadow-floating">
          <CardHeader className="text-center">
            <div className="mx-auto mb-3">
              <MulticaIcon size={36} />
            </div>
            <CardTitle className="text-title-lg">
              {t(($) => $.mcp_oauth.errors.title)}
            </CardTitle>
            <CardDescription>
              {loadError ?? t(($) => $.mcp_oauth.errors.load_failed)}
            </CardDescription>
          </CardHeader>
        </Card>
      </div>
    );
  }

  const canApprove =
    (lockedWorkspace ? Boolean(selectedWorkspaceId) : selectedWorkspaceIds.length > 0) &&
    !lockedMissing && !submitting;

  return (
    <div className="flex min-h-svh flex-col items-center justify-center bg-background p-6">
      <Card className="w-full max-w-[424px] shadow-floating">
        <CardHeader className="items-center text-center pb-2">
          <div className="mb-3 flex items-center justify-center gap-3">
            <div
              className="flex size-10 items-center justify-center rounded-lg border border-surface-border bg-muted text-body font-semibold text-foreground"
              aria-hidden="true"
            >
              {clientInitials(clientInfo.client_name)}
            </div>
            <ArrowLeftRight
              className="size-4 text-faint-foreground"
              aria-hidden="true"
            />
            <MulticaIcon size={40} />
          </div>
          <CardTitle className="text-title-lg">
            {t(($) => $.mcp_oauth.title, { client: clientInfo.client_name })}
          </CardTitle>
          <CardDescription className="text-label">
            {t(($) => $.mcp_oauth.signed_in_as, { email })}{" "}
            <button
              type="button"
              onClick={onSwitchAccount}
              className="font-medium text-brand hover:underline"
            >
              {t(($) => $.mcp_oauth.switch_account)}
            </button>
          </CardDescription>
        </CardHeader>

        <CardContent className="flex flex-col gap-5 pt-2">
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between text-caption font-medium text-muted-foreground">
              <span>{t(($) => $.mcp_oauth.workspace_label)}</span>
              <span>{lockedWorkspace ? t(($) => $.mcp_oauth.single_workspace_hint) : "Select workspaces"}</span>
            </div>

            {lockedWorkspace ? (
              <div
                data-testid="oauth-locked-workspace"
                className="flex h-9 items-center justify-between gap-2 rounded-lg border border-surface-border bg-muted px-3 text-body"
              >
                <span className="flex min-w-0 items-center gap-2 truncate">
                  <span className="truncate font-medium text-foreground">
                    {lockedWorkspace.name}
                  </span>
                  <span className="truncate font-mono text-caption text-muted-foreground">
                    {`/w/${lockedWorkspace.slug}/mcp`}
                  </span>
                </span>
                <span className="inline-flex shrink-0 items-center gap-1 text-micro text-muted-foreground">
                  <Lock className="size-3" aria-hidden="true" />
                  {t(($) => $.mcp_oauth.workspace_locked)}
                </span>
              </div>
            ) : lockedMissing ? (
              <div className="rounded-lg border border-destructive/30 bg-destructive/5 px-3 py-2 text-caption text-destructive">
                {t(($) => $.mcp_oauth.errors.workspace_inaccessible, {
                  slug: clientInfo.locked_workspace_slug,
                })}
              </div>
            ) : workspaces.length === 0 ? (
              <div className="rounded-lg border border-surface-border bg-muted px-3 py-2 text-caption text-muted-foreground">
                {t(($) => $.mcp_oauth.errors.no_workspaces)}
              </div>
            ) : (
              <div className="flex flex-col gap-2">
                <div className="flex items-center gap-2 rounded-lg border border-surface-border px-3 py-2 text-caption">
                  <Checkbox
                    checked={allWorkspaces}
                    aria-label={t(($) => $.mcp_oauth.all_workspaces)}
                    onCheckedChange={(checked) => {
                      setAllWorkspaces(checked);
                      if (checked) {
                        setSelectedWorkspaceIds(workspaces.map((ws) => ws.id));
                      }
                    }}
                  />
                  <span>{t(($) => $.mcp_oauth.all_workspaces)}</span>
                </div>
                {!allWorkspaces ? (
                  <Select
                    value={selectedWorkspaceId}
                    onValueChange={(value) => {
                      if (value) {
                        setSelectedWorkspaceId(value);
                        setSelectedWorkspaceIds([value]);
                      }
                    }}
                    items={workspaceItems}
                  >
                    <SelectTrigger
                      className="h-9 w-full"
                      aria-label={t(($) => $.mcp_oauth.workspace_label)}
                    >
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {workspaces.map((ws) => (
                        <SelectItem key={ws.id} value={ws.id}>
                          {ws.name}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : null}
              </div>
            )}
          </div>

          <div className="flex flex-col gap-1.5">
            <span className="text-caption font-medium text-muted-foreground">
              {t(($) => $.mcp_oauth.access_label)}
            </span>
            <div className="grid grid-cols-2 gap-2" role="radiogroup" aria-label={t(($) => $.mcp_oauth.access_label)}>
              {(["rw", "ro"] as const).map((option) => {
                const selected = access === option;
                return (
                  <button
                    key={option}
                    type="button"
                    role="radio"
                    aria-checked={selected}
                    onClick={() => setAccess(option)}
                    className={cn(
                      "flex flex-col gap-1 rounded-lg border p-2.5 text-left transition-colors focus-visible:outline-2 focus-visible:outline-ring",
                      selected
                        ? "border-foreground bg-surface-hover"
                        : "border-surface-border bg-surface hover:bg-surface-hover/50",
                    )}
                  >
                    <span className="flex items-center justify-between text-label font-semibold text-foreground">
                      <span>{t(($) => $.mcp_oauth.access[option].title)}</span>
                      <span
                        aria-hidden="true"
                        className={cn(
                          "inline-flex size-3.5 items-center justify-center rounded-full border",
                          selected
                            ? "border-foreground bg-foreground"
                            : "border-faint-foreground",
                        )}
                      >
                        {selected ? (
                          <span className="size-1.5 rounded-full bg-surface" />
                        ) : null}
                      </span>
                    </span>
                    <span className="text-caption leading-4 text-muted-foreground">
                      {t(($) => $.mcp_oauth.access[option].description)}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="flex flex-col gap-2 border-t border-surface-border pt-3.5 text-caption text-muted-foreground">
            <div className="flex items-start gap-2">
              <Check className="mt-0.5 size-3.5 shrink-0 text-success" aria-hidden="true" />
              <span>{t(($) => $.mcp_oauth.boundaries.inherits_acl)}</span>
            </div>
            <div className="flex items-start gap-2">
              <Shield className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
              <span>{t(($) => $.mcp_oauth.boundaries.restricted_routes)}</span>
            </div>
          </div>

          <div className="rounded-lg border border-surface-border bg-muted/60 px-3 py-2">
            <p className="text-micro text-muted-foreground">
              {t(($) => $.mcp_oauth.redirect_label)}
            </p>
            <p
              data-testid="oauth-redirect-host"
              className="mt-0.5 break-all font-mono text-caption font-medium text-foreground"
            >
              {clientInfo.redirect_host}
            </p>
          </div>

          {submitError ? (
            <p className="text-center text-caption text-destructive" role="alert">
              {submitError}
            </p>
          ) : null}

          <div className="flex flex-col gap-1.5">
            <Button
              type="button"
              size="lg"
              className="w-full"
              disabled={!canApprove}
              onClick={() => void handleApprove()}
            >
              {submitting ? (
                <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
              ) : null}
              {submitting
                ? t(($) => $.mcp_oauth.authorizing)
                : t(($) => $.mcp_oauth.allow)}
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="lg"
              className="w-full"
              disabled={submitting}
              onClick={handleDeny}
            >
              {t(($) => $.mcp_oauth.cancel)}
            </Button>
          </div>
        </CardContent>
      </Card>

      <p className="mt-3.5 text-center text-caption text-muted-foreground">
        {t(($) => $.mcp_oauth.footer_note)}
      </p>
    </div>
  );
}
