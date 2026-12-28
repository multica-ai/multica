"use client";

import { Checkbox } from "@multica/ui/components/ui/checkbox";
import { Button } from "@multica/ui/components/ui/button";
import { toast } from "sonner";
import { useLayoutEffect, useRef, useState } from "react";
import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import { api, ApiError } from "@multica/core/api";
import {
  applyDraftRuntimeChange,
  buildCreateAgentRequest,
  EMPTY_AGENT_DRAFT,
  type AgentDraft,
} from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import { paths as routes, useWorkspacePaths } from "@multica/core/paths";
import { runtimeModelsOptions } from "@multica/core/runtimes";
import { agentListOptions, workspaceKeys, workspaceListOptions } from "@multica/core/workspace/queries";
import { useT } from "../../i18n";
import { useBackOrReplace, useNavigation } from "../../navigation";
import { AgentConfigurationPanel } from "./agent-configuration-panel";
import { CreateAgentFooter } from "./create-agent-footer";
import { AgentCreateShell } from "./create-shell";
import { useCreateAgentForm } from "./use-create-agent-form";
import { classifyAgentCreateError } from "./use-create-agent-submit";

// Detached desktop tabs unmount. Never put source text in serialized tab
// mementos, local storage, or a workspace-wide manual creation draft.
const drafts = new WeakMap<object, { owner: string; version: string; draft: AgentDraft }>();

interface CopyProps {
  source: string;
  agentId: string;
}

type Preview = Awaited<ReturnType<typeof api.previewAgentCopy>>;

export function WorkspaceCopyPage({ source, agentId }: CopyProps) {
  const { t } = useT("agents");
  const target = useWorkspaceId();
  const user = useAuthStore((state) => state.user?.id);
  const owner = JSON.stringify([user, target, source, agentId]);
  const pending = useIsMutating({ mutationKey: ["copy-agent", owner] }) > 0;
  const paths = useWorkspacePaths();
  const back = useBackOrReplace();
  const { data: workspaces = [] } = useQuery(workspaceListOptions());
  const preview = useQuery({
    queryKey: ["agent-copy", target, user, source, agentId],
    queryFn: () => api.previewAgentCopy(source, agentId, target),
    enabled: !!target,
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
  });
  const [attempt, setAttempt] = useState(0);
  const restart = async () => {
    const result = await preview.refetch();
    if (!result.isSuccess) return;
    if (navigation.pageSession) drafts.delete(navigation.pageSession);
    setAttempt((value) => value + 1);
  };
  const origin = workspaces.find((ws) => ws.id === source);
  const navigation = useNavigation();
  const leave = () => {
    if (pending || navigation.isCurrentPage?.() === false) return;
    if (navigation.pageSession) drafts.delete(navigation.pageSession);
    navigation.finishPageSession?.(paths.agents(), { dismiss: true });
    if (origin) navigation.replace(routes.workspace(origin.slug).agents());
    else if (!navigation.finishPageSession) back(paths.agents());
  };
  const workspaceName = (id: string) => workspaces.find((ws) => ws.id === id)?.name ?? id;

  return (
    <AgentCreateShell
      title={t(($) => $.workspace_copy.action)}
      step={workspaceName(source) + " → " + workspaceName(target)}
      onClose={leave}
      closeDisabled={pending}
    >
      {preview.isError ? (
        <p role="alert" className="p-5 text-body text-destructive">{preview.error.message}</p>
      ) : preview.data ? (
        <CopyForm key={owner + attempt} restart={restart} refreshing={preview.isFetching} owner={owner} pending={pending} source={source} agentId={agentId}
          preview={preview.data} leave={leave} />
      ) : (
        <p role="status" className="p-5 text-body">{t(($) => $.creation_studio.runtime_loading)}</p>
      )}
    </AgentCreateShell>
  );
}

