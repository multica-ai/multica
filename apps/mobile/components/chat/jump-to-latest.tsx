/**
 * Way back to the end of a chat the reader has scrolled up in. Same states as
 * web's `packages/views/chat/components/jump-to-live-end.tsx`: a plain arrow,
 * "Replying" while a reply is running, and "New reply" once one lands out of
 * view. Reading position never moves until the button is tapped.
 */
import { useLayoutEffect, useMemo, useState } from "react";
import {
  Pressable,
  View,
  type LayoutChangeEvent,
  type NativeScrollEvent,
  type NativeSyntheticEvent,
} from "react-native";
import Animated, { FadeIn, FadeOut } from "react-native-reanimated";
import { Ionicons } from "@expo/vector-icons";
import { Text } from "@/components/ui/text";
import { createJumpTracker, JUMP_HIDDEN } from "@/lib/chat-jump";
import { useT } from "@/lib/i18n";
import { THEME } from "@/lib/theme";
import { useColorScheme } from "@/lib/use-color-scheme";

/**
 * `listKey` is the list's remount key; `replyId` is the newest agent reply.
 * Spread `listProps` onto the list: a running reply, Markdown and the keyboard
 * change the distance to the end without a scroll event.
 */
export function useJumpToLatest(listKey: string, replyId: string | null) {
  const [state, setState] = useState(JUMP_HIDDEN);
  const [tracker] = useState(() => createJumpTracker(setState));

  // Declared before the reply effect: switching sessions changes both keys,
  // and the other session's reply is not a new one.
  useLayoutEffect(() => () => tracker.reset(), [listKey, tracker]);

  // In the layout phase, so a reply is recorded before the list reports the
  // height that reply added.
  useLayoutEffect(() => tracker.setLatestReply(replyId), [replyId, tracker]);

  const listProps = useMemo(
    () => ({
      onScroll: ({ nativeEvent }: NativeSyntheticEvent<NativeScrollEvent>) =>
        tracker.measure({
          offset: nativeEvent.contentOffset.y,
          contentHeight: nativeEvent.contentSize.height,
          viewportHeight: nativeEvent.layoutMeasurement.height,
        }),
      onContentSizeChange: (_width: number, height: number) =>
        tracker.measure({ contentHeight: height }),
      onLayout: ({ nativeEvent }: LayoutChangeEvent) =>
        tracker.measure({ viewportHeight: nativeEvent.layout.height }),
    }),
    [tracker],
  );

  return {
    ...state,
    listProps,
    jumpToEnd: tracker.jumpToEnd,
    cancelJump: tracker.cancelJump,
  };
}

export function JumpToLatestButton({
  hasNewReply,
  isReplying,
  onPress,
}: {
  hasNewReply: boolean;
  isReplying: boolean;
  onPress: () => void;
}) {
  const { t } = useT("chat");
  const { colorScheme } = useColorScheme();
  const label = hasNewReply
    ? t("jump.new_reply")
    : isReplying
      ? t("jump.replying")
      : null;

  return (
    // `className` is not wired up for Animated.View in this app.
    <Animated.View
      entering={FadeIn.duration(120)}
      exiting={FadeOut.duration(120)}
      style={{ position: "absolute", bottom: 12, alignSelf: "center" }}
    >
      <Pressable
        onPress={onPress}
        className="h-9 min-w-9 flex-row items-center justify-center gap-1.5 rounded-full border border-border bg-popover px-2.5 active:opacity-80"
        hitSlop={8}
        accessibilityRole="button"
        accessibilityLabel={
          label ? `${label}, ${t("jump.to_latest")}` : t("jump.to_latest")
        }
        style={{
          shadowColor: "#000",
          shadowOffset: { width: 0, height: 2 },
          shadowOpacity: 0.18,
          shadowRadius: 6,
          elevation: 4,
        }}
      >
        {label ? (
          <>
            <View className="size-1.5 rounded-full bg-brand" />
            <Text className="text-xs font-medium" numberOfLines={1}>
              {label}
            </Text>
          </>
        ) : null}
        <Ionicons
          name="arrow-down"
          size={16}
          color={THEME[colorScheme].popoverForeground}
        />
      </Pressable>
    </Animated.View>
  );
}
