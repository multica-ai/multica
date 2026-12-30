/**
 * Project detail screen.
 *
 * When workspace `new_project` or `multica_v1` is enabled and the current
 * non-guest user owns this project's private Lead Agent chat, opens directly in
 * Project Chat (Option 1) with a top segmented bar to switch between Chat and
 * Details plus a Lead Agent switcher for in-place hot-swap.
 *
 * Legacy projects without a bound chat surface an "Enable project chat" row
 * inside Details; non-owners, guests, and workspaces without either project
 * workbench flag keep the classic single-column project details view.
 *
 * Per-record realtime: `useProjectRealtime(id, onDeleted=back)` subscribes
 * to `project:updated` (full replace) and `project:deleted` (pop back).
 *
 * Right-top "…" menu (ActionSheetIOS) → Pin / Edit / Open on web / Delete.
 */
import { useCallback, useMemo, useState } from "react";
import {
  ActivityIndicator,
  Alert,
  Linking,
  Pressable,
  RefreshControl,
  ScrollView,
  View,
} from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";
import { Stack, router, useFocusEffect, useLocalSearchParams } from "expo-router";
import { Ionicons } from "@expo/vector-icons";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { Agent } from "@multica/core/types";
import { canAssignAgentToIssue } from "@multica/core/permissions/rules";
import { canDeleteProject } from "@multica/core/projects/deletion-permissions";
import { Text } from "@/components/ui/text";
import { Button } from "@/components/ui/button";
import { IconButton } from "@/components/ui/icon-button";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { AgentPickerSheet } from "@/components/chat/agent-picker-sheet";
import { ProjectChatView } from "@/components/project/project-chat-view";
import { ProjectHeaderCard } from "@/components/project/project-header-card";
import { ProjectPropertiesSection } from "@/components/project/project-properties-section";
import { ProjectRelatedIssues } from "@/components/project/project-related-issues";
import { ProjectResourcesSection } from "@/components/project/project-resources-section";
import {
  projectDetailOptions,
  projectResourcesOptions,
} from "@/data/queries/projects";
import { agentListOptions } from "@/data/queries/agents";
import { pendingChatTaskOptions, syncChatSessionQueries } from "@/data/queries/chat";
import { memberListOptions } from "@/data/queries/members";
import { workspaceListOptions } from "@/data/queries/workspaces";
import { issueKeys } from "@/data/queries/issue-keys";
import { useDeleteProject, useUpdateProject } from "@/data/mutations/projects";
import { pinListOptions } from "@/data/queries/pins";
import { useCreatePin, useDeletePin } from "@/data/mutations/pins";
import { useAuthStore } from "@/data/auth-store";
import { useChatSessionRealtime } from "@/data/realtime/use-chat-session-realtime";
import { useProjectRealtime } from "@/data/realtime/use-project-realtime";
import { useWorkspaceStore } from "@/data/workspace-store";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import {
  canActivateProjectChat,
  canUseProjectChat,
  isLeadSwapToUnboundBlocked,
  isProjectWorkbenchEnabled,
} from "@/lib/project-chat";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { cn } from "@/lib/utils";
import { useT } from "@/lib/i18n";
import { showActionSheet } from "@/lib/action-sheet";

type ProjectViewMode = "chat" | "details";
type LeadPickerMode = "activate" | "swap" | null;

