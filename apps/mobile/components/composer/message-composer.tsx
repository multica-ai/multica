/**
 * Shared message composer for issue comments and chat.
 *
 * Mentions, images, and files live in a chip row outside the plain multiline
 * `<TextInput>` (no inline overlays); on submit, mention markdown links are
 * prepended so the server mention parser (`server/internal/util/mention.go`)
 * handles them uniformly. Clears `useMentionDraftStore` on unmount so drafts
 * do not leak across screens.
 */
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { ActionSheetIOS, Alert, Keyboard, Pressable, TextInput, View } from "react-native";
import { KeyboardStickyView } from "react-native-keyboard-controller";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { Ionicons } from "@expo/vector-icons";
import { router, type Href } from "expo-router";
import * as Haptics from "expo-haptics";
import * as ImagePicker from "expo-image-picker";
import * as DocumentPicker from "expo-document-picker";
import { api, MAX_FILE_SIZE } from "@/data/api";
import { useMentionDraftStore } from "@/data/stores/mention-draft-store";
import { useColorScheme } from "@/lib/use-color-scheme";
import { composerActions, type RunningReplyMode } from "@/lib/composer-actions";
import { stripMarkdown } from "@/lib/strip-markdown";
import { THEME } from "@/lib/theme";
import { continuousCorners } from "@/lib/radius";
import { Text } from "@/components/ui/text";
import { IconButton } from "@/components/ui/icon-button";
import {
  ComposerAttachmentRow,
  type ComposerAttachmentItem,
  type MentionChip,
} from "@/components/issue/composer-attachment-row";
import { useT } from "@/lib/i18n";
import { isStorageLimitReached } from "@/lib/upload-error";

export interface MessageComposerReplyTarget {
  actorName: string;
  preview: string;
}

interface Props {
  /** Submit callback. Composer awaits this; on rejection it restores text,
   *  attachments, and mentions so the user can retry without losing
   *  context. Resolved promise → text + chips cleared, composer collapses
   *  back to pill. */
  onSubmit: (args: {
    content: string;
    attachmentIds: string[];
    mentions: MentionChip[];
    /** True when submitted through `queueAction` instead of Send. */
    queue: boolean;
  }) => Promise<void>;

  /** Push target for the `@` button. The picker route reads /
   *  writes `useMentionDraftStore` directly. */
  mentionPickerPath: Href;

  /** Attachment upload context — forwarded to `api.uploadFile`. Comment
   *  passes `issueId`; chat passes `chatSessionId` when bound to a session
   *  so project-chat drafts stay scoped to the owner's private session. */
  uploadContext?: { issueId?: string; commentId?: string; chatSessionId?: string };

  placeholder?: string;
  pillLabel?: string;
  pillIcon?: keyof typeof Ionicons.glyphMap;

  /** Optional controlled-text mode. When `value` + `onChangeText` are
   *  both provided, the parent owns the draft (chat: persists to its
   *  draft store across sessions). When omitted, composer manages its
   *  own internal text state (comment). */
  value?: string;
  onChangeText?: (next: string) => void;

  /** Optional reply chip (comment only). */
  replyTarget?: MessageComposerReplyTarget | null;
  onClearReplyTarget?: () => void;

  /** Composer enters "auto-expanded + focused" mode when this changes to
   *  a truthy stable key. Comment uses it to react to long-press → reply
   *  flow. Chat doesn't pass it. */
  expandTrigger?: string | null;

  /** When `isSending` is true AND `renderStop` is provided, the trailing
   *  send button is replaced by whatever `renderStop` returns. Chat uses
   *  this to show a Stop affordance while the agent is running. */
  isSending?: boolean;
  renderStop?: () => ReactNode;
  /** While `isSending`, still accept typed content. Send takes the action
   *  slot whenever there is content to send; Stop stays reachable for an
   *  empty composer or an upload in flight (same slot rule as web chat). */
  allowSubmitWhileSending?: boolean;
  /** Server-confirmed steering capability for the running turn. */
  canSteerWhileSending?: boolean;
  /** User preference for default send behavior while running. */
  defaultReplyMode?: RunningReplyMode;
  /** Long-pressing Send while `isSending` with content offers this one
   *  message in the other running-reply mode (queue or steer). */
  queueAction?: {
    queueAccessibilityLabel: string;
    steerAccessibilityLabel: string;
    /** Action-sheet labels for the long-press alternative. */
    queueLabel: string;
    steerLabel: string;
    cancelLabel: string;
  };

