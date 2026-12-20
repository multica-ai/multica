/**
 * Telepathy card: a running agent's message to its person, sent without
 * ending its turn, with its own reply box. Shared by issue comments
 * (components/telepathy/issue-telepathy.tsx) and chat messages
 * (components/telepathy/chat-telepathy.tsx). Mirrors web's
 * packages/views/common/telepathy-card.tsx at phone scale.
 *
 * Look: a bordered card with a thick leading accent edge and a radio-wave
 * icon, so it never reads as an ordinary reply. An open ask takes the
 * `warning` tone (tinted fill while the agent holds for the reply); a share
 * or an answered message stays calm on the `brand` tone. Text never uses the
 * warning colour itself (yellow on white fails contrast): emphasis comes from
 * weight and the tinted badge, colour only from icons and edges.
 *
 * The reply box sits outside any long-press wrapper so tapping or
 * long-pressing in the input never opens the message's action sheet; the
 * surface passes its long-press handler for the message area instead.
 */
import { useState, type ReactNode } from "react";
import { ActivityIndicator, Pressable, View } from "react-native";
import { Ionicons } from "@expo/vector-icons";
import type { Telepathy } from "@multica/core/types";
import { Text } from "@/components/ui/text";
import { TextField } from "@/components/ui/text-field";
import { AutosizeTextArea } from "@/components/ui/autosize-textarea";
import { THEME } from "@/lib/theme";
import { useColorScheme } from "@/lib/use-color-scheme";
import { cn } from "@/lib/utils";
import { continuousCorners } from "@/lib/radius";
import { useT } from "@/lib/i18n";
import {
  telepathyCardState,
  telepathyDeliveryKey,
  telepathyReplyContent,
  type TelepathyLiveness,
} from "@/lib/telepathy";

/** Outcome of a send: accepted, or the message to show under the box. */
export type TelepathySendResult = { ok: true } | { ok: false; error: string };

export interface TelepathyCardProps {
  telepathy: Telepathy;
  agentName: string;
  /** Show "from {agent}" in the header. Off where the surface already names
   *  the author right above the card (an issue comment). */
  showAgent?: boolean;
  /** The agent's message, rendered the way the surface renders Markdown. */
  children: ReactNode;
  liveness: TelepathyLiveness;
  /** Who answered, once someone has. */
  answeredByName?: string | null;
  /** False for readers who cannot reply (signed out, guests). */
  canReply: boolean;
  onSend: (content: string, sensitive: boolean) => Promise<TelepathySendResult>;
  /** Long-press on the header and message (the surface's action sheet). */
  onMessageLongPress?: () => void;
}

