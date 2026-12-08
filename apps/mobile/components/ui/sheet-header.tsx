import type { ReactNode } from "react";
import { View } from "react-native";
import { router } from "expo-router";
import { Text } from "@/components/ui/text";
import { IconButton } from "@/components/ui/icon-button";
import { useT } from "@/lib/i18n";

interface Props {
  title: string;
  right?: ReactNode;
  onClose?: () => void;
}

/**
 * Shared form-sheet heading: title left, optional action and the explicit
 * close affordance right, with the divider outside the scroll content.
 */
export function SheetHeader({ title, right, onClose }: Props) {
  const { t } = useT();

  return (
    <View
      collapsable={false}
      className="shrink-0 flex-row items-center gap-2 border-b border-border/60 bg-card px-4 py-2.5"
      style={{ minHeight: 56 }}
    >
      <Text
        className="min-w-0 flex-1 text-title font-semibold text-foreground"
        numberOfLines={1}
      >
        {title}
      </Text>
      {right}
      <IconButton
        name="close"
        iconSize={18}
        variant="secondary"
        className="size-8 rounded-full"
        hitSlop={8}
        onPress={onClose ?? (() => router.back())}
        accessibilityLabel={t("common:actions.close")}
      />
    </View>
  );
}
