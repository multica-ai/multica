/**
 * Close icon (✕) rendered in the modal Stack header. Matches the iOS
 * "close-in-a-circle" pattern used by Linear / Things on mobile create
 * sheets — visually pairs with the submit button on the opposite side.
 *
 * Implementation goes through `<HeaderIconButton>` so the modal header
 * uses the same translucent glass circle as the tab roots and the chat
 * title bar — the whole app's header actions share one surface.
 *
 * Used by `[workspace]/_layout.tsx` for the new-issue, search, and
 * new-comment modals.
 */
import { router } from "expo-router";
import { HeaderIconButton } from "@/components/ui/header-icon-button";
import { useT } from "@/lib/i18n";

export function ModalCloseButton() {
  const { t } = useT();
  return (
    <HeaderIconButton
      name="close"
      iconSize={18}
      onPress={() => router.back()}
      accessibilityLabel={t("common:actions.close")}
    />
  );
}