export function TelepathyCard({
  telepathy,
  agentName,
  showAgent = false,
  children,
  liveness,
  answeredByName,
  canReply,
  onSend,
  onMessageLongPress,
}: TelepathyCardProps) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const theme = THEME[colorScheme];
  const state = telepathyCardState(telepathy, liveness);
  const [expanded, setExpanded] = useState(false);
  const [value, setValue] = useState("");
  const [sensitive, setSensitive] = useState(state.sensitiveByDefault);
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const showBox = canReply && (state.boxOpenByDefault || expanded);
  const content = telepathyReplyContent(value, sensitive);
  const canSend = content !== null && !sending;

  const send = () => {
    if (!canSend || content === null) return;
    setSending(true);
    setError(null);
    void onSend(content, sensitive)
      .catch((): TelepathySendResult => ({ ok: false, error: t("telepathy.send_failed") }))
      .then((result) => {
        setSending(false);
        if (!result.ok) {
          setError(result.error);
          return;
        }
        setValue("");
        setExpanded(false);
      });
  };

  const run = state.run === "live" ? t("telepathy.run_live") : t("telepathy.run_ended");
  const kindLabel = state.share ? t("telepathy.kind_share") : t("telepathy.kind_ask");
  const cardLabel = t("telepathy.a11y_card", {
    kind: state.share ? t("telepathy.a11y_kind_share") : t("telepathy.a11y_kind_ask"),
    name: agentName,
    run,
  });
  const deliveryKey = telepathyDeliveryKey(state.delivery);
  const placeholder = sensitive
    ? t("telepathy.sensitive_placeholder")
    : t("telepathy.reply_placeholder", { name: agentName });

  const messageArea = (
    <View className="gap-2">
      <View
        className="flex-row flex-wrap items-center gap-x-2 gap-y-1"
        accessible
        accessibilityRole="header"
        accessibilityLabel={cardLabel}
      >
        <Ionicons name="radio-outline" size={16} color={theme.brand} />
        <Text className="text-sm font-semibold text-foreground">
          {t("telepathy.header", { run })}
        </Text>
        <View
          className={cn(
            "rounded-full px-2 py-0.5",
            state.openAsk ? "bg-warning/25" : "bg-secondary",
          )}
        >
          <Text className="text-xs font-semibold text-foreground">{kindLabel}</Text>
        </View>
        {showAgent ? (
          <Text className="text-xs text-muted-foreground shrink" numberOfLines={1}>
            {t("telepathy.from", { name: agentName })}
          </Text>
        ) : null}
      </View>
      {children}
    </View>
  );

  return (
    <View
      accessibilityRole="summary"
      accessibilityLabel={cardLabel}
      testID="telepathy-card"
      className={cn(
        "rounded-lg border border-l-4 overflow-hidden",
        state.tone === "waiting"
          ? "border-warning bg-warning/10"
          : state.tone === "open"
            ? "border-warning/70 bg-background"
            : "border-brand/50 bg-background",
      )}
      style={continuousCorners}
    >
      <View className="px-3 pt-2.5 pb-2">
        {onMessageLongPress ? (
          <Pressable onLongPress={onMessageLongPress} delayLongPress={500}>
            {messageArea}
          </Pressable>
        ) : (
          messageArea
        )}
      </View>

      <View className="border-t border-border/60 px-3 py-2 gap-1.5">
        {state.answered ? (
          <View className="flex-row flex-wrap items-center gap-x-1.5 gap-y-0.5" accessible>
            <Ionicons name="checkmark-circle" size={14} color={theme.success} />
            <Text className="text-xs text-muted-foreground">
              {answeredByName
                ? t("telepathy.answered_by", { name: answeredByName })
                : t("telepathy.answered")}
              {deliveryKey ? ` · ${t(deliveryKey)}` : ""}
            </Text>
          </View>
        ) : null}
        {!state.answered || showBox ? (
          <StateLine stateLine={state.stateLine} waitingAsk={state.tone === "waiting"} />
        ) : null}
        {canReply && !state.boxOpenByDefault && !expanded ? (
          <Pressable
            onPress={() => setExpanded(true)}
            className="self-start min-h-11 justify-center rounded-md bg-secondary px-4 active:opacity-70"
            hitSlop={4}
            accessibilityRole="button"
            accessibilityLabel={t("telepathy.reply_a11y", { name: agentName })}
          >
            <Text className="text-sm font-medium text-foreground">{t("telepathy.reply")}</Text>
          </Pressable>
        ) : null}
      </View>

      {showBox ? (
        <View className="border-t border-border/60 px-3 py-2 gap-1.5">
          <View className="flex-row items-end gap-2">
            {!state.share ? (
              <Pressable
                onPress={() => setSensitive((s) => !s)}
                disabled={sending}
                className={cn(
                  "h-11 min-w-11 flex-row items-center justify-center gap-1 rounded-md px-2 active:opacity-70",
                  sensitive ? "bg-brand/15" : "bg-transparent",
                )}
                accessibilityRole="switch"
                accessibilityState={{ checked: sensitive, disabled: sending }}
                accessibilityLabel={t("telepathy.sensitive")}
                accessibilityHint={t("telepathy.sensitive_hint")}
              >
                <Ionicons
                  name={sensitive ? "lock-closed" : "lock-open-outline"}
                  size={16}
                  color={sensitive ? theme.foreground : theme.mutedForeground}
                />
              </Pressable>
            ) : null}
            <View className="flex-1">
              {sensitive ? (
                <TextField
                  value={value}
                  onChangeText={setValue}
                  editable={!sending}
                  secureTextEntry
                  autoCorrect={false}
                  autoCapitalize="none"
                  autoComplete="off"
                  textContentType="none"
                  spellCheck={false}
                  returnKeyType="send"
                  onSubmitEditing={send}
                  autoFocus={expanded}
                  placeholder={placeholder}
                  accessibilityLabel={placeholder}
                  className="h-11 bg-background border-input"
                  testID="telepathy-reply-input"
                />
              ) : (
                <AutosizeTextArea
                  value={value}
                  onChangeText={setValue}
                  editable={!sending}
                  autoFocus={expanded}
                  minHeight={44}
                  maxHeight={132}
                  placeholder={placeholder}
                  accessibilityLabel={placeholder}
                  className="rounded-md border border-input bg-background px-3 pt-3 text-foreground"
                  style={{ fontSize: 15 }}
                  testID="telepathy-reply-input"
                />
              )}
            </View>
            <Pressable
              onPress={send}
              disabled={!canSend}
              className={cn(
                "h-11 w-11 items-center justify-center rounded-full bg-primary active:opacity-80",
                !canSend && "opacity-40",
              )}
              accessibilityRole="button"
              accessibilityLabel={t("telepathy.send")}
              accessibilityState={{ disabled: !canSend, busy: sending }}
              testID="telepathy-send"
            >
              {sending ? (
                <ActivityIndicator size="small" color={theme.primaryForeground} />
              ) : (
                <Ionicons name="arrow-up" size={20} color={theme.primaryForeground} />
              )}
            </Pressable>
          </View>
          {error ? (
            <View className="flex-row items-center gap-1.5" accessibilityLiveRegion="polite">
              <Ionicons name="alert-circle" size={14} color={theme.destructive} />
              <Text className="flex-1 text-xs text-destructive">{error}</Text>
            </View>
          ) : null}
        </View>
      ) : null}
    </View>
  );
}

