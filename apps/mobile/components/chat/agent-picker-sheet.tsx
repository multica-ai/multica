/**
 * Agent picker — bottom sheet listing agents the current user can assign /
 * chat with. Shown when the user taps `+ New Chat` and the workspace has
 * more than one usable agent; with exactly one, the chat screen skips this
 * sheet and goes straight to the blank state for that agent.
 *
 * Filtering is delegated to the caller (the screen passes a pre-filtered
 * `agents` list) so the same filter logic — archived + canAssignAgentToIssue
 * + order — stays in one place.
 *
 * Presented as a lightweight bottom sheet so agent selection shares the same
 * spatial model as the native formSheet routes.
 */
import { Modal, Pressable, ScrollView, View } from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import type { Agent } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { SheetHeader } from "@/components/ui/sheet-header";
import { cn } from "@/lib/utils";
import { isAgentRuntimeBound } from "@/lib/is-agent-runtime-bound";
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
  const insets = useSafeAreaInsets();

  return (
    <Modal
      visible={visible}
      transparent
      animationType="fade"
      onRequestClose={onClose}
    >
      <View className="flex-1 justify-end bg-black/40">
        <Pressable
          className="absolute inset-0"
          onPress={onClose}
          accessibilityRole="button"
          accessibilityLabel={t("common:actions.close")}
        />
        <View
          className="max-h-[75%] overflow-hidden rounded-t-4xl border-t border-border/60 bg-card"
          style={{ paddingBottom: insets.bottom + 8 }}
        >
          <View className="items-center pb-0.5 pt-2.5">
            <View className="h-1 w-9 rounded-full bg-border-strong/50" />
          </View>
          <SheetHeader title={t("picker.title")} onClose={onClose} />

          <ScrollView
            className="flex-shrink"
            showsVerticalScrollIndicator={false}
          >
            {agents.length === 0 ? (
              <View className="px-4 py-10">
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
                      "min-h-[64px] flex-row items-center gap-3 border-b border-border/50 px-4 py-2.5 active:bg-secondary/60",
                      selected && "bg-secondary/45",
                      !runtimeBound && "opacity-50",
                    )}
                  >
                    <ActorAvatar
                      type="agent"
                      id={agent.id}
                      size={38}
                      showPresence
                    />
                    <View className="min-w-0 flex-1">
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
      </View>
    </Modal>
  );
}
