import { Ionicons } from "@expo/vector-icons";
import { View } from "react-native";
import { Text } from "@/components/ui/text";
import { useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";

export function RuntimeRequiredBanner({ agentName }: { agentName?: string }) {
  const { t } = useT("chat");
  const { colorScheme } = useColorScheme();
  const name = agentName?.trim() || t("title.this_agent");
  return (
    <View className="mx-3 mb-1.5 flex-row items-center gap-1.5 rounded-lg bg-warning/15 px-3 py-2">
      <Ionicons
        name="server-outline"
        size={14}
        color={THEME[colorScheme].warning}
      />
      <Text className="flex-1 text-footnote text-warning">
        {t("banners.runtime_required_name", { name })}
      </Text>
    </View>
  );
}
