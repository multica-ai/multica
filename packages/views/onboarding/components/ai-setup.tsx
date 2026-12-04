"use client";

import { useMemo, useState, type ReactNode } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Bot, Check, Copy, FolderKanban, Loader2, Monitor, Terminal, Users } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { copyText } from "@multica/ui/lib/clipboard";
import { api } from "@multica/core/api";
import { useConfigStore } from "@multica/core/config";
import { aiSetupTarget } from "@multica/core/onboarding";
import { providerDisplayName } from "@multica/core/runtimes";
import type { AgentRuntime } from "@multica/core/types";
import { useT } from "../../i18n";
import { StepFooter, StepHeading } from "./step-shell";
import { CODING_TOOLS, codingToolForProvider } from "./coding-tool-catalog";
import { useRuntimePicker } from "./use-runtime-picker";

const POLL_MS = 3000;

/**
 * The message a member pastes into their own AI coding tool. It only points at
 * the manual and names the workspace; everything else is the manual's job, so
 * the setup can improve without changing what people copy.
 */
export function useAiSetupPrompt(wsSlug: string): string | null {
  const { t } = useT("onboarding");
  const status = useConfigStore((s) => s.daemonConfigStatus);
  const target = useConfigStore((s) => s.daemonSetupTarget);
  const serverUrl = useConfigStore((s) => s.daemonServerUrl);
  const appUrl = useConfigStore((s) => s.daemonAppUrl);
  const setup = aiSetupTarget({ status, target, serverUrl, appUrl });
  if (setup.status !== "ready") return null;
  return [
    t(($) => $.ai_setup.prompt_intro),
    setup.manualUrl,
    t(($) => $.ai_setup.prompt_workspace, { slug: wsSlug }),
    setup.selfHost &&
      t(($) => $.ai_setup.prompt_server, {
        serverUrl: setup.selfHost.serverUrl,
        appUrl: setup.selfHost.appUrl,
      }),
  ]
    .filter(Boolean)
    .join("\n");
}

/** Copies the prompt; resolves true once it is on the clipboard. */
export function useCopyPrompt(prompt: string | null) {
  const { t } = useT("onboarding");
  return async () => {
    if (!prompt) return false;
    if (await copyText(prompt)) return true;
    toast.error(t(($) => $.ai_setup.copy_failed));
    return false;
  };
}

export function SectionLabel({ children }: { children: ReactNode }) {
  return <div className="text-caption font-medium text-muted-foreground">{children}</div>;
}

export function RowIcon({ children }: { children: ReactNode }) {
  return (
    <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-md border bg-background text-muted-foreground">
      {children}
    </span>
  );
}

/** The recommended route: the prompt itself, with one button to copy it. */
export function AiSetupCard({ prompt, onCopied }: { prompt: string; onCopied: () => void }) {
  const { t } = useT("onboarding");
  const copy = useCopyPrompt(prompt);
  return (
    <section className="flex flex-col gap-2">
      <SectionLabel>{t(($) => $.ai_setup.recommended_label)}</SectionLabel>
      <div className="rounded-lg border border-foreground bg-card">
        <div className="flex items-center gap-3 px-4 py-3">
          <RowIcon>
            <Terminal className="h-4 w-4" />
          </RowIcon>
          <div className="min-w-0 flex-1">
            <div className="text-body font-medium text-foreground">{t(($) => $.ai_setup.card_title)}</div>
            <div className="text-caption text-muted-foreground">{t(($) => $.ai_setup.card_subtitle)}</div>
          </div>
          <Button size="sm" onClick={async () => (await copy()) && onCopied()}>
            <Copy className="h-3.5 w-3.5" />
            {t(($) => $.ai_setup.copy)}
          </Button>
        </div>
        <div className="border-t px-4 py-3">
          <pre className="m-0 whitespace-pre-wrap wrap-anywhere rounded-md bg-muted px-3.5 py-3 font-mono text-caption leading-[1.7] text-foreground">
            {prompt}
          </pre>
        </div>
      </div>
      <p className="flex items-center gap-2 pt-1 text-caption text-muted-foreground">
        <span aria-hidden className="inline-block size-1.5 rounded-full bg-success animate-pulse" />
        {t(($) => $.ai_setup.live)}
      </p>
    </section>
  );
}

