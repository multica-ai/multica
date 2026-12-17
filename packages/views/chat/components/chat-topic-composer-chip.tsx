"use client";

import { useState } from "react";
import { toast } from "sonner";
import { ChevronDown, Hash, MessagesSquare, Sparkles } from "@multica/ui/icons";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { useCreateChatTopic } from "@multica/core/chat/topics";
import { useT } from "../../i18n";
import { ChatTopicPickerPanel, topicLabel } from "./chat-topic-picker";
import { useChatTopics, type ChatTopicTarget } from "./use-chat-topics";

/**
 * Where the next message goes, at the bottom-left of the composer: "Auto"
 * (the server files it), "General", or one topic. Opens a searchable list of
 * the chat's topics with a way to start a new one. Hidden until the chat has
 * a topic.
 */
export function ChatTopicComposerChip({
  sessionId,
  target,
  onTargetChange,
  disabled,
}: {
  sessionId: string;
  target: ChatTopicTarget;
  onTargetChange: (target: ChatTopicTarget) => void;
  disabled?: boolean;
}) {
  const { t } = useT("chat");
  const [open, setOpen] = useState(false);
  const { topics } = useChatTopics(sessionId, true);
  const createTopic = useCreateChatTopic();

  const topic = target !== "auto" && target !== "general"
    ? topics.find((candidate) => candidate.id === target)
    : undefined;
  // A topic that vanished (merged elsewhere) falls back to automatic filing.
  const effective: ChatTopicTarget = target !== "auto" && target !== "general" && !topic ? "auto" : target;
  const label = topic
    ? topicLabel(topic)
    : effective === "general"
      ? t(($) => $.topics.general)
      : t(($) => $.topics.composer.auto);
  const Icon = topic ? Hash : effective === "general" ? MessagesSquare : Sparkles;

  const select = (value: string) => {
    onTargetChange(value as ChatTopicTarget);
    setOpen(false);
  };

  const create = (title: string) => {
    setOpen(false);
    createTopic
      .mutateAsync({ sessionId, title })
      .then((created) => onTargetChange(created.id), () => {
        toast.error(t(($) => $.topics.create_failed));
      });
  };

  // A chat with no topics keeps today's composer; the rail creates the first.
  if (topics.length === 0 && !createTopic.isPending) return null;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <TruncatedTooltip content={label}>
        <PopoverTrigger
          disabled={disabled}
          data-slot="chat-topic-composer-chip"
          aria-label={t(($) => $.topics.composer.trigger_aria, { target: label })}
          className="flex h-7 min-w-0 max-w-48 items-center gap-1 rounded-md px-1.5 text-caption text-muted-foreground outline-none transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-brand data-[popup-open]:bg-accent disabled:pointer-events-none disabled:opacity-50"
        >
          <Icon aria-hidden className="size-3.5 shrink-0" />
          <span className="min-w-0 truncate">{createTopic.isPending ? t(($) => $.topics.creating) : label}</span>
          <ChevronDown aria-hidden className="size-3 shrink-0" />
        </PopoverTrigger>
      </TruncatedTooltip>
      <PopoverContent align="start" side="top" sideOffset={6} className="w-64 gap-0 p-0">
        <ChatTopicPickerPanel
          open={open}
          topics={topics}
          selected={effective}
          onSelect={select}
          includeAuto
          onCreate={create}
        />
      </PopoverContent>
    </Popover>
  );
}
