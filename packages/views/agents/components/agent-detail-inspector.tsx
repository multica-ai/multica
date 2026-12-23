"use client";

import { useCallback, useEffect, useMemo, useState, type ReactNode } from "react";
import type {
  Agent,
  AgentConversationStarter,
  AgentRuntime,
  MemberWithUser,
} from "@multica/core/types";
import {
  AGENT_DESCRIPTION_MAX_LENGTH,
  AGENT_MAX_CONCURRENT_TASKS_MAX,
  AGENT_MAX_CONCURRENT_TASKS_MIN,
  agentDescriptionLength,
  COMMAND_ENV_PLACEHOLDERS,
  COMMAND_PROVIDER,
  commandExecutable,
  formatCommandArgsInput,
  isAgentDescriptionWithinLimit,
  isValidCommandToken,
  parseCommandArgsInput,
  parseCommandRuntimeConfig,
  serializeCommandRuntimeConfig,
} from "@multica/core/agents";
import { useAuthStore } from "@multica/core/auth";
import { useConfigStore } from "@multica/core/config";
import { getCurrentWsId } from "@multica/core/platform";
import { isImeComposing } from "@multica/core/utils";
import { Input } from "@multica/ui/components/ui/input";
import { Textarea } from "@multica/ui/components/ui/textarea";
import { cn } from "@multica/ui/lib/utils";
import { AvatarUploadControl } from "../../common/avatar-upload-control";
import {
  SettingsCard,
  SettingsRow,
  SettingsSaveState,
  SettingsSection,
  type SettingsSaveStatus,
} from "../../settings/components/settings-layout";
import { useAutoSave } from "../../settings/components/use-auto-save";
import { useEditedValue } from "../../settings/components/use-edited-value";
import { useServerValue } from "../../settings/components/use-server-value";
import { useT } from "../../i18n";
import { CharCounter } from "./char-counter";
import { ConversationStartersEditor } from "./conversation-starters-editor";
import { NewChatPreview } from "./new-chat-preview";
import { useConversationStartersFocus } from "./use-conversation-starters-focus";
import { ModelPicker } from "./inspector/model-picker";
import { RuntimePicker } from "./inspector/runtime-picker";
import { ThinkingSettingField } from "./inspector/thinking-prop-row";
import { ServiceTierSettingField } from "./inspector/service-tier-setting-field";
import { useExecutionControls } from "./inspector/use-execution-controls";

interface InspectorProps {
  agent: Agent;
  runtime: AgentRuntime | null;
  runtimes: AgentRuntime[];
  members: MemberWithUser[];
  currentUserId: string | null;
  canEdit: boolean;
  onUpdate: (id: string, data: Record<string, unknown>) => Promise<void>;
  /** Rendered last in the form column, below the execution settings. */
  footer?: ReactNode;
}

interface ProfileDraft {
  name: string;
  description: string;
}

function profileDraftsEqual(left: ProfileDraft, right: ProfileDraft) {
  return left.name === right.name && left.description === right.description;
}

// Names are saved trimmed.
function nameMatchesSaved(value: string, saved: string) {
  return value.trim() === saved;
}

function sameString(left: string, right: string) {
  return left === right;
}

function startersEqual(
  left: AgentConversationStarter[],
  right: AgentConversationStarter[],
) {
  return JSON.stringify(left) === JSON.stringify(right);
}

// The server trims each starter.
function startersMatchSaved(
  left: AgentConversationStarter[],
  right: AgentConversationStarter[],
) {
  return (
    left.length === right.length &&
    left.every(
      (item, index) =>
        item.label.trim() === right[index]!.label.trim() &&
        item.prompt.trim() === right[index]!.prompt.trim(),
    )
  );
}

function combinedSaveStatus(
  ...statuses: SettingsSaveStatus[]
): SettingsSaveStatus {
  for (const status of ["error", "saving", "saved"] as const) {
    if (statuses.includes(status)) return status;
  }
  return "idle";
}

/**
 * Full-width General settings form. Every editable value is presented as an
 * explicit field; compact inspector chips are used only through their
 * settings-field variants, where the whole control is a visible click target.
 */