  /** Hard-disable. Used when chat has no usable agent. The pill shows
   *  `disabledReason` instead of `pillLabel`, and the pill is
   *  non-interactive (cannot expand). */
  disabled?: boolean;
  disabledReason?: string;

  /** When true the composer renders flush at the bottom of its parent
   *  WITHOUT the KeyboardStickyView keyboard-aware lift + safe-area
   *  inset. Chat's parent owns its own KeyboardAvoidingView and
   *  bottom-inset handling (chat.tsx), so the composer must not also
   *  apply them. Comment's parent does NOT handle keyboard, so the
   *  composer keeps the default `true`. */
  manageKeyboard?: boolean;
}

function makeLocalId(): string {
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`;
}

/** Serialises mention chips into the markdown link form the backend
 *  regex parser recognises. The string lands at the START of the
 *  outgoing content; mobile can't position mentions inline because the
 *  TextInput is plain. Acceptable semantic difference vs web/desktop's
 *  rich editor (web supports anywhere-in-text). */
function serializeMentions(chips: MentionChip[]): string {
  return chips
    .map((m) => {
      const label =
        m.type === "issue"
          ? m.name
          : m.type === "all"
            ? "@all"
            : `@${m.name}`;
      return `[${label}](mention://${m.type}/${m.id})`;
    })
    .join(" ");
}

