/**
 * Inline notice rendered above the chat input when the active agent's
 * runtime isn't reachable. Mirror of
 * `packages/views/chat/components/offline-banner.tsx`.
 *
 * Two states render copy:
 *   - `unstable` (runtime offline < 5 min) → amber, "may reconnect"
 *   - `offline`  (runtime offline ≥ 5 min) → muted, "won't run until back"
 *
 * Loading silence: `undefined` and the implicit "online" case render nothing.
 * The chat composer never sees a speculative offline flash during the cold
 * fetch window — copy only appears when there's a real-world implication for
 * the message the user is about to send.
 */
import { Ionicons } from "@expo/vector-icons";
import { View } from "react-native";
import type { AgentAvailability } from "@multica/core/agents";
import { Text } from "@/components/ui/text";
import { useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

interface Props {
  /** Display name for the copy. */
  agentName?: string;
  /**
   * Resolved presence availability. Pass `undefined` to suppress the banner
   * — we only surface known offline / unstable states, never speculative
   * copy during loading.
   */
  availability: AgentAvailability | undefined;
}

export function OfflineBanner({ agentName, availability }: Props) {
  const { t } = useT("chat");
  const { colorScheme } = useColorScheme();
  if (availability !== "offline" && availability !== "unstable") return null;
  const name = agentName?.trim() || t("title.this_agent");

  if (availability === "unstable") {
    return (
      <View className="mx-3 mb-1.5 flex-row items-center gap-1.5 rounded-lg bg-warning/15 px-3 py-2">
        <Ionicons
          name="alert-circle-outline"
          size={14}
          color={THEME[colorScheme].warning}
        />
        <Text
          className="flex-1 text-footnote text-warning"
          numberOfLines={1}
        >
          {t("banners.offline_unstable", { name })}
        </Text>
      </View>
    );
  }

  return (
    <View className="mx-3 mb-1.5 flex-row items-center gap-1.5 rounded-lg bg-secondary px-3 py-2">
      <Ionicons
        name="cloud-offline-outline"
        size={14}
        color={THEME[colorScheme].textTertiary}
      />
      <Text
        className="flex-1 text-footnote text-muted-foreground"
        numberOfLines={1}
      >
        {t("banners.offline", { name })}
      </Text>
    </View>
  );
}