function StateLine({
  stateLine,
  waitingAsk,
}: {
  stateLine: "live" | "waiting" | "ended";
  waitingAsk: boolean;
}) {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  const theme = THEME[colorScheme];
  if (stateLine === "ended") {
    return <Text className="text-xs text-muted-foreground">{t("telepathy.ended")}</Text>;
  }
  return (
    <View className="gap-1">
      <View className="flex-row items-center gap-1.5">
        <View className="size-2 rounded-full bg-success" />
        <Text className="text-xs text-muted-foreground">{t("telepathy.live")}</Text>
      </View>
      {stateLine === "waiting" ? (
        <View className="flex-row items-center gap-1.5">
          <Ionicons
            name="hourglass-outline"
            size={14}
            color={waitingAsk ? theme.warning : theme.mutedForeground}
          />
          <Text
            className={cn(
              "text-sm text-foreground",
              waitingAsk ? "font-semibold" : "font-medium",
            )}
          >
            {t("telepathy.waiting")}
          </Text>
        </View>
      ) : null}
    </View>
  );
}

/** A person's sensitive reply: its stored text is a placeholder, so say what it was. */
export function TelepathySensitiveReply() {
  const { t } = useT("issues");
  const { colorScheme } = useColorScheme();
  return (
    <View className="flex-row items-center gap-1.5" accessible>
      <Ionicons
        name="lock-closed"
        size={14}
        color={THEME[colorScheme].mutedForeground}
      />
      <Text className="text-sm text-muted-foreground">
        {t("telepathy.sensitive_reply_sent")}
      </Text>
    </View>
  );
}