export function MessageComposer({
  onSubmit,
  mentionPickerPath,
  uploadContext,
  placeholder,
  pillLabel,
  pillIcon = "chatbubble-ellipses-outline",
  value: controlledValue,
  onChangeText: controlledOnChange,
  replyTarget = null,
  onClearReplyTarget,
  expandTrigger,
  isSending = false,
  renderStop,
  allowSubmitWhileSending = false,
  canSteerWhileSending,
  defaultReplyMode = "steer",
  queueAction,
  disabled = false,
  disabledReason,
  manageKeyboard = true,
}: Props) {
  const { colorScheme } = useColorScheme();
  const theme = THEME[colorScheme];
  const { t } = useT("chat");
  const resolvedPlaceholder = placeholder ?? t("composer.default_placeholder");
  const resolvedPillLabel = pillLabel ?? t("composer.default_placeholder");
  const insets = useSafeAreaInsets();
  const inputRef = useRef<TextInput>(null);
  const [expanded, setExpanded] = useState(false);
  const [internalText, setInternalText] = useState("");
  const [attachments, setAttachments] = useState<ComposerAttachmentItem[]>([]);
  const [submitting, setSubmitting] = useState(false);
  const [queuedSend, setQueuedSend] = useState<{
    queue: boolean;
    sessionId: string | undefined;
  } | null>(null);
  const sessionId = uploadContext?.chatSessionId;
  if (queuedSend && queuedSend.sessionId !== sessionId) setQueuedSend(null);
  const uploading = attachments.some((a) => a.status === "uploading");
  const uploadFailed = attachments.some((a) => a.status === "failed");

  // Hybrid controlled / uncontrolled pattern (React-canonical). Chat
  // passes `value`/`onChangeText` for cross-session draft persistence;
  // comment omits both and the composer manages local state.
  const isControlled =
    controlledValue !== undefined && controlledOnChange !== undefined;
  const text = isControlled ? controlledValue : internalText;
  const setText = useCallback(
    (next: string) => {
      if (isControlled) {
        controlledOnChange(next);
      } else {
        setInternalText(next);
      }
    },
    [isControlled, controlledOnChange],
  );

  const mentions = useMentionDraftStore((s) => s.mentions);
  const removeMention = useMentionDraftStore((s) => s.remove);
  const clearMentions = useMentionDraftStore((s) => s.clear);

  // Drop mention draft on composer unmount so navigating away doesn't
  // leak chips into the next composer's session.
  useEffect(() => {
    return () => {
      clearMentions();
    };
  }, [clearMentions]);

  // Auto-expand + focus when an `expandTrigger` changes. Comment uses
  // this to react to the long-press → reply flow setting a reply target.
  const [triggerSeen, setTriggerSeen] = useState<string | null>(null);
  if (
    expandTrigger &&
    triggerSeen !== expandTrigger &&
    !disabled
  ) {
    setTriggerSeen(expandTrigger);
    setExpanded(true);
  }
  useEffect(() => {
    if (!expanded || !triggerSeen || disabled) return;
    const frame = requestAnimationFrame(() => inputRef.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [expanded, triggerSeen, disabled]);

  const { canSend, showStop, offersAlternate, primaryQueues, alternateQueues } = composerActions({
    isSending,
    allowSubmitWhileSending,
    canSteerWhileSending,
    defaultReplyMode,
    hasStop: !!renderStop,
    hasQueueAction: !!queueAction,
    hasContent: text.trim().length > 0 || mentions.length > 0,
    hasInFlightUpload: uploading,
    submitting,
    disabled,
  });

  const expand = useCallback(() => {
    if (disabled) return;
    Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light).catch(() => {});
    setExpanded(true);
    // Tapping the pill = "I want to write a new message". Drop any
    // lingering reply target so a stale chip from a prior long-press →
    // dismiss-without-send cycle doesn't bleed into the fresh draft.
    onClearReplyTarget?.();
    requestAnimationFrame(() => inputRef.current?.focus());
  }, [disabled, onClearReplyTarget]);

  const handleSubmit = useCallback(async (queue: boolean) => {
    if (!canSend) return;
    if (uploading) {
      setQueuedSend({ queue, sessionId });
      Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light).catch(() => {});
      return;
    }
    const textSnap = text;
    const mentionsSnap = mentions;
    const attachmentsSnap = attachments;

    const mentionMd = serializeMentions(mentionsSnap);
    const trimmed = textSnap.trim();
    const content = mentionMd
      ? trimmed
        ? `${mentionMd} ${trimmed}`
        : mentionMd
      : trimmed;

    const activeIds = attachmentsSnap
      .filter((a) => a.status === "completed")
      .map((a) => a.id)
      .filter((id): id is string => !!id);

    // Optimistic clear: text + chips empty out immediately so the next
    // typing tick doesn't double-include them. Restored on rejection.
    setText("");
    setAttachments([]);
    clearMentions();
    setSubmitting(true);
    Haptics.impactAsync(Haptics.ImpactFeedbackStyle.Light).catch(() => {});

    try {
      await onSubmit({
        content,
        attachmentIds: activeIds,
        mentions: mentionsSnap,
        queue,
      });
      // Success → fully exit composing mode. Explicit triple-step
      // because a missing blur leaves the keyboard up; missing
      // Keyboard.dismiss races on iOS when focus is in-flight; missing
      // setExpanded(false) leaves the expanded card on screen.
      inputRef.current?.blur();
      Keyboard.dismiss();
      setExpanded(false);
    } catch {
      setText(textSnap);
      setAttachments(attachmentsSnap);
      mentionsSnap.forEach((m) =>
        useMentionDraftStore.getState().toggle(m),
      );
    } finally {
      setSubmitting(false);
    }
  }, [
    canSend,
    text,
    mentions,
    attachments,
    setText,
    clearMentions,
    onSubmit,
    uploading,
    sessionId,
  ]);

  const submitRef = useRef(handleSubmit);
  useEffect(() => {
    submitRef.current = handleSubmit;
  }, [handleSubmit]);

  useEffect(() => {
    if (!queuedSend || uploading) return;
    const timer = setTimeout(() => {
      setQueuedSend(null);
      if (!uploadFailed) void submitRef.current(queuedSend.queue);
    }, 0);
    return () => clearTimeout(timer);
  }, [queuedSend, uploading, uploadFailed]);

  // Send's long-press: this one message in the other mode. A native action
  // sheet rather than a second button, so the composer looks the same as
  // when idle and the default mode stays one tap away.
  const showAlternate = useCallback(() => {
    if (!offersAlternate || !queueAction || !canSend) return;
    Haptics.selectionAsync().catch(() => {});
    ActionSheetIOS.showActionSheetWithOptions(
      {
        options: [
          alternateQueues ? queueAction.queueLabel : queueAction.steerLabel,
          queueAction.cancelLabel,
        ],
        cancelButtonIndex: 1,
      },
      (index) => {
        if (index === 0) void handleSubmit(alternateQueues);
      },
    );
  }, [offersAlternate, queueAction, canSend, alternateQueues, handleSubmit]);

  /** Streams a picked asset to /api/upload-file, updating the matching
   *  thumbnail's status as it goes. Pulled out so retry can call it
   *  again without re-opening the picker. */
  const startUpload = useCallback(
    async (
      localId: string,
      asset: { uri: string; name: string; type: string },
    ) => {
      try {
        const result = await api.uploadFile(asset, uploadContext);
        setAttachments((prev) =>
          prev.map((it) =>
            it.localId === localId
              ? {
                  ...it,
                  status: "completed",
                  id: result.id,
                  url: result.url,
                  downloadUrl: result.download_url,
                }
              : it,
          ),
        );
      } catch (err) {
        const message = isStorageLimitReached(err)
          ? t("editor:upload.storage_full_title")
          : err instanceof Error
            ? err.message
            : t("common:states.error");
        setAttachments((prev) =>
          prev.map((it) =>
            it.localId === localId
              ? { ...it, status: "failed", error: message }
              : it,
          ),
        );
      }
    },
    [uploadContext, t, setAttachments],
  );

  const onImagePress = useCallback(async () => {
    const picker = await ImagePicker.launchImageLibraryAsync({
      mediaTypes: ImagePicker.MediaTypeOptions.Images,
      quality: 1,
    });
    if (picker.canceled) return;
    const picked = picker.assets[0];
    if (!picked) return;
    if (picked.fileSize != null && picked.fileSize > MAX_FILE_SIZE) {
      Alert.alert(
        t("composer.file_too_large_title"),
        t("composer.file_too_large_message"),
      );
      return;
    }
    const filename = picked.fileName ?? `image-${Date.now()}.jpg`;
    const mimeType = picked.mimeType ?? "image/jpeg";
    const localId = makeLocalId();
    setAttachments((prev) => [
      ...prev,
      {
        localId,
        localUri: picked.uri,
        filename,
        mimeType,
        status: "uploading",
      },
    ]);
    requestAnimationFrame(() => inputRef.current?.focus());
    await startUpload(localId, {
      uri: picked.uri,
      name: filename,
      type: mimeType,
    });
  }, [startUpload, t]);

  const onFilePress = useCallback(async () => {
    const picker = await DocumentPicker.getDocumentAsync({
      type: "*/*",
      copyToCacheDirectory: true,
    });
    if (picker.canceled) return;
    const picked = picker.assets[0];
    if (!picked) return;
    if (picked.size != null && picked.size > MAX_FILE_SIZE) {
      Alert.alert(
        t("composer.file_too_large_title"),
        t("composer.file_too_large_message"),
      );
      return;
    }
    const mimeType = picked.mimeType ?? "application/octet-stream";
    const localId = makeLocalId();
    setAttachments((prev) => [
      ...prev,
      {
        localId,
        localUri: picked.uri,
        filename: picked.name,
        mimeType,
        status: "uploading",
      },
    ]);
    requestAnimationFrame(() => inputRef.current?.focus());
    await startUpload(localId, {
      uri: picked.uri,
      name: picked.name,
      type: mimeType,
    });
  }, [startUpload, t]);

  const onRemoveAttachment = useCallback((localId: string) => {
    setQueuedSend(null);
    setAttachments((prev) => prev.filter((it) => it.localId !== localId));
  }, [setAttachments]);

  const onRetryAttachment = useCallback(
    (localId: string) => {
      const item = attachments.find((it) => it.localId === localId);
      if (!item) return;
      setAttachments((prev) =>
        prev.map((it) =>
          it.localId === localId
            ? { ...it, status: "uploading", error: undefined }
            : it,
        ),
      );
      void startUpload(localId, {
        uri: item.localUri,
        name: item.filename,
        type: item.mimeType,
      });
    },
    [attachments, startUpload, setAttachments],
  );

  const onAtPress = useCallback(() => {
    Haptics.selectionAsync().catch(() => {});
    router.push(mentionPickerPath);
  }, [mentionPickerPath]);

  /** Auto-collapse to pill when input loses focus AND nothing's worth
   *  keeping the composer expanded for. Deferred one tick so a toolbar
   *  IconButton tap (which briefly resigns first responder) doesn't
   *  trigger a collapse before its onPress runs. */
  const onBlur = useCallback(() => {
    setTimeout(() => {
      const empty =
        text.trim().length === 0 &&
        attachments.length === 0 &&
        mentions.length === 0;
      if (empty && !inputRef.current?.isFocused()) {
        setExpanded(false);
        onClearReplyTarget?.();
      }
    }, 80);
  }, [text, attachments.length, mentions.length, onClearReplyTarget]);

  // One-line preview of a draft kept while collapsed (a picked suggestion,
  // or a stored draft after remount). Whitespace runs, including newlines,
  // collapse to single spaces so a draft that starts with a blank line
  // still shows its text.
  const draftPreview = disabled ? "" : text.trim().replace(/\s+/g, " ");
  const pillText =
    disabled && disabledReason ? disabledReason : resolvedPillLabel;

  const pillContent = (
    <View
      className="border-t border-border bg-background px-3 pt-2"
      style={{ paddingBottom: (manageKeyboard ? insets.bottom : 0) + 8 }}
    >
      <Pressable
        onPress={expand}
        disabled={disabled}
        accessibilityRole="button"
        accessibilityLabel={pillText}
        accessibilityValue={draftPreview ? { text: draftPreview } : undefined}
        accessibilityState={{ disabled }}
        className="flex-row items-center gap-2 min-h-11 py-2 px-4 rounded-full bg-secondary active:opacity-80"
      >
        <Ionicons
          name={pillIcon}
          size={18}
          color={theme.mutedForeground}
        />
        {draftPreview ? (
          <Text className="flex-1 text-base text-foreground" numberOfLines={1}>
            {draftPreview}
          </Text>
        ) : (
          <Text
            className="flex-1 text-base text-muted-foreground"
            numberOfLines={1}
          >
            {pillText}
          </Text>
        )}
      </Pressable>
    </View>
  );

  const expandedContent = (
    <View
      className="bg-background px-3 pt-2 gap-2"
      style={{ paddingBottom: (manageKeyboard ? insets.bottom : 0) + 4 }}
    >
      {replyTarget && (
        <View className="px-3 py-1.5 rounded-md bg-secondary/60 gap-0.5">
          <View className="flex-row items-center gap-2">
            <Ionicons
              name="return-up-back"
              size={14}
              color={theme.mutedForeground}
            />
            <Text
              className="flex-1 text-xs font-medium text-muted-foreground"
              numberOfLines={1}
            >
              {t("composer.replying_to", { name: replyTarget.actorName })}
            </Text>
            <Pressable
              onPress={onClearReplyTarget}
              hitSlop={8}
              accessibilityRole="button"
              accessibilityLabel={t("composer.cancel_reply")}
            >
              <Ionicons
                name="close-circle"
                size={16}
                color={theme.mutedForeground}
              />
            </Pressable>
          </View>
          {replyTarget.preview ? (
            <Text
              className="text-xs text-muted-foreground pl-5"
              numberOfLines={2}
            >
              {stripMarkdown(replyTarget.preview)}
            </Text>
          ) : null}
        </View>
      )}

      <View
        className="rounded-2xl border border-border bg-secondary"
        style={continuousCorners}
      >
        {(mentions.length > 0 || attachments.length > 0) ? (
          <View className="px-2 pt-2 pb-1">
            <ComposerAttachmentRow
              mentions={mentions}
              attachments={attachments}
              onRemoveMention={removeMention}
              onRemoveAttachment={onRemoveAttachment}
              onRetryAttachment={onRetryAttachment}
            />
          </View>
        ) : null}

        <TextInput
          ref={inputRef}
          value={text}
          onChangeText={setText}
          onBlur={onBlur}
          placeholder={resolvedPlaceholder}
          placeholderTextColor={theme.mutedForeground}
          multiline
          editable={!disabled && !queuedSend}
          className="px-4 pt-3 pb-1 text-base text-foreground"
          style={{ minHeight: 28, maxHeight: 140, textAlignVertical: "top" }}
        />

        {queuedSend ? (
          <View className="flex-row items-center gap-2 px-4 pt-1">
            <Ionicons
              name="time-outline"
              size={14}
              color={theme.mutedForeground}
            />
            <Text
              className="flex-1 text-xs text-muted-foreground"
              accessibilityLiveRegion="polite"
            >
              {t("composer.sends_after_upload")}
            </Text>
            <Pressable
              onPress={() => setQueuedSend(null)}
              hitSlop={8}
              accessibilityRole="button"
            >
              <Text className="text-xs font-medium">
                {t("common:actions.cancel")}
              </Text>
            </Pressable>
          </View>
        ) : null}

        <View className="flex-row items-center px-2 pb-2 pt-1">
          {/* @ leads the toolbar — highest-signal attachment (only one
           *  that drives notifications) and cross-resource (people +
           *  issues), pride-of-place left. */}
          <IconButton
            name="at"
            iconSize={20}
            color={mentions.length > 0 ? theme.primary : undefined}
            onPress={onAtPress}
            accessibilityLabel={t("composer.mention")}
            className="h-8 w-8"
          />
          <IconButton
            name="image-outline"
            iconSize={20}
            onPress={onImagePress}
            accessibilityLabel={t("composer.upload_image")}
            className="h-8 w-8"
          />
          <IconButton
            name="attach-outline"
            iconSize={20}
            onPress={onFilePress}
            accessibilityLabel={t("composer.upload_file")}
            className="h-8 w-8"
          />
          <View className="flex-1" />
          {showStop && renderStop ? (
            renderStop()
          ) : (
            <IconButton
              name={primaryQueues ? "time-outline" : "arrow-up"}
              iconSize={primaryQueues ? 19 : 18}
              color={theme.primaryForeground}
              variant="default"
              onPress={() => void handleSubmit(primaryQueues)}
              onLongPress={offersAlternate ? showAlternate : undefined}
              disabled={!canSend || !!queuedSend}
              hitSlop={12}
              className="h-8 w-8 rounded-full"
              accessibilityLabel={
                primaryQueues && queueAction
                  ? queueAction.queueAccessibilityLabel
                  : isSending && allowSubmitWhileSending && queueAction
                    ? queueAction.steerAccessibilityLabel
                    : t("composer.send")
              }
              accessibilityState={{ disabled: !canSend || !!queuedSend }}
              accessibilityActions={
                offersAlternate && queueAction
                  ? [{
                      name: "longpress",
                      label: alternateQueues
                        ? queueAction.queueLabel
                        : queueAction.steerLabel,
                    }]
                  : undefined
              }
              onAccessibilityAction={(event) => {
                if (event.nativeEvent.actionName === "longpress") showAlternate();
              }}
            />
          )}
        </View>
      </View>
    </View>
  );

  const body = expanded ? expandedContent : pillContent;

  // When the parent owns keyboard handling (chat.tsx wraps in
  // KeyboardAvoidingView + SafeAreaView), skip the KeyboardStickyView —
  // double-stacking causes the composer to jump twice on keyboard show.
  if (!manageKeyboard) return body;

  return (
    <KeyboardStickyView offset={{ closed: 0, opened: insets.bottom }}>
      {body}
    </KeyboardStickyView>
  );
}
