"use client";

import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { useReplyToIssueTelepathy } from "@multica/core/issues/mutations";
import { issueTasksOptions } from "@multica/core/issues/queries";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { telepathyLivenessFromTask } from "@multica/core/telepathy";
import type { Telepathy, TimelineEntry } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ActorAvatar } from "../../common/actor-avatar";
import { TelepathyCard } from "../../common/telepathy-card";
import { ReadonlyContent } from "../../editor";
import { useT } from "../../i18n";

/** A live run's message: its card keeps a reply box, so it never auto-folds. */
export function isTelepathyCarrier(entry: TimelineEntry): boolean {
  return entry.type === "comment" && !!entry.telepathy && !isDeletedComment(entry);
}

/**
 * The body of an agent's Telepathy comment: the card with the agent's message
 * and a reply box. Liveness follows the run in the issue's task list, which
 * task WebSocket events keep current; the payload's `run_live` covers a run
 * the list does not hold.
 */
export function IssueTelepathyBody({
  issueId,
  entry,
  telepathy,
}: {
  issueId: string;
  entry: TimelineEntry;
  telepathy: Telepathy;
}) {
  const { t } = useT("issues");
  const { getActorName } = useActorName();
  const userId = useAuthStore((s) => s.user?.id ?? null);
  const guest = useIsGuest(useCurrentWorkspace()?.id);
  const { data: task } = useQuery({
    ...issueTasksOptions(issueId),
    enabled: !!issueId && !guest,
    select: (tasks) => tasks.find((candidate) => candidate.id === telepathy.task_id),
  });
  const liveness = telepathyLivenessFromTask(telepathy, task);
  const reply = useReplyToIssueTelepathy(issueId);
  const agentName = entry.actor_name || getActorName(entry.actor_type, entry.actor_id);
  const replyAuthorId = telepathy.reply?.author_id;

  const onSend = (content: string, sensitive: boolean) =>
    reply
      .mutateAsync({ carrierCommentId: entry.id, telepathyId: telepathy.id, content, sensitive })
      .then(
        // A 2xx is accepted even when the body was unreadable; the
        // mutation refetches the timeline in that case.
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
      className="mt-1"
      telepathy={telepathy}
      agentName={agentName}
      avatar={<ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} size="xs" />}
      liveness={liveness}
      answeredByName={replyAuthorId ? getActorName("member", replyAuthorId) : null}
      canReply={!!userId && !guest}
      onSend={onSend}
    >
      <ReadonlyContent content={entry.content ?? ""} attachments={entry.attachments} />
    </TelepathyCard>
  );
}
