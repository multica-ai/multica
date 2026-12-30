import { useEffect, useState } from "react";
import { Modal, Pressable, ScrollView, View } from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { Text } from "@/components/ui/text";
import { Separator } from "@/components/ui/separator";
import {
  subscribeActionSheet,
  type ActionSheetRequest,
} from "@/lib/action-sheet";

/**
 * Root-mounted bottom sheet renderer for `showActionSheet()` on non-iOS
 * platforms. Renders nothing when idle; on iOS `showActionSheet()` routes
 * directly to native `ActionSheetIOS` so this host stays inert.
 */
export function ActionSheetHost() {
  const [request, setRequest] = useState<ActionSheetRequest | null>(null);
  const insets = useSafeAreaInsets();

  useEffect(() => subscribeActionSheet(setRequest), []);

  if (!request) return null;

  const { options, callback } = request;
  const cancelIndex = options.cancelButtonIndex;
  const destructiveIndex = options.destructiveButtonIndex;

  const selectIndex = (index: number) => {
    // Clear state before firing callback so nested sheets (e.g. comment
    // context menu -> reaction picker) can open immediately on Android.
    setRequest(null);
    callback(index);
  };

  const handleDismiss = () => {
    setRequest(null);
    if (cancelIndex !== undefined && cancelIndex >= 0) {
      callback(cancelIndex);
    }
  };

  const actionEntries = options.options
    .map((label, index) => ({ label, index }))
    .filter(({ index }) => index !== cancelIndex);

  const cancelLabel =
    cancelIndex !== undefined && cancelIndex >= 0
      ? options.options[cancelIndex]
      : undefined;

  return (
    <Modal
      visible
      transparent
      animationType="fade"
      statusBarTranslucent
      onRequestClose={handleDismiss}
    >
      <View className="flex-1 justify-end bg-black/50">
        <Pressable className="flex-1" onPress={handleDismiss} />
        <View
          className="px-3 pt-2 gap-2"
          style={{ paddingBottom: Math.max(insets.bottom, 12) }}
        >
          <View className="rounded-2xl bg-card border border-border overflow-hidden">
            {options.title || options.message ? (
              <View className="px-4 py-3 items-center gap-1 border-b border-border">
                {options.title ? (
                  <Text className="text-sm font-semibold text-foreground text-center">
                    {options.title}
                  </Text>
                ) : null}
                {options.message ? (
                  <Text className="text-xs text-muted-foreground text-center">
                    {options.message}
                  </Text>
                ) : null}
              </View>
            ) : null}
            <ScrollView bounces={false} className="max-h-96">
              {actionEntries.map(({ label, index }, position) => {
                const isDestructive = index === destructiveIndex;
                return (
                  <View key={`${index}-${label}`}>
                    {position > 0 ? <Separator /> : null}
                    <Pressable
                      onPress={() => selectIndex(index)}
                      className="px-4 py-3.5 items-center active:bg-secondary"
                    >
                      <Text
                        className={
                          isDestructive
                            ? "text-base font-medium text-destructive"
                            : "text-base text-foreground"
                        }
                      >
                        {label}
                      </Text>
                    </Pressable>
                  </View>
                );
              })}
            </ScrollView>
          </View>

          {cancelLabel ? (
            <Pressable
              onPress={handleDismiss}
              className="rounded-2xl bg-card border border-border px-4 py-3.5 items-center active:bg-secondary"
            >
              <Text className="text-base font-semibold text-foreground">
                {cancelLabel}
              </Text>
            </Pressable>
          ) : null}
        </View>
      </View>
    </Modal>
  );
}
