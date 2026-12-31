import { useState } from "react";
import { Alert, Pressable, View } from "react-native";
import { useQuery } from "@tanstack/react-query";
import { Ionicons } from "@expo/vector-icons";
import type { Issue } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { api, ApiError } from "@/data/api";
import { issueActiveTasksOptions } from "@/data/queries/issues";
import { useUpdateIssue } from "@/data/mutations/issues";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useActorLookup } from "@/data/use-actor-name";
import { useIssueStatuses } from "@/lib/use-issue-statuses";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { useT } from "@/lib/i18n";

/**
 * Standby banner rendered inside `IssueHeaderCard` when an agent or squad is
 * assigned while the issue is in a parked status with no active runs.
 *
 * Previews workflow handoff before moving to `todo` so a project workflow that
 * hands off on `todo` never silently reassigns the issue to another handler.
 */
export function StandbyBanner({ issue }: { issue: Issue }) {
  const { t } = useT("issues");
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { isParked, labelOf } = useIssueStatuses();
  const { getName } = useActorLookup();
  const updateIssue = useUpdateIssue(issue.id);
  const [checkingHandoff, setCheckingHandoff] = useState(false);
  const { colorScheme } = useColorScheme();
  const mutedFg = THEME[colorScheme].mutedForeground;

  const isAgentLike =
    (issue.assignee_type === "agent" || issue.assignee_type === "squad") &&
    !!issue.assignee_id;
  const candidate = isAgentLike && isParked(issue.status);

  const { data: activeTasks = [] } = useQuery({
    ...issueActiveTasksOptions(wsId, issue.id),
    enabled: candidate,
  });

  if (!candidate || activeTasks.length > 0) return null;

  const assigneeName = getName(issue.assignee_type, issue.assignee_id);
  const statusName = labelOf(issue.status);

  const handleMoveToTodo = async () => {
    if (checkingHandoff || updateIssue.isPending) return;
    setCheckingHandoff(true);
    try {
      const preview = await api.previewWorkflowHandoff(
        issue.id,
        "todo",
        issue.project_id ?? undefined,
      );
      if (preview.handoff) {
        const handlerName =
          preview.handler_type && preview.handler_id
            ? getName(preview.handler_type, preview.handler_id)
            : preview.workflow_name;
        Alert.alert(
          t("parked.handoff_alert_title", { status: labelOf("todo") }),
          t("parked.handoff_alert_message", {
            name: handlerName,
            status: labelOf("todo"),
          }),
          [
            { text: t("common:actions.cancel"), style: "cancel" },
            {
              text: t("parked.handoff_alert_confirm"),
              onPress: () => updateIssue.mutate({ status: "todo" }),
            },
          ],
        );
        return;
      }
      updateIssue.mutate({ status: "todo" });
    } catch (err) {
      // Rolling-deploy fallback: an older server without the preview endpoint
      // answers 404; any other failure blocks silent reassignment and surfaces.
      if (err instanceof ApiError && err.status === 404) {
        updateIssue.mutate({ status: "todo" });
        return;
      }
      Alert.alert(
        t("form.save_failed"),
        err instanceof Error ? err.message : t("common:states.error"),
      );
    } finally {
      setCheckingHandoff(false);
    }
  };

  return (
    <View className="flex-row flex-wrap items-center justify-between gap-x-3 gap-y-2 rounded-lg border border-border bg-secondary/60 px-3 py-2.5">
      <View className="flex-1 min-w-[160px] flex-row items-center gap-2">
        <Ionicons name="pause-circle-outline" size={16} color={mutedFg} />
        <Text className="flex-1 text-xs text-foreground">
          {t("parked.banner_agent", { name: assigneeName, status: statusName })}
        </Text>
      </View>
      <Pressable
        disabled={checkingHandoff || updateIssue.isPending}
        onPress={() => void handleMoveToTodo()}
        className="shrink-0 max-w-full rounded-md bg-primary px-2.5 py-1.5 active:opacity-80"
      >
        <Text
          className="text-xs font-medium text-primary-foreground"
          numberOfLines={1}
        >
          {t("parked.banner_move_and_start")}
        </Text>
      </Pressable>
    </View>
  );
}
