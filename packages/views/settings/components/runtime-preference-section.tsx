"use client";

import { useRef, useState } from "react";
import { AlertCircle, Loader2 } from "@multica/ui/icons";
import { toast } from "sonner";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  AgentRuntime,
  UpdateUserRuntimePreferenceRequest,
  UserRuntimePreference,
} from "@multica/core/types";
import { AGENT_MAX_CONCURRENT_TASKS_DEFAULT } from "@multica/core/agents";
import { api } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useCurrentWorkspace } from "@multica/core/paths";
import {
  runtimeKeys,
  runtimeListOptions,
  runtimeModelsOptions,
  userRuntimePreferenceOptions,
} from "@multica/core/runtimes";
import {
  memberListOptions,
  workspaceKeys,
} from "@multica/core/workspace/queries";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import { useT } from "../../i18n";
import { ConcurrencySettingField } from "../../agents/components/inspector/concurrency-setting-field";
import {
  buildModelChangeUpdate,
  type ModelCatalog,
} from "../../agents/components/inspector/model-change-cleanup";
import { ModelPicker } from "../../agents/components/inspector/model-picker";
import { RuntimePicker } from "../../agents/components/inspector/runtime-picker";
import { ServiceTierSettingField } from "../../agents/components/inspector/service-tier-setting-field";
import { ThinkingSettingField } from "../../agents/components/inspector/thinking-prop-row";
import {
  runtimeConfigResolutionStatusFromError,
  runtimeConfigResolutionStatusLabel,
} from "../../agents/runtime-config-resolution";
import {
  SettingsCard,
  SettingsRow,
  SettingsSection,
} from "./settings-layout";

/**
 * Workspace-scoped per-user preferred runtime configuration for smart-runtime
 * agents (`share_runtime === false`).
 */
