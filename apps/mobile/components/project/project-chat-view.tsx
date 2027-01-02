/**
 * Native Project Chat view for a Project with a bound Lead Agent and private
 * main chat session (`project.chat_session_id`).
 *
 * Reuses mobile's existing chat primitives (`ChatMessageList`, `ChatComposer`,
 * `useChatSessionRealtime`, `OfflineBanner`, `RuntimeRequiredBanner`,
 * `useChatDraftsStore`) so streaming traces, follow-up steering/queueing,
 * attachments, image lightbox, and realtime sync stay consistent with the
 * main Chat tab while isolating per-project drafts and filtering system-owned
 * wakeup/check-in/kickoff queue entries.
 */
import { useCallback, useEffect, useMemo } from "react";
import { Alert, KeyboardAvoidingView, Platform, View } from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { useFocusEffect, useIsFocused } from "expo-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type {
  Agent,
  Attachment,
  ChatMessage,
  ChatPendingTask,
  Project,
} from "@multica/core/types";
import {
  enqueuePendingChatTask,
  hideQueuedChatMessages,
  removePendingChatTask,
} from "@multica/core/chat/pending";
import { canAssignAgentToIssue } from "@multica/core/permissions/rules";
import { api } from "@/data/api";
import { useAuthStore } from "@/data/auth-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import { agentListOptions } from "@/data/queries/agents";
import { memberListOptions } from "@/data/queries/members";
import {
  chatKeys,
  chatMessagesOptions,
  pendingChatTaskOptions,
  syncChatSessionQueries,
  taskMessagesOptions,
} from "@/data/queries/chat";
import { useMarkChatSessionRead } from "@/data/mutations/chat";
import { useChatDraftsStore } from "@/data/stores/chat-drafts-store";
import { useMobileRunningAgentReplyStore } from "@/data/stores/running-agent-reply-store";
import { useChatSelectStore } from "@/data/chat-select-store";
import {
  invalidatePendingTask,
  reconcileAcceptedChatSend,
} from "@/data/realtime/chat-ws-updaters";
import { queuedChatMessages } from "@/lib/chat-queued-messages";
import { sendFailureMessage } from "@/lib/dispatch-reason";
import { useT } from "@/lib/i18n";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import {
  isProjectUserQueuedTask,
  projectChatDraftKey,
} from "@/lib/project-chat";
import { useAgentPresence } from "@/lib/use-agent-presence";
import { Text } from "@/components/ui/text";
import { Button } from "@/components/ui/button";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { ChatMessageList } from "@/components/chat/chat-message-list";
import { ChatComposer } from "@/components/chat/chat-composer";
import { OfflineBanner } from "@/components/chat/offline-banner";
import { RuntimeRequiredBanner } from "@/components/chat/runtime-required-banner";

interface Props {
  project: Project;
  sessionId: string;
}

const IOS_NAV_HEADER_HEIGHT = 44;

