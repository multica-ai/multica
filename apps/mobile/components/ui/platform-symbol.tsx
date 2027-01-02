import type { ComponentProps } from "react";
import { Platform, type ColorValue } from "react-native";
import { Image as ExpoImage } from "expo-image";
import { Ionicons } from "@expo/vector-icons";

export type IoniconsName = ComponentProps<typeof Ionicons>["name"];

interface PlatformSymbolProps {
  /** SF Symbol name without the `sf:` prefix, rendered natively on iOS. */
  sf: string;
  /** Ionicons glyph used on Android and other non-iOS platforms. */
  fallback: IoniconsName;
  size: number;
  color: ColorValue;
}

/**
 * Renders native SF Symbols via `expo-image` on iOS and an equivalent
 * `Ionicons` glyph on Android (where `sf:` image sources render blank).
 */
export function PlatformSymbol({
  sf,
  fallback,
  size,
  color,
}: PlatformSymbolProps) {
  if (Platform.OS === "ios") {
    return (
      <ExpoImage
        source={`sf:${sf}`}
        tintColor={typeof color === "string" ? color : undefined}
        style={{ width: size, height: size, color }}
      />
    );
  }

  return <Ionicons name={fallback} size={size} color={color} />;
}
