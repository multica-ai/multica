"use client";

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AlertTriangle,
  Check,
  ChevronRight,
  Copy,
  Download,
  Loader2,
  RefreshCw,
  WifiOff,
} from "@multica/ui/icons";
import { Badge } from "@multica/ui/components/ui/badge";
import { Button } from "@multica/ui/components/ui/button";
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from "@multica/ui/components/ui/collapsible";
import { cn } from "@multica/ui/lib/utils";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentMember } from "@multica/core/permissions";
import {
  CLI_TOOL_LARK_CLI,
  LARK_CLI_MANUAL_COMMAND,
  resolveRuntimeCLIToolStatus,
  runtimeDisplayName,
  runtimeKeys,
  runtimeListOptions,
  type RuntimeCLIToolStatus,
} from "@multica/core/runtimes";
import type { Agent, AgentRuntime, AppsOverview } from "@multica/core/types";
import { agentListOptions } from "@multica/core/workspace/queries";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { LarkMark } from "../../settings/components/lark-mark";
import { useT } from "../../i18n";

function canManageRuntime(
  runtime: AgentRuntime,
  currentUserId: string | null,
  isAdmin: boolean,
): boolean {
  if (!currentUserId) return false;
  if (runtime.owner_id === currentUserId) return true;
  return isAdmin && runtime.visibility === "public";
}

function runtimeMachineTitle(runtime: AgentRuntime): string {
  const custom = runtime.custom_name?.trim();
  if (custom) return custom;
  const host = runtime.device_info?.split(" · ")[0]?.trim();
  if (host) return host;
  return runtimeDisplayName(runtime);
}

function useStaleProgressTick(active: boolean, intervalMs = 5_000): number {
  const [nowMs, setNowMs] = useState(() => Date.now());
  useEffect(() => {
    if (!active) return;
    setNowMs(Date.now());
    const id = window.setInterval(() => setNowMs(Date.now()), intervalMs);
    return () => window.clearInterval(id);
  }, [active, intervalMs]);
  return nowMs;
}

async function copyManualCommand(): Promise<boolean> {
  if (typeof navigator === "undefined" || !navigator.clipboard?.writeText) {
    return false;
  }
  try {
    await navigator.clipboard.writeText(LARK_CLI_MANUAL_COMMAND);
    return true;
  } catch {
    return false;
  }
}

function formatProgressLabel(
  tool: RuntimeCLIToolStatus,
  t: ReturnType<typeof useT<"settings">>["t"],
): string {
  if (tool.status === "verifying") {
    return t(($) => $.connected_apps.lark_cli.verifying);
  }
  if (tool.step === "npmmirror" || tool.step === "github" || tool.step === "mirror") {
    return t(($) => $.connected_apps.lark_cli.downloading_mirror, { mirror: tool.step });
  }
  return t(($) => $.connected_apps.lark_cli.preparing);
}

/**
 * Option 1 inline readiness label for an agent bound to Feishu.
 * Returns null when the runtime is ready (or on an older daemon that does not
 * report `cli_tools`), letting the normal account-ready label render unchanged.
 */
