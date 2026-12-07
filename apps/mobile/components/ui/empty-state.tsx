import type { ComponentProps } from "react";
import { Ionicons } from "@expo/vector-icons";
import { View } from "react-native";
import { Button } from "@/components/ui/button";
import { Text } from "@/components/ui/text";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { cn } from "@/lib/utils";

interface Props {
  icon: ComponentProps<typeof Ionicons>["name"];
  title: string;
  description?: string;
  actionLabel?: string;
  onAction?: () => void;
  /** Inline variant for a section inside a scrolling page. */
  compact?: boolean;
  className?: string;
}

/**
 * One empty-state composition for every list and section. The glyph sits in
 * a quiet 64pt neutral disc instead of floating loose, which keeps the
 * block anchored at every phone width and in both themes.
 */
export function EmptyState({
  icon,
  title,
  description,
  actionLabel,
  onAction,
  compact = false,
  className,
}: Props) {
  const { colorScheme } = useColorScheme();
  return (
    <View
      className={cn(
        "items-center justify-center px-8",
        compact ? "py-10 gap-2.5" : "flex-1 gap-3 py-12",
        className,
      )}
    >
      <View className="mb-1 size-16 items-center justify-center rounded-full bg-secondary">
        <Ionicons
          name={icon}
          size={26}
          color={THEME[colorScheme].textTertiary}
        />
      </View>
      <Text className="text-center text-body font-medium text-foreground">
        {title}
      </Text>
      {description ? (
        <Text className="max-w-[280px] text-center text-footnote text-muted-foreground">
          {description}
        </Text>
      ) : null}
      {actionLabel && onAction ? (
        <Button variant="outline" size="sm" onPress={onAction} className="mt-2">
          <Text>{actionLabel}</Text>
        </Button>
      ) : null}
    </View>
  );
}