export function RuntimePreferenceSection() {
  const { t } = useT("settings");
  const { t: ta } = useT("agents");
  const wsId = useCurrentWorkspace()?.id ?? "";
  const currentUserId = useAuthStore((s) => s.user?.id ?? null);
  const queryClient = useQueryClient();

  const prefQuery = useQuery({
    ...userRuntimePreferenceOptions(wsId),
    enabled: !!wsId,
  });
  const { data: runtimes = [] } = useQuery({
    ...runtimeListOptions(wsId),
    enabled: !!wsId,
  });
  const { data: members = [] } = useQuery({
    ...memberListOptions(wsId),
    enabled: !!wsId,
  });

  const [saving, setSaving] = useState(false);
  const inFlightCountRef = useRef(0);
  const mutationQueueRef = useRef<Promise<void>>(Promise.resolve());

  const pref = prefQuery.data ?? null;

  const selectableRuntimes: AgentRuntime[] = currentUserId
    ? runtimes.filter(
        (r) => r.owner_id === currentUserId && r.provider !== "qoder_cloud",
      )
    : [];

  const currentRuntime = pref?.runtime_id
    ? (selectableRuntimes.find((r) => r.id === pref.runtime_id) ?? null)
    : null;

  const canDiscoverRuntimeModels =
    !!wsId && !!currentRuntime && currentRuntime.status === "online";

  const modelsQuery = useQuery(
    runtimeModelsOptions(canDiscoverRuntimeModels ? currentRuntime.id : null),
  );

  if (!wsId) {
    return null;
  }

  const modelCatalog: ModelCatalog = modelsQuery.isSuccess
    ? modelsQuery.data.supported
      ? modelsQuery.data.models
      : []
    : null;

  const resolutionMessage =
    pref && pref.resolution_status !== "ready"
      ? pref.resolution_status === "model_unavailable" && pref.model.trim()
        ? t(($) => $.preferences.runtime.model_unavailable_named, {
            model: pref.model.trim(),
          })
        : runtimeConfigResolutionStatusLabel(pref.resolution_status, ta)
      : null;

  const canEdit = !!pref?.editable && selectableRuntimes.length > 0;

  const syncAfterMutation = (next: UserRuntimePreference) => {
    queryClient.setQueryData(runtimeKeys.preference(wsId), next);
    queryClient.invalidateQueries({ queryKey: workspaceKeys.agents(wsId) });
    queryClient.invalidateQueries({ queryKey: ["agents"] });
    queryClient.invalidateQueries({ queryKey: workspaceKeys.squads(wsId) });
    queryClient.invalidateQueries({
      queryKey: ["workspaces", wsId, "agent-runtime-config"],
    });
  };

  const enqueueMutation = <T,>(task: () => Promise<T>): Promise<T> => {
    inFlightCountRef.current += 1;
    setSaving(true);
    const next = mutationQueueRef.current.catch(() => undefined).then(task);
    mutationQueueRef.current = next.then(
      () => undefined,
      () => undefined,
    );
    return next.finally(() => {
      inFlightCountRef.current = Math.max(0, inFlightCountRef.current - 1);
      setSaving(inFlightCountRef.current > 0);
    });
  };

  const saveFailedMessage = (failure: unknown, attemptedModel?: string) => {
    const status = runtimeConfigResolutionStatusFromError(failure);
    if (status && status !== "ready") {
      if (status === "model_unavailable" && attemptedModel?.trim()) {
        return t(($) => $.preferences.runtime.model_unavailable_named, {
          model: attemptedModel.trim(),
        });
      }
      return runtimeConfigResolutionStatusLabel(status, ta);
    }
    return failure instanceof Error
      ? failure.message
      : t(($) => $.preferences.runtime.save_failed_toast);
  };

  const savePreference = (
    patch: UpdateUserRuntimePreferenceRequest,
  ): Promise<boolean> => {
    if (!pref) return Promise.resolve(false);
    return enqueueMutation(async () => {
      const currentPref =
        queryClient.getQueryData<UserRuntimePreference>(
          runtimeKeys.preference(wsId),
        ) ?? pref;
      try {
        const updated = await api.updateUserRuntimePreference(patch);
        syncAfterMutation(updated);
        toast.success(t(($) => $.preferences.runtime.saved_toast));
        return true;
      } catch (err) {
        if (
          patch.model === undefined &&
          currentPref.model !== "" &&
          runtimeConfigResolutionStatusFromError(err) === "model_unavailable"
        ) {
          try {
            const fallback = await api.updateUserRuntimePreference({
              ...patch,
              model: "",
              thinking_level: patch.thinking_level ?? "",
              service_tier: patch.service_tier ?? "",
            });
            syncAfterMutation(fallback);
            toast.warning(
              ta(($) => $.runtime_config.template_model_reset_toast, {
                model: currentPref.model,
              }),
            );
            return true;
          } catch (retryErr) {
            toast.error(saveFailedMessage(retryErr));
            return false;
          }
        }
        toast.error(saveFailedMessage(err, patch.model));
        return false;
      }
    });
  };

  const changeRuntime = async (runtimeId: string) => {
    await savePreference({ runtime_id: runtimeId });
  };

  const resetPreference = () => {
    return enqueueMutation(async () => {
      try {
        const reset = await api.resetUserRuntimePreference();
        syncAfterMutation(reset);
        toast.success(t(($) => $.preferences.runtime.reset_toast));
      } catch (err) {
        toast.error(
          err instanceof Error
            ? err.message
            : t(($) => $.preferences.runtime.reset_failed_toast),
        );
      }
    });
  };

  return (
    <SettingsSection
      title={t(($) => $.preferences.runtime_title)}
      description={t(($) => $.preferences.runtime.description)}
      scope="workspace-only"
      anchor="runtime-preference"
      action={
        pref?.persisted ? (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            disabled={saving}
            onClick={() => void resetPreference()}
          >
            {t(($) => $.preferences.runtime.reset)}
          </Button>
        ) : undefined
      }
    >
      {pref && resolutionMessage && (
        <div
          role="status"
          className="flex items-start gap-2 rounded-lg border border-warning/30 bg-warning/10 px-3 py-2 text-caption text-foreground"
        >
          <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0 text-warning" />
          <span className="min-w-0 flex-1">{resolutionMessage}</span>
        </div>
      )}
      <SettingsCard>
        {prefQuery.isLoading && !pref && (
          <div className="flex items-center gap-2 px-4 py-3 text-caption text-muted-foreground">
            <Loader2 className="h-3.5 w-3.5 animate-spin motion-reduce:animate-none" />
            {t(($) => $.preferences.runtime.loading)}
          </div>
        )}
        {prefQuery.isError && !pref && (
          <div className="flex items-start gap-2 bg-destructive/10 px-4 py-3 text-caption text-destructive">
            <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
            {t(($) => $.preferences.runtime.load_failed)}
          </div>
        )}
        {pref && (
          <>
            <SettingsRow
              label={t(($) => $.preferences.runtime.runtime)}
              size="select-wide"
            >
              <RuntimePicker
                variant="field"
                showLabel={false}
                value={pref.runtime_id ?? ""}
                runtimes={selectableRuntimes}
                members={members}
                currentUserId={currentUserId}
                canEdit={canEdit}
                onChange={changeRuntime}
              />
            </SettingsRow>
            <SettingsRow
              label={t(($) => $.preferences.runtime.model)}
              size="select-wide"
            >
              <ModelPicker
                variant="field"
                showLabel={false}
                runtimeId={pref.runtime_id}
                runtimeOnline={currentRuntime?.status === "online"}
                value={pref.model}
                canEdit={canEdit}
                onChange={async (model) => {
                  await savePreference(
                    buildModelChangeUpdate({
                      provider: currentRuntime?.provider ?? "",
                      model,
                      thinkingLevel: pref.thinking_level,
                      serviceTier: pref.service_tier,
                      catalog: modelCatalog,
                    }),
                  );
                }}
              />
            </SettingsRow>
            <ThinkingSettingField
              label={t(($) => $.preferences.runtime.thinking)}
              runtimeId={pref.runtime_id}
              runtimeOnline={currentRuntime?.status === "online"}
              provider={currentRuntime?.provider ?? ""}
              model={pref.model}
              value={pref.thinking_level}
              canEdit={canEdit}
              onChange={async (thinking_level) => {
                await savePreference({ thinking_level });
              }}
            />
            <ServiceTierSettingField
              label={t(($) => $.preferences.runtime.speed)}
              runtimeId={pref.runtime_id}
              runtimeOnline={currentRuntime?.status === "online"}
              provider={currentRuntime?.provider ?? ""}
              model={pref.model}
              value={pref.service_tier}
              canEdit={canEdit}
              onChange={async (service_tier) => {
                await savePreference({ service_tier });
              }}
            />
            <SettingsRow
              label={t(($) => $.preferences.runtime.concurrency)}
              description={t(($) => $.preferences.runtime.concurrency_hint, {
                count: AGENT_MAX_CONCURRENT_TASKS_DEFAULT,
              })}
              size="select-wide"
            >
              <ConcurrencySettingField
                value={
                  pref.max_concurrent_tasks > 0
                    ? pref.max_concurrent_tasks
                    : AGENT_MAX_CONCURRENT_TASKS_DEFAULT
                }
                canEdit={canEdit}
                inputId="runtime-preference-concurrency"
                ariaLabel={t(($) => $.preferences.runtime.concurrency)}
                onChange={async (max_concurrent_tasks) => {
                  await savePreference({ max_concurrent_tasks });
                }}
              />
            </SettingsRow>
            <SettingsRow
              anchor="runtime-preference-priority"
              label={t(
                ($) => $.preferences.runtime.prioritize_over_recommended,
              )}
              description={t(
                ($) => $.preferences.runtime.prioritize_over_recommended_hint,
              )}
            >
              <Switch
                id="runtime-preference-priority"
                aria-label={t(
                  ($) => $.preferences.runtime.prioritize_over_recommended,
                )}
                checked={pref.prioritize_over_recommended}
                disabled={!canEdit}
                onCheckedChange={(checked) =>
                  void savePreference({ prioritize_over_recommended: checked })
                }
              />
            </SettingsRow>
          </>
        )}
      </SettingsCard>
    </SettingsSection>
  );
}
