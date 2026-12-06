"use client";

import { useEffect, useId, useMemo, useRef, useState } from "react";
import type { Attachment, Issue, TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowLeft, ChevronDown, MessageSquare } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { ReadonlyContent } from "../../editor";
import { useStatusLabel } from "../utils/status-label";
import { StatusIcon } from "./status-icon";
import { useT } from "../../i18n";
import { AgentRunComment, CommentRow, type CommentCardProps } from "./comment-card";
import type { ReplyInputHandle } from "./reply-input";
import { CommentInput } from "./comment-input";
import { InlineCommentRun } from "./inline-comment-run";
import type { CommentRun } from "./comment-runs";
import { collectThreadReplies } from "./thread-utils";

type MessageActions = Pick<CommentCardProps, "canModerate" | "onEdit" | "onDelete" | "onToggleReaction"
  | "onCreateSubIssue" | "onCopyLink" | "onPinToggle" | "pinLimitReached" | "onResolveToggle">;

export function IssueTopic({ issue, attachments, source, repliesByParent, highlightId, runs, userId, canAttach, actions, onReply, onClose }: {
  issue: Issue;
  attachments?: Attachment[];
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
  const issueId = issue.id;
  const detailsId = useId();
  const [detailsOpen, setDetailsOpen] = useState(false);
  const statusLabel = useStatusLabel(issue.workspace_id);
  const statuses = useIssueStatuses(issue.workspace_id);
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
    <section aria-label={t(($) => $.comment.topic_title)} className="@container/topic flex min-h-0 min-w-0 flex-1 flex-col bg-background">
      <div className="grid min-h-0 flex-1 grid-cols-[minmax(0,1fr)_auto] grid-rows-[auto_auto_minmax(0,1fr)] @3xl/topic:grid-cols-[minmax(0,2fr)_minmax(0,3fr)] @3xl/topic:grid-rows-[auto_minmax(0,1fr)]">
        <header className="flex min-w-0 items-center gap-2 border-b px-3 py-2.5 @3xl/topic:gap-3 @3xl/topic:px-5">
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t(($) => $.comment.back_to_chat)}
            title={t(($) => $.comment.back_to_chat)} onClick={onClose}><ArrowLeft aria-hidden /></Button>
          <div className="min-w-0 flex-1">
            <div className="text-caption font-medium tabular-nums text-muted-foreground">{issue.identifier}</div>
            <h2 title={issue.title} className={cn("break-words text-body font-semibold @3xl/topic:line-clamp-2 @3xl/topic:text-heading", detailsOpen ? "line-clamp-3" : "line-clamp-1")}>{issue.title}</h2>
          </div>
          <Button type="button" variant="ghost" size="icon-sm" className="@3xl/topic:hidden"
            aria-label={t(($) => $.comment.issue_details)} aria-expanded={detailsOpen} aria-controls={detailsId}
            onClick={() => setDetailsOpen(open => !open)}>
            <ChevronDown aria-hidden className={cn("size-4", detailsOpen && "rotate-180")} />
          </Button>
        </header>
        <h1 ref={heading} tabIndex={-1} className="flex items-center gap-2 border-b px-3 text-body font-semibold outline-none @3xl/topic:border-l @3xl/topic:px-6">
          <MessageSquare aria-hidden className="size-4 text-info" />{t(($) => $.comment.topic_title)}
        </h1>
        <aside id={detailsId} aria-label={t(($) => $.comment.issue_details)}
          className={cn("col-span-2 max-h-[35dvh] min-w-0 overflow-auto border-b bg-muted/20 px-5 py-4 @3xl/topic:col-span-1 @3xl/topic:block @3xl/topic:max-h-none @3xl/topic:border-b-0 @3xl/topic:px-6", !detailsOpen && "hidden")}>
          <div className="flex items-center gap-2 text-label text-muted-foreground">
            <StatusIcon status={issue.status} category={issue.status_category ?? statuses.categoryOf(issue.status)}
              color={statuses.colorOf(issue.status)} icon={statuses.iconOf(issue.status)} />
            {statusLabel(issue.status)}
          </div>
          {issue.description && <ReadonlyContent className="mt-4 break-words" content={issue.description} attachments={attachments} />}
        </aside>
        <div className="col-span-2 row-start-3 flex min-h-0 min-w-0 flex-col @3xl/topic:col-span-1 @3xl/topic:col-start-2 @3xl/topic:row-start-2 @3xl/topic:border-l">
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
        </div>
      </div>
    </section>
  );
}
