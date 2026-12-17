import { Pressable, View } from "react-native";
import { useQuery } from "@tanstack/react-query";
import { Ionicons } from "@expo/vector-icons";
import type { Issue } from "@multica/core/types";
import { Text } from "@/components/ui/text";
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
 */
export function StandbyBanner({ issue }: { issue: Issue }) {
  const { t } = useT("issues");
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const { isParked, labelOf } = useIssueStatuses();
  const { getName } = useActorLookup();
  const updateIssue = useUpdateIssue(issue.id);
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

  return (
    <View className="flex-row items-center justify-between gap-3 rounded-lg border border-border bg-secondary/60 px-3 py-2.5">
      <View className="flex-1 flex-row items-center gap-2">
        <Ionicons name="pause-circle-outline" size={16} color={mutedFg} />
        <Text className="flex-1 text-xs text-foreground">
          {t("parked.banner_agent", { name: assigneeName, status: statusName })}
        </Text>
      </View>
      <Pressable
        disabled={updateIssue.isPending}
        onPress={() => updateIssue.mutate({ status: "todo" })}
        className="rounded-md bg-primary px-2.5 py-1.5 active:opacity-80"
      >
        <Text className="text-xs font-medium text-primary-foreground">
          {t("parked.banner_move_and_start")}
        </Text>
      </Pressable>
    </View>
  );
}
