"use client";

import { useEffect, useRef, useState } from "react";
import { Loader2, PencilLine } from "@multica/ui/icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "@multica/core/api";
import {
  EMPTY_AGENT_DRAFT,
  agentBuilderSessionKeys,
  restrictedSkillsLeftOut,
  toStoredAgentDraft,
  type AgentDraft,
  type StoredAgentDraft,
} from "@multica/core/agents";
import { useWorkspaceId } from "@multica/core/hooks";
import { useModalStore } from "@multica/core/modals";
import { usePaidFeatureAccess } from "@multica/core/billing";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  runtimeDisplayLabel,
  userRuntimePreferenceOptions,
} from "@multica/core/runtimes";
import type { RuntimeDevice } from "@multica/core/types";
import { agentDetailOptions } from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useBackOrReplace, useNavigation } from "../../navigation";
import { useT } from "../../i18n";
import { ProviderLogo } from "../../runtimes/components/provider-logo";
import { splitRuntimeName } from "../../runtimes/components/runtime-machines";
import { AgentConfigurationPanel } from "./agent-configuration-panel";
import { CreateAgentFooter } from "./create-agent-footer";
import { AgentCreateChip, AgentCreateShell } from "./create-shell";
import {
  applyRuntimePreferencePatch,
  buildRuntimePreferenceDraftPatch,
} from "./runtime-preference-seed";
import { useRuntimeStrategy } from "./use-runtime-strategy";
import {
  CREATE_PROJECT_RETURN_ORIGIN,
  createPathWithParams,
  sanitizeReturnPath,
} from "./squad-param";
import { useCreateAgentForm } from "./use-create-agent-form";
import { useCreateAgentSubmit } from "./use-create-agent-submit";
import { useDuplicateDraftSeed } from "./use-duplicate-draft-seed";
import {
  clearManualDraftForOwner,
  useManualDraftSync,
} from "./use-manual-draft-sync";

const TRACKED_PREFERENCE_FIELDS: ReadonlyArray<keyof AgentDraft> = [
  "runtimeId",
  "model",
  "thinkingLevel",
  "serviceTier",
  "maxConcurrentTasks",
];

/**
 * Step 2 of agent creation: configure an agent on the runtime chosen in step 1
 * (`?runtime=`).
 *
 * `?duplicate=<id>` seeds the same form from an existing agent instead of
 * starting empty — the two share one route because after seeding they are the
 * same screen with the same submit path. A duplicate skips step 1 and keeps the
 * inline runtime picker, since its runtime comes from the source agent.
 */
