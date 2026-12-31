/**
 * Centred, tappable title region for the Chat tab's native Stack header.
 * Rendered as `headerTitle: () => <ChatTitleButton ... />` so iOS positions
 * it where it expects the screen title, but the whole region is a Pressable
 * — tap opens the sessions + agent picker sheet.
 */
import { Pressable, View } from "react-native";
import type { Agent, ChatSession, Squad } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { chatSessionDisplayTitle } from "@/lib/chat-session-title";
import { useT } from "@/lib/i18n";

interface Props {
  currentSession: ChatSession | null;
  currentAgent: Agent | null;
  squad?: Squad;
  onPress: () => void;
}

export function ChatTitleButton({
  currentSession,
  currentAgent,
  squad,
  onPress,
}: Props) {
  const { t } = useT("chat");
  const agentName = squad?.name ?? currentAgent?.name ?? t("title.fallback");
  const subtitle = chatSessionDisplayTitle(currentSession?.title, t);

  return (
    <Pressable
      onPress={onPress}
      hitSlop={4}
      className="flex-row items-center gap-2 px-2 py-1 rounded-lg active:bg-secondary min-w-0 max-w-full"
      accessibilityRole="button"
      accessibilityLabel={t("a11y.sessions_agent_picker")}
    >
      <ActorAvatar
        type={squad ? "squad" : currentAgent ? "agent" : null}
        id={squad?.id ?? currentAgent?.id ?? null}
        size={24}
        showPresence={!squad}
      />
      <View className="flex-1 min-w-0">
        <View className="flex-row items-center gap-1 min-w-0">
          <Text
            className="text-base font-semibold text-foreground shrink"
            numberOfLines={1}
          >
            {agentName}
          </Text>
          <Text className="text-xs text-muted-foreground shrink-0">▼</Text>
        </View>
        <Text
          className="text-xs text-muted-foreground"
          numberOfLines={1}
        >
          {subtitle}
        </Text>
      </View>
    </Pressable>
  );
}
