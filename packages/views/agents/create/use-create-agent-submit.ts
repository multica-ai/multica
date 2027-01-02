"use client";

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { buildCreateAgentRequest, type AgentDraft } from "@multica/core/agents";
import { api, ApiError } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useModalStore } from "@multica/core/modals";
import { useProjectDraftStore } from "@multica/core/projects";
import { refreshFeaturesOnLockedError } from "@multica/core/billing";
import { useWorkspacePaths } from "@multica/core/paths";
import type { AgentDetail } from "@multica/core/types";
import {
  cacheAgentResponse,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { useNavigation } from "../../navigation";
import { recordRecentLeadAgentId } from "../../projects/components/lead-agent-selector-list";
import {
  CREATE_PROJECT_RETURN_ORIGIN,
  sanitizeReturnPath,
  withSquadParam,
} from "./squad-param";
import { useT } from "../../i18n";
import { usePaidFeatureErrorMessage } from "../../billing";

interface AgentCreateErrors {
  nameError: string | null;
  formError: string | null;
}

export function classifyAgentCreateError(
  error: unknown,
  fallbackMessage: string,
  conflictMessage: string,
): AgentCreateErrors {
  const message =
    error instanceof Error && error.message ? error.message : fallbackMessage;
  return error instanceof ApiError && error.status === 409
    ? { nameError: conflictMessage, formError: null }
    : { nameError: null, formError: message };
}

/**
 * Commits the draft and leaves the creation flow.
 *
 * Deliberately not optimistic: the flow navigates away on success, so the agent
 * has to exist before the destination renders. A failed squad join is reported
 * as a warning instead of failing the create — the agent is already committed
 * at that point and a retry would duplicate it.
 */
export function useCreateAgentSubmit(options: {
  draft: AgentDraft;
  runtimeId: string | null;
  /** Smart-runtime recommended CLI. Sent only when creating with smart runtime. */
  runtimeCli?: string;
  /** Provider of `runtimeId`, so settings it cannot run are not submitted. */
  runtimeProvider?: string;
  squadId: string | null;
  /** Creation-source attribution for the `agent_created` analytics event. */
  template?: string;
  duplicateSource?: AgentDetail | null;
  shareRuntime?: boolean;
  /** Runs after the agent is committed, before navigation. */
  onCreated?: (agent: AgentDetail) => Promise<void> | void;
}) {
  const { t } = useT("agents");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const navigation = useNavigation();
  const qc = useQueryClient();
  const paidFeatureError = usePaidFeatureErrorMessage();

  const [creating, setCreating] = useState(false);
  const [nameError, setNameError] = useState<string | null>(null);
  const [formError, setFormError] = useState<string | null>(null);

  const {
    draft,
    runtimeId,
    runtimeCli,
    runtimeProvider,
    squadId,
    template,
    duplicateSource,
    shareRuntime,
    onCreated,
  } = options;

  const create = async () => {
    // A smart draft carries a recommended CLI instead of a machine, so an
    // empty runtimeId is a valid submission for it — and only for it.
    if ((!runtimeId && shareRuntime !== false) || creating) return;
    setCreating(true);
    setNameError(null);
    setFormError(null);
    try {
      const request = buildCreateAgentRequest({
        draft,
        runtimeId: runtimeId ?? '',
        runtimeCli: shareRuntime === false ? (runtimeCli ?? undefined) : undefined,
        runtimeProvider,
        template,
        duplicateSource,
      });
        if (shareRuntime !== undefined) {
        request.share_runtime = shareRuntime;
      }
      const agent = await api.createAgent(request);
      if (!agent.id) throw new Error(t(($) => $.creation_studio.create_failed));

      if (squadId) {
        try {
          await api.addSquadMember(squadId, {
            member_type: "agent",
            member_id: agent.id,
          });
          await Promise.all([
            qc.invalidateQueries({
              queryKey: [...workspaceKeys.squads(wsId), squadId, "members"],
            }),
            qc.invalidateQueries({
              queryKey: [...workspaceKeys.squads(wsId), squadId],
            }),
          ]);
        } catch (error) {
          toast.warning(
            t(($) => $.create_dialog.squad_join_failed_toast, {
              name: agent.name || draft.name.trim(),
              error: error instanceof Error ? error.message : "unknown error",
            }),
          );
        }
      }

      await onCreated?.(agent);
      cacheAgentResponse(qc, wsId, agent);
      // The create response is authoritative enough to open immediately.
      // Reconcile other list projections in the background instead of making
      // navigation wait on a second network request.
      void qc.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
      // When opened from CreateProjectModal's Lead Agent picker, return straight
      // to the originating modal with the draft preserved and the new agent
      // selected instead of stranding the user on the generic agent done page.
      const returnOrigin = navigation.searchParams?.get("from");
      if (returnOrigin === CREATE_PROJECT_RETURN_ORIGIN) {
        const returnDest =
          sanitizeReturnPath(navigation.searchParams?.get("return_to")) ??
          paths.projects();
        recordRecentLeadAgentId(wsId, agent.id);
        useProjectDraftStore.getState().setDraft({ leadAgentId: agent.id });
        navigation.replace(returnDest);
        useModalStore.getState().open("create-project", { leadAgentId: agent.id });
        return;
      }
      // Replace, not push: back from the done step must not reopen a form
      // whose agent already exists.
      navigation.replace(withSquadParam(paths.newAgentDone(agent.id), squadId));
    } catch (error) {
      const nextErrors = classifyAgentCreateError(
        error,
        t(($) => $.creation_studio.create_failed),
        t(($) => $.creation_studio.name_conflict),
      );
      refreshFeaturesOnLockedError(qc, wsId, error);
      setNameError(nextErrors.nameError);
      setFormError(
        nextErrors.formError === null ? null : paidFeatureError(error, nextErrors.formError),
      );
      setCreating(false);
    }
  };

  return {
    create,
    creating,
    nameError,
    formError,
    clearNameError: () => setNameError(null),
  };
}
