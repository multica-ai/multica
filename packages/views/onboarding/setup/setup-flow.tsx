"use client";

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, api, errorCode } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { connectedAppsKeys } from "@multica/core/connected-apps";
import { matchLocale } from "@multica/core/i18n";
import {
  SETUP_STEPS,
  completeOnboarding,
  guidedProjectOptions,
  hasIntroducedThemselves,
  isMikaAgent,
  passedRuntimeIds,
  resumeStep,
  runtimeTrialsOptions,
  saveQuestionnaire,
  setupKeys,
  type QuestionnaireAnswers,
  type Role,
  type SetupStep,
} from "@multica/core/onboarding";
import { isReservedSlug } from "@multica/core/paths";
import { projectKeys } from "@multica/core/projects/queries";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import type { Agent, AppsOverview, Project, Workspace } from "@multica/core/types";
import { useCreateWorkspace } from "@multica/core/workspace/mutations";
import { workspaceKeys } from "@multica/core/workspace/queries";
import { CheckCircle2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { Input } from "@multica/ui/components/ui/input";
import { Label } from "@multica/ui/components/ui/label";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@multica/ui/components/ui/select";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import { cn } from "@multica/ui/lib/utils";
import { useLogout } from "../../auth";
import { AvatarUploadControl } from "../../common/avatar-upload-control";
import { ComposioToolkitLogo } from "../../common/composio-toolkit-logo";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { isDesktopShell, openExternal } from "../../platform";
import { saveWorkbenchTab } from "../../projects/components/workbench-storage";
import { ProviderLogo } from "../../runtimes/components/provider-logo";
import { isWorkspaceSlugConflict, nameToWorkspaceSlug } from "../../workspace/slug";
import { pickContentLang } from "../templates";
import { ConnectTool } from "./connect-tool";
import {
  SetupBack,
  SetupError,
  SetupHint,
  SetupPanel,
  SetupRow,
  SetupRows,
  SetupStage,
  SetupSubmit,
} from "./setup-card";
import { toolName } from "./tools";

const AGENT_NAME_MAX = 60;

export interface SetupFlowProps {
  mode: "first_run" | "new_workspace";
  /** The workspace an earlier visit already made, if any. */
  resume: Workspace | null;
  onCancel?: () => void;
  onComplete: (workspace: Workspace, project: Project) => void;
  /** Present on the web: how to connect a computer from its terminal. */
  runtimeInstructions?: ReactNode;
  onRuntimeRefresh?: () => void | Promise<void>;
  runtimesPending?: boolean;
}

/**
 * Setting up a workspace, from its name to the first project (MUL-11767):
 * one thing per screen, and every answer saved with the account as it is
 * given, so it continues at the same step on another device.
 */
export function SetupFlow({
  mode,
  resume,
  onCancel,
  onComplete,
  runtimeInstructions,
  onRuntimeRefresh,
  runtimesPending,
}: SetupFlowProps) {
  const user = useAuthStore((s) => s.user);
  const [workspace, setWorkspace] = useState<Workspace | null>(resume);
  const [resumed, setResumed] = useState(false);
  const [connectedId, setConnectedId] = useState<string | null>(null);
  const [step, setStep] = useState<SetupStep | null>(resume ? null : "workspace");
  const wsId = workspace?.id ?? "";
  const slug = workspace?.slug;
  const steps = mode === "first_run" ? SETUP_STEPS : SETUP_STEPS.filter((s) => s !== "about_you");

  // What exists already. It decides where to continue once, on arrival; from
  // then on the person moves the flow.
  const runtimes = useQuery({ ...runtimeListOptions(wsId, "me", slug), enabled: !!wsId });
  const trials = useQuery({ ...runtimeTrialsOptions(wsId, slug), enabled: !!wsId });
  // This is the step people move to another device for, so coming back to the
  // window checks whether the rest was done there.
  const guided = useQuery({
    ...guidedProjectOptions(wsId, slug),
    enabled: !!wsId,
    refetchOnWindowFocus: step === "runtime" ? "always" : false,
  });
  const agents = useQuery({
    queryKey: workspaceKeys.agents(wsId),
    queryFn: () => api.listAgents({ workspace_id: wsId, include_archived: true }, slug),
    enabled: !!wsId,
  });
  const mika = agents.data?.find((agent) => isMikaAgent(agent) && !agent.archived_at) ?? null;
  const settled = [runtimes, trials, guided, agents].every((query) => !query.isPending);

  const finish = async (ws: Workspace, project: Project) => {
    // Its steps are in the overview, which the first message points at.
    saveWorkbenchTab(project.id, "overview");
    // For someone who had a workspace already this only settles the layout tour.
    const recorded = completeOnboarding("full", ws.id);
    await (mode === "first_run" ? recorded : recorded.catch(() => {}));
    onComplete(ws, project);
  };
  const finishRef = useRef(finish);
  finishRef.current = finish;
  const existing = guided.data ?? null;
  useEffect(() => {
    if (!settled || !workspace) return;
    if (existing && (step === null || step === "runtime")) {
      // Everything was made: on another device, or only the last call was lost.
      void finishRef.current(workspace, existing).catch(() => setStep("apps"));
      return;
    }
    if (step !== null) return;
    const next = resumeStep({
      hasWorkspace: true,
      introduced: mode === "new_workspace" || !user || hasIntroducedThemselves(user),
      hasPassedRuntime: passedRuntimeIds(runtimes.data ?? [], trials.data ?? []).length > 0,
      hasTeammate: mika !== null,
    });
    setResumed(true);
    setStep(next);
  }, [existing, mika, mode, runtimes.data, settled, step, trials.data, user, workspace]);

  const go = (from: SetupStep, by: 1 | -1) => {
    setResumed(false);
    setStep(steps[steps.indexOf(from) + by] ?? from);
  };
  const web = !!runtimeInstructions;
  const navigation = useNavigation();

  let content: ReactNode;
  if (step === "workspace") {
    content = (
      <WorkspaceStep
        workspace={workspace}
        personName={user?.name ?? ""}
        onDone={(ws) => {
          setWorkspace(ws);
          // A reload of the "new workspace" page has nothing else to find it by.
          if (web && mode === "new_workspace") {
            navigation.replace(`${navigation.pathname}?workspace=${encodeURIComponent(ws.slug)}`);
          }
          go("workspace", 1);
        }}
      />
    );
  } else if (!workspace || step === null) {
    content = <SetupLoading />;
  } else if (step === "about_you") {
    content = <AboutYouStep onBack={() => go("about_you", -1)} onDone={() => go("about_you", 1)} />;
  } else if (step === "runtime") {
    content = (
      <ConnectTool
        wsId={workspace.id}
        wsSlug={workspace.slug}
        web={web}
        welcomeBack={resumed && mode === "first_run" ? user?.name : undefined}
        runtimeInstructions={runtimeInstructions}
        onRescan={onRuntimeRefresh}
        runtimesPending={runtimesPending}
        onBack={() => go("runtime", -1)}
        onConnected={(runtime) => {
          setConnectedId(runtime.id);
          go("runtime", 1);
        }}
      >
        {({ body, ...view }) => <SetupPanel {...view}>{body}</SetupPanel>}
      </ConnectTool>
    );
  } else if (step === "teammate") {
    content = (
      <TeammateStep
        workspace={workspace}
        mika={mika}
        connectedId={connectedId}
        onBack={() => go("teammate", -1)}
        onDone={() => go("teammate", 1)}
      />
    );
  } else {
    content = (
      <AppsStep
        workspace={workspace}
        mika={mika}
        returnTo={
          mode === "first_run" ? navigation.pathname : `${navigation.pathname}?workspace=${encodeURIComponent(workspace.slug)}`
        }
        onBack={() => go("apps", -1)}
        onDone={(project) => finish(workspace, project)}
      />
    );
  }

  return (
    <SetupStage step={step ? { index: steps.indexOf(step), count: steps.length } : undefined} onClose={onCancel}>
      {content}
    </SetupStage>
  );
}

function SetupLoading() {
  return (
    <div aria-busy className="space-y-4 rounded-page bg-page-canvas p-7 shadow-page ring-hairline ring-page-border">
      <Skeleton className="h-6 w-48" />
      <Skeleton className="h-4 w-72" />
      <Skeleton className="h-24 w-full" />
    </div>
  );
}

const randomSuffix = () => Math.random().toString(36).slice(2, 6).padEnd(4, "0");

function WorkspaceStep({
  workspace,
  personName,
  onDone,
}: {
  workspace: Workspace | null;
  personName: string;
  onDone: (workspace: Workspace) => void;
}) {
  const { t, i18n } = useT("onboarding");
  const logout = useLogout();
  const qc = useQueryClient();
  const creationDisabled = useConfigStore((s) => s.workspaceCreationDisabled);
  const create = useCreateWorkspace();
  const [name, setName] = useState(
    () => workspace?.name ?? (personName ? t(($) => $.setup.workspace.default_name, { name: personName }) : ""),
  );
  const [avatar, setAvatar] = useState(workspace?.avatar_url ?? null);
  const trimmed = name.trim();

  const save = useMutation({
    mutationFn: async () => {
      let ws = workspace;
      if (!ws) {
        const locale = matchLocale([i18n.resolvedLanguage ?? i18n.language]);
        const base = nameToWorkspaceSlug(trimmed, locale).slice(0, 40).replace(/-$/, "");
        let slug = base && !isReservedSlug(base) ? base : `${base || "team"}-${randomSuffix()}`;
        for (let attempt = 0; !ws; attempt++) {
          try {
            ws = await create.mutateAsync({ name: trimmed, slug });
          } catch (error) {
            // The address is not asked for here, so a taken one is ours to solve.
            if (attempt >= 3 || !isWorkspaceSlugConflict(error)) throw error;
            slug = `${base || "team"}-${randomSuffix()}`;
          }
        }
      }
      if (ws.name !== trimmed || (avatar && avatar !== ws.avatar_url)) {
        ws = await api.updateWorkspace(ws.id, { name: trimmed, ...(avatar ? { avatar_url: avatar } : {}) });
        const saved = ws;
        qc.setQueryData<Workspace[]>(workspaceKeys.list(), (old = []) =>
          old.map((other) => (other.id === saved.id ? { ...other, ...saved } : other)),
        );
      }
      return ws;
    },
    onSuccess: onDone,
  });

  if (creationDisabled && !workspace) {
    return (
      <SetupPanel
        title={t(($) => $.step_workspace.creation_disabled_headline)}
        description={t(($) => $.step_workspace.creation_disabled_lede)}
        footer={
          <Button type="button" variant="outline" onClick={logout}>
            {t(($) => $.step_workspace.creation_disabled_logout)}
          </Button>
        }
      />
    );
  }

  return (
    <SetupPanel
      title={t(($) => $.setup.workspace.title)}
      description={t(($) => $.setup.workspace.description)}
      onSubmit={() => {
        if (trimmed && !save.isPending) save.mutate();
      }}
      footer={
        <SetupSubmit pending={save.isPending} disabled={!trimmed}>
          {t(($) => $.common.continue)}
        </SetupSubmit>
      }
    >
      <div className="flex items-end gap-4">
        <AvatarUploadControl variant="workspace" name={trimmed} value={avatar} size={60} onUploaded={setAvatar} />
        <div className="min-w-0 flex-1 space-y-2">
          <Label htmlFor="setup-workspace">{t(($) => $.setup.workspace.name)}</Label>
          <Input id="setup-workspace" autoFocus value={name} maxLength={80} onChange={(e) => setName(e.target.value)} />
        </div>
      </div>
      <SetupError>{save.isError && t(($) => $.setup.save_failed)}</SetupError>
    </SetupPanel>
  );
}

const ROLES = ["engineer", "product", "designer", "marketing", "writer", "research", "ops", "founder", "other"] as const satisfies readonly Role[];

function AboutYouStep({ onBack, onDone }: { onBack: () => void; onDone: () => void }) {
  const { t } = useT("onboarding");
  const user = useAuthStore((s) => s.user);
  const setUser = useAuthStore((s) => s.setUser);
  const stored = user?.onboarding_questionnaire ?? {};
  const [name, setName] = useState(user?.name ?? "");
  const [role, setRole] = useState<Role | null>(
    () => ROLES.find((candidate) => candidate === stored.role) ?? null,
  );
  const trimmed = name.trim();

  const save = useMutation({
    mutationFn: async () => {
      if (trimmed !== user?.name) setUser(await api.updateMe({ name: trimmed }));
      // Last: this is what marks the step as done.
      const answers: Partial<QuestionnaireAnswers> = {
        ...stored,
        role,
        role_other: role === "other" ? ((stored.role_other as string | null | undefined) ?? null) : null,
        role_skipped: role === null,
        version: 2,
      };
      await saveQuestionnaire(answers);
    },
    onSuccess: onDone,
  });

  return (
    <SetupPanel
      title={t(($) => $.setup.you.title)}
      description={t(($) => $.setup.you.description)}
      onSubmit={() => {
        if (trimmed && !save.isPending) save.mutate();
      }}
      footer={
        <>
          <SetupBack onClick={onBack} disabled={save.isPending} />
          <SetupSubmit pending={save.isPending} disabled={!trimmed}>
            {t(($) => $.common.continue)}
          </SetupSubmit>
        </>
      }
    >
      <div className="flex items-end gap-4">
        <AvatarUploadControl
          variant="user"
          name={trimmed}
          value={user?.avatar_url ?? null}
          size={60}
          onUploaded={async (url) => setUser(await api.updateMe({ avatar_url: url }))}
        />
        <div className="min-w-0 flex-1 space-y-2">
          <Label htmlFor="setup-name">{t(($) => $.setup.you.name)}</Label>
          <Input id="setup-name" autoFocus value={name} maxLength={80} onChange={(e) => setName(e.target.value)} />
        </div>
      </div>
      <fieldset className="mt-6">
        <legend className="flex items-baseline gap-2 text-label font-medium">
          {t(($) => $.setup.you.role)}
          <span className="font-normal text-muted-foreground">{t(($) => $.setup.you.optional)}</span>
        </legend>
        <div className="mt-2.5 flex flex-wrap gap-2">
          {ROLES.map((option) => (
            <Button
              key={option}
              type="button"
              variant="outline"
              size="sm"
              aria-pressed={role === option}
              className={cn("font-normal", role === option && "border-foreground bg-surface-selected")}
              onClick={() => setRole(role === option ? null : option)}
            >
              {t(($) => $.setup.you.roles[option])}
            </Button>
          ))}
        </div>
      </fieldset>
      <SetupError>{save.isError && t(($) => $.setup.save_failed)}</SetupError>
    </SetupPanel>
  );
}

function TeammateStep({
  workspace,
  mika,
  connectedId,
  onBack,
  onDone,
}: {
  workspace: Workspace;
  mika: Agent | null;
  /** The tool chosen in the step before, when it was not skipped. */
  connectedId: string | null;
  onBack: () => void;
  onDone: () => void;
}) {
  const { t, i18n } = useT("onboarding");
  const qc = useQueryClient();
  const { data: runtimes = [] } = useQuery(runtimeListOptions(workspace.id, "me", workspace.slug));
  const { data: trials = [] } = useQuery(runtimeTrialsOptions(workspace.id, workspace.slug));
  const passed = passedRuntimeIds(runtimes, trials);
  const options = runtimes.filter((rt) => passed.includes(rt.id) || rt.id === mika?.runtime_id);
  const [picked, setPicked] = useState<string | null>(connectedId);
  const runtime = options.find((rt) => rt.id === (picked ?? mika?.runtime_id)) ?? options[0] ?? null;
  const [name, setName] = useState(mika?.name ?? "Mika");
  const [avatar, setAvatar] = useState(mika?.avatar_url ?? null);
  const trimmed = name.trim();

  const save = useMutation({
    mutationFn: async () => {
      if (!runtime) throw new Error("no runtime");
      let agent: Agent =
        mika ??
        (await api.createMikaAgent(
          { runtime_id: runtime.id, language: pickContentLang(i18n.language), name: trimmed, skip_session: true },
          workspace.slug,
        ));
      const patch = {
        ...(agent.name !== trimmed && { name: trimmed }),
        ...(agent.runtime_id !== runtime.id && { runtime_id: runtime.id }),
        ...(avatar && agent.avatar_url !== avatar && { avatar_url: avatar }),
      };
      if (Object.keys(patch).length > 0) agent = await api.updateAgent(agent.id, patch, workspace.slug);
      return agent;
    },
    onSuccess: (agent) => {
      qc.setQueryData<Agent[]>(workspaceKeys.agents(workspace.id), (old = []) => [
        ...old.filter((other) => other.id !== agent.id),
        agent,
      ]);
      onDone();
    },
  });
  const taken =
    errorCode(save.error) === "agent_name_taken" ||
    (mika !== null && save.error instanceof ApiError && save.error.status === 409);

  return (
    <SetupPanel
      title={t(($) => $.setup.teammate.title)}
      description={t(($) => $.setup.teammate.description)}
      onSubmit={() => {
        if (trimmed && runtime && !save.isPending) save.mutate();
      }}
      footer={
        <>
          <SetupBack onClick={onBack} disabled={save.isPending} />
          <SetupSubmit pending={save.isPending} disabled={!trimmed || !runtime}>
            {mika ? t(($) => $.common.continue) : t(($) => $.setup.teammate.create, { name: trimmed || "Mika" })}
          </SetupSubmit>
        </>
      }
    >
      <div className="flex items-end gap-4">
        <AvatarUploadControl
          variant="agent"
          name={trimmed}
          value={avatar}
          size={60}
          onUploaded={setAvatar}
          onEmojiSelected={setAvatar}
        />
        <div className="min-w-0 flex-1 space-y-2">
          <Label htmlFor="setup-teammate">{t(($) => $.setup.you.name)}</Label>
          <Input
            id="setup-teammate"
            autoFocus
            value={name}
            maxLength={AGENT_NAME_MAX}
            onChange={(e) => {
              save.reset();
              setName(e.target.value);
            }}
          />
        </div>
      </div>
      <div className="mt-5 space-y-2">
        <Label htmlFor="setup-runtime">{t(($) => $.setup.teammate.tool)}</Label>
        <Select
          value={runtime?.id ?? ""}
          onValueChange={(value) => setPicked(value as string)}
          items={options.map((rt) => ({ value: rt.id, label: toolName(rt.provider) }))}
        >
          <SelectTrigger id="setup-runtime" className="w-full">
            <SelectValue>
              {runtime && (
                <span className="flex items-center gap-2.5">
                  <ProviderLogo provider={runtime.provider} className="size-4" />
                  {toolName(runtime.provider)}
                </span>
              )}
            </SelectValue>
          </SelectTrigger>
          <SelectContent>
            {options.map((rt) => (
              <SelectItem key={rt.id} value={rt.id}>
                <ProviderLogo provider={rt.provider} className="size-4" />
                {toolName(rt.provider)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </div>
      <SetupError>
        {save.isError &&
          (taken ? t(($) => $.setup.teammate.name_taken, { name: trimmed }) : t(($) => $.setup.save_failed))}
      </SetupError>
    </SetupPanel>
  );
}

const APPS = [
  { slug: "github", name: "GitHub", key: "github" },
  { slug: "googlecalendar", name: "Google Calendar", key: "calendar" },
  { slug: "gmail", name: "Gmail", key: "mail" },
  { slug: "notion", name: "Notion", key: "notes" },
] as const;

function AppsStep({
  workspace,
  mika,
  returnTo,
  onBack,
  onDone,
}: {
  workspace: Workspace;
  mika: Agent | null;
  returnTo: string;
  onBack: () => void;
  onDone: (project: Project) => Promise<void>;
}) {
  const { t, i18n } = useT("onboarding");
  const qc = useQueryClient();
  const [opened, setOpened] = useState(false);
  // The account is connected in another window; nothing here hears about it.
  const overview = useQuery({
    queryKey: connectedAppsKeys.overview(workspace.id),
    queryFn: () => api.getAppsOverview(workspace.slug),
    refetchInterval: opened ? 3000 : false,
    refetchOnMount: "always",
    retry: false,
  });
  const connected = new Set(
    (overview.data?.personal ?? []).filter((c) => c.status === "active").map((c) => c.toolkit_slug.toLowerCase()),
  );
  const teammate = mika?.name ?? "Mika";

  const connect = useMutation({
    mutationFn: async (slug: string) => {
      const desktop = isDesktopShell();
      const { redirect_url } = await api.connectApp("personal", slug, desktop ? undefined : returnTo, {
        workspaceSlug: workspace.slug,
        ...(desktop && { desktop: true }),
      });
      openExternal(redirect_url, { webTarget: "same-tab" });
    },
    onSuccess: () => setOpened(true),
  });

  const start = useMutation({
    mutationFn: async () => {
      if (!mika) throw new Error("no teammate");
      if (overview.data && connected.size > 0) await shareApps(mika, overview.data, connected, workspace.slug);
      const project = await api.startGuidedProject(
        { lead_agent_id: mika.id, language: pickContentLang(i18n.language) },
        workspace.slug,
      );
      qc.setQueryData(setupKeys.guidedProject(workspace.id), project);
      qc.setQueryData(projectKeys.detail(workspace.id, project.id), project);
      void qc.invalidateQueries({ queryKey: projectKeys.list(workspace.id) });
      await onDone(project);
    },
  });

  return (
    <SetupPanel
      title={t(($) => $.setup.apps.title, { name: teammate })}
      description={t(($) => $.setup.apps.description)}
      onSubmit={() => {
        if (mika && !start.isPending) start.mutate();
      }}
      footer={
        <>
          <SetupBack onClick={onBack} disabled={start.isPending} />
          <SetupSubmit pending={start.isPending} disabled={!mika || overview.isPending} autoFocus>
            {t(($) => $.setup.apps.start)}
          </SetupSubmit>
        </>
      }
    >
      {overview.isError ? (
        <p className="text-body text-muted-foreground">{t(($) => $.setup.apps.unavailable)}</p>
      ) : (
        <>
          <SetupRows>
            {APPS.map((app) => (
              <SetupRow
                key={app.slug}
                icon={<ComposioToolkitLogo slug={app.slug} name={app.name} className="size-5" />}
                name={app.slug === "googlecalendar" ? t(($) => $.setup.apps.calendar_name) : app.name}
                detail={t(($) => $.setup.apps[app.key])}
                action={
                  overview.isPending ? (
                    <Skeleton className="h-7 w-16" />
                  ) : connected.has(app.slug) ? (
                    <span className="inline-flex h-7 items-center gap-1.5 text-label text-success">
                      <CheckCircle2 className="size-4" />
                      {t(($) => $.setup.apps.connected)}
                    </span>
                  ) : (
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      disabled={connect.isPending || start.isPending}
                      onClick={() => connect.mutate(app.slug)}
                    >
                      {t(($) => $.setup.apps.connect)}
                    </Button>
                  )
                }
              />
            ))}
          </SetupRows>
          <SetupHint>{t(($) => $.setup.apps.hint)}</SetupHint>
        </>
      )}
      <SetupError>
        {start.isError
          ? t(($) => $.setup.apps.start_failed)
          : connect.isError && t(($) => $.setup.apps.connect_failed)}
      </SetupError>
    </SetupPanel>
  );
}

/**
 * Lets the teammate read the accounts connected here, and only read: that is
 * the one level at which the server itself refuses changes and sending.
 */
async function shareApps(mika: Agent, overview: AppsOverview, connected: Set<string>, slug: string) {
  const own = overview.agent_apps.filter((app) => app.agent_id === mika.id);
  const added = APPS.filter((app) => connected.has(app.slug) && !own.some((other) => other.toolkit_slug === app.slug));
  if (added.length === 0) return;
  await api.updateAgentApps(
    mika.id,
    {
      apps: [
        ...own.map(({ toolkit_slug, account_scope, level }) => ({ toolkit_slug, account_scope, level })),
        ...added.map((app) => ({ toolkit_slug: app.slug, account_scope: "personal" as const, level: "read" as const })),
      ],
    },
    slug,
  );
}