export function AgentDetailInspector({
  agent,
  runtime,
  runtimes,
  members,
  currentUserId,
  canEdit,
  onUpdate,
  footer,
}: InspectorProps) {
  const { t } = useT("agents");
  const { t: ts } = useT("settings");
  const update = useCallback(
    (data: Record<string, unknown>) => onUpdate(agent.id, data),
    [agent.id, onUpdate],
  );

  // Edits can still be sent after this form is gone: on leaving, and from the
  // save queue. Send them only while the user who made them is still signed
  // in to this agent's workspace.
  const workspaceId = agent.workspace_id;
  const saveEdit = useCallback(
    async (data: Record<string, unknown>) => {
      const sessionUserId = useAuthStore.getState().user?.id ?? null;
      if (
        sessionUserId === null ||
        sessionUserId !== currentUserId ||
        getCurrentWsId() !== workspaceId
      ) {
        throw new Error("The session that made this edit has ended");
      }
      await update(data);
    },
    [currentUserId, update, workspaceId],
  );

  // Compared with what the server holds rather than the cache, which also
  // shows this form's optimistic writes until they land or roll back.
  const serverName = useServerValue(agent.name, sameString);
  const serverDescription = useServerValue(agent.description ?? "", sameString);
  const cachedStarters = useMemo(
    () => agent.conversation_starters ?? [],
    [agent.conversation_starters],
  );
  const serverStarters = useServerValue(cachedStarters, startersMatchSaved);
  const savedStarters = serverStarters.value;

  const nameField = useEditedValue(serverName.value, agent.id, {
    matchesSaved: nameMatchesSaved,
    saving: serverName.saving,
  });
  const descriptionField = useEditedValue(serverDescription.value, agent.id, {
    saving: serverDescription.saving,
  });
  const name = nameField.value;
  const description = descriptionField.value;
  const startersField = useEditedValue(savedStarters, agent.id, {
    isEqual: startersEqual,
    matchesSaved: startersMatchSaved,
    saving: serverStarters.saving,
  });
  const starters = startersField.value;

  const profileDraft = useMemo(
    () => ({ name: name.trim(), description }),
    [description, name],
  );
  const savedProfile = useMemo(
    () => ({ name: serverName.value, description: serverDescription.value }),
    [serverDescription.value, serverName.value],
  );
  const saveProfile = useCallback(
    async (next: ProfileDraft) => {
      // Send only what was edited here, so the rest keeps changes made elsewhere.
      const changes: Partial<ProfileDraft> = {};
      if (nameField.edited) changes.name = next.name;
      if (descriptionField.edited) changes.description = next.description;
      if (Object.keys(changes).length === 0) return;
      const saves = [
        changes.name !== undefined ? serverName.begin(changes.name) : null,
        changes.description !== undefined
          ? serverDescription.begin(changes.description)
          : null,
      ];
      try {
        await saveEdit(changes);
      } catch (error) {
        for (const save of saves) save?.fail();
        throw error;
      }
      for (const save of saves) save?.succeed();
      nameField.markSaved(next.name);
      descriptionField.markSaved(next.description);
    },
    [descriptionField, nameField, saveEdit, serverDescription, serverName],
  );
  const profileAutoSave = useAutoSave({
    value: profileDraft,
    savedValue: savedProfile,
    onSave: saveProfile,
    enabled:
      canEdit &&
      profileDraft.name.length > 0 &&
      isAgentDescriptionWithinLimit(profileDraft.description),
    isEqual: profileDraftsEqual,
  });

  const {
    qoderRuntime,
    canDiscoverRuntimeModels,
    runtimeOptions,
    changeModel,
    changeRuntime,
  } = useExecutionControls({ agent, runtime, runtimes, currentUserId, update });
  const commandRuntime = runtime?.provider === COMMAND_PROVIDER;
  const commandConfig = useMemo(
    () => parseCommandRuntimeConfig(agent.runtime_config),
    [agent.runtime_config],
  );
  const conversationStartersEnabled = useConfigStore(
    (state) => state.agentConversationStartersSupported,
  );
  const showStarters = conversationStartersEnabled && !commandRuntime;
  const startersComplete = starters.every(
    (item) => item.label.trim() && item.prompt.trim(),
  );
  const saveStarters = useCallback(
    async (next: AgentConversationStarter[]) => {
      const save = serverStarters.begin(next);
      try {
        await saveEdit({ conversation_starters: next });
      } catch (error) {
        save.fail();
        throw error;
      }
      save.succeed();
      startersField.markSaved(next);
    },
    [saveEdit, serverStarters, startersField],
  );
  const startersAutoSave = useAutoSave({
    value: starters,
    savedValue: savedStarters,
    onSave: saveStarters,
    enabled: canEdit && showStarters && startersComplete,
    isEqual: startersMatchSaved,
  });

  // Closing settings, switching sections, going back and leaving the page all
  // unmount this form, so leaving sends the edits still waiting on the
  // debounce. Only the user's own edits can be sent: an untouched or undone
  // field follows what is saved, so the flush has nothing to write.
  const flushProfile = profileAutoSave.flush;
  const flushStarters = startersAutoSave.flush;
  useEffect(
    () => () => {
      flushProfile();
      flushStarters();
    },
    [flushProfile, flushStarters],
  );

  const startersFocus = useConversationStartersFocus(agent.id, showStarters);
  const nameInvalid = name.trim().length === 0;

  return (
    <div className="@container">
      <div className="@4xl:grid @4xl:grid-cols-[minmax(0,1fr)_17.5rem] @4xl:items-start @4xl:gap-8">
        <div className="min-w-0 space-y-8">
          <SettingsSection
            title={t(($) => $.inspector.section_profile)}
            action={
              <SettingsSaveState
                status={combinedSaveStatus(
                  profileAutoSave.status,
                  startersAutoSave.status,
                )}
                savingLabel={ts(($) => $.auto_save.saving)}
                savedLabel={ts(($) => $.auto_save.saved)}
                errorLabel={ts(($) => $.auto_save.failed)}
              />
            }
          >
            <SettingsCard>
              <SettingsRow
                label={t(($) => $.inspector.avatar_label)}
                size="none"
              >
                <div className="flex justify-start sm:justify-end">
                  <AvatarUploadControl
                    variant="agent"
                    value={agent.avatar_url ?? null}
                    name={agent.name}
                    size={56}
                    disabled={!canEdit}
                    onUploaded={(url) => update({ avatar_url: url })}
                    onEmojiSelected={(value) => update({ avatar_url: value })}
                  />
                </div>
              </SettingsRow>

              <SettingsRow
                label={t(($) => $.inspector.name_label)}
                size="text"
              >
                <div>
                  <Input
                    type="text"
                    name="agent-name"
                    autoComplete="off"
                    aria-label={t(($) => $.inspector.name_label)}
                    value={name}
                    onChange={(event) => nameField.edit(event.target.value)}
                    onBlur={profileAutoSave.flush}
                    disabled={!canEdit}
                    aria-invalid={nameInvalid || undefined}
                  />
                  {nameInvalid ? (
                    <p className="mt-1 text-caption text-destructive">
                      {t(($) => $.inspector.rename_required)}
                    </p>
                  ) : null}
                </div>
              </SettingsRow>

              <SettingsRow
                label={t(($) => $.inspector.description_label)}
                size="text"
                align="start"
              >
                <div>
                  <Textarea
                    name="agent-description"
                    autoComplete="off"
                    aria-label={t(($) => $.inspector.description_label)}
                    value={description}
                    onChange={(event) => descriptionField.edit(event.target.value)}
                    onBlur={profileAutoSave.flush}
                    disabled={!canEdit}
                    rows={5}
                    // No maxLength: it counts UTF-16 units and would disagree
                    // with the counter on emoji. Past the limit the counter
                    // turns red and autosave holds off.
                    className="resize-y"
                    placeholder={t(($) => $.inspector.description_placeholder)}
                  />
                  <CharCounter
                    length={agentDescriptionLength(description)}
                    max={AGENT_DESCRIPTION_MAX_LENGTH}
                  />
                </div>
              </SettingsRow>

              {showStarters ? (
                <div
                  ref={startersFocus.ref}
                  className={cn(
                    "scroll-mt-4 transition-shadow duration-500",
                    startersFocus.focused && "ring-2 ring-inset ring-brand/50",
                  )}
                >
                  <SettingsRow
                    label={t(($) => $.conversation_starters.label)}
                    description={t(($) => $.conversation_starters.hint)}
                    size="text"
                    align="start"
                  >
                    <ConversationStartersEditor
                      value={starters}
                      onChange={startersField.edit}
                      disabled={!canEdit}
                    />
                  </SettingsRow>
                </div>
              ) : null}
            </SettingsCard>
          </SettingsSection>

          <SettingsSection
            title={t(($) => $.inspector.section_execution)}
            description={
              qoderRuntime ? t(($) => $.inspector.qoder_execution_note) : undefined
            }
          >
            <SettingsCard>
              <SettingsRow
                label={t(($) => $.inspector.prop_runtime)}
                size="select-wide"
              >
                <RuntimePicker
                  variant="field"
                  showLabel={false}
                  value={agent.runtime_id}
                  runtimes={runtimeOptions}
                  members={members}
                  currentUserId={currentUserId}
                  canEdit={canEdit && !qoderRuntime}
                  onChange={changeRuntime}
                />
              </SettingsRow>
              {qoderRuntime ? null : commandRuntime ? (
                <>
                  <SettingsRow
                    label={t(($) => $.tab_body.mcp_config.dialog_command_label)}
                    size="select-wide"
                  >
                    <CommandField
                      value={commandExecutable(agent.runtime_config)}
                      canEdit={canEdit}
                      onSave={(next) =>
                        update({
                          runtime_config: serializeCommandRuntimeConfig({
                            ...commandConfig,
                            command: next,
                          }),
                        })
                      }
                    />
                  </SettingsRow>
                  <SettingsRow
                    label={t(($) => $.tab_body.mcp_config.dialog_args_label)}
                    description={t(($) => $.inspector.command_variables_hint, {
                      vars: COMMAND_ENV_PLACEHOLDERS.join(", "),
                    })}
                    size="text"
                    align="start"
                  >
                    <CommandArgsField
                      value={formatCommandArgsInput(commandConfig.args)}
                      canEdit={canEdit}
                      onSave={(nextArgs) =>
                        update({
                          runtime_config: serializeCommandRuntimeConfig({
                            ...commandConfig,
                            command:
                              commandConfig.command ??
                              commandExecutable(agent.runtime_config),
                            args: nextArgs,
                          }),
                        })
                      }
                    />
                  </SettingsRow>
                  <SettingsRow
                    label={t(($) => $.inspector.command_working_dir)}
                    size="select-wide"
                  >
                    <CommandTextField
                      id="agent-command-working-dir"
                      ariaLabel={t(($) => $.inspector.command_working_dir)}
                      value={commandConfig.workingDir ?? ""}
                      // eslint-disable-next-line no-restricted-syntax -- technical environment variable placeholder
                      placeholder="${MULTICA_WORK_DIR}"
                      canEdit={canEdit}
                      onSave={(nextDir) =>
                        update({
                          runtime_config: serializeCommandRuntimeConfig({
                            ...commandConfig,
                            command:
                              commandConfig.command ??
                              commandExecutable(agent.runtime_config),
                            workingDir: nextDir || undefined,
                          }),
                        })
                      }
                    />
                  </SettingsRow>
                </>
              ) : (
                <>
                  <SettingsRow
                    label={t(($) => $.inspector.prop_model)}
                    size="select-wide"
                  >
                    <ModelPicker
                      variant="field"
                      showLabel={false}
                      runtimeId={agent.runtime_id}
                      runtimeOnline={canDiscoverRuntimeModels}
                      value={agent.model ?? ""}
                      canEdit={canEdit}
                      onChange={changeModel}
                    />
                  </SettingsRow>
                  <ThinkingSettingField
                    label={t(($) => $.inspector.prop_thinking)}
                    runtimeId={agent.runtime_id}
                    runtimeOnline={canDiscoverRuntimeModels}
                    provider={runtime?.provider ?? ""}
                    model={agent.model ?? ""}
                    value={agent.thinking_level ?? ""}
                    canEdit={canEdit}
                    onChange={(thinkingLevel) =>
                      update({ thinking_level: thinkingLevel })
                    }
                  />
                  <ServiceTierSettingField
                    label={t(($) => $.inspector.prop_speed)}
                    runtimeId={agent.runtime_id}
                    runtimeOnline={canDiscoverRuntimeModels}
                    provider={runtime?.provider ?? ""}
                    model={agent.model ?? ""}
                    value={agent.service_tier ?? ""}
                    canEdit={canEdit}
                    onChange={(serviceTier) =>
                      update({ service_tier: serviceTier })
                    }
                  />
                </>
              )}
              <SettingsRow
                label={t(($) => $.inspector.prop_concurrency)}
                size="select-wide"
              >
                <ConcurrencyField
                  value={agent.max_concurrent_tasks}
                  canEdit={canEdit}
                  onSave={(next) => update({ max_concurrent_tasks: next })}
                />
              </SettingsRow>
            </SettingsCard>
          </SettingsSection>

          {footer}
        </div>

        {!commandRuntime && (
          <SettingsSection
            title={t(($) => $.conversation_starters.preview_label)}
            className="hidden @4xl:sticky @4xl:top-0 @4xl:block"
          >
            <NewChatPreview
              name={name.trim() || agent.name}
              description={description}
              avatarUrl={agent.avatar_url ?? null}
              starters={showStarters ? starters : []}
            />
          </SettingsSection>
        )}
      </div>
    </div>
  );
}

