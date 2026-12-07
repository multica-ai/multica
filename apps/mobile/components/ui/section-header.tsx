import type { ReactNode } from "react";
import { View } from "react-native";
import { Text } from "@/components/ui/text";
import { cn } from "@/lib/utils";

interface Props {
  title: string;
  count?: number;
  icon?: ReactNode;
  right?: ReactNode;
  className?: string;
}

/**
 * Eyebrow above a list group. Section headers carry the grouping signal so
 * rows can stay quiet: 11pt uppercase label in the tertiary ink tier, an
 * optional status glyph, and a plain count. No background fill or divider —
 * the vertical rhythm is what separates sections.
 */
export function SectionHeader({ title, count, icon, right, className }: Props) {
  return (
    <View
      className={cn(
        "flex-row items-center gap-2 px-4 pt-5 pb-2",
        className,
      )}
    >
      {icon}
      <Text className="text-micro font-semibold uppercase tracking-[0.08em] text-tertiary">
        {title}
      </Text>
      {typeof count === "number" ? (
        <Text className="text-micro tabular-nums text-tertiary">{count}</Text>
      ) : null}
      <View className="flex-1" />
      {right}
    </View>
  );
}
