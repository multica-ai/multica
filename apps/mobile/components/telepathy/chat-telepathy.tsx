/**
 * A running turn's Telepathy message in a chat. It sits in the transcript
 * where it was sent; its reply goes into that turn while it runs, or starts a
 * new turn once it has ended. Mirrors web's
 * packages/views/chat/components/chat-telepathy.tsx. Liveness comes from the
 * session's in-flight task, computed by the list.
 */
import type { ChatMessage, Telepathy } from "@multica/core/types";
import { ApiError } from "@/data/api";
import { useAuthStore } from "@/data/auth-store";
import { useReplyToChatTelepathy } from "@/data/mutations/telepathy";
import { useActorLookup } from "@/data/use-actor-name";
import { Markdown } from "@/lib/markdown";
import { useT } from "@/lib/i18n";
import type { TelepathyLiveness } from "@/lib/telepathy";
import { CommentAttachmentList } from "@/components/issue/comment-attachment-list";
import { TelepathyCard, type TelepathySendResult } from "./telepathy-card";

export function ChatTelepathyMessage({
  message,
  telepathy,
  liveness,
  selectable,
  onMessageLongPress,
}: {
  message: ChatMessage;
  telepathy: Telepathy;
  liveness: TelepathyLiveness;
  selectable?: boolean;
  onMessageLongPress?: () => void;
}) {
  const { t } = useT("issues");
  const { getName } = useActorLookup();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const reply = useReplyToChatTelepathy();
  const agentName = getName("agent", telepathy.agent_id);
  const replyAuthorId = telepathy.reply?.author_id;

  const onSend = (content: string, sensitive: boolean): Promise<TelepathySendResult> =>
    reply
      .mutateAsync({
        sessionId: message.chat_session_id,
        carrierMessageId: message.id,
        telepathyId: telepathy.id,
        content,
        sensitive,
      })
      .then(
        (): TelepathySendResult => ({ ok: true }),
        (err: unknown): TelepathySendResult => ({
          ok: false,
          error:
            err instanceof ApiError && err.status === 403
              ? t("telepathy.not_allowed", { name: agentName })
              : t("telepathy.send_failed"),
        }),
      );

  return (
    <TelepathyCard
      telepathy={telepathy}
      agentName={agentName}
      showAgent
      liveness={liveness}
      answeredByName={replyAuthorId ? getName("member", replyAuthorId) : null}
      canReply={!!userId}
      onSend={onSend}
      onMessageLongPress={onMessageLongPress}
    >
      {message.content ? (
        <Markdown
          content={message.content}
          attachments={message.attachments}
          selectable={selectable}
          compact
        />
      ) : null}
      <CommentAttachmentList attachments={message.attachments} content={message.content} />
    </TelepathyCard>
  );
}
