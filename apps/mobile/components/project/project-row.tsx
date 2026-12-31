/**
 * Project list row. Mirrors the IssueRow layout shape from
 * `(tabs)/my-issues.tsx` (left icon + flex title + right column for
 * counts + time stacked vertically in the right column).
 *
 * Layout:
 *   [📦 icon]  Project title          [3/12]
 *              [● in progress] [▍▍ high]   2d ago
 */
import { Pressable, View } from "react-native";
import type { Project } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ProjectIcon } from "@/components/ui/project-icon";
import { ProjectStatusIcon } from "@/components/ui/project-status-icon";
import { ProjectPriorityIcon } from "@/components/ui/project-priority-icon";
import {
  projectPriorityLabel,
  projectStatusLabel,
} from "@/lib/project-status";
import { timeAgo } from "@/lib/time-ago";
import { TABULAR_NUMS } from "@/lib/typography";

interface Props {
  project: Project;
  onPress: () => void;
}

export function ProjectRow({ project, onPress }: Props) {
  const totalIssues = project.issue_count;
  const showCount = totalIssues > 0;

  return (
    <Pressable onPress={onPress} className="active:bg-secondary px-4 py-3">
      <View className="flex-row items-start gap-3">
        <ProjectIcon icon={project.icon} size="lg" />
        <View className="flex-1 min-w-0 gap-1">
          <Text
            className="text-base text-foreground font-medium"
            numberOfLines={1}
          >
            {project.title}
          </Text>
          <View className="flex-row flex-wrap items-center gap-x-3 gap-y-1">
            <View className="flex-row items-center gap-1.5 shrink-0">
              <ProjectStatusIcon status={project.status} size={12} />
              <Text className="text-xs text-muted-foreground" numberOfLines={1}>
                {projectStatusLabel(project.status)}
              </Text>
            </View>
            {project.priority !== "none" ? (
              <View className="flex-row items-center gap-1.5 shrink-0">
                <ProjectPriorityIcon priority={project.priority} size={12} />
                <Text className="text-xs text-muted-foreground" numberOfLines={1}>
                  {projectPriorityLabel(project.priority)}
                </Text>
              </View>
            ) : null}
          </View>
        </View>
        <View className="items-end gap-1 shrink-0">
          {showCount ? (
            <Text
              className="text-xs text-muted-foreground"
              numberOfLines={1}
              style={TABULAR_NUMS}
            >
              {project.done_count}/{totalIssues}
            </Text>
          ) : (
            <Text className="text-xs text-muted-foreground/60" numberOfLines={1}>
              —
            </Text>
          )}
          <Text
            className="text-[11px] text-muted-foreground/70"
            numberOfLines={1}
          >
            {timeAgo(project.updated_at)}
          </Text>
        </View>
      </View>
    </Pressable>
  );
}