export function LarkAgentRuntimeStatus({
  runtime,
  canRetry,
  className,
}: {
  runtime: AgentRuntime | undefined;
  canRetry: boolean;
  className?: string;
}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [retrying, setRetrying] = useState(false);

  const rawTool = runtime && runtime.runtime_mode === "local"
    ? resolveRuntimeCLIToolStatus(runtime.metadata, CLI_TOOL_LARK_CLI)
    : null;
  const nowMs = useStaleProgressTick(
    !!rawTool && (rawTool.status === "downloading" || rawTool.status === "verifying"),
  );

  if (!runtime || runtime.runtime_mode !== "local") return null;
  const tool = resolveRuntimeCLIToolStatus(runtime.metadata, CLI_TOOL_LARK_CLI, nowMs);

  if (runtime.status !== "online") {
    if (tool && tool.status !== "ready") {
      return (
        <span className={cn("inline-flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground", className)}>
          <span aria-hidden="true" className="size-1.5 shrink-0 rounded-full border border-muted-foreground" />
          <span className="truncate">{t(($) => $.connected_apps.lark_cli.offline_queued)}</span>
        </span>
      );
    }
    return null;
  }

  if (!tool || tool.status === "ready") return null;

  if (retrying || tool.status === "downloading" || tool.status === "verifying") {
    return (
      <span className={cn("inline-flex min-w-0 items-center gap-1.5 text-caption text-muted-foreground", className)}>
        <Loader2 aria-hidden="true" className="size-3 shrink-0 animate-spin text-brand motion-reduce:animate-none" />
        <span className="truncate">{formatProgressLabel(tool, t)}</span>
      </span>
    );
  }

  if (tool.status === "failed") {
    const triggerRetry = async () => {
      setRetrying(true);
      try {
        await api.ensureRuntimeCLITool(runtime.id, CLI_TOOL_LARK_CLI);
        toast.success(
          t(($) => $.connected_apps.lark_cli.toast_retry_sent, {
            machine: runtimeMachineTitle(runtime),
          }),
        );
        void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
      } catch {
        toast.error(t(($) => $.connected_apps.lark_cli.toast_retry_failed));
      } finally {
        setRetrying(false);
      }
    };

    if (canRetry) {
      return (
        <button
          type="button"
          onClick={() => void triggerRetry()}
          className={cn(
            "inline-flex min-w-0 items-center gap-1 rounded-xs text-caption text-warning hover:underline focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none",
            className,
          )}
        >
          <AlertTriangle aria-hidden="true" className="size-3 shrink-0" />
          <span className="truncate">
            {t(($) => $.connected_apps.lark_cli.install_failed)} · {t(($) => $.connected_apps.lark_cli.retry)}
          </span>
        </button>
      );
    }
    return (
      <span className={cn("inline-flex min-w-0 items-center gap-1 text-caption text-warning", className)}>
        <AlertTriangle aria-hidden="true" className="size-3 shrink-0" />
        <span className="truncate">{t(($) => $.connected_apps.lark_cli.install_failed)}</span>
      </span>
    );
  }

  return null;
}

interface FailedMachineGroup {
  key: string;
  runtime: AgentRuntime;
  machineName: string;
  agentNames: string[];
  tool: RuntimeCLIToolStatus;
  canRetry: boolean;
}

/**
 * Option 1 failure diagnostic strip on `/apps/feishu`.
 * Renders NOTHING while all bound runtimes are ready or warming up; surfaces
 * only when at least one online local runtime failed to install `lark-cli`.
 */
