/**
 * Way back to the end of a chat the reader has scrolled up in. Same states as
 * web's `packages/views/chat/components/jump-to-live-end.tsx`: a plain arrow,
 * "Replying" while a reply is running, and "New reply" once one lands out of
 * view. Reading position never moves until the button is tapped.
 */
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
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
import { shouldShowJump, type ChatScrollMetrics } from "@/lib/chat-jump";
import { useT } from "@/lib/i18n";
import { THEME } from "@/lib/theme";
import { useColorScheme } from "@/lib/use-color-scheme";

/** Keeps the button from flashing while a newly opened list settles. */
const SHOW_DELAY_MS = 150;

const UNMEASURED: ChatScrollMetrics = {
  offset: 0,
  contentHeight: 0,
  viewportHeight: 0,
};

/**
 * `listKey` is the list's remount key; `replyId` is the newest agent reply.
 * Spread `listProps` onto the list: a running reply, Markdown and the keyboard
 * change the distance to the end without a scroll event.
 */
export function useJumpToLatest(listKey: string, replyId: string | null) {
  const [visible, setVisible] = useState(false);
  const [hasNewReply, setHasNewReply] = useState(false);
  const visibleRef = useRef(false);
  const metricsRef = useRef(UNMEASURED);
  const showTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const seenReplyIdRef = useRef(replyId);

  const hide = useCallback(() => {
    if (showTimerRef.current) clearTimeout(showTimerRef.current);
    showTimerRef.current = null;
    visibleRef.current = false;
    setVisible(false);
    setHasNewReply(false);
  }, []);

  const update = useCallback(
    (patch: Partial<ChatScrollMetrics>) => {
      metricsRef.current = { ...metricsRef.current, ...patch };
      if (!shouldShowJump(metricsRef.current, visibleRef.current)) {
        if (visibleRef.current || showTimerRef.current) hide();
        return;
      }
      if (visibleRef.current || showTimerRef.current) return;
      // A long reply leaves the list far from the end until the scroll that
      // follows it arrives, so wait while the list is still moving down.
      const showOnceSettled = () => {
        const { offset } = metricsRef.current;
        showTimerRef.current = setTimeout(() => {
          if (metricsRef.current.offset > offset) {
            showOnceSettled();
            return;
          }
          showTimerRef.current = null;
          visibleRef.current = true;
          setVisible(true);
        }, SHOW_DELAY_MS);
      };
      showOnceSettled();
    },
    [hide],
  );

  // Declared before the reply effect: switching sessions changes both keys,
  // and the other session's reply is not a new one.
  useEffect(
    () => () => {
      metricsRef.current = UNMEASURED;
      hide();
    },
    [listKey, hide],
  );

  useEffect(() => {
    if (seenReplyIdRef.current === replyId) return;
    seenReplyIdRef.current = replyId;
    if (replyId && visibleRef.current) setHasNewReply(true);
  }, [replyId]);

  const listProps = useMemo(
    () => ({
      onScroll: ({ nativeEvent }: NativeSyntheticEvent<NativeScrollEvent>) =>
        update({
          offset: nativeEvent.contentOffset.y,
          contentHeight: nativeEvent.contentSize.height,
          viewportHeight: nativeEvent.layoutMeasurement.height,
        }),
      onContentSizeChange: (_width: number, height: number) =>
        update({ contentHeight: height }),
      onLayout: ({ nativeEvent }: LayoutChangeEvent) =>
        update({ viewportHeight: nativeEvent.layout.height }),
    }),
    [update],
  );

  return { visible, hasNewReply, listProps };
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