function CommandField({
  value,
  canEdit,
  onSave,
}: {
  value: string;
  canEdit: boolean;
  onSave: (next: string) => Promise<void>;
}) {
  const { t } = useT("agents");
  const [draft, setDraft] = useState(value);

  useEffect(() => setDraft(value), [value]);

  const commit = () => {
    const next = draft.trim();
    if (!isValidCommandToken(next)) {
      setDraft(value);
      return;
    }
    if (next !== value) void onSave(next);
  };

  return (
    <Input
      id="agent-command"
      type="text"
      name="agent-command"
      autoComplete="off"
      spellCheck={false}
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => {
        if (isImeComposing(event)) return;
        if (event.key === "Enter") {
          event.preventDefault();
          commit();
        }
      }}
      disabled={!canEdit}
      // eslint-disable-next-line no-restricted-syntax -- technical CLI command example
      placeholder="python3"
      aria-label={t(($) => $.tab_body.mcp_config.dialog_command_label)}
      className="font-mono"
    />
  );
}

function CommandArgsField({
  value,
  canEdit,
  onSave,
}: {
  value: string;
  canEdit: boolean;
  onSave: (nextArgs: string[]) => Promise<void>;
}) {
  const { t } = useT("agents");
  const [draft, setDraft] = useState(value);

  useEffect(() => setDraft(value), [value]);

  const commit = () => {
    const parsed = parseCommandArgsInput(draft);
    const normalized = formatCommandArgsInput(parsed);
    setDraft(normalized);
    if (normalized !== value) {
      void onSave(parsed);
    }
  };

  return (
    <Input
      id="agent-command-args"
      type="text"
      name="agent-command-args"
      autoComplete="off"
      spellCheck={false}
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => {
        if (isImeComposing(event)) return;
        if (event.key === "Enter") {
          event.preventDefault();
          commit();
        }
      }}
      disabled={!canEdit}
      // eslint-disable-next-line no-restricted-syntax -- technical CLI arguments example
      placeholder="review --from ${MULTICA_BASE_BRANCH} --to ${MULTICA_WORK_BRANCH}"
      aria-label={t(($) => $.tab_body.mcp_config.dialog_args_label)}
      className="font-mono"
    />
  );
}