export function LarkAppFailureBanner({ overview }: { overview: AppsOverview }) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const qc = useQueryClient();
  const currentUserId = useAuthStore((s) => s.user?.id ?? null);
  const viewer = useCurrentMember(wsId);
  const isAdmin = viewer?.role === "owner" || viewer?.role === "admin";

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));

  const [open, setOpen] = useState(true);
  const [retryingKeys, setRetryingKeys] = useState<Record<string, boolean>>({});
  const [copiedKey, setCopiedKey] = useState<string | null>(null);
  const [fallbackCommandKeys, setFallbackCommandKeys] = useState<Record<string, boolean>>({});

  const hasInProgress = runtimes.some((rt) => {
    const st = resolveRuntimeCLIToolStatus(rt.metadata, CLI_TOOL_LARK_CLI);
    return st !== null && (st.status === "downloading" || st.status === "verifying");
  });
  const nowMs = useStaleProgressTick(hasInProgress);

  const feishuAgentIds = new Set(
    overview.agent_apps
      .filter((a) => a.toolkit_slug === "feishu")
      .map((a) => a.agent_id),
  );
  if (feishuAgentIds.size === 0) return null;

  const runtimeById = new Map(runtimes.map((r) => [r.id, r]));
  const grouped = new Map<string, FailedMachineGroup>();

  for (const agent of agents) {
    if (agent.archived_at || !agent.runtime_id || !feishuAgentIds.has(agent.id)) continue;
    const rt = runtimeById.get(agent.runtime_id);
    if (!rt || rt.runtime_mode !== "local" || rt.status !== "online") continue;
    const tool = resolveRuntimeCLIToolStatus(rt.metadata, CLI_TOOL_LARK_CLI, nowMs);
    if (!tool || tool.status !== "failed") continue;

    const groupKey = rt.daemon_id || rt.id;
    const existing = grouped.get(groupKey);
    if (existing) {
      if (!existing.agentNames.includes(agent.name)) {
        existing.agentNames.push(agent.name);
      }
      continue;
    }
    grouped.set(groupKey, {
      key: groupKey,
      runtime: rt,
      machineName: runtimeMachineTitle(rt),
      agentNames: [agent.name],
      tool,
      canRetry: canManageRuntime(rt, currentUserId, isAdmin),
    });
  }

  const failedGroups = Array.from(grouped.values());
  if (failedGroups.length === 0) return null;

  const retryOne = async (group: FailedMachineGroup) => {
    setRetryingKeys((prev) => ({ ...prev, [group.key]: true }));
    try {
      await api.ensureRuntimeCLITool(group.runtime.id, CLI_TOOL_LARK_CLI);
      toast.success(
        t(($) => $.connected_apps.lark_cli.toast_retry_sent, {
          machine: group.machineName,
        }),
      );
      void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
    } catch {
      toast.error(t(($) => $.connected_apps.lark_cli.toast_retry_failed));
    } finally {
      setRetryingKeys((prev) => ({ ...prev, [group.key]: false }));
    }
  };

  const retryableGroups = failedGroups.filter((g) => g.canRetry);
  const anyRetrying = failedGroups.some((g) => retryingKeys[g.key]);

  return (
    <div
      data-testid="lark-cli-failure-banner"
      className="mx-4 mb-3 rounded-md border border-warning/40 bg-warning/10 px-3 py-2.5 text-caption"
    >
      <Collapsible open={open} onOpenChange={setOpen}>
        <div className="flex flex-wrap items-center gap-2">
          <AlertTriangle aria-hidden="true" className="size-3.5 shrink-0 text-warning" />
          <p className="min-w-0 flex-1 text-foreground">
            <span className="font-medium">
              {t(($) => $.connected_apps.lark_cli.banner_title, { count: failedGroups.length })}
            </span>
            <span className="text-muted-foreground">
              {" · "}
              {t(($) => $.connected_apps.lark_cli.banner_hint)}
            </span>
          </p>
          <div className="flex shrink-0 items-center gap-1.5">
            {retryableGroups.length > 0 && (
              <Button
                size="xs"
                variant="outline"
                disabled={anyRetrying}
                onClick={() => {
                  for (const g of retryableGroups) void retryOne(g);
                }}
              >
                {anyRetrying ? (
                  <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <RefreshCw className="size-3" />
                )}
                {t(($) => $.connected_apps.lark_cli.retry_all)}
              </Button>
            )}
            <CollapsibleTrigger
              render={
                <Button size="xs" variant="ghost">
                  {open
                    ? t(($) => $.connected_apps.lark_cli.hide_details)
                    : t(($) => $.connected_apps.lark_cli.show_details)}
                  <ChevronRight
                    className={cn(
                      "size-3 transition-transform duration-150 motion-reduce:transition-none",
                      open && "rotate-90",
                    )}
                  />
                </Button>
              }
            />
          </div>
        </div>

        <CollapsibleContent>
          <div className="mt-2.5 divide-y rounded-md border bg-card">
            {failedGroups.map((group) => {
              const busy = !!retryingKeys[group.key];
              const copied = copiedKey === group.key;
              const showManualFallback = !!fallbackCommandKeys[group.key];
              return (
                <div
                  key={group.key}
                  className="space-y-1.5 px-3 py-2"
                >
                  <div className="flex flex-wrap items-center gap-2.5">
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <AppLink
                          href={paths.runtimeDetail(group.runtime.id)}
                          className="font-medium text-foreground hover:underline"
                        >
                          {group.machineName}
                        </AppLink>
                        <span className="text-micro text-muted-foreground">
                          ({group.agentNames.join(", ")})
                        </span>
                        <Badge variant="destructive" className="text-micro">
                          {t(($) => $.connected_apps.lark_cli.download_restricted)}
                        </Badge>
                      </div>
                      {group.tool.error && (
                        <p className="text-micro text-muted-foreground wrap-anywhere">
                          {group.tool.error}
                        </p>
                      )}
                    </div>
                    <div className="flex shrink-0 items-center gap-1">
                      {group.canRetry && (
                        <Button
                          size="xs"
                          variant="outline"
                          disabled={busy}
                          onClick={() => void retryOne(group)}
                        >
                          {busy ? (
                            <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                          ) : (
                            <RefreshCw className="size-3" />
                          )}
                          {t(($) => $.connected_apps.lark_cli.retry)}
                        </Button>
                      )}
                      <Button
                        size="xs"
                        variant="ghost"
                        onClick={() => {
                          void copyManualCommand().then((ok) => {
                            if (ok) {
                              setCopiedKey(group.key);
                              toast.success(t(($) => $.connected_apps.lark_cli.toast_copied));
                              window.setTimeout(() => setCopiedKey((c) => (c === group.key ? null : c)), 1800);
                            } else {
                              setFallbackCommandKeys((prev) => ({ ...prev, [group.key]: true }));
                              toast.error(t(($) => $.connected_apps.lark_cli.toast_copy_failed));
                            }
                          });
                        }}
                      >
                        {copied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
                        {copied
                          ? t(($) => $.connected_apps.lark_cli.copied)
                          : t(($) => $.connected_apps.lark_cli.manual_command)}
                      </Button>
                    </div>
                  </div>
                  {showManualFallback && (
                    <code
                      data-testid="lark-cli-manual-command-fallback"
                      className="block select-all overflow-x-auto rounded-sm border bg-muted/50 px-2 py-1 font-mono text-micro text-foreground"
                    >
                      {LARK_CLI_MANUAL_COMMAND}
                    </code>
                  )}
                </div>
              );
            })}
          </div>
        </CollapsibleContent>
      </Collapsible>
    </div>
  );
}

