/**
 * Icon-only button — RNR `<Button variant="ghost" size="icon">` wrapping an
 * Ionicon. The icon color falls back to the active navigation theme's
 * foreground (via `useTheme()`), so dark mode flips automatically without
 * anyone passing a color prop.
 *
 * Use everywhere we'd otherwise hand-write
 *   <Pressable className="size-9 active:bg-secondary"><Ionicons color="#3f3f46" /></Pressable>
 * — that pattern hardcodes a light-mode hex and reinvents button chrome RNR
 * already ships.
 */
import { type ComponentProps, type ReactNode } from "react";
import { Ionicons } from "@expo/vector-icons";
import { useTheme } from "expo-router";
import { Button, type ButtonProps } from "@/components/ui/button";

export interface IconButtonProps extends Omit<ButtonProps, "children" | "size"> {
  /** Ionicon to render. Optional when `children` supplies the content. */
  name?: ComponentProps<typeof Ionicons>["name"];
  /** Glyph size in points. Default 20 matches iOS toolbar icons. */
  iconSize?: number;
  /** Override the icon color. Defaults to NAV_THEME[scheme].text. */
  color?: string;
  /** Custom content (e.g. a spinner) rendered instead of the glyph. */
  children?: ReactNode;
}

export function IconButton({
  name,
  iconSize = 20,
  color,
  children,
  ...buttonProps
}: IconButtonProps) {
  const { colors } = useTheme();
  return (
    <Button
      variant="ghost"
      size="icon"
      hitSlop={buttonProps.hitSlop ?? 2}
      {...buttonProps}
    >
      {children ??
        (name ? (
          <Ionicons name={name} size={iconSize} color={color ?? colors.text} />
        ) : null)}
    </Button>
  );
}
