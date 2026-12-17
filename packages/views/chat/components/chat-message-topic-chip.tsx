"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { Hash } from "@multica/ui/icons";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { cn } from "@multica/ui/lib/utils";
import { useFeatureEnabled } from "@multica/core/config";
import { CHAT_TOPICS_FLAG } from "@multica/core/feature-flags";
import { chatTopicsOptions, useMoveChatMessageTopic } from "@multica/core/chat/topics";
import type { ChatMessage, ChatTopic } from "@multica/core/types";
import { useT } from "../../i18n";
import { ChatTopicPickerPanel, topicLabel } from "./chat-topic-picker";

/**
 * The small `T7` chip on a message filed under a topic. Its popover says how
 * the message got there and moves it to another topic or back to General.
 * Renders nothing for a message without a topic, with the flag off, or while
 * the topic is not known yet.
 */
export function ChatMessageTopicChip({
  message,
  className,
}: {
  message: Pick<ChatMessage, "id" | "chat_session_id" | "topic_id" | "topic_filed_by">;
  className?: string;
}) {
  const enabled = useFeatureEnabled(CHAT_TOPICS_FLAG, false);
  if (!enabled || !message.topic_id) return null;
  return <TopicChip message={message} topicId={message.topic_id} className={className} />;
}

function TopicChip({
  message,
  topicId,
  className,
}: {
  message: Pick<ChatMessage, "id" | "chat_session_id" | "topic_filed_by">;
  topicId: string;
  className?: string;
}) {
  const { t } = useT("chat");
  const [open, setOpen] = useState(false);
  const sessionId = message.chat_session_id;
  // Each chip selects only its own topic, so a change to another topic (or
  // to this chat's rail order) does not re-render it.
  const { data: topic } = useQuery({
    ...chatTopicsOptions(sessionId),
    select: (topics: ChatTopic[]) => topics.find((candidate) => candidate.id === topicId),
  });
  const { data: topics = [] } = useQuery({ ...chatTopicsOptions(sessionId), enabled: open });
  const move = useMoveChatMessageTopic();
  if (!topic) return null;

  const label = topicLabel(topic);
  const reason = message.topic_filed_by
    ? t(($) => $.topics.filed_by[message.topic_filed_by!])
    : "";

  const select = (value: string) => {
    setOpen(false);
    const next = value === "general" ? null : value;
    if (next === topicId) return;
    move
      .mutateAsync({ sessionId, messageId: message.id, topicId: next })
      .catch(() => toast.error(t(($) => $.topics.message_chip.move_failed)));
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={label}>
        <PopoverTrigger
          data-slot="chat-message-topic-chip"
          aria-label={
            reason
              ? t(($) => $.topics.message_chip.aria, { topic: label, reason })
              : t(($) => $.topics.message_chip.aria_plain, { topic: label })
          }
          className={cn(
            "inline-flex h-5 min-w-0 max-w-40 items-center gap-0.5 rounded-sm px-1 text-caption text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-brand data-[popup-open]:bg-accent",
            className,
          )}
        >
          <Hash aria-hidden className="size-3 shrink-0" />
          <span className="shrink-0 tabular-nums">{topic.ref}</span>
          <span className="min-w-0 truncate">{topic.title}</span>
        </PopoverTrigger>
      </TruncatedTooltip>
      <PopoverContent align="start" side="top" sideOffset={6} className="w-64 gap-0 p-0">
        <ChatTopicPickerPanel
          open={open}
          topics={topics}
          selected={topicId}
          onSelect={select}
          header={
            <div className="px-2 py-1.5">
              <div className="text-caption font-medium">{t(($) => $.topics.message_chip.move)}</div>
              {reason && <div className="text-caption text-muted-foreground">{reason}</div>}
            </div>
          }
        />
      </PopoverContent>
    </Popover>
  );
}
