/**
 * ↑ submit icon button rendered in the new-issue modal's Stack header
 * (headerRight slot). Renders through the same `<HeaderIconButton>` as
 * every other header action so both buttons share one glass surface
 * implementation. The glyph carries the state: brand when the draft can
 * be submitted, muted while disabled. Shows a spinner instead of the
 * arrow while the mutation is in-flight, so the user can't double-tap.
 */
import { ActivityIndicator } from "react-native";
import { cn } from "@/lib/utils";
import { useT } from "@/lib/i18n";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { HeaderIconButton } from "@/components/ui/header-icon-button";

interface Props {
  disabled: boolean;
  onPress: () => void;
  loading?: boolean;
}

export function SubmitIssueButton({ disabled, onPress, loading }: Props) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const interactive = !disabled && !loading;
  return (
    <HeaderIconButton
      name="arrow-up"
      iconSize={18}
      color={
        interactive
          ? THEME[colorScheme].brand
          : THEME[colorScheme].textPlaceholder
      }
      hitSlop={8}
      onPress={interactive ? onPress : undefined}
      accessibilityLabel={t("new.create")}
      accessibilityState={{ disabled: !interactive, busy: loading }}
      className={cn(!interactive && "active:bg-transparent")}
    >
      {loading ? (
        <ActivityIndicator size="small" color={THEME[colorScheme].brand} />
      ) : null}
    </HeaderIconButton>
  );
}
