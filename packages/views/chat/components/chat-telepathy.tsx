"use client";

import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useReplyToChatTelepathy } from "@multica/core/chat/mutations";
import type { TelepathyLiveness } from "@multica/core/telepathy";
import type { ChatMessage, Telepathy } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { TelepathyCard } from "../../common/telepathy-card";
import { RichContent } from "../../rich-content";
import { useT } from "../../i18n";

/**
 * A running turn's Telepathy message in a chat. It sits in the transcript
 * where it was sent; its reply goes into that turn while it runs, or starts a
 * new turn once it has ended. Liveness comes from the session's in-flight task
 * (see `telepathyLivenessFromPendingChatTask`), computed by the list.
 */
export function ChatTelepathyMessage({
  message,
  telepathy,
  liveness,
}: {
  message: ChatMessage;
  telepathy: Telepathy;
  liveness: TelepathyLiveness;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const reply = useReplyToChatTelepathy();
  const agentName = getActorName("agent", telepathy.agent_id);
  const replyAuthorId = telepathy.reply?.author_id;

  const onSend = (content: string, sensitive: boolean) =>
    reply
      .mutateAsync({
        sessionId: message.chat_session_id,
        carrierMessageId: message.id,
        telepathyId: telepathy.id,
        content,
        sensitive,
      })
      .then(
        () => true,
        (err: unknown) => {
          toast.error(
            err instanceof ApiError && err.status === 403
              ? t(($) => $.telepathy.not_allowed, { name: agentName })
              : t(($) => $.telepathy.send_failed),
          );
          return false;
        },
      );

  return (
    <TelepathyCard
      telepathy={telepathy}
      agentName={agentName}
      avatar={<ActorAvatar actorType="agent" actorId={telepathy.agent_id} size="xs" />}
      liveness={liveness}
      answeredByName={replyAuthorId ? getActorName("member", replyAuthorId) : null}
      canReply={!!userId}
      onSend={onSend}
    >
      <RichContent content={message.content} attachments={message.attachments} density="compact" phase="settled" />
    </TelepathyCard>
  );
}
