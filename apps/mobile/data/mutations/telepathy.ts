/**
 * Telepathy replies — the person's answer to a live run's message, sent from
 * the message's own card. Mirrors web's `useReplyToIssueTelepathy`
 * (packages/core/issues/mutations.ts) and `useReplyToChatTelepathy`
 * (packages/core/chat/mutations.ts): same endpoints and request shape, not
 * optimistic. Once the server accepts the reply the carrier is marked
 * answered in the cache from the server's answer, then the thread refetches
 * the way mobile does after posting a comment or a chat message, plus the
 * run caches, since a reply to an ended run starts a new one.
 */
import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query";
import type { ChatMessage, TimelineEntry } from "@multica/core/types";
import { api } from "@/data/api";
import { useAuthStore } from "@/data/auth-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import { issueKeys } from "@/data/queries/issue-keys";
import { chatKeys } from "@/data/queries/chat";
import { onIssueAuxiliaryRevision } from "@/data/realtime/issue-ws-updaters";
import { answeredTelepathy } from "@/lib/telepathy";

export interface IssueTelepathyReplyVars {
  /** The agent's carrier comment; the reply is posted under it. */
  carrierCommentId: string;
  telepathyId: string;
  content: string;
  sensitive: boolean;
}

export interface ChatTelepathyReplyVars {
  sessionId: string;
  /** The agent's Telepathy message being answered. */
  carrierMessageId: string;
  telepathyId: string;
  content: string;
  sensitive: boolean;
}

/** Mark the carrier comment answered in the issue timeline cache. */
export function markIssueTelepathyAnswered(
  qc: QueryClient,
  wsId: string | null,
  issueId: string,
  vars: Pick<IssueTelepathyReplyVars, "carrierCommentId" | "telepathyId" | "sensitive">,
  reply: {
    authorId: string;
    commentId: string;
    delivery?: "wait" | "run" | "follow_up";
    sensitive?: boolean;
    repliedAt: string;
  },
): void {
  qc.setQueryData<TimelineEntry[]>(issueKeys.timeline(wsId, issueId), (old) =>
    old?.map((entry) =>
      entry.id === vars.carrierCommentId && entry.telepathy?.id === vars.telepathyId
        ? {
            ...entry,
            telepathy: answeredTelepathy(entry.telepathy, {
              author_id: reply.authorId,
              comment_id: reply.commentId,
              sensitive: reply.sensitive ?? vars.sensitive,
              delivery: reply.delivery,
              replied_at: reply.repliedAt,
            }),
          }
        : entry,
    ),
  );
}

/** Mark the carrier message answered in the chat transcript cache. */
export function markChatTelepathyAnswered(
  qc: QueryClient,
  vars: Pick<ChatTelepathyReplyVars, "sessionId" | "carrierMessageId" | "telepathyId" | "sensitive">,
  reply: {
    authorId: string;
    messageId: string;
    delivery?: "wait" | "run" | "follow_up";
    sensitive?: boolean;
    repliedAt: string;
  },
): void {
  qc.setQueryData<ChatMessage[]>(chatKeys.messages(vars.sessionId), (old) =>
    old?.map((message) =>
      message.id === vars.carrierMessageId && message.telepathy?.id === vars.telepathyId
        ? {
            ...message,
            telepathy: answeredTelepathy(message.telepathy, {
              author_id: reply.authorId,
              chat_message_id: reply.messageId,
              sensitive: reply.sensitive ?? vars.sensitive,
              delivery: reply.delivery,
              replied_at: reply.repliedAt,
            }),
          }
        : message,
    ),
  );
}

export function useReplyToIssueTelepathy(issueId: string) {
  const qc = useQueryClient();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);

  return useMutation({
    mutationFn: ({ carrierCommentId, telepathyId, content, sensitive }: IssueTelepathyReplyVars) =>
      api.replyToIssueTelepathy(issueId, carrierCommentId, content, {
        telepathy_id: telepathyId,
        sensitive,
      }),
    onSuccess: (comment, vars) => {
      // An unreadable 2xx body (id "") was still accepted; the refetch
      // below brings the carrier as the server has it.
      if (comment.id) {
        if (wsId) {
          onIssueAuxiliaryRevision(qc, wsId, issueId, comment.issue_revision);
        }
        markIssueTelepathyAnswered(qc, wsId, issueId, vars, {
          authorId: comment.author_id,
          commentId: comment.id,
          delivery: comment.telepathy_reply?.delivery,
          sensitive: comment.telepathy_reply?.sensitive,
          repliedAt: comment.created_at,
        });
      }
      qc.invalidateQueries({ queryKey: issueKeys.timeline(wsId, issueId) });
      qc.invalidateQueries({ queryKey: issueKeys.tasks(wsId, issueId) });
      qc.invalidateQueries({ queryKey: issueKeys.activeTasks(wsId, issueId) });
    },
    onError: () => {
      qc.invalidateQueries({ queryKey: issueKeys.timeline(wsId, issueId) });
    },
  });
}

export function useReplyToChatTelepathy() {
  const qc = useQueryClient();

  return useMutation({
    mutationFn: ({ sessionId, telepathyId, content, sensitive }: ChatTelepathyReplyVars) =>
      api.replyToChatTelepathy(sessionId, content, {
        telepathy_id: telepathyId,
        sensitive,
      }),
    onSuccess: (result, vars) => {
      markChatTelepathyAnswered(qc, vars, {
        authorId: useAuthStore.getState().user?.id ?? "",
        messageId: result.message_id,
        delivery: result.telepathy_reply?.delivery,
        sensitive: result.telepathy_reply?.sensitive,
        repliedAt: result.created_at ?? new Date().toISOString(),
      });
      qc.invalidateQueries({ queryKey: chatKeys.messages(vars.sessionId) });
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(vars.sessionId) });
    },
    onError: (_err, vars) => {
      qc.invalidateQueries({ queryKey: chatKeys.messages(vars.sessionId) });
    },
  });
}
