/**
 * Project properties section. Tappable rows for Status / Priority / Lead.
 * Each row opens a picker sheet via the corresponding `onPress*` callback.
 *
 * Layout mirrors iOS Settings rows: label on left, current value on right
 * with a disclosure chevron, full-width separator below each row. Tapping
 * anywhere on the row triggers the picker.
 *
 * Lead supports both member and agent (Project.lead_type), resolved via
 * useActorLookup so it shares the same lookup with my-issues + issue detail.
 */
import { Pressable, View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import type { Project } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { ProjectStatusIcon } from "@/components/ui/project-status-icon";
import { ProjectPriorityIcon } from "@/components/ui/project-priority-icon";
import {
  projectPriorityLabel,
  projectStatusLabel,
} from "@/lib/project-status";
import { useActorLookup } from "@/data/use-actor-name";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { useT } from "@/lib/i18n";

interface Props {
  project: Project;
  onPressStatus: () => void;
  onPressPriority: () => void;
  onPressLead: () => void;
  /** Shown separately from legacy `lead` when Project Chat is active for the owner. */
  onPressLeadAgent?: () => void;
  leadAgentDisabled?: boolean;
}

export function ProjectPropertiesSection({
  project,
  onPressStatus,
  onPressPriority,
  onPressLead,
  onPressLeadAgent,
  leadAgentDisabled = false,
}: Props) {
  const { getName } = useActorLookup();
  const { t } = useT("projects");
  const leadName =
    project.lead_type && project.lead_id
      ? getName(project.lead_type, project.lead_id)
      : null;
  const leadAgentName = project.lead_agent_id
    ? getName("agent", project.lead_agent_id)
    : null;

  return (
    <View className="border-y border-border bg-background">
      <Row
        label={t("properties.status")}
        onPress={onPressStatus}
        left={<ProjectStatusIcon status={project.status} size={16} />}
        right={
          <Text className="flex-1 text-sm text-foreground" numberOfLines={1}>
            {projectStatusLabel(project.status)}
          </Text>
        }
      />
      <Separator />
      <Row
        label={t("properties.priority")}
        onPress={onPressPriority}
        left={<ProjectPriorityIcon priority={project.priority} size={16} />}
        right={
          <Text className="flex-1 text-sm text-foreground" numberOfLines={1}>
            {projectPriorityLabel(project.priority)}
          </Text>
        }
      />
      <Separator />
      <Row
        label={t("properties.lead")}
        onPress={onPressLead}
        left={
          leadName ? (
            <ActorAvatar
              type={project.lead_type}
              id={project.lead_id}
              size={20}
              showPresence
            />
          ) : (
            <PlaceholderAvatar />
          )
        }
        right={
          <Text
            numberOfLines={1}
            className={
              leadName
                ? "flex-1 text-sm text-foreground"
                : "flex-1 text-sm text-muted-foreground"
            }
          >
            {leadName ?? t("properties.unassigned")}
          </Text>
        }
      />
      {onPressLeadAgent && project.lead_agent_id ? (
        <>
          <Separator />
          <Row
            label={t("properties.lead_agent")}
            onPress={onPressLeadAgent}
            disabled={leadAgentDisabled}
            left={
              <ActorAvatar
                type="agent"
                id={project.lead_agent_id}
                size={20}
                showPresence
              />
            }
            right={
              <Text className="flex-1 text-sm text-foreground" numberOfLines={1}>
                {leadAgentName ?? t("chat.lead_agent")}
              </Text>
            }
          />
        </>
      ) : null}
    </View>
  );
}

function Row({
  label,
  onPress,
  disabled = false,
  left,
  right,
}: {
  label: string;
  onPress: () => void;
  disabled?: boolean;
  left: React.ReactNode;
  right: React.ReactNode;
}) {
  return (
    <Pressable
      onPress={onPress}
      disabled={disabled}
      className="flex-row items-center gap-3 px-4 py-3 active:bg-secondary"
    >
      <Text
        className="text-sm text-muted-foreground min-w-28 max-w-[42%] shrink-0"
        numberOfLines={1}
      >
        {label}
      </Text>
      <View className="flex-row items-center gap-2 flex-1 min-w-0">
        {left}
        {right}
      </View>
      {!disabled ? <Chevron /> : null}
    </Pressable>
  );
}

function Separator() {
  return <View className="h-px bg-border ml-4" />;
}

function Chevron() {
  const { colorScheme } = useColorScheme();
  return (
    <Ionicons
      name="chevron-forward"
      size={14}
      color={THEME[colorScheme].mutedForeground}
    />
  );
}

function PlaceholderAvatar() {
  return (
    <View
      style={{ width: 20, height: 20, borderRadius: 10 }}
      className="border border-dashed border-muted-foreground/40"
    />
  );
}
