/**
 * Agent picker — bottom Modal listing agents the current user can assign /
 * chat with. Shown when the user taps `+ New Chat` and the workspace has
 * more than one usable agent; with exactly one, the chat screen skips this
 * sheet and goes straight to the blank state for that agent.
 *
 * Filtering is delegated to the caller (the screen passes a pre-filtered
 * `agents` list) so the same filter logic — archived + canAssignAgentToIssue
 * + order — stays in one place.
 *
 * Layout mirrors `components/issue/my-issues-filter-sheet.tsx`: transparent
 * Modal + dimmed backdrop + centered card. Bottom-sheet anchoring would be
 * nicer but the current codebase doesn't pull in a bottom-sheet lib and
 * centered cards already work well on iOS.
 */
import { Modal, Pressable, ScrollView, View } from "react-native";
import type { Agent, Squad } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { cn } from "@/lib/utils";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import { continuousCorners } from "@/lib/radius";
import { useT } from "@/lib/i18n";

interface Props {
  visible: boolean;
  agents: Agent[];
  squads?: Squad[];
  currentSquadId?: string | null;
  currentAgentId: string | null;
  onPick: (agent: Agent, squad?: Squad) => void;
  onClose: () => void;
  title?: string;
  subtitle?: string;
  allowUnbound?: boolean;
}

export function AgentPickerSheet({
  visible,
  agents,
  squads = [],
  currentSquadId,
  currentAgentId,
  onPick,
  onClose,
  title,
  subtitle,
  allowUnbound = false,
}: Props) {
  const { t } = useT("chat");
  const leaders = new Map(agents.map((agent) => [agent.id, agent]));
  const choices: { agent: Agent; squad?: Squad }[] = agents.map((agent) => ({ agent }));
  for (const squad of squads) {
    const agent = leaders.get(squad.leader_id);
    if (agent) choices.push({ agent, squad });
  }

  return (
    <Modal
      visible={visible}
      transparent
      animationType="fade"
      onRequestClose={onClose}
    >
      <Pressable className="flex-1 bg-black/40" onPress={onClose}>
        <View className="flex-1 items-center justify-center px-6">
          <Pressable onPress={() => {}} className="w-full max-w-sm">
            <View
              className="bg-popover rounded-xl overflow-hidden"
              style={continuousCorners}
            >
              <View className="px-4 py-3 border-b border-border gap-0.5">
                <Text className="text-base font-semibold text-foreground">
                  {title ?? (squads.length ? t("picker.choose_recipient") : t("picker.title"))}
                </Text>
                {subtitle ? (
                  <Text className="text-xs text-muted-foreground">
                    {subtitle}
                  </Text>
                ) : null}
              </View>

              <ScrollView className="max-h-96">
                {agents.length === 0 ? (
                  <View className="px-4 py-8">
                    <Text className="text-sm text-muted-foreground text-center">
                      {t("picker.empty")}
                    </Text>
                  </View>
                ) : (
                  choices.map(({ agent, squad }) => {
                    const selected = squad
                      ? squad.id === currentSquadId
                      : !currentSquadId && agent.id === currentAgentId;
                    const recipient = squad ?? agent;
                    const runtimeBound = isAgentRuntimeBound(agent);
                    const disabled = !allowUnbound && !runtimeBound;
                    return (
                      <Pressable
                        key={recipient.id}
                        disabled={disabled}
                        onPress={() => {
                          onPick(agent, squad);
                          onClose();
                        }}
                        className={cn(
                          "flex-row items-center gap-3 px-4 py-3 active:bg-secondary",
                          selected && "bg-secondary/60",
                          disabled && "opacity-50",
                        )}
                      >
                        <ActorAvatar type={squad ? "squad" : "agent"} id={recipient.id} size={32} showPresence={!squad} />
                        <View className="flex-1 min-w-0">
                          <Text
                            className="text-sm font-medium text-foreground"
                            numberOfLines={1}
                          >
                            {recipient.name}
                          </Text>
                          {recipient.description ? (
                            <Text
                              className="text-xs text-muted-foreground mt-0.5"
                              numberOfLines={1}
                            >
                              {recipient.description}
                            </Text>
                          ) : null}
                        </View>
                        {squad ? <Text className="text-xs text-muted-foreground">{t("picker.squad")}</Text> : null}
                        {!runtimeBound ? (
                          <Text
                            className="text-xs font-medium text-warning shrink-0"
                            numberOfLines={1}
                          >
                            {t("picker.needs_runtime")}
                          </Text>
                        ) : null}
                        {selected ? (
                          <Text className="text-sm text-primary font-semibold shrink-0">
                            ✓
                          </Text>
                        ) : null}
                      </Pressable>
                    );
                  })
                )}
              </ScrollView>
            </View>
          </Pressable>
        </View>
      </Pressable>
    </Modal>
  );
}
