"use client";

import { useQuery } from "@tanstack/react-query";
import { Hash } from "@multica/ui/icons";
import { useFeatureEnabled } from "@multica/core/config";
import { CHAT_TOPICS_FLAG } from "@multica/core/feature-flags";
import { chatTopicLookupOptions } from "@multica/core/chat/topics";
import { useWorkspacePaths } from "@multica/core/paths";
import { AppLink } from "../../navigation";
import { useT } from "../../i18n";

const CHIP_CLASS =
  "mx-0.5 inline-flex min-w-0 max-w-[min(18rem,100%)] items-center gap-1 rounded-md border px-2 py-0.5 align-middle text-caption";

/**
 * `mention://topic/<id>`: "T7 Title", linking to the chat with that topic
 * selected. A viewer who can't see the chat (or with topics off) gets a
 * plain "Chat topic" label, never a link. Topic mentions notify nobody.
 */
export function ChatTopicMentionCard({
  topicId,
  fallbackLabel,
}: {
  topicId: string;
  fallbackLabel?: string;
}) {
  const { t } = useT("chat");
  const p = useWorkspacePaths();
  const enabled = useFeatureEnabled(CHAT_TOPICS_FLAG, false);
  const { data, isPending } = useQuery(chatTopicLookupOptions(topicId, enabled));

  if (!enabled || !data) {
    const label = enabled && isPending && fallbackLabel ? fallbackLabel : t(($) => $.topics.mention_fallback);
    return (
      <span data-slot="chat-topic-mention" className={`${CHIP_CLASS} text-muted-foreground`}>
        <Hash aria-hidden className="size-3.5 shrink-0" />
        <span className="min-w-0 truncate">{label}</span>
      </span>
    );
  }

  // A merged topic's number resolves to its target; the server answers with
  // the target, so the link follows it.
  const { topic } = data;
  const label = `${topic.ref} ${topic.title}`;
  return (
    <AppLink
      href={p.chatTopic(data.chat_session_id, topic.id)}
      newTabTitle={label}
      className="align-middle"
    >
      <span data-slot="chat-topic-mention" className={CHIP_CLASS}>
        <Hash aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="shrink-0 tabular-nums text-muted-foreground">{topic.ref}</span>
        <span className="min-w-0 truncate text-foreground">{topic.title}</span>
      </span>
    </AppLink>
  );
}