export function ManualCreateAgentPage() {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const backOrReplace = useBackOrReplace();
  const duplicateId = navigation.searchParams.get("duplicate");
  const squadId = navigation.searchParams.get("squad");
  const fromParam = navigation.searchParams.get("from");
  const returnToParam = sanitizeReturnPath(navigation.searchParams.get("return_to"));
  const runtimeParam = duplicateId ? null : navigation.searchParams.get("runtime");
  // Step 1's "continue without a machine" entry: a smart runtime agent picks a
  // recommended CLI in step 2, so it arrives without a runtime to seed.
  const smartEntry = navigation.searchParams.get("strategy") === "smart";
  // On desktop the location is the tab's URL, and it moves to the done page
  // while this route is still mounted. Its missing `?runtime=` is not a
  // skipped step 1; redirecting on it threw the user back there.
  const onThisRoute = navigation.pathname === paths.newAgentManual();
  const needsRuntime = onThisRoute && !duplicateId && !runtimeParam && !smartEntry;

  useEffect(() => {
    if (needsRuntime) {
      navigation.replace(
        createPathWithParams(paths.newAgent(), {
          squad: squadId,
          from: fromParam,
          returnTo: returnToParam,
        }),
      );
    }
  }, [needsRuntime, navigation, paths, squadId, fromParam, returnToParam]);

  // A copy starts from the agent itself: its row in the agent list has no
  // instructions. Disabled when this is not a duplicate.
  const duplicateQuery = useQuery(agentDetailOptions(wsId, duplicateId ?? ""));
  const duplicateAgent = duplicateQuery.data ?? null;
  const runtimeStrategy = useRuntimeStrategy(duplicateAgent);
  const smartDraft = runtimeStrategy.shareRuntime === false;
  // A machine-less member picks a bare recommended CLI; it lives beside the
  // form because the draft's runtime fields stay machine-shaped.
  const [recommendedCli, setRecommendedCli] = useState("");
  const form = useCreateAgentForm({
    runtimeSeed: { ready: !needsRuntime, runtimeId: runtimeParam ?? "" },
    runtimeOptional: smartDraft,
  });

  // A new agent has no member list yet, so a locked plan is "unavailable".
  const invocationMembers = usePaidFeatureAccess(wsId, "agent_invocation_members", {
    hasExistingConfig: false,
  });

  // True when a duplicate had to fall back to another runtime, which drops the
  // source's model / thinking / speed. The notice explains the empty fields.
  const [duplicateRuntimeReset, setDuplicateRuntimeReset] = useState(false);
  // A duplicate seeds asynchronously (it waits for the runtime query). Saving
  // before that lands would persist the empty form the seed is about to
  // replace, and restoring before it would be undone a tick later.
  const [duplicateSeeded, setDuplicateSeeded] = useState(false);

  useDuplicateDraftSeed({
    // Seeding happens once. A copy kept from an earlier visit may predate an
    // edit made since, so wait for its refetch rather than seed from it.
    source: duplicateQuery.isFetching ? null : duplicateAgent,
    // `buildDuplicateDraft` decides whether the copy can stay on the source
    // runtime by looking it up in this list. An error is a decidable answer
    // (the runtime cannot be confirmed, so the fallback is right); a pending
    // query is not.
    runtimesSettled: form.runtimesSettled,
    runtimes: form.runtimes,
    currentUserId: form.currentUserId,
    fallbackRuntimeId: form.usableRuntimes[0]?.id ?? "",
    nameSuffix: t(($) => $.create_dialog.duplicate_copy_suffix),
    canAddInvocationMembers: invocationMembers.isPending ? null : invocationMembers.canAdd,
    onSeed: (duplicated, runtimeReset) => {
      // Only the forced fallback gets the notice; a later manual runtime switch
      // is the user's own doing and needs no explanation.
      setDuplicateRuntimeReset(runtimeReset);
      form.setDraft(duplicated);
      setDuplicateSeeded(true);
    },
  });

  // What #6287 reported: the desktop shell mounts only the active tab, so
  // coming back from another tab is a remount and everything typed was gone.
  const prefEnabled = !!wsId && !duplicateId;
  const prefQuery = useQuery({
    ...userRuntimePreferenceOptions(wsId),
    enabled: prefEnabled,
  });
  const prefSettled = !prefEnabled || prefQuery.isSuccess || prefQuery.isError;
  const [prefSeeded, setPrefSeeded] = useState(!prefEnabled);
  const [prefBaseline, setPrefBaseline] = useState<StoredAgentDraft | null>(null);
  const touchedFieldsRef = useRef<Set<keyof AgentDraft>>(new Set());
  const prefSeedAppliedRef = useRef(false);

  const manualDraftSync = useManualDraftSync({
    duplicateId,
    draft: form.draft,
    setDraft: form.setDraft,
    ready: !duplicateId || duplicateSeeded,
    saveReady: !prefEnabled || prefSeeded,
    baselineDraft: prefBaseline,
    runtimeId: runtimeParam,
  });
  const manualDraftRestored = manualDraftSync?.restored ?? true;
  const restoredFromManualDraft = manualDraftSync?.restoredFromStorage ?? false;
  const {
    setDraft: setFormDraft,
    runtimes: formRuntimes,
    runtimesSettled: formRuntimesSettled,
    currentUserId: formCurrentUserId,
  } = form;
  const formRuntimeId = form.draft.runtimeId;

  useEffect(() => {
    if (
      !prefEnabled ||
      prefSeedAppliedRef.current ||
      !manualDraftRestored ||
      !formRuntimesSettled ||
      !prefSettled
    ) {
      return;
    }
    if (!restoredFromManualDraft && runtimeParam && !formRuntimeId) {
      return;
    }
    prefSeedAppliedRef.current = true;
    if (restoredFromManualDraft) {
      setPrefSeeded(true);
      return;
    }
    const activeRuntimeId = formRuntimeId || runtimeParam || "";
    const patch = buildRuntimePreferenceDraftPatch({
      pref: prefQuery.data,
      runtimeId: activeRuntimeId,
      runtimes: formRuntimes,
      currentUserId: formCurrentUserId,
    });
    if (patch) {
      setPrefBaseline(
        toStoredAgentDraft(
          { ...EMPTY_AGENT_DRAFT, runtimeId: activeRuntimeId, ...patch },
          null,
        ),
      );
      setFormDraft((current) =>
        applyRuntimePreferencePatch(current, patch, touchedFieldsRef.current),
      );
    }
    setPrefSeeded(true);
  }, [
    prefEnabled,
    manualDraftRestored,
    restoredFromManualDraft,
    formRuntimesSettled,
    prefSettled,
    runtimeParam,
    formRuntimeId,
    prefQuery.data,
    formRuntimes,
    formCurrentUserId,
    setFormDraft,
  ]);

  const handleUserDraftChange = (next: AgentDraft) => {
    for (const field of TRACKED_PREFERENCE_FIELDS) {
      if (field === "runtimeId" && form.draft.runtimeId === "") continue;
      if (next[field] !== form.draft[field]) {
        touchedFieldsRef.current.add(field);
      }
    }
    form.setDraft(next);
  };

  const submit = useCreateAgentSubmit({
    draft: form.draft,
    runtimeId: form.selectedRuntime?.id ?? null,
    runtimeCli: form.selectedRuntime?.provider ?? recommendedCli,
    runtimeProvider: form.selectedRuntime?.provider ?? recommendedCli,
    squadId,
    duplicateSource: duplicateAgent,
    shareRuntime: runtimeStrategy.shareRuntime,
    // The work is committed; leaving it stored would hand the finished agent's
    // fields to whoever opens this form next. Only this flow's slot — another
    // half-finished copy is still someone's unfinished work.
    onCreated: () => clearManualDraftForOwner(duplicateId),
  });

  const changeRuntime = () =>
    navigation.replace(
      createPathWithParams(paths.newAgent(), {
        squad: squadId,
        runtime: form.draft.runtimeId || runtimeParam,
        from: fromParam,
        returnTo: returnToParam,
      }),
    );

  // A duplicate arrives from the agents list, so going back returns there.
  // Behind step 2 is step 1, so leaving the flow has to go forward to where it
  // was opened from instead.
  const leave = () => {
    if (fromParam === CREATE_PROJECT_RETURN_ORIGIN) {
      navigation.replace(returnToParam ?? paths.projects());
      useModalStore.getState().open("create-project");
      return;
    }
    if (duplicateId) {
      backOrReplace(paths.agents());
      return;
    }
    navigation.push(squadId ? paths.squadDetail(squadId) : paths.agents());
  };

  // Hands the current draft to a builder conversation on the same runtime.
  const [startingAi, setStartingAi] = useState(false);
  const [aiError, setAiError] = useState<string | null>(null);
  const runtime = form.selectedRuntime;
  const canAskAi =
    !!runtime && runtime.runtime_mode !== "cloud" && runtime.status === "online";
  const askAi = async () => {
    if (!runtime) return;
    setStartingAi(true);
    setAiError(null);
    try {
      const session = await api.createAgentBuilderSession({
        runtime_id: runtime.id,
        model: form.draft.model.trim() || undefined,
      });
      if (!session.session_id) {
        throw new Error(t(($) => $.creation_studio.builder.start_failed));
      }
      await api.saveAgentBuilderDraft(
        session.session_id,
        toStoredAgentDraft(form.draft, null, null),
      );
      void qc.invalidateQueries({ queryKey: agentBuilderSessionKeys.list(wsId) });
      navigation.replace(
        createPathWithParams(paths.newAgentAiSession(session.session_id), {
          squad: squadId,
          runtime: runtime.id,
          from: fromParam,
          returnTo: returnToParam,
        }),
      );
    } catch (err) {
      setAiError(
        err instanceof Error
          ? err.message
          : t(($) => $.creation_studio.builder.start_failed),
      );
      setStartingAi(false);
    }
  };

  const canCreate =
    form.draft.name.trim().length > 0 && form.draftReady && !submit.creating;

  if (needsRuntime) return null;

  return (
    <AgentCreateShell
      title={
        duplicateAgent
          ? t(($) => $.creation_studio.duplicate_title, {
              name: duplicateAgent.name,
            })
          : squadId
            ? t(($) => $.creation_studio.squad_title)
            : t(($) => $.creation_studio.title)
      }
      step={t(($) => $.creation_studio.steps.configure)}
      stepIndex={duplicateId ? undefined : 2}
      onClose={leave}
      chips={
        duplicateId && form.selectedRuntime ? (
          <AgentCreateChip>
            {runtimeDisplayLabel(form.selectedRuntime)}
          </AgentCreateChip>
        ) : undefined
      }
    >
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto w-full max-w-4xl px-5 py-8 sm:px-8">
          {duplicateAgent && (
            <div className="mb-5 rounded-lg border border-warning/30 bg-warning/5 px-4 py-3 text-body">
              {t(($) => $.creation_studio.duplicate_env_notice)}
            </div>
          )}
          {duplicateAgent && restrictedSkillsLeftOut(duplicateAgent) > 0 && (
            <div className="mb-5 rounded-lg border border-warning/30 bg-warning/5 px-4 py-3 text-body">
              {t(($) => $.creation_studio.duplicate_restricted_skills_notice, {
                count: restrictedSkillsLeftOut(duplicateAgent),
              })}
            </div>
          )}
          {duplicateRuntimeReset && (
            <div className="mb-5 rounded-lg border border-warning/30 bg-warning/5 px-4 py-3 text-body">
              {t(($) => $.creation_studio.duplicate_runtime_reset_notice)}
            </div>
          )}
          {!duplicateId ? (
            <div className="mb-6 flex flex-wrap items-center justify-between gap-3">
              <h2 className="min-w-0 text-title font-semibold tracking-tight">
                {t(($) => $.creation_studio.configure_title)}
              </h2>
              {canAskAi ? (
                <div className="flex flex-col items-end gap-1">
                  <Button
                    variant="outline"
                    disabled={startingAi}
                    onClick={() => void askAi()}
                  >
                    {startingAi ? (
                      <Loader2 aria-hidden="true" className="size-3.5 animate-spin motion-reduce:animate-none" />
                    ) : (
                      <PencilLine aria-hidden="true" className="size-3.5" />
                    )}
                    {t(($) => $.creation_studio.ask_ai)}
                  </Button>
                  {aiError ? (
                    <p role="alert" className="text-caption text-destructive">
                      {aiError}
                    </p>
                  ) : null}
                </div>
              ) : null}
            </div>
          ) : null}
          <AgentConfigurationPanel
            draft={form.draft}
            onChange={handleUserDraftChange}
            onAutomaticChange={form.setDraft}
            runtimes={form.runtimes}
            runtimesLoading={form.runtimesLoading}
            members={form.members}
            currentUserId={form.currentUserId}
            nameError={submit.nameError}
            onNameChange={(name) => {
              submit.clearNameError();
              touchedFieldsRef.current.add("name");
              form.setDraft((current) => ({ ...current, name }));
            }}
            shareRuntime={runtimeStrategy.shareRuntime}
            onShareRuntimeChange={
              runtimeStrategy.setShareRuntime
            }
            onRecommendedCliSelect={setRecommendedCli}
            runtimeSummary={
              duplicateId ? undefined : (
                // Under the smart runtime policy the panel
                // must render the Recommended runtime CLI picker, so the
                // machine summary card is withheld there entirely. Under the
                // fixed policy it only appears once a machine is explicitly
                // chosen (two-step flow handoff or the policy switch); with
                // nothing chosen yet the inline picker stays available.
                !runtimeStrategy.shareRuntime
                  ? undefined
                  : form.draft.runtimeId
                    ? (
                      <RuntimeSummaryCard
                        runtime={runtime}
                        loading={form.runtimesLoading}
                        onChange={changeRuntime}
                      />
                    )
                    : undefined
              )
            }
          />
        </div>
      </div>
      <CreateAgentFooter
        stepIndex={duplicateId ? undefined : 2}
        canCreate={canCreate}
        creating={submit.creating}
        squad={!!squadId}
        error={submit.formError}
        onCreate={() => void submit.create()}
        onCancel={leave}
      />
    </AgentCreateShell>
  );
}

