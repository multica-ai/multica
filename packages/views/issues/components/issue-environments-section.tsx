"use client";

import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import {
  AppWindow,
  ArrowUpRight,
  Bot,
  ChevronRight,
  ExternalLink,
  Globe,
  Laptop,
  MoreHorizontal,
  RotateCw,
  X,
  ScrollText,
  Server,
  Square,
  WifiOff,
} from "@multica/ui/icons";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useControlIssueEnvironment, type IssueEnvironmentControl } from "@multica/core/issues/environments";
import { useCreateComment } from "@multica/core/issues/mutations";
import { issueEnvironmentsOptions, issueKeys, issueTasksOptions } from "@multica/core/issues/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type {
  Agent,
  DeclaredEnvironment,
  IssueAssigneeType,
  IssueEnvironment,
  IssueEnvironmentActionRecord,
  IssueEnvironmentConfig,
  IssueEnvironmentState,
} from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { IconButton } from "@multica/ui/components/common/icon-button";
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
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { escapeMarkdownLabel } from "../../editor/utils/escape-markdown-label";
import { useT, useTimeAgo } from "../../i18n";
import { canFocusLocalEnvironments, focusLocalEnvironment } from "../../platform/environment-focus";
import { useLocalDaemonStatus } from "../../platform/use-local-daemon-status";
import { buildRuntimeMachines, type RuntimeMachine } from "../../runtimes/components/runtime-machines";
import { EnvironmentLogDialog } from "./environment-log-dialog";
import {
  displayHost,
  environmentTitle,
  exitCode,
  isDeclaredAs,
  isLive,
  isLoopbackUrl,
  isPinnedCrash,
  pendingAction,
  preparingRun,
  recentFailure,
  runOrdinals,
} from "./environment-model";
import { EnvironmentStartMenu, type DeclaredState } from "./environment-start-menu";
import { IssueSidebarCollapsible, IssueSidebarSectionHeader } from "./issue-sidebar-section";
import { useSidebarRevealMotion } from "./use-sidebar-reveal-motion";

type IssuesT = ReturnType<typeof useT<"issues">>["t"];

type RowState = IssueEnvironmentState | "stopping";

const STATE_TONE: Record<RowState, string> = {
  starting: "text-warning",
  running: "text-success",
  unreachable: "text-warning",
  exited: "text-destructive",
  stopped: "text-muted-foreground",
  stopping: "text-muted-foreground",
};

// Comments this tab asked an agent to start the environment with, so the
// "preparing" row shows before the run's summary is fetched.
const requestedStartComments = new Map<string, Set<string>>();

type MachineGroup<T> = { key: string; machine: RuntimeMachine | null; offline: boolean; items: T[] };

/** How a row can be acted on, given the machine and the caller. */
interface RowAccess {
  machineTitle: string | null;
  offline: boolean;
  localhostHint: string | null;
  /** Why this machine cannot switch to an app's window; null when it can. */
  appHint: string | null;
  originLabel: string | null;
  /** Names the machine on the row when no machine heading above does. */
  machineInline: string | null;
}

/**
 * "Environments" in the issue sidebar: the servers this issue's runs left
 * running — declared in the repository's environment config or found
 * listening in a run's directory — grouped by the machine they run on,
 * because a localhost URL only opens there. A desktop app has no URL; Desktop
 * brings its window forward, but only through the daemon that found it.
 * Members who may use a machine
 * stop, restart and start its environments here; the machine carries the
 * command out and the row shows it pending until it answers.
 */
