"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { READING_COLUMN } from "../../layout/reading-column";
import { ThreadMinimap } from "./thread-minimap";
import { useT } from "../../i18n";
import { AgentRunComment, CommentRow, type CommentCardProps } from "./comment-card";
import type { ReplyInputHandle } from "./reply-input";
import { CommentInput } from "./comment-input";
import { InlineCommentRun } from "./inline-comment-run";
import type { CommentRun } from "./comment-runs";
import { useFollowPostedMessage } from "./use-follow-posted-message";
import { TopicSourceHeading, topicSourceClassName } from "./topic-source";
import { collectThreadReplies } from "./thread-utils";

const topicColumn = `${READING_COLUMN} px-6 md:px-[var(--space-xl,2rem)]`;

type MessageActions = Pick<CommentCardProps, "canModerate" | "onEdit" | "onDelete" | "onToggleReaction"
  | "onCreateSubIssue" | "onCopyLink" | "onPinToggle" | "pinLimitReached" | "onResolveToggle">;

export function IssueTopic({ issueId, source, repliesByParent, highlightId, runs, userId, canAttach, actions, onReply }: {
  issueId: string;
  source: TimelineEntry;
  highlightId?: string | null;
  repliesByParent: Map<string, TimelineEntry[]>;
  runs: readonly CommentRun[];
  userId: string;
  canAttach: boolean;
  actions: MessageActions;
  onReply: CommentCardProps["onReply"];
}) {
  const { t } = useT("issues");
  const composer = useRef<ReplyInputHandle>(null);
  const messages = useMemo(() => [
    source, ...collectThreadReplies(source.id, repliesByParent).filter(entry => !isDeletedComment(entry)),
  ], [source, repliesByParent]);
  const runsByMessage = useMemo(() => {
    const byMessage = new Map<string, CommentRun[]>();
    for (const run of runs) {
      const key = run.hasReply ? run.commentId : run.anchorCommentId;
      if (!key) continue;
      const group = byMessage.get(key) ?? [];
      group.push(run);
      byMessage.set(key, group);
    }
    return byMessage;
  }, [runs]);
  const region = useRef<HTMLElement>(null);
  useEffect(() => { region.current?.focus({ preventScroll: true }); }, [source.id]);
  const [list, setList] = useState<HTMLDivElement | null>(null);
  const target = messages.find(entry => entry.id === highlightId)?.id;
  useEffect(() => {
    if (target) document.getElementById(`topic-message-${target}`)?.scrollIntoView({ block: "center" });
  }, [target]);
  const content = useRef<HTMLDivElement>(null);
  const pinTopic = useCallback(() => {
    if (list) list.scrollTop = list.scrollHeight;
  }, [list]);
  const followAfterSend = useFollowPostedMessage(list, content, pinTopic, source.id);
  const follow = useRef(false);
  useEffect(() => {
    const el = list;
    if (!el) return;
    if (follow.current) el.scrollTop = el.scrollHeight;
    follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 48;
  }, [list, messages.length]);

  return (
    <section ref={region} tabIndex={-1} data-comment-images="compact" aria-label={t(($) => $.comment.topic_title)} className="@container flex min-h-0 min-w-0 flex-1 flex-col bg-background outline-none">
      <div className="relative flex min-h-0 flex-1">
        <div ref={setList} className="min-h-0 min-w-0 flex-1 overflow-y-auto"
          onScroll={e => {
            const el = e.currentTarget;
            follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 48;
          }}>
          <div ref={content} className={`${topicColumn} pb-4 pt-3 sm:pt-5`}>
            {messages.map((entry, index) => {
              const entryRuns = runsByMessage.get(entry.id) ?? [];
              const published = entryRuns.find(run => run.hasReply);
              const commentProps = {
                ...actions, issueId, entry, currentUserId: userId, latestCommentId: messages.at(-1)?.id,
              };
              const hasReplies = repliesByParent.has(entry.id);
              const replyActions = {
                hasReplies, onFocusReply: () => composer.current?.focus(),
                onAttach: canAttach ? (file: File) => composer.current?.attach(file) : undefined,
              };
              return (
                <article key={entry.id} id={`topic-message-${entry.id}`} className={index === 0
                  ? topicSourceClassName
                  : "-mx-4 min-w-0 max-md:-mx-3"}>
                  {index === 0 && <TopicSourceHeading />}
                  {index === 1 && <div className="my-3 flex items-center gap-3 px-4 max-md:px-3 text-caption text-muted-foreground">
                    <span>{t(($) => $.comment.reply_count, { count: messages.length - 1 })}</span>
                    <span aria-hidden className="h-px flex-1 bg-border" />
                  </div>}
                  {isDeletedComment(entry) ? <p className="px-4 py-3 text-muted-foreground">{t(($) => $.comment.deleted_placeholder)}</p> : published ? <AgentRunComment run={published} {...replyActions}
                    commentProps={{ ...commentProps, replies: [], onReply }} />
                    : <CommentRow {...commentProps} {...replyActions} isResolution={!!entry.resolved_at} />}
                  {entryRuns.filter(run => !run.hasReply).map(run =>
                    <InlineCommentRun key={run.task.id} run={run} showIdentity className="px-4" />)}
                </article>
              );
            })}
          </div>
        </div>
        {messages.length > 1 && <ThreadMinimap topicMessages={messages} scrollContainerEl={list}
          onJump={id => document.getElementById(`topic-message-${id}`)?.scrollIntoView({ block: "center" })}
          className="absolute inset-y-0 right-0.5 md:right-3" />}
      </div>
      <div className={`${topicColumn} shrink-0 pb-4 pt-2 max-md:pb-chat-launcher`}>
        <CommentInput issueId={issueId} topicId={source.id} handleRef={composer}
          onSubmit={(...args) => onReply(source.id, ...args)}
          onAccepted={() => {
            follow.current = true;
            followAfterSend();
          }} />
      </div>
    </section>
  );
}
