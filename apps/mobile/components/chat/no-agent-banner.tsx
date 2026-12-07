/**
 * Banner shown when the workspace has zero usable agents for the current
 * user. Mirrors the role of packages/views/chat/components/no-agent-banner.tsx
 * on web — distinct visual cue + a route into the place where users can
 * add agents.
 *
 * Rendered just under ChatHeader. Tap → More → Agents.
 */
import { Pressable } from "react-native";
import { router } from "expo-router";
import { Text } from "@/components/ui/text";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useT } from "@/lib/i18n";

export function NoAgentBanner() {
  const wsSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const { t } = useT("chat");

  const handlePress = () => {
    if (!wsSlug) return;
    router.push(`/${wsSlug}/more/agents`);
  };

  return (
    <Pressable
      onPress={handlePress}
      className="mx-3 mb-1 mt-2 rounded-xl border border-border bg-card px-3 py-2.5 active:opacity-80"
      accessibilityRole="button"
      accessibilityLabel={t("a11y.no_agents")}
    >
      <Text className="text-body-sm font-medium text-foreground">
        {t("banners.no_agent")}
      </Text>
      <Text className="mt-0.5 text-footnote text-tertiary">
        {t("banners.no_agent_action")}
      </Text>
    </Pressable>
  );
}