/**
 * Compact retry strip shown inside an agent's Feishu row on `/agents/:id`
 * only when the agent's local runtime failed to install `lark-cli`.
 */
export function AgentLarkFailureNotice({
  agent,
  runtime,
}: {
  agent: Agent;
  runtime: AgentRuntime | undefined;
}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const currentUserId = useAuthStore((s) => s.user?.id ?? null);
  const viewer = useCurrentMember(wsId);
  const isAdmin = viewer?.role === "owner" || viewer?.role === "admin";
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [showFallbackCommand, setShowFallbackCommand] = useState(false);

  const initialTool = runtime && runtime.runtime_mode === "local"
    ? resolveRuntimeCLIToolStatus(runtime.metadata, CLI_TOOL_LARK_CLI)
    : null;
  const nowMs = useStaleProgressTick(
    !!initialTool && (initialTool.status === "downloading" || initialTool.status === "verifying"),
  );

  if (!agent.runtime_id || !runtime || runtime.runtime_mode !== "local" || runtime.status !== "online") {
    return null;
  }
  const tool = resolveRuntimeCLIToolStatus(runtime.metadata, CLI_TOOL_LARK_CLI, nowMs);
  if (!tool || tool.status !== "failed") return null;

  const machineName = runtimeMachineTitle(runtime);
  const canRetry = canManageRuntime(runtime, currentUserId, isAdmin);

  const handleRetry = async () => {
    setBusy(true);
    try {
      await api.ensureRuntimeCLITool(runtime.id, CLI_TOOL_LARK_CLI);
      toast.success(
        t(($) => $.connected_apps.lark_cli.toast_retry_sent, { machine: machineName }),
      );
      void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
    } catch {
      toast.error(t(($) => $.connected_apps.lark_cli.toast_retry_failed));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="mx-3 mb-2.5 space-y-1.5 rounded-md border border-warning/40 bg-warning/10 px-3 py-2 text-caption">
      <div className="flex flex-wrap items-center gap-2">
        <AlertTriangle aria-hidden="true" className="size-3.5 shrink-0 text-warning" />
        <span className="min-w-0 flex-1 text-foreground">
          {t(($) => $.connected_apps.lark_cli.agent_failed_hint, { machine: machineName })}
        </span>
        {canRetry && (
          <Button size="xs" variant="outline" disabled={busy} onClick={() => void handleRetry()}>
            {busy ? <Loader2 className="size-3 animate-spin motion-reduce:animate-none" /> : <RefreshCw className="size-3" />}
            {t(($) => $.connected_apps.lark_cli.retry)}
          </Button>
        )}
        <Button
          size="xs"
          variant="ghost"
          onClick={() => {
            void copyManualCommand().then((ok) => {
              if (ok) {
                setCopied(true);
                toast.success(t(($) => $.connected_apps.lark_cli.toast_copied));
                window.setTimeout(() => setCopied(false), 1800);
              } else {
                setShowFallbackCommand(true);
                toast.error(t(($) => $.connected_apps.lark_cli.toast_copy_failed));
              }
            });
          }}
        >
          {copied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
          {copied
            ? t(($) => $.connected_apps.lark_cli.copied)
            : t(($) => $.connected_apps.lark_cli.manual_command)}
        </Button>
      </div>
      {showFallbackCommand && (
        <code
          data-testid="lark-cli-manual-command-fallback"
          className="block select-all overflow-x-auto rounded-sm border bg-card px-2 py-1 font-mono text-micro text-foreground"
        >
          {LARK_CLI_MANUAL_COMMAND}
        </code>
      )}
    </div>
  );
}

/**
 * Companion `lark-cli` row displayed inside the Machine Detail `守护进程` card
 * beneath `UpdateSection`. Only rendered when the machine has an active, ready,
 * or failed `lark-cli` status so non-Feishu machines stay completely uncluttered.
 */
export function MachineLarkCLIRow({
  runtimeId,
  machineName,
  isOnline,
  tool,
}: {
  runtimeId: string | null;
  machineName: string;
  isOnline: boolean;
  tool: RuntimeCLIToolStatus | null;
}) {
  const { t } = useT("settings");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);

  if (!tool || tool.status === "not_installed") return null;

  const isInProgress = busy || tool.status === "downloading" || tool.status === "verifying";

  const verifiedManaged =
    tool.source === "managed" &&
    (tool.step === "github" || tool.step === "npmmirror" || tool.step === "mirror");

  const sourceDetail =
    tool.status === "ready"
      ? tool.source === "host_path"
        ? t(($) => $.connected_apps.lark_cli.source_host)
        : tool.source === "explicit_env"
          ? t(($) => $.connected_apps.lark_cli.source_explicit)
          : verifiedManaged
            ? t(($) => $.connected_apps.lark_cli.source_managed_verified)
            : t(($) => $.connected_apps.lark_cli.source_managed)
      : tool.error;

  const handleInstall = async () => {
    if (!runtimeId) return;
    setBusy(true);
    try {
      await api.ensureRuntimeCLITool(runtimeId, CLI_TOOL_LARK_CLI);
      toast.success(
        t(($) => $.connected_apps.lark_cli.toast_retry_sent, { machine: machineName }),
      );
      void qc.invalidateQueries({ queryKey: runtimeKeys.all(wsId) });
    } catch {
      toast.error(t(($) => $.connected_apps.lark_cli.toast_retry_failed));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      data-testid="machine-lark-cli-row"
      className="mt-2.5 space-y-2 border-t pt-2.5"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <LarkMark className="size-3.5 shrink-0 text-brand" />
          <span className="font-mono font-medium">{CLI_TOOL_LARK_CLI}</span>
          {tool.version && (
            <span className="font-mono text-muted-foreground">{tool.version}</span>
          )}
          {tool.status === "ready" && (
            <span className="inline-flex items-center gap-1 text-micro text-success">
              <span aria-hidden="true" className="size-1.5 rounded-full bg-success" />
              {t(($) => $.connected_apps.lark_cli.ready)}
            </span>
          )}
          {isInProgress && (
            <span className="inline-flex items-center gap-1 text-micro text-brand">
              <Loader2 aria-hidden="true" className="size-3 animate-spin motion-reduce:animate-none" />
              {formatProgressLabel(tool, t)}
            </span>
          )}
          {tool.status === "failed" && !busy && (
            <Badge variant="destructive" className="text-micro">
              {t(($) => $.connected_apps.lark_cli.download_restricted)}
            </Badge>
          )}
        </div>

        {tool.status === "failed" && (
          <div className="flex shrink-0 items-center gap-1.5">
            {runtimeId && isOnline && (
              <Button
                size="xs"
                variant="outline"
                disabled={busy}
                onClick={() => void handleInstall()}
              >
                {busy ? (
                  <Loader2 className="size-3 animate-spin motion-reduce:animate-none" />
                ) : (
                  <Download className="size-3" />
                )}
                {t(($) => $.connected_apps.lark_cli.retry_install)}
              </Button>
            )}
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                void copyManualCommand().then((ok) => {
                  if (ok) {
                    setCopied(true);
                    toast.success(t(($) => $.connected_apps.lark_cli.toast_copied));
                    window.setTimeout(() => setCopied(false), 1800);
                  } else {
                    toast.error(t(($) => $.connected_apps.lark_cli.toast_copy_failed));
                  }
                });
              }}
            >
              {copied ? <Check className="size-3 text-success" /> : <Copy className="size-3" />}
              {copied
                ? t(($) => $.connected_apps.lark_cli.copied)
                : t(($) => $.connected_apps.lark_cli.manual_command)}
            </Button>
          </div>
        )}
      </div>

      {sourceDetail && (
        <p className="text-micro text-muted-foreground wrap-anywhere">{sourceDetail}</p>
      )}

      {tool.status === "failed" && (
        <div className="space-y-1.5 rounded-md border bg-muted/50 px-2.5 py-2">
          <div className="flex items-center gap-1.5 text-micro text-destructive">
            <WifiOff aria-hidden="true" className="size-3 shrink-0" />
            <span>{t(($) => $.connected_apps.lark_cli.mirror_hint)}</span>
          </div>
          <code className="block select-all overflow-x-auto rounded-sm bg-background px-2 py-1 font-mono text-micro text-foreground">
            {LARK_CLI_MANUAL_COMMAND}
          </code>
        </div>
      )}
    </div>
  );
}
