import { View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import { useT } from "@/lib/i18n";
import { THEME } from "@/lib/theme";
import { useColorScheme } from "@/lib/use-color-scheme";

export function StatusTick({ sending }: { sending: boolean }) {
  const { colorScheme } = useColorScheme();
  const { t } = useT("chat");
  return (
    <View
      accessible
      accessibilityLabel={
        sending ? t("message_status.sending") : t("message_status.sent")
      }
    >
      <Ionicons
        name={sending ? "time-outline" : "checkmark"}
        size={13}
        color={THEME[colorScheme].mutedForeground}
      />
    </View>
  );
}