// Keep the source text out of persisted manual drafts. This form is mounted
// only after the server has authorized both workspaces.
function CopyForm({ source, agentId, preview, leave, owner, pending, restart, refreshing }: CopyProps & {
  pending: boolean;
  owner: string;
  preview: Preview;
  restart: () => void;
  refreshing: boolean;
  leave: () => void;
}) {
  const { t } = useT("agents");
  const target = useWorkspaceId();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const qc = useQueryClient();
  const { t: tSkills } = useT("skills");
  const { t: tCommon } = useT("common");
  const session = navigation.pageSession;
  const [saved] = useState(() => session && drafts.get(session));
  const [version] = useState(() => saved?.owner === owner ? saved.version : preview.source_version);
  const [stale, setStale] = useState(false);
  const active = useRef(false);
  useLayoutEffect(() => {
    active.current = true;
    return () => { active.current = false; };
  }, []);
  const form = useCreateAgentForm({
    runtimeSeed: { ready: true, runtimeId: "", fallbackToFirstUsable: false },
    initialDraft: saved?.owner === owner ? saved.draft : {
      ...EMPTY_AGENT_DRAFT,
      name: preview.name,
      description: preview.description,
      instructions: preview.instructions,
      conversationStarters: preview.conversation_starters,
      avatarUrl: preview.avatar_url ?? null,
    },
  });
  useLayoutEffect(() => {
    if (session) drafts.set(session, { owner, version, draft: form.draft });
  }, [session, owner, version, form.draft]);

  const [nameError, setNameError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);
  const runtime = form.selectedRuntime;
  const { data: agents = [] } = useQuery(agentListOptions(target));
  const draftName = form.draft.name.trim();
  const conflict = agents.some((agent) => !agent.archived_at && agent.name === draftName);
  const catalog = useQuery(runtimeModelsOptions(
    preview.model && runtime?.status === "online" && runtime.provider !== "qoder_cloud" ? runtime.id : null,
  ));
  const matchingModel = catalog.data?.models.find((item) => item.id === preview.model);
  const qoder = runtime?.provider === "qoder_cloud";
  const skillMatches = preview.skill_names.map((name) => {
    const matches = form.workspaceSkills.filter((skill) => skill.name === name);
    return { name, skill: matches.length === 1 ? matches[0] : undefined };
  });
  const matchedIds = skillMatches.flatMap(({ skill }) => skill ? [skill.id] : []);
  const selectedMatches = matchedIds.filter((id) => form.draft.skillIds.has(id)).length;
  const allMatchedSelected = selectedMatches === matchedIds.length;

  function setSkillsSelected(ids: string[], selected: boolean) {
    form.setDraft((draft) => {
      const skillIds = new Set(draft.skillIds);
      for (const id of ids) {
        if (selected) skillIds.add(id);
        else skillIds.delete(id);
      }
      return { ...draft, skillIds };
    });
  }

  const needsSkills = !qoder && (preview.skill_names.length > 0 || form.draft.skillIds.size > 0);
  const canCreate = (!needsSkills || form.skillsLoaded) && !conflict && !nameError && form.draftReady && !!draftName && runtime?.status === "online";
  const submit = useMutation({
    mutationKey: ["copy-agent", owner],
    mutationFn: () => api.copyAgentToWorkspace(source, agentId, target, {
      source_version: version,
      ...buildCreateAgentRequest({
        draft: form.draft, runtimeId: form.draft.runtimeId, runtimeProvider: runtime?.provider,
      }),
    }),
    onSuccess: (agent) => {
      void qc.invalidateQueries({ queryKey: workspaceKeys.agents(target) });
      if (session) drafts.delete(session);
      const current = active.current && (navigation.isCurrentPage?.() ?? true);
      const done = paths.newAgentDone(agent.id);
      if (navigation.finishPageSession) navigation.finishPageSession(done);
      else if (current) navigation.replace(done);
      if (!current) {
        toast.success(t(($) => $.creation_studio.done.title, { name: form.draft.name }));
      }
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 412) {
        if (active.current) setStale(true);
        if (!active.current || navigation.isCurrentPage?.() === false) toast.error(t(($) => $.workspace_copy.changed));
        return;
      }
      const errors = classifyAgentCreateError(error, t(($) => $.creation_studio.create_failed),
        t(($) => $.creation_studio.name_conflict));
      if (!errors.nameError) {
        // A lost response may still have committed the copy. Refresh names
        // before the next attempt; the unique constraint is authoritative.
        void qc.invalidateQueries({ queryKey: workspaceKeys.agents(target) });
      }
      if (!active.current || navigation.isCurrentPage?.() === false) {
        toast.error(errors.nameError ?? errors.formError ?? t(($) => $.creation_studio.create_failed));
        return;
      }
      setNameError(errors.nameError);
      setFormError(errors.formError);
    },
    retry: false,
  });

  if (stale || version !== preview.source_version) {
    return (
      <div className="space-y-3 p-5">
        <p role="alert">{t(($) => $.workspace_copy.changed)}</p>
        <Button disabled={refreshing || pending} onClick={restart}>{t(($) => $.workspace_copy.restart)}</Button>
      </div>
    );
  }

  return (
    <>
      <div inert={pending} className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-4xl px-5 py-8 sm:px-8">
          <div className="mb-5 space-y-2 rounded-lg border border-warning/30 bg-warning/5 px-4 py-3 text-body">
            <p>{t(($) => $.workspace_copy.notice)}</p>
            <p>{t(($) => $.inspector.prop_concurrency)} · {preview.max_concurrent_tasks}</p>
            {preview.tool_details_visibility === "restricted" && (
              <p>{t(($) => $.access.restrict_tool_details_label)} · {t(($) => $.access.restrict_tool_details_desc)}</p>
            )}
            {preview.model && !qoder && (
              <label className="flex items-center gap-2">
                {matchingModel && (
                  <Checkbox checked={form.draft.model === preview.model}
                    onCheckedChange={(checked) => form.setDraft((draft) => ({
                      ...draft,
                      model: checked ? preview.model : "",
                      thinkingLevel: checked && matchingModel.thinking?.supported_levels.some(
                        (level) => level.value === preview.thinking_level,
                      ) ? preview.thinking_level : "",
                      serviceTier: checked && matchingModel.service_tiers?.some(
                        (tier) => tier.id === preview.service_tier,
                      ) ? preview.service_tier : "",
                    }))}
                  />
                )}
                {t(($) => $.workspace_copy.model)} {preview.model}
              </label>
            )}
            {form.runtimesSettled && !form.usableRuntimes.length && (
              <p role="alert">{t(($) => $.workspace_copy.unavailable)}</p>
            )}
            {qoder && (
              <p role="status">
                {t(($) => $.workspace_copy.qoder)}
                {" "}{form.workspaceSkills.filter((skill) => form.draft.skillIds.has(skill.id))
                  .map((skill) => skill.name).join(", ")}
              </p>
            )}
            {needsSkills && !form.skillsLoaded && (
              form.skillsFailed ? (
                <div role="alert">
                  {tSkills(($) => $.page.list_error.title)}
                  <Button type="button" variant="outline" size="sm" onClick={form.retrySkills}>
                    {tSkills(($) => $.page.list_error.retry)}
                  </Button>
                </div>
              ) : <p role="status">{tCommon(($) => $.loading)}</p>
            )}
            {preview.skill_names.length > 0 && !qoder && form.skillsLoaded && (
              <>
                <p>{t(($) => $.workspace_copy.skills)}</p>
                <div className="flex flex-wrap items-center gap-2">
                  <span role="status">
                    {t(($) => $.workspace_copy.skill_summary, {
                      matched: matchedIds.length,
                      total: skillMatches.length,
                      unmatched: skillMatches.length - matchedIds.length,
                      selected: selectedMatches,
                    })}
                  </span>
                  {matchedIds.length > 0 && (
                    <Button type="button" variant="outline" size="sm"
                      onClick={() => setSkillsSelected(matchedIds, !allMatchedSelected)}>
                      {allMatchedSelected
                        ? t(($) => $.workspace_copy.clear_matches)
                        : t(($) => $.workspace_copy.select_matches)}
                    </Button>
                  )}
                </div>
                {skillMatches.map(({ name, skill }) => {
                  if (!skill) return <p key={name}>{name} · {t(($) => $.workspace_copy.unmatched)}</p>;
                  return (
                    <label key={name} className="flex items-center gap-2">
                      <Checkbox checked={form.draft.skillIds.has(skill.id)}
                        onCheckedChange={(checked) => setSkillsSelected([skill.id], checked === true)} />
                      {name}
                    </label>
                  );
                })}
              </>
            )}
          </div>
          <AgentConfigurationPanel
            draft={form.draft}
            onChange={form.setDraft}
            runtimes={form.usableRuntimes}
            runtimesLoading={form.runtimesLoading}
            members={form.members}
            currentUserId={form.currentUserId}
            nameError={conflict ? t(($) => $.creation_studio.name_conflict) : nameError}
            onNameChange={(name) => {
              setNameError(null);
              form.setDraft((draft) => ({ ...draft, name }));
            }}
            onRuntimeSelect={(id) => form.setDraft((draft) => applyDraftRuntimeChange(draft, id))}
          />
        </div>
      </div>
      <CreateAgentFooter
        canCreate={canCreate && !pending}
        creating={pending}
        squad={false}
        error={formError}
        onCreate={() => {
          if (canCreate && !pending && !qc.isMutating({ mutationKey: ["copy-agent", owner] })) {
            setFormError(null);
            submit.mutate();
          }
        }}
        onCancel={leave}
      />
    </>
  );
}
