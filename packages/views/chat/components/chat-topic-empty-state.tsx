"use client";

import { GENERAL_TOPIC } from "@multica/core/chat/topics";
import type { ChatSession } from "@multica/core/types";
import { useT } from "../../i18n";
import { useChatTopics, type ChatTopicFilter } from "./use-chat-topics";

/**
 * Whether an empty message list is a selected topic (or General) with nothing
 * in it yet, rather than a chat with no messages at all. Only a chat that has
 * no messages anywhere gets the new-chat empty state with its starters.
 */
export function isEmptyTopicView({
  topicsEnabled,
  topicFilter,
  session,
}: {
  topicsEnabled: boolean;
  topicFilter: ChatTopicFilter;
  session: ChatSession | null | undefined;
}): boolean {
  return topicsEnabled && !!topicFilter && !!session?.last_message;
}

/** A quiet note in place of the message list for a topic with no messages yet. */
export function ChatTopicEmptyState({
  sessionId,
  filter,
}: {
  sessionId: string;
  filter: string;
}) {
  const { t } = useT("chat");
  const { topics } = useChatTopics(sessionId, true);
  const general = filter === GENERAL_TOPIC;
  const topic = general ? undefined : topics.find((candidate) => candidate.id === filter);

  const title = general
    ? t(($) => $.topics.empty.title, { topic: t(($) => $.topics.general) })
    : topic
      ? t(($) => $.topics.empty.title, { topic: topic.ref || `T${topic.number}` })
      : t(($) => $.topics.empty.title_unknown);
  const description = general
    ? t(($) => $.topics.empty.general_description)
    : t(($) => $.topics.empty.description);

  return (
    <div
      data-slot="chat-topic-empty-state"
      className="flex min-h-0 flex-1 flex-col items-center justify-center gap-1 px-6 py-8 text-center"
    >
      <p className="text-body font-medium text-foreground">{title}</p>
      <p className="max-w-sm text-caption text-muted-foreground">{description}</p>
    </div>
  );
}
