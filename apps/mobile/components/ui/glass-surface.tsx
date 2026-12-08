import type { ReactNode } from "react";
import type { StyleProp, ViewStyle } from "react-native";
import { StyleSheet, View } from "react-native";
import { GlassView, isLiquidGlassAvailable } from "expo-glass-effect";
import { cn } from "@/lib/utils";

/** iOS 26+ renders Liquid Glass; everywhere else we fall back to tokens. */
// `EXPO_OS` instead of `Platform.OS` so the constant is readable in tests
// that mock react-native without a Platform export.
export const LIQUID_GLASS =
  process.env.EXPO_OS === "ios" && isLiquidGlassAvailable();

/** Hairline rim drawn over the native material. Glass on a flat page has no
 *  edge of its own, so the rim is what makes it read as a surface. */
const GLASS_RIM = "border border-white/50";

interface Props {
  /** Corner radius of the surface; pass half the size for a circle. */
  radius: number;
  children?: ReactNode;
  className?: string;
  style?: StyleProp<ViewStyle>;
  /** Applied instead of the glass styling when the effect is unavailable. */
  fallbackClassName?: string;
}

/**
 * One glass surface for the whole app: a native `GlassView` fills the rounded
 * shape and the content renders above it. Header actions and the composer both
 * use this, so a round tab button and the comment box are the same material
 * rather than two look-alikes.
 *
 * `react-native-screens`-hosted glass samples what is behind it: over the page
 * it reads as a light lens, over scrolling content it shows the blur. That is
 * the native behaviour, not a difference in styling.
 */
export function GlassSurface({
  radius,
  children,
  className,
  style,
  fallbackClassName = "border border-border/60 bg-card/95",
}: Props) {
  if (!LIQUID_GLASS) {
    return (
      <View
        className={cn(fallbackClassName, className)}
        style={[{ borderRadius: radius }, style]}
      >
        {children}
      </View>
    );
  }

  return (
    <View
      className={cn("overflow-hidden", GLASS_RIM, className)}
      style={[{ borderRadius: radius }, style]}
    >
      <GlassView
        glassEffectStyle="regular"
        style={[StyleSheet.absoluteFill, { borderRadius: radius }]}
      />
      {children}
    </View>
  );
}