export default function ProjectDetail() {
  const { id } = useLocalSearchParams<{ id: string }>();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const wsSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const qc = useQueryClient();
  const { colorScheme } = useColorScheme();
  const theme = THEME[colorScheme];

  const [viewMode, setViewMode] = useState<ProjectViewMode>("chat");
  const [leadPickerMode, setLeadPickerMode] = useState<LeadPickerMode>(null);

  const detail = useQuery(projectDetailOptions(wsId, id));
  const updateProject = useUpdateProject(id);
  const deleteProject = useDeleteProject(id);

  // Per-record realtime — when another client deletes the project we're
  // viewing, pop back so the user isn't stranded on a 404.
  useProjectRealtime(id, () => router.back());

  const onRefresh = useCallback(async () => {
    await Promise.all([
      detail.refetch(),
      qc.invalidateQueries({ queryKey: projectResourcesOptions(wsId, id).queryKey }),
      qc.invalidateQueries({
        queryKey: [...issueKeys.list(wsId), "byProject", id],
      }),
    ]);
  }, [detail, qc, wsId, id]);

  const project = detail.data;

  // EMPTY_PROJECT carries an empty id — parseWithFallback returned the
  // fallback because the response shape drifted. Treat as "not found".
  const projectMissing = !project || project.id === "";

  const userId = useAuthStore((s) => s.user?.id ?? null);
  const { data: workspaces = [] } = useQuery(workspaceListOptions());
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const { data: agents = [] } = useQuery(agentListOptions(wsId, { includeArchived: true }));
  const role = members.find((m) => m.user_id === userId)?.role ?? null;
  const isGuest = role === "guest";
  const currentWorkspace = workspaces.find((w) => w.id === wsId);
  const workbenchEnabled = isProjectWorkbenchEnabled(currentWorkspace);

  const accessCtx = { workbenchEnabled, userId, isGuest };
  const canChat = !projectMissing && canUseProjectChat(project, accessCtx);
  const activeChatSessionId = canChat ? (project.chat_session_id ?? null) : null;
  const canActivate =
    !projectMissing && canActivateProjectChat(project, accessCtx);
  const isArchived = Boolean(project?.archived_at);

  // Keep per-session realtime mounted at the screen level so toggling
  // Chat <-> Details never drops live updates, and resync on screen focus
  // to recover from updates that landed while away despite staleTime: Infinity.
  useChatSessionRealtime(activeChatSessionId);
  const pendingTaskQuery = useQuery(pendingChatTaskOptions(activeChatSessionId));
  useFocusEffect(
    useCallback(() => {
      if (!activeChatSessionId) return;
      void syncChatSessionQueries(qc, activeChatSessionId);
    }, [qc, activeChatSessionId]),
  );

  const invocableAgents = useMemo(
    () =>
      agents.filter(
        (a) =>
          !a.archived_at &&
          canAssignAgentToIssue(a, { userId, role }).allowed,
      ),
    [agents, userId, role],
  );

  const leadAgent = useMemo(
    () => agents.find((a) => a.id === project?.lead_agent_id) ?? null,
    [agents, project?.lead_agent_id],
  );

  const canDelete = !!project && canDeleteProject(project, userId, role, agents);
  const { data: pins } = useQuery(pinListOptions(wsId, userId));
  const isPinned =
    !!project &&
    !!pins?.some(
      (p) => p.item_type === "project" && p.item_id === project.id,
    );
  const createPin = useCreatePin();
  const deletePin = useDeletePin();
  const { t } = useT("projects");

  const handlePickLeadAgent = useCallback(
    async (agent: Agent) => {
      if (!project || updateProject.isPending) return;
      const mode = leadPickerMode;
      if (mode === "swap" && agent.id === project.lead_agent_id) return;
      if (
        mode === "swap" &&
        isLeadSwapToUnboundBlocked({
          targetRuntimeBound: isAgentRuntimeBound(agent),
          pendingTask: pendingTaskQuery.data,
          pendingTaskStatus: pendingTaskQuery.status,
          pendingTaskFetching: pendingTaskQuery.isFetching,
        })
      ) {
        const needsRefresh =
          pendingTaskQuery.status !== "success" || pendingTaskQuery.isFetching;
        if (needsRefresh) {
          Alert.alert(
            t("chat.swap_blocked_title"),
            t("chat.swap_blocked_unbound_unverified"),
            [
              { text: t("common:actions.cancel"), style: "cancel" },
              {
                text: t("common:actions.retry"),
                onPress: () => {
                  void pendingTaskQuery.refetch();
                },
              },
            ],
          );
        } else {
          Alert.alert(
            t("chat.swap_blocked_title"),
            t("chat.swap_blocked_unbound_pending"),
          );
        }
        return;
      }
      try {
        await updateProject.mutateAsync(
          mode === "activate"
            ? { lead_agent_id: agent.id, trigger_lead_kickoff: true }
            : { lead_agent_id: agent.id },
        );
        if (mode === "activate") {
          setViewMode("chat");
        }
      } catch (err) {
        const title =
          mode === "activate"
            ? t("chat.activate_failed")
            : t("chat.swap_failed");
        Alert.alert(
          title,
          err instanceof Error ? err.message : t("common:states.error"),
        );
      }
    },
    [
      leadPickerMode,
      pendingTaskQuery,
      project,
      t,
      updateProject,
    ],
  );

  const onPressMore = () => {
    if (!project) return;
    const wsUrl = process.env.EXPO_PUBLIC_WEB_URL;
    const actions = ["cancel", isPinned ? "unpin" : "pin"];
    if (!isGuest) actions.push("edit");
    if (wsUrl) actions.push("open_web");
    if (canDelete) actions.push("delete");
    const options = actions.map((action) =>
      action === "cancel"
        ? t("common:actions.cancel")
        : action === "pin"
          ? t("menu.pin")
          : action === "unpin"
            ? t("menu.unpin")
            : action === "edit"
              ? t("menu.edit_details")
              : action === "open_web"
                ? t("menu.open_web")
                : t("common:actions.delete"),
    );
    const destructiveIndex = actions.indexOf("delete");
    showActionSheet(
      {
        options,
        cancelButtonIndex: 0,
        destructiveButtonIndex: destructiveIndex >= 0 ? destructiveIndex : undefined,
      },
      (i) => {
        const action = actions[i];
        if (action === "pin") {
          createPin.mutate({ item_type: "project", item_id: project.id });
          return;
        }
        if (action === "unpin") {
          deletePin.mutate({ itemType: "project", itemId: project.id });
          return;
        }
        if (action === "edit") {
          if (wsSlug) router.push(`/${wsSlug}/project/${id}/edit`);
          return;
        }
        if (action === "open_web" && wsUrl) {
          Linking.openURL(`${wsUrl}/${wsSlug}/projects/${id}`);
          return;
        }
        if (action === "delete" && canDelete) {
          onDelete();
        }
      },
    );
  };

  const onDelete = () => {
    Alert.alert(
      t("delete.title"),
      t("delete.message"),
      [
        { text: t("common:actions.cancel"), style: "cancel" },
        {
          text: t("common:actions.delete"),
          style: "destructive",
          onPress: () => {
            deleteProject.mutate(undefined, {
              onSuccess: () => router.back(),
            });
          },
        },
      ],
    );
  };

  const showChatView = canChat && viewMode === "chat";

  return (
    <SafeAreaView className="flex-1 bg-background" edges={["bottom"]}>
      <Stack.Screen
        options={{
          title: project?.title || t("navigation:routes.project"),
          headerBackTitle: t("common:actions.back"),
          headerRight: project
            ? () => (
                <IconButton
                  name="ellipsis-horizontal"
                  onPress={onPressMore}
                  accessibilityLabel={t("menu.project_actions")}
                />
              )
            : undefined,
        }}
      />
      {detail.isLoading ? (
        <View className="flex-1 items-center justify-center">
          <ActivityIndicator />
        </View>
      ) : detail.error || projectMissing ? (
        <View className="flex-1 items-center justify-center px-6 gap-3">
          <Text className="text-sm text-destructive text-center">
            {t("errors.load_failed", {
              message:
                detail.error instanceof Error
                  ? detail.error.message
                  : "not found",
            })}
          </Text>
          <Button variant="outline" onPress={() => detail.refetch()}>
            <Text>{t("common:actions.retry")}</Text>
          </Button>
        </View>
      ) : (
        <View className="flex-1">
          {canChat ? (
            <View className="flex-row items-center justify-between gap-2 border-b border-border bg-background px-3 py-2">
              <View className="flex-row items-center rounded-lg bg-secondary/70 p-0.5 shrink-0">
                <Pressable
                  onPress={() => setViewMode("chat")}
                  accessibilityRole="tab"
                  accessibilityState={{ selected: viewMode === "chat" }}
                  className={cn(
                    "rounded-md px-3 py-1 shrink-0",
                    viewMode === "chat" && "bg-background",
                  )}
                >
                  <Text
                    numberOfLines={1}
                    className={cn(
                      "text-xs font-medium",
                      viewMode === "chat"
                        ? "text-foreground"
                        : "text-muted-foreground",
                    )}
                  >
                    {t("chat.tab_chat")}
                  </Text>
                </Pressable>
                <Pressable
                  onPress={() => setViewMode("details")}
                  accessibilityRole="tab"
                  accessibilityState={{ selected: viewMode === "details" }}
                  className={cn(
                    "rounded-md px-3 py-1 shrink-0",
                    viewMode === "details" && "bg-background",
                  )}
                >
                  <Text
                    numberOfLines={1}
                    className={cn(
                      "text-xs font-medium",
                      viewMode === "details"
                        ? "text-foreground"
                        : "text-muted-foreground",
                    )}
                  >
                    {t("chat.tab_details")}
                  </Text>
                </Pressable>
              </View>

              <Pressable
                onPress={() => setLeadPickerMode("swap")}
                disabled={isArchived || updateProject.isPending || invocableAgents.length === 0}
                accessibilityRole="button"
                accessibilityLabel={t("chat.swap_picker_title")}
                className={cn(
                  "flex-row items-center gap-1.5 rounded-full border border-border bg-secondary/40 px-2.5 py-1 flex-shrink min-w-0 max-w-[55%]",
                  (isArchived || updateProject.isPending) && "opacity-50",
                )}
              >
                {leadAgent ? (
                  <ActorAvatar
                    type="agent"
                    id={leadAgent.id}
                    size={18}
                    showPresence
                  />
                ) : null}
                <Text
                  className="text-xs font-medium text-foreground flex-shrink"
                  numberOfLines={1}
                >
                  {leadAgent?.name ?? t("chat.lead_agent")}
                </Text>
                {!isArchived ? (
                  <Ionicons
                    name="chevron-down"
                    size={12}
                    color={theme.mutedForeground}
                  />
                ) : null}
              </Pressable>
            </View>
          ) : null}

          {showChatView && project.chat_session_id ? (
            <ProjectChatView
              key={project.id}
              project={project}
              sessionId={project.chat_session_id}
            />
          ) : (
            <ScrollView
              contentContainerClassName="pb-10"
              refreshControl={
                <RefreshControl
                  refreshing={detail.isRefetching}
                  onRefresh={onRefresh}
                />
              }
              keyboardDismissMode="on-drag"
            >
              <ProjectHeaderCard
                project={project}
                onEdit={() => {
                  if (wsSlug && !isGuest) router.push(`/${wsSlug}/project/${id}/edit`);
                }}
              />
              {canActivate && invocableAgents.length > 0 ? (
                <Pressable
                  onPress={() => setLeadPickerMode("activate")}
                  disabled={updateProject.isPending}
                  className="flex-row items-center gap-3 border-b border-border bg-secondary/30 px-4 py-3 active:bg-secondary"
                >
                  <Ionicons
                    name="chatbubble-ellipses-outline"
                    size={18}
                    color={theme.foreground}
                  />
                  <View className="flex-1 gap-0.5">
                    <Text className="text-sm font-medium text-foreground">
                      {t("chat.activate_title")}
                    </Text>
                    <Text className="text-xs text-muted-foreground">
                      {t("chat.activate_description")}
                    </Text>
                  </View>
                  <Ionicons
                    name="chevron-forward"
                    size={14}
                    color={theme.mutedForeground}
                  />
                </Pressable>
              ) : null}
              <ProjectPropertiesSection
                project={project}
                onPressStatus={() => {
                  if (wsSlug && !isGuest)
                    router.push({
                      pathname: "/[workspace]/project/[id]/picker/status",
                      params: { workspace: wsSlug, id },
                    });
                }}
                onPressPriority={() => {
                  if (wsSlug && !isGuest)
                    router.push({
                      pathname: "/[workspace]/project/[id]/picker/priority",
                      params: { workspace: wsSlug, id },
                    });
                }}
                onPressLead={() => {
                  if (wsSlug && !isGuest)
                    router.push({
                      pathname: "/[workspace]/project/[id]/picker/lead",
                      params: { workspace: wsSlug, id },
                    });
                }}
                onPressLeadAgent={
                  canChat ? () => setLeadPickerMode("swap") : undefined
                }
                leadAgentDisabled={isArchived || updateProject.isPending}
              />
              <ProjectResourcesSection
                projectId={id}
                onAdd={() => {
                  if (wsSlug && !isGuest)
                    router.push({
                      pathname: "/[workspace]/project/[id]/add-resource",
                      params: { workspace: wsSlug, id },
                    });
                }}
              />
              <View className="h-3" />
              <ProjectRelatedIssues projectId={id} />
            </ScrollView>
          )}
        </View>
      )}

      <AgentPickerSheet
        visible={leadPickerMode !== null}
        agents={invocableAgents}
        currentAgentId={project?.lead_agent_id ?? null}
        title={
          leadPickerMode === "activate"
            ? t("chat.activate_picker_title")
            : t("chat.swap_picker_title")
        }
        subtitle={
          leadPickerMode === "activate"
            ? t("chat.private_note")
            : t("chat.swap_picker_hint")
        }
        allowUnbound
        onPick={(agent) => {
          void handlePickLeadAgent(agent);
        }}
        onClose={() => setLeadPickerMode(null)}
      />
    </SafeAreaView>
  );
}