interface ProgressItem {
  key: string;
  icon: ReactNode;
  title: string;
  subtitle: string;
  at: string;
}

/**
 * Step 3 once the member has handed setup to their AI tool: everything the
 * tool creates in the workspace appears here as it lands. The member can enter
 * the workspace once there is an agent to work with; the rest keeps syncing.
 */
export function StepAiSetupProgress({
  wsId,
  wsSlug,
  isDesktop,
  localDaemonId,
  onEnter,
  onBack,
}: {
  wsId: string;
  wsSlug: string;
  isDesktop: boolean;
  /** Desktop: the bundled daemon, whose runtimes are this computer's. */
  localDaemonId?: string | null;
  onEnter: () => Promise<void>;
  onBack: () => void;
}) {
  const { t } = useT("onboarding");
  const prompt = useAiSetupPrompt(wsSlug);
  const copy = useCopyPrompt(prompt);
  const [entering, setEntering] = useState(false);

  const { runtimes: memberRuntimes } = useRuntimePicker(wsId, wsSlug);
  const { data: agents = [] } = useQuery({
    queryKey: ["onboarding", "ai-setup", wsId, "agents"],
    queryFn: () => api.listAgents({ workspace_id: wsId }, wsSlug),
    refetchInterval: POLL_MS,
  });
  const { data: projects = [] } = useQuery({
    queryKey: ["onboarding", "ai-setup", wsId, "projects"],
    queryFn: async () => (await api.listProjects(undefined, wsSlug)).projects,
    refetchInterval: POLL_MS,
  });
  const { data: squads = [] } = useQuery({
    queryKey: ["onboarding", "ai-setup", wsId, "squads"],
    queryFn: () => api.listSquads(wsSlug),
    refetchInterval: POLL_MS,
  });

  // The tools Multica installs lead, the way Step 3 lists them.
  const online = useMemo(() => {
    const rank = (runtime: AgentRuntime) => {
      const index = CODING_TOOLS.findIndex((tool) => tool.provider === runtime.provider);
      return index < 0 ? CODING_TOOLS.length : index;
    };
    return memberRuntimes
      .filter((runtime) => runtime.status === "online" && (!localDaemonId || runtime.daemon_id === localDaemonId))
      .sort((a, b) => rank(a) - rank(b));
  }, [localDaemonId, memberRuntimes]);
  const workspaceAgents = useMemo(() => agents.filter((agent) => !agent.system_key), [agents]);
  const items = useMemo<ProgressItem[]>(() => {
    const byRuntime = new Map(memberRuntimes.map((runtime) => [runtime.id, runtime]));
    const rows: ProgressItem[] = [
      ...projects.map((project) => ({
        key: `project:${project.id}`,
        icon: <FolderKanban className="h-3.5 w-3.5" />,
        title: t(($) => $.ai_setup.item_project, { name: project.title }),
        subtitle: firstLine(project.description),
        at: project.created_at,
      })),
      ...workspaceAgents.map((agent) => ({
        key: `agent:${agent.id}`,
        icon: <Bot className="h-3.5 w-3.5" />,
        title: t(($) => $.ai_setup.item_agent, { name: agent.name }),
        subtitle: [runtimeToolName(byRuntime.get(agent.runtime_id)), firstLine(agent.description)]
          .filter(Boolean)
          .join(" · "),
        at: agent.created_at,
      })),
      ...squads
        .filter((squad) => !squad.archived_at)
        .map((squad) => ({
          key: `squad:${squad.id}`,
          icon: <Users className="h-3.5 w-3.5" />,
          title: t(($) => $.ai_setup.item_squad, { name: squad.name }),
          subtitle: firstLine(squad.description),
          at: squad.created_at,
        })),
    ];
    return rows.sort((a, b) => a.at.localeCompare(b.at));
  }, [memberRuntimes, projects, workspaceAgents, squads, t]);

  const tools = [...new Set(online.map(runtimeToolName))].join(t(($) => $.ai_setup.list_separator));
  const canEnter = workspaceAgents.length > 0;

  const handleEnter = async () => {
    if (!canEnter || entering) return;
    setEntering(true);
    try {
      await onEnter();
    } finally {
      setEntering(false);
    }
  };

  return (
    <>
      <div className="animate-onboarding-enter flex flex-col gap-8 pt-2 sm:pt-6">
        <StepHeading
          title={t(($) => $.ai_setup.progress_heading)}
          description={t(($) => $.ai_setup.progress_lede)}
        />
        <div className="rounded-lg border border-foreground bg-card">
          <div className="flex items-center gap-3 px-4 py-3">
            <RowIcon>
              <Terminal className="h-4 w-4" />
            </RowIcon>
            <div className="min-w-0 flex-1">
              <div className="text-body font-medium text-foreground">{t(($) => $.ai_setup.card_title)}</div>
              <div className="text-caption text-muted-foreground">{t(($) => $.ai_setup.progress_card_subtitle)}</div>
            </div>
            <Button size="sm" variant="outline" disabled={!prompt} onClick={() => void copy().then((ok) => ok && toast.success(t(($) => $.ai_setup.copied)))}>
              <Copy className="h-3.5 w-3.5" />
              {t(($) => $.ai_setup.copy_again)}
            </Button>
          </div>
          <ol aria-live="polite" className="flex flex-col gap-3 border-t px-4 py-3 text-caption">
            {online.length > 0 ? (
              <DoneRow
                icon={<Monitor className="h-3.5 w-3.5" />}
                title={isDesktop ? t(($) => $.ai_setup.item_computer_desktop) : t(($) => $.ai_setup.item_computer)}
                subtitle={
                  isDesktop
                    ? t(($) => $.ai_setup.item_computer_desktop_tools, { tools })
                    : t(($) => $.ai_setup.item_computer_tools, { tools })
                }
              />
            ) : (
              <WaitingRow label={t(($) => $.ai_setup.waiting_computer)} />
            )}
            {items.map((item) => (
              <DoneRow key={item.key} icon={item.icon} title={item.title} subtitle={item.subtitle} />
            ))}
            {online.length > 0 && <WaitingRow label={t(($) => $.ai_setup.waiting_next)} />}
          </ol>
        </div>
      </div>

      <StepFooter
        hint={canEnter ? t(($) => $.ai_setup.enter_ready_hint) : t(($) => $.ai_setup.enter_wait_hint)}
      >
        <Button className="w-full" disabled={!canEnter || entering} onClick={handleEnter}>
          {entering && <Loader2 className="h-4 w-4 animate-spin" />}
          {t(($) => $.ai_setup.enter)}
        </Button>
        <Button variant="ghost" className="w-full" disabled={entering} onClick={onBack}>
          {t(($) => $.ai_setup.other_method)}
        </Button>
      </StepFooter>
    </>
  );
}

function runtimeToolName(runtime: AgentRuntime | undefined): string {
  if (!runtime) return "";
  return codingToolForProvider(runtime.provider)?.name ?? providerDisplayName(runtime.provider);
}

function firstLine(text: string | null | undefined): string {
  return text?.trim().split("\n")[0] ?? "";
}

function DoneRow({ icon, title, subtitle }: { icon: ReactNode; title: string; subtitle: string }) {
  return (
    <li className="flex items-start gap-2.5">
      <Check className="mt-px h-4 w-4 shrink-0 text-success" />
      <div className="min-w-0 flex-1">
        <div className="flex items-center gap-1.5 text-foreground">
          <span className="text-muted-foreground">{icon}</span>
          <span className="truncate">{title}</span>
        </div>
        {subtitle && <div className="truncate text-muted-foreground">{subtitle}</div>}
      </div>
    </li>
  );
}

function WaitingRow({ label }: { label: string }) {
  return (
    <li className="flex items-start gap-2.5 text-muted-foreground">
      <Loader2 className="mt-px h-4 w-4 shrink-0 animate-spin" />
      {label}
    </li>
  );
}
