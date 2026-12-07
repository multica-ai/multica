import { useEffect, useState } from "react";
import { Pressable, View } from "react-native";
import Animated, {
  Easing,
  useAnimatedStyle,
  useReducedMotion,
  useSharedValue,
  withTiming,
} from "react-native-reanimated";
import { Text } from "@/components/ui/text";
import { cn } from "@/lib/utils";

export interface SegmentedItem<T extends string> {
  value: T;
  label: string;
  accessibilityLabel?: string;
}

/**
 * Issue-scope picker for the My Issues and workspace Issues lists. The thumb
 * is a card-coloured disc on a chip-coloured track; selection is also
 * carried by the label colour, so it survives a reduced-motion or
 * high-contrast render.
 */
export function IssueScopeTabs<T extends string>({
  items,
  value,
  onChange,
  className,
}: {
  items: SegmentedItem<T>[];
  value: T;
  onChange: (next: T) => void;
  className?: string;
}) {
  const [trackWidth, setTrackWidth] = useState(0);
  const reduceMotion = useReducedMotion();
  const selectedIndex = Math.max(
    0,
    items.findIndex((item) => item.value === value),
  );
  const segmentWidth = trackWidth
    ? (trackWidth - 8) / Math.max(items.length, 1)
    : 0;
  const offset = useSharedValue(0);

  useEffect(() => {
    const target = segmentWidth * selectedIndex;
    offset.value = reduceMotion
      ? target
      : withTiming(target, {
          duration: 200,
          easing: Easing.out(Easing.cubic),
        });
  }, [offset, reduceMotion, segmentWidth, selectedIndex]);

  const thumbStyle = useAnimatedStyle(() => ({
    transform: [{ translateX: offset.value }],
  }));

  return (
    <View
      className={cn(
        "flex-row rounded-full bg-secondary p-1",
        className,
      )}
      onLayout={(event) => setTrackWidth(event.nativeEvent.layout.width)}
      accessibilityRole="tablist"
    >
      {segmentWidth > 0 ? (
        <Animated.View
          pointerEvents="none"
          className="absolute bottom-1 left-1 top-1 rounded-full border border-border bg-card"
          style={[thumbStyle, { width: segmentWidth }]}
        />
      ) : null}
      {items.map((item) => {
        const selected = item.value === value;
        return (
          <Pressable
            key={item.value}
            onPress={() => onChange(item.value)}
            accessibilityRole="tab"
            accessibilityLabel={item.accessibilityLabel ?? item.label}
            accessibilityState={{ selected }}
            className="h-9 flex-1 items-center justify-center rounded-full px-2"
          >
            <Text
              numberOfLines={1}
              className={cn(
                "text-footnote font-medium",
                selected ? "text-foreground" : "text-muted-foreground",
              )}
            >
              {item.label}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}