function CommandTextField({
  id,
  ariaLabel,
  value,
  placeholder,
  canEdit,
  onSave,
}: {
  id: string;
  ariaLabel: string;
  value: string;
  placeholder?: string;
  canEdit: boolean;
  onSave: (next: string) => Promise<void>;
}) {
  const [draft, setDraft] = useState(value);

  useEffect(() => setDraft(value), [value]);

  const commit = () => {
    const next = draft.trim();
    setDraft(next);
    if (next !== value) {
      void onSave(next);
    }
  };

  return (
    <Input
      id={id}
      type="text"
      name={id}
      autoComplete="off"
      spellCheck={false}
      value={draft}
      onChange={(event) => setDraft(event.target.value)}
      onBlur={commit}
      onKeyDown={(event) => {
        if (isImeComposing(event)) return;
        if (event.key === "Enter") {
          event.preventDefault();
          commit();
        }
      }}
      disabled={!canEdit}
      placeholder={placeholder}
      aria-label={ariaLabel}
      className="font-mono"
    />
  );
}

function ConcurrencyField({
  value,
  canEdit,
  onSave,
}: {
  value: number;
  canEdit: boolean;
  onSave: (next: number) => Promise<void>;
}) {
  const { t } = useT("agents");
  const [draft, setDraft] = useState(String(value));

  useEffect(() => setDraft(String(value)), [value]);

  const commit = () => {
    const next = Number(draft);
    if (
      !Number.isInteger(next) ||
      next < AGENT_MAX_CONCURRENT_TASKS_MIN ||
      next > AGENT_MAX_CONCURRENT_TASKS_MAX
    ) {
      setDraft(String(value));
      return;
    }
    if (next !== value) void onSave(next);
  };

  return (
    <div>
      <Input
        id="agent-concurrency"
        type="number"
        name="agent-concurrency"
        autoComplete="off"
        inputMode="numeric"
        min={AGENT_MAX_CONCURRENT_TASKS_MIN}
        max={AGENT_MAX_CONCURRENT_TASKS_MAX}
        value={draft}
        onChange={(event) => setDraft(event.target.value)}
        onBlur={commit}
        onKeyDown={(event) => {
          if (isImeComposing(event)) return;
          if (event.key === "Enter") {
            event.preventDefault();
            commit();
          }
        }}
        disabled={!canEdit}
        aria-label={t(($) => $.inspector.prop_concurrency)}
        className="font-mono tabular-nums"
      />
      <p className="mt-1 text-caption text-muted-foreground">
        {t(($) => $.pickers.concurrency_range, {
          min: AGENT_MAX_CONCURRENT_TASKS_MIN,
          max: AGENT_MAX_CONCURRENT_TASKS_MAX,
        })}
      </p>
    </div>
  );
}