export function IssueEnvironmentsSection({
  issueId,
  assigneeType = null,
  assigneeId = null,
  reveal = false,
  onRevealEnd,
}: {
  issueId: string;
  assigneeType?: IssueAssigneeType | null;
  assigneeId?: string | null;
  /** Shows the section while empty with the start menu open, until it closes. */
  reveal?: boolean;
  onRevealEnd?: () => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [open, setOpen] = useState(true);
  const [showEnded, setShowEnded] = useState(false);
  const { data } = useQuery(issueEnvironmentsOptions(wsId, issueId));
  const { data: runtimes = [] } = useQuery(runtimeListOptions(wsId));
  const { data: tasks = [] } = useQuery(issueTasksOptions(issueId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { getActorName } = useActorName();
  const local = useLocalDaemonStatus();
  const currentUserId = useAuthStore((state) => state.user?.id ?? null);
  const control = useControlIssueEnvironment(issueId);
  const createComment = useCreateComment(issueId);
  const [requested, setRequested] = useState<ReadonlySet<string>>(() => requestedStartComments.get(issueId) ?? new Set());

  const machineByRuntime = useMemo(() => {
    const machines = buildRuntimeMachines(runtimes, {
      now: Date.now(),
      localDaemonId: local.daemonId,
      localMachineName: local.deviceName,
      currentUserId,
    });
    const byRuntime = new Map<string, RuntimeMachine>();
    for (const machine of machines) {
      for (const runtime of machine.runtimes) byRuntime.set(runtime.id, machine);
    }
    return byRuntime;
  }, [runtimes, local.daemonId, local.deviceName, currentUserId]);
  const runtimeOnline = useMemo(() => new Map(runtimes.map((runtime) => [runtime.id, runtime.status === "online"])), [runtimes]);
  const ordinals = useMemo(() => runOrdinals(tasks), [tasks]);

  const envs = data?.environments ?? [];
  const configs = data?.configs ?? [];
  const pendingStarts = data?.pending_starts ?? [];
  const failedStarts = data?.failed_starts ?? [];
  const [dismissedStarts, setDismissedStarts] = useState<ReadonlySet<string>>(() => new Set());
  const now = Date.now();

  // An unknown runtime is one this member cannot see; only a known one reads offline.
  const isOffline = (runtimeId: string | null) => !!runtimeId && runtimeOnline.get(runtimeId) === false;
  const machineOf = (runtimeId: string | null) => (runtimeId ? machineByRuntime.get(runtimeId) ?? null : null);
  const machineTitle = (runtimeId: string | null) => machineOf(runtimeId)?.title ?? t(($) => $.environments.unknown_machine);
  const runLabel = (taskId: string) => {
    const ordinal = ordinals.get(taskId);
    if (!ordinal) return null;
    return ordinal === 1 ? t(($) => $.environments.run_first) : t(($) => $.environments.run_nth, { count: ordinal });
  };
  const actorName = (record: IssueEnvironmentActionRecord) =>
    record.actor_id ? getActorName(record.actor_type, record.actor_id) : t(($) => $.environments.someone);

  const originLabel = (env: IssueEnvironment): string | null => {
    if (env.source === "detected") return t(($) => $.environments.detected_label, { name: env.name });
    if (env.origin) {
      const name = actorName(env.origin);
      return env.origin.action === "restart"
        ? t(($) => $.environments.restarted_by, { name })
        : t(($) => $.environments.started_by, { name });
    }
    if (!env.agent_id) return null;
    const agent = getActorName("agent", env.agent_id);
    const run = runLabel(env.task_id);
    return run
      ? t(($) => $.environments.started_by_agent_in_run, { name: agent, run })
      : t(($) => $.environments.started_by, { name: agent });
  };

  // Who "let the agent start it" goes to: the agent the issue is assigned to,
  // else the last agent that ran on it; with neither, the reader picks.
  const activeAgents = agents.filter((agent) => !agent.archived_at);
  const agentById = (id: string | null | undefined) => (id ? activeAgents.find((agent) => agent.id === id) ?? null : null);
  const latestAgentTask = [...tasks].sort((a, b) => b.created_at.localeCompare(a.created_at)).find((task) => agentById(task.agent_id));
  const startAgent = (assigneeType === "agent" ? agentById(assigneeId) : null) ?? agentById(latestAgentTask?.agent_id);

  const preparing = preparingRun(tasks, requested);
  const preparingShown = preparing && !envs.some((env) => env.task_id === preparing.id && isLive(env));
  const [justRequested, setJustRequested] = useState<string | null>(null);
  const preparingAgentName = preparing
    ? getActorName("agent", preparing.agent_id)
    : justRequested;

  const runControl = (action: IssueEnvironmentControl) => {
    control.mutate(action, {
      onError: (error) => {
        toast.error(t(($) => $.environments.action_failed[action.action]), {
          description: error instanceof Error ? error.message : undefined,
        });
      },
    });
  };

  const askAgent = (agent: Agent) => {
    const mention = `[@${escapeMarkdownLabel(agent.name)}](mention://agent/${agent.id})`;
    setJustRequested(agent.name);
    createComment.mutate(
      { content: `${mention} ${t(($) => $.environments.start_menu.agent_instruction)}` },
      {
        onSuccess: (comment) => {
          const ids = new Set(requestedStartComments.get(issueId) ?? []);
          ids.add(comment.id);
          requestedStartComments.set(issueId, ids);
          setRequested(ids);
          void qc.invalidateQueries({ queryKey: issueKeys.tasks(issueId) });
        },
        onError: (error) => {
          toast.error(t(($) => $.environments.start_menu.ask_failed), {
            description: error instanceof Error ? error.message : undefined,
          });
        },
        onSettled: () => setJustRequested(null),
      },
    );
  };

  const live = envs.filter(isLive);
  const pinned = envs.filter((env) => isPinnedCrash(env, envs, now));
  const ended = envs.filter((env) => !isLive(env) && !pinned.includes(env));
  // A start is settled once the environment it asked for has come up since,
  // however it got there.
  const startedSince = (start: IssueEnvironmentActionRecord) =>
    live.some((env) => isDeclaredAs(env, start.runtime_id, start.repo, start.name) && env.started_at >= start.created_at);
  const shownStarts = pendingStarts.filter((start) => !startedSince(start));
  const shownFailures = failedStarts.filter((start) => !startedSince(start) && !dismissedStarts.has(start.id));
  const running = live.filter((env) => env.state === "running").length;
  const knowsLocal = !!local.daemonId;

  const declaredState = (config: IssueEnvironmentConfig, declared: DeclaredEnvironment): DeclaredState => {
    if (pendingStarts.some((start) =>
      start.runtime_id === config.runtime_id && start.repo === declared.repo && start.name === declared.name,
    )) return "starting";
    const current = live.find((env) => isDeclaredAs(env, config.runtime_id, declared.repo, declared.name));
    if (!current) return "available";
    return current.state === "starting" || pendingAction(current)?.action === "restart" ? "starting" : "running";
  };

  const groupBy = <T,>(items: T[], runtimeOf: (item: T) => string | null): MachineGroup<T>[] => {
    const byMachine = new Map<string, MachineGroup<T>>();
    for (const item of items) {
      const runtimeId = runtimeOf(item);
      const machine = machineOf(runtimeId);
      const key = machine?.id ?? "unknown";
      const group = byMachine.get(key) ?? { key, machine, offline: true, items: [] };
      group.items.push(item);
      group.offline = group.offline && isOffline(runtimeId);
      byMachine.set(key, group);
    }
    return [...byMachine.values()].sort((a, b) =>
      Number(a.offline) - Number(b.offline) ||
      Number(b.machine?.isCurrent ?? false) - Number(a.machine?.isCurrent ?? false));
  };

  type MainItem = { kind: "env"; env: IssueEnvironment } | { kind: "start" | "failed"; start: IssueEnvironmentActionRecord };
  const mainItems: MainItem[] = [
    ...[...live, ...pinned].map((env) => ({ kind: "env" as const, env })),
    ...shownStarts.map((start) => ({ kind: "start" as const, start })),
    ...shownFailures.map((start) => ({ kind: "failed" as const, start })),
  ];
  const mainGroups = groupBy(mainItems, (item) => (item.kind === "env" ? item.env.runtime_id : item.start.runtime_id));
  const endedGroups = groupBy(ended, (env) => env.runtime_id);
  // One reachable machine needs no heading; its name moves onto the rows.
  const machineKeys = new Set([...mainGroups, ...endedGroups].map((group) => group.key));
  const onlyGroup = mainGroups[0] ?? endedGroups[0];
  const singleMachine = machineKeys.size === 1 && !!onlyGroup && !onlyGroup.offline;

  const access = (env: IssueEnvironment, group: MachineGroup<unknown>): RowAccess => {
    const hint = knowsLocal && group.machine?.isCurrent
      ? null
      : group.machine
        ? t(($) => $.environments.remote_hint, { machine: group.machine.title })
        : t(($) => $.environments.localhost_hint);
    // Only the daemon that detected an app knows its process, so a machine
    // that is merely named like this one does not count.
    const focusesHere = canFocusLocalEnvironments() && knowsLocal && group.machine?.daemonId === local.daemonId;
    const appHint = focusesHere
      ? null
      : group.machine && !(knowsLocal && group.machine.isCurrent)
        ? t(($) => $.environments.app_remote_hint, { machine: group.machine.title })
        : t(($) => $.environments.app_desktop_hint);
    return {
      machineTitle: group.machine?.title ?? null,
      offline: isOffline(env.runtime_id),
      localhostHint: hint,
      appHint,
      originLabel: originLabel(env),
      machineInline: singleMachine ? (group.machine?.title ?? t(($) => $.environments.unknown_machine)) : null,
    };
  };

  const renderGroupHeader = (group: MachineGroup<unknown>) => singleMachine ? null : (
    <div className="flex min-h-7 items-center gap-1.5 px-2 text-micro text-muted-foreground">
      <Laptop className="size-3 shrink-0" />
      <span className="min-w-0 truncate">{group.machine?.title ?? t(($) => $.environments.unknown_machine)}</span>
      {group.machine?.isCurrent ? (
        <span className="shrink-0 rounded-xs bg-muted px-1 text-micro font-medium">{t(($) => $.environments.this_machine)}</span>
      ) : null}
      {group.offline ? (
        <span className="inline-flex shrink-0 items-center gap-0.5 rounded-xs bg-warning/10 px-1 text-micro font-medium text-warning">
          <WifiOff className="size-2.5" />
          {t(($) => $.environments.offline)}
        </span>
      ) : null}
    </div>
  );

  const renderEnv = (env: IssueEnvironment, group: MachineGroup<unknown>) => (
    <EnvironmentRow
      key={env.id}
      issueId={issueId}
      env={env}
      access={access(env, group)}
      pinned={pinned.includes(env)}
      actorName={actorName}
      onControl={runControl}
    />
  );

  const declaringConfig = (start: IssueEnvironmentActionRecord) => {
    for (const config of configs) {
      if (config.runtime_id !== start.runtime_id) continue;
      const declared = config.environments.find((env) => env.repo === start.repo && env.name === start.name);
      if (declared) return { config, declared };
    }
    return null;
  };

  const renderFailedStart = (start: IssueEnvironmentActionRecord) => {
    const found = declaringConfig(start);
    // Retry against the run that declares it now; the one first asked may
    // have been cleaned up since.
    const taskId = found?.config.task_id ?? start.task_id;
    const canRetry = !!taskId && (found?.config.can_control ?? true) && !isOffline(start.runtime_id);
    const expired = start.status === "expired";
    return (
      <FailedStartRow
        key={start.id}
        title={found?.declared.label || start.name}
        state={expired ? t(($) => $.environments.no_response) : t(($) => $.environments.action_failed.start)}
        meta={`${t(($) => $.environments.started_by, { name: actorName(start) })} · ${
          expired ? t(($) => $.environments.log.no_response) : start.error || t(($) => $.environments.action_failed.start)
        }`}
        error={start.error}
        canRetry={canRetry}
        onRetry={() => taskId && runControl({ action: "start", body: { task_id: taskId, repo: start.repo, name: start.name } })}
        onDismiss={() => setDismissedStarts((prev) => new Set(prev).add(start.id))}
      />
    );
  };

  const renderStart = (start: IssueEnvironmentActionRecord) => {
    const declared = declaringConfig(start)?.declared;
    return (
      <StatusRow
        key={start.id}
        icon={<Server className="mt-px size-3.5 shrink-0 text-warning" />}
        title={declared?.label || start.name}
        state={<PendingState label={t(($) => $.environments.state.starting)} />}
        meta={`${t(($) => $.environments.started_by, { name: actorName(start) })} · ${t(($) => $.environments.waiting_ready)}`}
      />
    );
  };

  // A start in flight counts: it settles only once the refetched list carries it.
  const starting = control.isPending && control.variables?.action === "start";
  const hasContent = envs.length > 0 || shownStarts.length > 0 || shownFailures.length > 0 || !!preparingShown || justRequested !== null || starting;
  const motion = useSidebarRevealMotion<HTMLDivElement>(reveal, hasContent, onRevealEnd);
  // An empty section is offered by the sidebar's add row instead.
  if (!motion.shown) return null;

  return (
    <div ref={motion.ref}>
      <IssueSidebarSectionHeader
        title={t(($) => $.environments.section_title)}
        open={open}
        onOpenChange={setOpen}
        count={live.length + pinned.length}
        status={!open && running > 0 ? (
          <span className="inline-flex shrink-0 items-center gap-1 text-caption text-success tabular-nums">
            <span aria-hidden="true" className="size-1.5 rounded-full bg-success" />
            {t(($) => $.environments.running_count, { count: running })}
          </span>
        ) : undefined}
        actions={
          <EnvironmentStartMenu
            configs={configs}
            machineFor={(runtimeId) => ({ title: machineTitle(runtimeId), offline: isOffline(runtimeId) })}
            runLabel={runLabel}
            declaredState={declaredState}
            onStart={(config, declared) =>
              runControl({ action: "start", body: { task_id: config.task_id, repo: declared.repo, name: declared.name } })
            }
            agent={startAgent}
            agentChoices={activeAgents}
            preparing={!!preparing || justRequested !== null}
            onAskAgent={askAgent}
            defaultOpen={reveal}
            onOpenChange={(next) => !next && reveal && motion.end()}
          />
        }
      />
      <IssueSidebarCollapsible open={open}>
        <div className="px-2">
          {(preparingShown || justRequested) && preparingAgentName && (
            <StatusRow
              icon={<Bot className="mt-px size-3.5 shrink-0 text-muted-foreground" />}
              title={t(($) => $.environments.preparing_title, { name: preparingAgentName })}
              state={<PendingState label={t(($) => $.environments.state.preparing)} />}
              meta={t(($) => $.environments.preparing_hint)}
            />
          )}
          {mainGroups.map((group) => (
            <div key={group.key}>
              {renderGroupHeader(group)}
              {group.items.map((item) =>
                item.kind === "env" ? renderEnv(item.env, group) : item.kind === "start" ? renderStart(item.start) : renderFailedStart(item.start),
              )}
            </div>
          ))}
          {ended.length > 0 && (
            <>
              <button
                type="button"
                aria-expanded={showEnded}
                onClick={() => setShowEnded((v) => !v)}
                className="flex w-full items-center gap-1 rounded-md px-2 py-1 text-left text-micro text-muted-foreground transition-colors hover:bg-accent/50 hover:text-foreground"
              >
                {t(($) => $.environments.ended_count, { count: ended.length })}
                <ChevronRight aria-hidden="true" className={cn("size-3 text-faint-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none", showEnded && "rotate-90")} />
              </button>
              <IssueSidebarCollapsible open={showEnded}>
                {endedGroups.map((group) => (
                  <div key={group.key}>
                    {renderGroupHeader(group)}
                    {group.items.map((env) => renderEnv(env, group))}
                  </div>
                ))}
              </IssueSidebarCollapsible>
            </>
          )}
        </div>
      </IssueSidebarCollapsible>
    </div>
  );
}

function PendingState({ label }: { label: string }) {
  return (
    <span className="inline-flex shrink-0 items-center gap-1 text-caption text-muted-foreground">
      <Spinner className="size-3" />
      {label}
    </span>
  );
}

function StatusRow({ icon, title, state, meta }: { icon: ReactNode; title: string; state: ReactNode; meta: string }) {
  return (
    <div data-testid="environment-pending-row" className="flex items-start gap-2.5 rounded-md px-2 py-2">
      {icon}
      <div className="min-w-0 flex-1">
        <p className="flex min-w-0 items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-label font-medium">{title}</span>
          {state}
        </p>
        <p className="mt-1 truncate text-caption text-muted-foreground">{meta}</p>
      </div>
    </div>
  );
}

function FailedStartRow({
  title,
  state,
  meta,
  error,
  canRetry,
  onRetry,
  onDismiss,
}: {
  title: string;
  state: string;
  meta: string;
  error: string;
  canRetry: boolean;
  onRetry: () => void;
  onDismiss: () => void;
}) {
  const { t } = useT("issues");
  return (
    <div data-testid="environment-failed-start" className="group/env relative rounded-md px-2 py-2" title={error || undefined}>
      <div className="flex items-start gap-2.5">
        <Server className="mt-px size-3.5 shrink-0 text-destructive" />
        <div className="min-w-0 flex-1">
          <p className="flex min-w-0 items-center gap-2">
            <span className="min-w-0 flex-1 truncate text-label font-medium">{title}</span>
            <span className="shrink-0 text-caption text-destructive">{state}</span>
          </p>
          <p className="mt-1 truncate text-caption text-muted-foreground">{meta}</p>
          <div className="mt-2 flex items-center gap-1.5">
            <Button variant="outline" size="xs" onClick={onRetry} disabled={!canRetry}>
              <RotateCw />
              {t(($) => $.environments.retry)}
            </Button>
            <Button variant="ghost" size="xs" onClick={onDismiss}>
              <X />
              {t(($) => $.environments.dismiss)}
            </Button>
          </div>
        </div>
      </div>
    </div>
  );
}

function EnvironmentRow({
  issueId,
  env,
  access,
  pinned,
  actorName,
  onControl,
}: {
  issueId: string;
  env: IssueEnvironment;
  access: RowAccess;
  pinned: boolean;
  actorName: (record: IssueEnvironmentActionRecord) => string;
  onControl: (control: IssueEnvironmentControl) => void;
}) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const [logsOpen, setLogsOpen] = useState(false);
  const [confirmStop, setConfirmStop] = useState(false);
  const [copiedUrl, setCopiedUrl] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => () => { if (copyTimerRef.current) clearTimeout(copyTimerRef.current); }, []);
  const live = isLive(env);
  const pending = pendingAction(env);
  const failure = pending ? null : recentFailure(env, Date.now());
  const declared = env.source === "config";
  const operable = env.controllable && env.can_control && !access.offline && !pending;
  const canStop = live && operable;
  const canRestart = declared && operable;
  const canReadLogs = declared && env.controllable && !access.offline;

  const app = env.kind === "app";
  const rowState: RowState = pending?.action === "stop" ? "stopping" : pending ? "starting" : env.state;
  const openable = !app && live && !pending && env.url !== "" && env.state !== "unreachable";
  // Without the daemon's key for it there is nothing to ask the daemon for.
  const focusable = app && live && env.state === "running" && access.appHint === null && env.local_key !== "";
  const Icon = app ? AppWindow : env.url ? Globe : Server;
  const host = !app && env.url ? displayHost(env.url) : null;
  const title = environmentTitle(env);
  const primary = declared ? host : app ? null : env.name;
  const meta = environmentMeta(env, pending, t, timeAgo, actorName);
  const expiry = live && !pending ? environmentExpiry(env, t) : null;
  const tooltip = [
    expiry && !expiry.soon ? expiry.label : null,
    env.source === "detected" ? t(($) => $.environments.detected_hint) : null,
    failure?.error || null,
    env.detail || null,
    app ? access.appHint : isLoopbackUrl(env.url) ? access.localhostHint : null,
  ].filter(Boolean).join("\n");

  const focus = () => {
    void focusLocalEnvironment(env.local_key).then((result) => {
      if (result.ok) return;
      if (result.reason === "gone") toast.error(t(($) => $.environments.focus_gone, { name: title }));
      else if (result.reason === "unsupported") toast.error(t(($) => $.environments.focus_unsupported));
      else if (result.reason === "unavailable") toast.error(t(($) => $.environments.focus_unavailable));
      else toast.error(t(($) => $.environments.focus_failed, { name: title }));
    });
  };

  const restart = () => onControl({ action: "restart", environmentId: env.id });
  const stop = () => onControl({ action: "stop", environmentId: env.id });

  const showRestartIcon = !live && !pinned && canRestart;
  // A detected app has no logs and is not stopped from here: it may be the
  // reader's own app, and the daemon knows its process, not its listener. A
  // declared one is supervised like any declared environment.
  const hasMenu = (declared || !app) && (live || declared);
  const hasActions = openable || focusable || hasMenu || showRestartIcon;

  const body = (
    <>
      <Icon className={cn("mt-px size-3.5 shrink-0", STATE_TONE[rowState] ?? "text-muted-foreground")} />
      <div className="min-w-0 flex-1">
        <p className="flex min-w-0 items-center gap-2">
          <span className="min-w-0 flex-1 truncate text-label font-medium">{title}</span>
          <span
            className={cn(
              "shrink-0 text-caption",
              STATE_TONE[rowState] ?? "text-muted-foreground",
              hasActions && "group-hover/env:invisible group-has-[:focus-visible]/env:invisible [@media(pointer:coarse)]:invisible",
            )}
          >
            {pending ? <PendingState label={t(($) => $.environments.state[rowState])} /> : t(($) => $.environments.state[rowState])}
          </span>
        </p>
        <p className="mt-1 flex min-w-0 items-center gap-1.5 overflow-hidden whitespace-nowrap text-caption text-muted-foreground tabular-nums">
          {[
            primary && <span key="primary" className="max-w-[60%] shrink-0 truncate">{primary}</span>,
            meta && <span key="meta" className="min-w-0 truncate">{meta}</span>,
            expiry?.soon && <span key="expiry" className="shrink-0 text-warning">{expiry.label}</span>,
            access.machineInline && <span key="machine" className="min-w-0 truncate">{access.machineInline}</span>,
          ]
            .filter(Boolean)
            .flatMap((part, index) => (index === 0 ? [part] : [<span key={`dot-${index}`} aria-hidden="true" className="text-faint-foreground">·</span>, part]))}
          {failure && (
            <>
              <span aria-hidden="true" className="text-faint-foreground">·</span>
              <span className="shrink-0 text-warning">
                {failure.status === "expired"
                  ? t(($) => $.environments.no_response)
                  : t(($) => $.environments.action_failed[failure.action])}
              </span>
            </>
          )}
        </p>
      </div>
    </>
  );


  return (
    <div data-testid="environment-row" className="group/env relative rounded-md transition-colors hover:bg-accent/50" title={tooltip || undefined}>
      {openable ? (
        <a href={env.url} target="_blank" rel="noreferrer noopener" className="flex items-start gap-2.5 rounded-md px-2 py-2">
          {body}
        </a>
      ) : focusable ? (
        <button type="button" onClick={focus} className="flex w-full items-start gap-2.5 rounded-md px-2 py-2 text-left">
          {body}
        </button>
      ) : (
        <div className="flex items-start gap-2.5 px-2 py-2">{body}</div>
      )}
      {pinned && (
        <div className="px-2 pb-2 pl-8">
          {env.excerpt && (
            <pre className="mb-2 overflow-hidden rounded-sm bg-destructive/10 px-2 py-1 font-mono text-micro leading-4 text-destructive">
              {env.excerpt.split("\n").slice(-2).map((line, index) => (
                <span key={index} className="block truncate">{line}</span>
              ))}
            </pre>
          )}
          <div className="flex items-center gap-1.5">
            <Button variant="outline" size="xs" onClick={() => setLogsOpen(true)} disabled={!env.controllable}>
              <ScrollText />
              {t(($) => $.environments.view_logs)}
            </Button>
            <Button variant="outline" size="xs" onClick={restart} disabled={!canRestart}>
              <RotateCw />
              {t(($) => $.environments.restart)}
            </Button>
          </div>
        </div>
      )}
      {hasActions && (
        <div className="absolute top-1 right-1 flex items-center gap-0.5 opacity-0 group-hover/env:opacity-100 group-has-[:focus-visible]/env:opacity-100 has-[[data-popup-open]]:opacity-100 [@media(pointer:coarse)]:opacity-100">
          {openable && (
            <>
              <IconButton
                variant="ghost"
                size="icon-xs"
                label={t(($) => $.environments.open)}
                nativeButton={false}
                render={<a href={env.url} target="_blank" rel="noreferrer noopener" />}
              >
                <ExternalLink />
              </IconButton>
              <IconButton
                variant="ghost"
                size="icon-xs"
                label={t(($) => $.environments.copy_url)}
                onClick={() => {
                  void copyText(env.url).then((ok) => {
                    if (ok) {
                      setCopiedUrl(true);
                      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
                      copyTimerRef.current = setTimeout(() => setCopiedUrl(false), 1800);
                      toast.success(t(($) => $.environments.copied));
                    } else {
                      toast.error(t(($) => $.environments.copy_failed));
                    }
                  });
                }}
              >
                <CopyCheckIcon copied={copiedUrl} />
              </IconButton>
            </>
          )}
          {focusable && (
            <IconButton variant="ghost" size="icon-xs" label={t(($) => $.environments.focus)} onClick={focus}>
              <ArrowUpRight />
            </IconButton>
          )}
          {showRestartIcon && (
            <IconButton variant="ghost" size="icon-xs" label={t(($) => $.environments.restart)} onClick={restart}>
              <RotateCw />
            </IconButton>
          )}
          {hasMenu && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <IconButton variant="ghost" size="icon-xs" label={t(($) => $.environments.more_actions)}>
                    <MoreHorizontal />
                  </IconButton>
                }
              />
              <DropdownMenuContent align="end" className="w-64">
                <DropdownMenuGroup>
                  <DropdownMenuLabel className="truncate">
                    {access.offline && access.machineTitle
                      ? t(($) => $.environments.machine_offline, { machine: access.machineTitle })
                      : access.originLabel ?? title}
                  </DropdownMenuLabel>
                  <DropdownMenuItem disabled={!canReadLogs} onClick={() => setLogsOpen(true)}>
                    <ScrollText />
                    {t(($) => $.environments.view_logs)}
                  </DropdownMenuItem>
                  {!declared && <MenuNote>{t(($) => $.environments.detected_no_logs)}</MenuNote>}
                  {declared && (env.can_control || access.offline || !env.controllable) && (
                    <DropdownMenuItem disabled={!canRestart} onClick={restart}>
                      <RotateCw />
                      {t(($) => $.environments.restart)}
                    </DropdownMenuItem>
                  )}
                </DropdownMenuGroup>
                {live && (env.can_control || access.offline || !env.controllable) && (
                  <>
                    <DropdownMenuSeparator />
                    <DropdownMenuItem
                      disabled={!canStop}
                      onClick={() => (declared ? stop() : setConfirmStop(true))}
                    >
                      <Square />
                      {declared ? t(($) => $.environments.stop) : t(($) => $.environments.stop_confirm_item)}
                    </DropdownMenuItem>
                  </>
                )}
                {access.offline ? (
                  <MenuNote>{t(($) => $.environments.offline_hint)}</MenuNote>
                ) : !env.controllable ? (
                  <MenuNote>{t(($) => $.environments.outdated_hint)}</MenuNote>
                ) : !env.can_control ? (
                  <>
                    <DropdownMenuSeparator />
                    <MenuNote>{t(($) => $.environments.no_permission_hint)}</MenuNote>
                  </>
                ) : null}
              </DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      )}
      {logsOpen && (
        <EnvironmentLogDialog
          issueId={issueId}
          env={env}
          open={logsOpen}
          onOpenChange={setLogsOpen}
          machineTitle={access.machineTitle}
          originLabel={access.originLabel}
          offline={access.offline}
          canRestart={canRestart}
          onRestart={() => {
            restart();
            setLogsOpen(false);
          }}
        />
      )}
      <AlertDialog open={confirmStop} onOpenChange={setConfirmStop}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>{t(($) => $.environments.stop_confirm_title, { name: title })}</AlertDialogTitle>
            <AlertDialogDescription>{t(($) => $.environments.stop_confirm_body, { process: env.name })}</AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>{t(($) => $.environments.cancel)}</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                setConfirmStop(false);
                stop();
              }}
            >
              {t(($) => $.environments.stop)}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  );
}

