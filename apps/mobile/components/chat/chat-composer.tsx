/**
 * Chat composer — thin wrapper around the shared `<MessageComposer>` with
 * chat-specific wiring:
 *
 *   - **Controlled text**: parent (chat.tsx) owns the draft via
 *     `useChatDraftsStore` so switching sessions rehydrates the right
 *     draft. Pass `value` + `onChangeText` through.
 *   - **Stop button**: while an agent task is running for the active
 *     session, `sending` flips true and we replace the Send button slot
 *     with a Stop affordance (filled foreground bg + stop glyph). Tap →
 *     `onStop()` cancels the in-flight task.
 *   - **Send during a reply**: when the server accepts follow-ups
 *     (`allowSendWhileSending`), typed content swaps Stop for Send, which
 *     follows the device default (add to the running reply unless changed
 *     in Settings). Long-pressing Send offers the other mode for that one
 *     message. Mirrors web's ChatInput action slot and context menu.
 *   - **Mention picker mode=chat**: chat is user ↔ single agent so
 *     @member / @agent / @squad / @all are noise + would notify the
 *     wrong people. Picker route honors `?mode=chat` and surfaces only
 *     Issues (useful for "reference this ticket for context").
 *   - **No reply target**: chat is a flat conversation; passes no
 *     reply chip.
 *   - **Session-scoped upload context**: when `sessionId` is provided,
 *     `MessageComposer` forwards `{ chatSessionId: sessionId }` to
 *     `api.uploadFile` so project-chat drafts stay scoped to the owner's
 *     private session from upload time; the server back-fills
 *     `chat_message_id` when the message persists.
 *   - **Parent owns keyboard**: chat.tsx wraps in KeyboardAvoidingView +
 *     SafeAreaView, so `manageKeyboard={false}` prevents the composer
 *     from double-stacking its own keyboard handling.
 *
 * Previously a hand-written 400-LOC twin of inline-comment-composer.tsx;
 * now ~50 LOC plus the StopButton subcomponent.
 */
import type { Attachment } from "@multica/core/types";
import { useCallback } from "react";
import { Pressable, View } from "react-native";
import Animated, { FadeIn, FadeOut } from "react-native-reanimated";
import * as Haptics from "expo-haptics";
import { hasActiveSkillRef } from "@multica/core/markdown";
import { MessageComposer } from "@/components/composer/message-composer";
import type { RunningReplyMode } from "@/lib/composer-actions";
import { useWorkspaceStore } from "@/data/workspace-store";
import { useColorScheme } from "@/lib/use-color-scheme";
import { THEME } from "@/lib/theme";
import { useT } from "@/lib/i18n";

interface Props {
  /** Current draft text (controlled). Empty string = no draft. */
  value: string;
  /** Fired on every keystroke. The caller writes to the drafts store. */
  onChangeText: (next: string) => void;
  /** Send the serialised markdown content + the completed attachments'
   *  server ids. Caller resets the input by setting `value=""` after a
   *  successful send. */
  onSend: (
    content: string,
    attachmentIds: string[],
    options?: { queue?: boolean; attachments?: Attachment[] },
  ) => Promise<void> | void;
  /** Cancel the in-flight agent task. Only callable while `sending===true`. */
  onStop: () => void;
  /** True while an agent task is running for the active session. The
   *  composer swaps Send for Stop. */
  sending: boolean;
  /** Queued tasks remain busy, but do not expose Stop without draft restore. */
  allowStop?: boolean;
  /** The server accepts sends while `sending` (queue-capable). Older
   *  servers keep the composer stop-only during a run. */
  allowSendWhileSending?: boolean;
  /** Server-confirmed steering capability for the active turn. */
  canSteerWhileSending?: boolean;
  /** User's preferred default reply mode while an agent is running. */
  defaultReplyMode?: RunningReplyMode;
  /** Active chat session id — forwarded as `chat_session_id` on upload. */
  sessionId?: string | null;
  /** Hard-disable typing + send. Used when there's no usable agent in the
   *  workspace or the session is archived (legacy). */
  disabled?: boolean;
  /** When `disabled`, replaces the pill label with the reason. */
  disabledReason?: string;
}

const IS_IOS = process.env.EXPO_OS === "ios";

export function ChatComposer({
  value,
  onChangeText,
  onSend,
  onStop,
  sending,
  allowStop = true,
  allowSendWhileSending = false,
  canSteerWhileSending,
  defaultReplyMode = "steer",
  sessionId,
  disabled = false,
  disabledReason,
}: Props) {
  const wsSlug = useWorkspaceStore((s) => s.currentWorkspaceSlug);
  const { t } = useT("chat");

  const onSubmit = useCallback(
    async ({
      content,
      attachmentIds,
      queue,
      attachments,
    }: {
      content: string;
      attachmentIds: string[];
      queue: boolean;
      attachments?: Attachment[];
    }) => {
      // `onSend` may be sync or async; await is safe in both cases. If it
      // throws, MessageComposer's catch restores text + chips.
      await onSend(content, attachmentIds, { queue, attachments });
    },
    [onSend],
  );

  const handleStop = useCallback(() => {
    if (IS_IOS) {
      void Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Medium);
    }
    onStop();
  }, [onStop]);

  return (
    <MessageComposer
      value={value}
      onChangeText={onChangeText}
      onSubmit={onSubmit}
      uploadContext={sessionId ? { chatSessionId: sessionId } : undefined}
      mentionPickerPath={{
        pathname: "/[workspace]/mention-picker",
        params: { workspace: wsSlug ?? "", mode: "chat" },
      }}
      placeholder={
        sending && !allowSendWhileSending
          ? t("composer.working")
          : t("composer.message")
      }
      pillLabel={
        sending
          ? t("composer.working")
          : disabled
            ? (disabledReason ?? t("composer.unavailable"))
            : t("composer.message")
      }
      pillIcon="chatbubble-ellipses-outline"
      disabled={disabled}
      disabledReason={disabledReason}
      isSending={sending}
      renderStop={allowStop ? () => <StopButton onPress={handleStop} /> : undefined}
      allowSubmitWhileSending={allowSendWhileSending}
      canSteerWhileSending={canSteerWhileSending === true && !hasActiveSkillRef(value)}
      defaultReplyMode={defaultReplyMode}
      queueAction={{
        queueAccessibilityLabel: t("composer.queue"),
        steerAccessibilityLabel: t("composer.steer"),
        queueLabel: t("composer.after_run"),
        steerLabel: t("composer.steer"),
        cancelLabel: t("common:actions.cancel"),
      }}
      manageKeyboard={false}
    />
  );
}

function StopButton({ onPress }: { onPress: () => void }) {
  const { colorScheme } = useColorScheme();
  const { t } = useT("chat");
  const theme = THEME[colorScheme];
  return (
    <Animated.View
      key="stop"
      entering={FadeIn.duration(120)}
      exiting={FadeOut.duration(120)}
    >
      <Pressable
        onPress={onPress}
        className="h-8 w-8 items-center justify-center rounded-full bg-foreground active:opacity-80"
        hitSlop={12}
        accessibilityRole="button"
        accessibilityLabel={t("composer.stop_agent")}
      >
        <View
          style={{
            width: 10,
            height: 10,
            backgroundColor: theme.background,
            borderRadius: 1.5,
          }}
        />
      </Pressable>
    </Animated.View>
  );
}