function RuntimeSummaryCard({
  runtime,
  loading,
  onChange,
}: {
  runtime: RuntimeDevice | null;
  loading: boolean;
  onChange: () => void;
}) {
  const { t } = useT("agents");
  const online = runtime?.status === "online";
  const where = !runtime
    ? ""
    : runtime.runtime_mode === "cloud"
      ? t(($) => $.creation_studio.runtime_step.groups.cloud)
      : splitRuntimeName(runtime.name).hostname ?? runtime.device_info;
  return (
    <div>
      <p className="mb-1.5 text-label font-medium">
        {t(($) => $.creation_studio.runtime_label)}
      </p>
      <div className="flex min-h-10 items-center gap-2 rounded-lg border bg-muted/30 px-3 py-2">
        {runtime ? (
          <>
            <ProviderLogo provider={runtime.provider} className="size-4 shrink-0" />
            <span className="min-w-0 flex-1">
              <span className="block truncate text-label font-medium">
                {runtimeDisplayLabel(runtime)}
              </span>
              <span className="flex items-center gap-1.5 truncate text-caption text-muted-foreground">
                <span
                  aria-hidden="true"
                  className={cn(
                    "size-1.5 shrink-0 rounded-full",
                    online ? "bg-success" : "bg-muted-foreground/40",
                  )}
                />
                {where}
              </span>
            </span>
          </>
        ) : (
          <span className="flex-1 text-label text-muted-foreground">
            {loading
              ? t(($) => $.creation_studio.runtime_loading)
              : t(($) => $.creation_studio.runtime_missing)}
          </span>
        )}
        <Button variant="ghost" size="sm" onClick={onChange}>
          {t(($) => $.creation_studio.change_runtime)}
        </Button>
      </div>
    </div>
  );
}