function MenuNote({ children }: { children: ReactNode }) {
  return <p className="px-2 py-1.5 text-caption text-muted-foreground">{children}</p>;
}

function environmentMeta(
  env: IssueEnvironment,
  pending: IssueEnvironmentActionRecord | null,
  t: IssuesT,
  timeAgo: (iso: string) => string,
  actorName: (record: IssueEnvironmentActionRecord) => string,
): string | null {
  if (pending?.action === "stop") return t(($) => $.environments.waiting_machine);
  if (pending?.action === "restart") {
    return `${t(($) => $.environments.restarted_by, { name: actorName(pending) })} · ${t(($) => $.environments.waiting_ready)}`;
  }
  if (env.ended_at) {
    const code = exitCode(env);
    if (env.state === "exited" && code !== null && code !== 0) {
      return `${t(($) => $.environments.exited_ago, { time: timeAgo(env.ended_at) })} · ${t(($) => $.environments.exit_code, { code })}`;
    }
    const last = env.last_action;
    if (env.state === "stopped" && last?.action === "stop" && last.status === "succeeded") {
      return `${t(($) => $.environments.stopped_by, { name: actorName(last) })} · ${timeAgo(env.ended_at)}`;
    }
    if (env.state === "stopped" && env.detail === "expired") return t(($) => $.environments.stopped_on_expiry);
    return t(($) => $.environments.ended_ago, { time: timeAgo(env.ended_at) });
  }
  if (env.state === "unreachable") return t(($) => $.environments.last_seen, { time: timeAgo(env.last_seen_at) });
  if (env.state === "starting" && env.origin) {
    const by = env.origin.action === "restart"
      ? t(($) => $.environments.restarted_by, { name: actorName(env.origin) })
      : t(($) => $.environments.started_by, { name: actorName(env.origin) });
    return `${by} · ${t(($) => $.environments.waiting_ready)}`;
  }
  // Expiry speaks for a live environment that has one; see environmentExpiry.
  if (env.expires_at) return null;
  return t(($) => $.environments.started_ago, { time: timeAgo(env.started_at) });
}

/** When a live environment stops on its own; `soon` within the hour, when the row says it. */
function environmentExpiry(env: IssueEnvironment, t: IssuesT): { label: string; soon: boolean } | null {
  if (!env.expires_at) return null;
  const minutes = Math.max(1, Math.round((new Date(env.expires_at).getTime() - Date.now()) / 60_000));
  if (minutes < 60) return { label: t(($) => $.environments.expires_in_minutes, { count: minutes }), soon: true };
  const hours = Math.round(minutes / 60);
  if (hours < 48) return { label: t(($) => $.environments.expires_in_hours, { count: hours }), soon: false };
  return { label: t(($) => $.environments.expires_in_days, { count: Math.round(hours / 24) }), soon: false };
}