export function ProjectChatView({ project, sessionId }: Props) {
  const qc = useQueryClient();
  const insets = useSafeAreaInsets();
  const { t: tProjects } = useT("projects");
  const { t: tChat } = useT("chat");
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const userId = useAuthStore((s) => s.user?.id);

  const runningAgentReply = useMobileRunningAgentReplyStore(
    (s) => s.runningAgentReply,
  );
  const hydrateRunningAgentReply = useMobileRunningAgentReplyStore(
    (s) => s.hydratePreference,
  );
  useEffect(() => {
    hydrateRunningAgentReply();
  }, [hydrateRunningAgentReply]);

  const { data: agents = [] } = useQuery(
    agentListOptions(wsId, { includeArchived: true }),
  );
  const { data: members = [] } = useQuery(memberListOptions(wsId));

  const { data: messages = [], isLoading: messagesLoading } = useQuery(
    chatMessagesOptions(sessionId),
  );
  const { data: pendingTask } = useQuery(pendingChatTaskOptions(sessionId));
  const { data: liveTaskMessages = [] } = useQuery(
    taskMessagesOptions(pendingTask?.task_id),
  );

  const visibleMessages = hideQueuedChatMessages(messages, pendingTask);
  const queuedMessages = queuedChatMessages(
    pendingTask,
    messages,
    isProjectUserQueuedTask,
  );

  const memberRole = useMemo(
    () => members.find((m) => m.user_id === userId)?.role ?? null,
    [members, userId],
  );

  const leadAgent: Agent | null = useMemo(
    () => agents.find((a) => a.id === project.lead_agent_id) ?? null,
    [agents, project.lead_agent_id],
  );

  const isArchived = Boolean(project.archived_at);
  const isAgentArchived = Boolean(leadAgent?.archived_at);
  const accessRevoked =
    leadAgent !== null &&
    !canAssignAgentToIssue(leadAgent, {
      userId: userId ?? null,
      role: memberRole,
    }).allowed;
  const runtimeBound = leadAgent !== null && isAgentRuntimeBound(leadAgent);
  const presenceDetail = useAgentPresence(wsId, leadAgent?.id);
  const presenceAvailability =
    presenceDetail === "loading" ? undefined : presenceDetail.availability;
  const sending = Boolean(pendingTask?.task_id);

  // Isolated per-project draft key (matches web's `project-workbench:<id>`).
  const draftKey = projectChatDraftKey(project.id);
  const draft = useChatDraftsStore((s) => s.drafts[draftKey] ?? "");
  const setDraft = useChatDraftsStore((s) => s.setDraft);
  const clearDraft = useChatDraftsStore((s) => s.clearDraft);

  // Resync cached messages and pending task on mount / session switch so
  // returning from Details always reconciles against server state despite
  // `staleTime: Infinity`. Realtime WS subscription stays owned by ProjectDetail.
  useEffect(() => {
    void syncChatSessionQueries(qc, sessionId);
  }, [qc, sessionId]);

  useFocusEffect(
    useCallback(() => () => useChatSelectStore.getState().clear(), []),
  );

  const isFocused = useIsFocused();
  const markRead = useMarkChatSessionRead();
  useEffect(() => {
    if (!isFocused || !sessionId) return;
    markRead.mutate(sessionId);
    // Mark read on focus/session entry rather than every mutation state change.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isFocused, sessionId]);

  const handleSend = useCallback(
    async (
      content: string,
      attachmentIds: string[] = [],
      options: {
        clearDraft?: boolean;
        queue?: boolean;
        attachments?: Attachment[];
      } = {},
    ) => {
      if (!leadAgent || isArchived || isAgentArchived) return;
      if (accessRevoked) {
        Alert.alert(
          tChat("alerts.no_permission_title"),
          tChat("alerts.no_permission_message"),
        );
        return;
      }
      if (!runtimeBound) {
        Alert.alert(
          tChat("alerts.runtime_title"),
          tChat("alerts.runtime_message"),
        );
        return;
      }

      const sentAt = new Date().toISOString();
      const optimistic: ChatMessage = {
        id: `optimistic-${Date.now()}`,
        chat_session_id: sessionId,
        role: "user",
        content,
        task_id: null,
        created_at: sentAt,
        attachments: options.attachments,
      };
      const optimisticTaskId = `optimistic-${optimistic.id}`;

      qc.setQueryData<ChatMessage[]>(chatKeys.messages(sessionId), (old) =>
        old ? [...old, optimistic] : [optimistic],
      );
      qc.setQueryData<ChatPendingTask>(
        chatKeys.pendingTask(sessionId),
        (old) =>
          enqueuePendingChatTask(
            old,
            {
              task_id: optimisticTaskId,
              status: "queued",
              created_at: sentAt,
              message_id: optimistic.id,
              content,
            },
            Boolean(old?.task_id),
          ),
      );

      try {
        const result = await api.sendChatMessage(sessionId, content, {
          attachmentIds: attachmentIds.length > 0 ? attachmentIds : undefined,
          queue: options.queue,
        });
        reconcileAcceptedChatSend(qc, {
          chat_session_id: sessionId,
          optimistic_message_id: optimistic.id,
          optimistic_task_id: optimisticTaskId,
          content,
          result,
        });
        if (options.clearDraft !== false) {
          clearDraft(draftKey);
        }
      } catch (err) {
        qc.setQueryData<ChatMessage[]>(chatKeys.messages(sessionId), (old) =>
          old ? old.filter((m) => m.id !== optimistic.id) : old,
        );
        qc.setQueryData<ChatPendingTask>(
          chatKeys.pendingTask(sessionId),
          (old) => removePendingChatTask(old, optimisticTaskId),
        );
        Alert.alert(tChat("alerts.not_sent"), sendFailureMessage(err, tChat));
        throw err;
      }
    },
    [
      leadAgent,
      isArchived,
      isAgentArchived,
      accessRevoked,
      runtimeBound,
      sessionId,
      qc,
      clearDraft,
      draftKey,
      tChat,
    ],
  );

  const handleStop = useCallback(() => {
    if (!pendingTask?.task_id) return;
    if (pendingTask.status === "queued") return;
    const taskId = pendingTask.task_id;
    qc.setQueryData<ChatPendingTask>(chatKeys.pendingTask(sessionId), (old) =>
      removePendingChatTask(old, taskId),
    );
    void api
      .cancelTaskById(taskId)
      .catch(() => {
        // Silent — task may have already terminated server-side.
      })
      .finally(() => invalidatePendingTask(qc, sessionId));
  }, [pendingTask, sessionId, qc]);

  const disabled =
    isArchived || !leadAgent || isAgentArchived || accessRevoked || !runtimeBound;
  const disabledReason = isArchived
    ? tProjects("chat.archived_readonly")
    : !leadAgent || isAgentArchived
      ? tChat("composer.no_agent")
      : accessRevoked
        ? tChat("composer.revoked")
        : !runtimeBound
          ? tChat("composer.runtime_required")
          : undefined;

  const starters = useMemo(
    () => [tProjects("chat.starter_plan"), tProjects("chat.starter_review")],
    [tProjects],
  );

  const emptyState = (
    <View className="flex-1 items-center justify-center px-6 py-8 gap-5">
      <View className="items-center gap-2">
        {leadAgent ? (
          <ActorAvatar type="agent" id={leadAgent.id} size={44} showPresence />
        ) : null}
        <Text className="text-base font-semibold text-foreground text-center">
          {project.title}
        </Text>
        <Text className="text-sm text-muted-foreground text-center">
          {leadAgent
            ? tProjects("chat.origin_with_lead", { name: leadAgent.name })
            : tProjects("chat.private_note")}
        </Text>
        {leadAgent ? (
          <Text className="text-xs text-muted-foreground text-center">
            {tProjects("chat.private_note")}
          </Text>
        ) : null}
      </View>
      {!disabled ? (
        <View className="w-full max-w-xs gap-2">
          {starters.map((prompt, index) => (
            <Button
              key={index}
              variant="outline"
              onPress={() => setDraft(draftKey, prompt)}
              className="h-auto justify-start px-3 py-2.5"
              accessibilityLabel={prompt}
            >
              <Text className="text-sm text-foreground">{prompt}</Text>
            </Button>
          ))}
        </View>
      ) : null}
    </View>
  );

  return (
    <KeyboardAvoidingView
      behavior={Platform.OS === "ios" ? "padding" : undefined}
      keyboardVerticalOffset={
        Platform.OS === "ios" ? insets.top + IOS_NAV_HEADER_HEIGHT : 0
      }
      className="flex-1"
    >
      <ChatMessageList
        messages={visibleMessages}
        loading={messagesLoading}
        hasSessions
        agent={leadAgent}
        onPickPrompt={(text) => setDraft(draftKey, text)}
        onQuickAction={(action) =>
          handleSend(action.prompt, [], { clearDraft: false })
        }
        quickActionsDisabled={sending || disabled}
        pendingTask={pendingTask}
        liveTaskMessages={liveTaskMessages}
        queuedMessages={queuedMessages}
        availability={presenceAvailability}
        emptyState={emptyState}
      />
      {!isArchived && runtimeBound ? (
        <OfflineBanner
          agentName={leadAgent?.name}
          availability={presenceAvailability}
        />
      ) : !isArchived && leadAgent ? (
        <RuntimeRequiredBanner agentName={leadAgent.name} />
      ) : null}
      <ChatComposer
        sessionId={sessionId}
        value={draft}
        onChangeText={(next) => setDraft(draftKey, next)}
        onSend={handleSend}
        onStop={handleStop}
        sending={sending}
        allowStop={pendingTask?.status !== "queued"}
        allowSendWhileSending={pendingTask?.supports_queue === true}
        canSteerWhileSending={pendingTask?.can_supplement}
        defaultReplyMode={runningAgentReply}
        disabled={disabled}
        disabledReason={disabledReason}
      />
    </KeyboardAvoidingView>
  );
}
