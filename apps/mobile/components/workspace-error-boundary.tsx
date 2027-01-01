/**
 * Error screen for a render error inside a workspace.
 *
 * The root boundary replaces the whole app. This one sits on the
 * workspace layout, where the root providers (i18n, theme, query client) are
 * still mounted: besides Retry it offers a way back to the inbox, so one
 * broken screen does not leave the user stuck on an error page.
 */
import { Pressable, Text, View } from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";
import { router, useLocalSearchParams, type ErrorBoundaryProps } from "expo-router";
import { useT } from "@/lib/i18n";

export function WorkspaceErrorBoundary({ retry }: ErrorBoundaryProps) {
  const { t } = useT("common");
  const { workspace } = useLocalSearchParams<{ workspace?: string }>();
  return (
    <SafeAreaView className="flex-1 bg-background">
      <View className="flex-1 items-center justify-center gap-3 px-8">
        <Text className="text-xl font-semibold text-foreground">{t("error_boundary.title")}</Text>
        <Text className="text-center text-sm text-muted-foreground">{t("error_boundary.message")}</Text>
        <Pressable
          onPress={() => void retry()}
          accessibilityRole="button"
          className="mt-3 min-h-11 py-2 items-center justify-center rounded-lg bg-primary px-6 active:opacity-80"
        >
          <Text className="text-base font-medium text-primary-foreground">{t("actions.retry")}</Text>
        </Pressable>
        {workspace ? (
          <Pressable
            onPress={() => router.replace(`/${workspace}/inbox`)}
            accessibilityRole="button"
            className="min-h-11 py-2 items-center justify-center rounded-lg px-6 active:opacity-60"
          >
            <Text className="text-base text-foreground">{t("error_boundary.back_to_inbox")}</Text>
          </Pressable>
        ) : null}
      </View>
    </SafeAreaView>
  );
}
