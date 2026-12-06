"use client";

import { useEffect, useMemo, useRef } from "react";
import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowLeft } from "@multica/ui/icons";
import { useT } from "../../i18n";
import { AgentRunComment, CommentRow, type CommentCardProps } from "./comment-card";
import type { ReplyInputHandle } from "./reply-input";
import { CommentInput } from "./comment-input";
import { InlineCommentRun } from "./inline-comment-run";
import type { CommentRun } from "./comment-runs";
import { collectThreadReplies } from "./thread-utils";

type MessageActions = Pick<CommentCardProps, "canModerate" | "onEdit" | "onDelete" | "onToggleReaction"
  | "onCreateSubIssue" | "onCopyLink" | "onPinToggle" | "pinLimitReached" | "onResolveToggle">;

export function IssueTopic({ issueId, identifier, source, repliesByParent, highlightId, runs, userId, canAttach, actions, onReply, onClose }: {
  issueId: string;
  identifier: string;
  source: TimelineEntry;
  highlightId?: string | null;
  repliesByParent: Map<string, TimelineEntry[]>;
  runs: readonly CommentRun[];
  userId: string;
  canAttach: boolean;
  actions: MessageActions;
  onReply: CommentCardProps["onReply"];
  onClose: () => void;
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
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => { heading.current?.focus({ preventScroll: true }); }, [source.id]);
  const list = useRef<HTMLDivElement>(null);
  const target = messages.find(entry => entry.id === highlightId)?.id;
  useEffect(() => {
    if (target) document.getElementById(`topic-message-${target}`)?.scrollIntoView({ block: "center" });
  }, [target]);
  const follow = useRef(false);
  useEffect(() => {
    const el = list.current;
    if (!el) return;
    if (follow.current) el.scrollTop = el.scrollHeight;
    follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 48;
  }, [messages.length]);

  return (
    <section aria-label={t(($) => $.comment.topic_title)} className="mx-auto flex min-h-0 w-full max-w-5xl flex-1 flex-col bg-background">
      <header className="flex items-center gap-3 border-b px-4 py-3">
        <Button type="button" variant="ghost" size="sm" onClick={onClose}>
          <ArrowLeft aria-hidden />{t(($) => $.comment.back_to_chat)}
        </Button>
        <span aria-hidden className="h-4 w-px bg-border" />
        <h1 ref={heading} tabIndex={-1} className="text-heading font-semibold outline-none">{t(($) => $.comment.topic_title)}</h1>
        <span className="ml-auto text-caption text-muted-foreground">{identifier}</span>
      </header>
      <div ref={list} className="min-h-0 flex-1 overflow-y-auto px-3 pb-4 sm:px-6"
        onScroll={e => {
          const el = e.currentTarget;
          follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 48;
        }}>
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
            <article key={entry.id} id={`topic-message-${entry.id}`} className="min-w-0">
              {index === 1 && <div className="my-3 flex items-center gap-3 px-4 text-caption text-muted-foreground">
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
      <div className="shrink-0 bg-background px-4 pb-4 pt-2 max-md:pb-chat-launcher sm:px-6">
        <CommentInput issueId={issueId} topicId={source.id} handleRef={composer}
          onSubmit={(...args) => onReply(source.id, ...args)}
          onAccepted={() => {
            follow.current = true;
            if (list.current) list.current.scrollTop = list.current.scrollHeight;
          }} />
      </div>
    </section>
  );
}
