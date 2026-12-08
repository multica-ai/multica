/**
 * Centred, tappable title region for the Chat tab's native Stack header.
 * Rendered as `headerTitle: () => <ChatTitleButton ... />` so iOS positions
 * it where it expects the screen title, but the whole region is a Pressable
 * — tap opens the sessions + agent picker sheet.
 */
import { Pressable, View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import type { Agent, ChatSession } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { ActorAvatar } from "@/components/ui/actor-avatar";
import { chatSessionDisplayTitle } from "@/lib/chat-session-title";
import { useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

interface Props {
  currentSession: ChatSession | null;
  currentAgent: Agent | null;
  onPress: () => void;
}

export function ChatTitleButton({
  currentSession,
  currentAgent,
  onPress,
}: Props) {
  const { t } = useT("chat");
  const { colorScheme } = useColorScheme();
  const agentName = currentAgent?.name ?? t("title.fallback");
  const subtitle = chatSessionDisplayTitle(currentSession?.title, t);

  return (
    <Pressable
      onPress={onPress}
      hitSlop={6}
      className="max-w-full flex-row items-center gap-2.5 rounded-full px-2 py-1.5 active:bg-secondary/60"
      accessibilityRole="button"
      accessibilityLabel={t("a11y.sessions_agent_picker")}
    >
      <ActorAvatar
        type={currentAgent ? "agent" : null}
        id={currentAgent?.id ?? null}
        size={32}
        showPresence
      />
      <View className="min-w-0">
        <View className="flex-row items-center gap-1">
          <Text
            className="max-w-[150px] text-body font-semibold text-foreground"
            numberOfLines={1}
          >
            {agentName}
          </Text>
          <Ionicons
            name="chevron-down"
            size={12}
            color={THEME[colorScheme].textTertiary}
          />
        </View>
        <Text
          className="max-w-[170px] text-caption text-tertiary"
          numberOfLines={1}
        >
          {subtitle}
        </Text>
      </View>
    </Pressable>
  );
}
