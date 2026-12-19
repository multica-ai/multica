/**
 * The body of an agent's Telepathy comment on an issue: the Telepathy card
 * with the agent's message and a reply box. Mirrors web's
 * packages/views/issues/components/issue-telepathy.tsx. Liveness follows the
 * run in the issue's task list (refreshed by task WebSocket events); the
 * payload's `run_live` covers a run the list does not hold.
 */
import { useQuery } from "@tanstack/react-query";
import type { Attachment, Telepathy, TimelineEntry } from "@multica/core/types";
import { ApiError } from "@/data/api";
import { useAuthStore } from "@/data/auth-store";
import { useWorkspaceStore } from "@/data/workspace-store";
import { issueTasksOptions } from "@/data/queries/issues";
import { useReplyToIssueTelepathy } from "@/data/mutations/telepathy";
import { useActorLookup } from "@/data/use-actor-name";
import { Markdown } from "@/lib/markdown";
import { useIsGuest } from "@/lib/use-is-guest";
import { telepathyLivenessFromTask } from "@/lib/telepathy";
import { useT } from "@/lib/i18n";
import { CommentAttachmentList } from "@/components/issue/comment-attachment-list";
import { TelepathyCard, type TelepathySendResult } from "./telepathy-card";

export function IssueTelepathyBody({
  issueId,
  entry,
  telepathy,
  attachments,
  selectable,
  onMessageLongPress,
}: {
  issueId: string;
  entry: TimelineEntry;
  telepathy: Telepathy;
  /** Issue attachments, for resolving inline `mc://file/<id>` images. */
  attachments?: Attachment[];
  selectable?: boolean;
  onMessageLongPress?: () => void;
}) {
  const { t } = useT("issues");
  const { getName } = useActorLookup();
  const wsId = useWorkspaceStore((s) => s.currentWorkspaceId);
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const guest = useIsGuest();
  const { data: task } = useQuery({
    ...issueTasksOptions(wsId, issueId),
    enabled: !!wsId && !!issueId && !guest,
    select: (tasks) => tasks.find((candidate) => candidate.id === telepathy.task_id),
  });
  const liveness = telepathyLivenessFromTask(telepathy, task);
  const reply = useReplyToIssueTelepathy(issueId);
  const agentName =
    entry.actor_name ||
    getName(entry.actor_type as "member" | "agent" | null | undefined, entry.actor_id);
  const replyAuthorId = telepathy.reply?.author_id;

  const onSend = (content: string, sensitive: boolean): Promise<TelepathySendResult> =>
    reply
      .mutateAsync({ carrierCommentId: entry.id, telepathyId: telepathy.id, content, sensitive })
      .then(
        // A 2xx is accepted even when the body was unreadable; the mutation
        // refetches the timeline in that case.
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
      liveness={liveness}
      answeredByName={replyAuthorId ? getName("member", replyAuthorId) : null}
      canReply={!!userId && !guest}
      onSend={onSend}
      onMessageLongPress={onMessageLongPress}
    >
      {entry.content ? (
        <Markdown content={entry.content} attachments={attachments} selectable={selectable} />
      ) : null}
      <CommentAttachmentList attachments={entry.attachments} content={entry.content} />
    </TelepathyCard>
  );
}
