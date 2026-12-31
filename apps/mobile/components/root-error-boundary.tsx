/**
 * Last-resort screen for a render error anywhere in the app. Without it a
 * single throwing screen closes the whole app.
 *
 * Expo Router renders this in place of the root layout, so none of the
 * layout's providers (i18n, theme, query client) exist here: read strings
 * from the i18n singleton and keep to plain views.
 */
import { Pressable, Text, View } from "react-native";
import { SafeAreaView } from "react-native-safe-area-context";
import type { ErrorBoundaryProps } from "expo-router";
import { i18n } from "@/lib/i18n";

export function RootErrorBoundary({ retry }: ErrorBoundaryProps) {
  return (
    <SafeAreaView className="flex-1 bg-background">
      <View className="flex-1 items-center justify-center gap-3 px-8">
        <Text className="text-xl font-semibold text-foreground">
          {i18n.t("common:error_boundary.title")}
        </Text>
        <Text className="text-center text-sm text-muted-foreground">
          {i18n.t("common:error_boundary.message")}
        </Text>
        <Pressable
          onPress={() => void retry()}
          accessibilityRole="button"
          className="mt-3 min-h-11 py-2 items-center justify-center rounded-lg bg-primary px-6 active:opacity-80"
        >
          <Text className="text-base font-medium text-primary-foreground">
            {i18n.t("common:actions.retry")}
          </Text>
        </Pressable>
      </View>
    </SafeAreaView>
  );
}
