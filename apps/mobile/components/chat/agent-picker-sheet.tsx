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
import type { Agent } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { cn } from "@/lib/utils";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
import { continuousCorners } from "@/lib/radius";
import { useT } from "@/lib/i18n";

interface Props {
  visible: boolean;
  agents: Agent[];
  currentAgentId: string | null;
  onPick: (agent: Agent) => void;
  onClose: () => void;
}

export function AgentPickerSheet({
  visible,
  agents,
  currentAgentId,
  onPick,
  onClose,
}: Props) {
  const { t } = useT("chat");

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
              <View className="border-b border-border px-4 py-4">
                <Text className="text-title font-semibold text-foreground">
                  {t("picker.title")}
                </Text>
              </View>

              <ScrollView className="max-h-96">
                {agents.length === 0 ? (
                  <View className="px-4 py-8">
                    <Text className="text-center text-body-sm text-muted-foreground">
                      {t("picker.empty")}
                    </Text>
                  </View>
                ) : (
                  agents.map((agent) => {
                    const selected = agent.id === currentAgentId;
                    const runtimeBound = isAgentRuntimeBound(agent);
                    return (
                      <Pressable
                        key={agent.id}
                        disabled={!runtimeBound}
                        onPress={() => {
                          onPick(agent);
                          onClose();
                        }}
                        className={cn(
                          "min-h-[60px] flex-row items-center gap-3 px-4 py-2.5 active:bg-secondary/60",
                          selected && "bg-secondary/45",
                          !runtimeBound && "opacity-50",
                        )}
                      >
                        <ActorAvatar type="agent" id={agent.id} size={36} showPresence />
                        <View className="flex-1">
                          <Text
                            className="text-body-sm font-medium text-foreground"
                            numberOfLines={1}
                          >
                            {agent.name}
                          </Text>
                          {agent.description ? (
                            <Text
                              className="mt-0.5 text-footnote text-tertiary"
                              numberOfLines={1}
                            >
                              {agent.description}
                            </Text>
                          ) : null}
                        </View>
                        {!runtimeBound ? (
                          <Text className="text-caption font-medium text-warning">
                            {t("picker.needs_runtime")}
                          </Text>
                        ) : null}
                        {selected ? (
                          <Text className="text-body-sm font-semibold text-brand-text">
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
