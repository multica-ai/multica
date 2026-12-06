"use client";

import { useEffect, useMemo, useRef } from "react";
import type { TimelineEntry } from "@multica/core/types";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { useActorName } from "@multica/core/workspace/hooks";
import { Dialog, DialogClose, DialogContent, DialogTitle } from "@multica/ui/components/ui/dialog";
import { Button } from "@multica/ui/components/ui/button";
import { ArrowLeft } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReadonlyContent } from "../../editor";
import { useT, useTimeAgo } from "../../i18n";
import { AttachmentList, type CommentCardProps } from "./comment-card";
import { ReplyInput } from "./reply-input";
import { collectThreadReplies } from "./thread-utils";

export function IssueTopic({ issueId, identifier, source, repliesByParent, userId, onReply, onClose }: {
  issueId: string;
  identifier: string;
  source: TimelineEntry;
  repliesByParent: Map<string, TimelineEntry[]>;
  userId: string;
  onReply: CommentCardProps["onReply"];
  onClose: () => void;
}) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const messages = useMemo(() => [
    source, ...collectThreadReplies(source.id, repliesByParent).filter(entry => !isDeletedComment(entry)),
  ], [source, repliesByParent]);
  const list = useRef<HTMLDivElement>(null);
  const follow = useRef(true);
  useEffect(() => {
    if (list.current && follow.current) list.current.scrollTop = list.current.scrollHeight;
  }, [messages.length]);

  return (
    <Dialog open onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent showCloseButton={false}
        className="flex h-full max-h-full max-w-full flex-col gap-0 overflow-hidden rounded-none p-0 sm:h-[85%] sm:max-w-3xl sm:rounded-dialog">
        <header className="flex items-center gap-3 border-b px-4 py-3">
          <DialogClose render={<Button variant="ghost" size="sm" />}>
            <ArrowLeft aria-hidden />{t(($) => $.comment.back_to_chat)}
          </DialogClose>
          <span aria-hidden className="h-4 w-px bg-border" />
          <DialogTitle>{t(($) => $.comment.topic_title)}</DialogTitle>
          <span className="ml-auto text-caption text-muted-foreground">{identifier}</span>
        </header>
        <div ref={list} className="min-h-0 flex-1 space-y-5 overflow-y-auto px-4 py-5 sm:px-6"
          onScroll={e => {
            const el = e.currentTarget;
            follow.current = el.scrollHeight - el.clientHeight - el.scrollTop < 48;
          }}>
          {messages.map(entry => {
            const own = entry.actor_type === "member" && entry.actor_id === userId;
            const name = entry.actor_name || getActorName(entry.actor_type, entry.actor_id);
            return (
              <article key={entry.id} className={cn("flex items-start gap-2", own && "flex-row-reverse")}>
                <ActorAvatar actorType={entry.actor_type} actorId={entry.actor_id} name={name} avatarUrl={entry.actor_avatar_url} size="md" />
                <div className="min-w-0 max-w-[88%]">
                  <div className={cn("mb-1 flex items-baseline gap-2", own && "justify-end")}>
                    <span className="truncate font-medium">{name}</span>
                    <time dateTime={entry.created_at} className="shrink-0 text-caption text-muted-foreground">{timeAgo(entry.created_at)}</time>
                  </div>
                  <div className={cn("break-words", own && "rounded-2xl rounded-tr-md bg-muted px-3 py-2")}>
                    <ReadonlyContent content={entry.content ?? ""} attachments={entry.attachments} />
                    <AttachmentList content={entry.content ?? ""} attachments={entry.attachments} />
                  </div>
                </div>
              </article>
            );
          })}
        </div>
        <div className="border-t px-4 py-3">
          <ReplyInput initiallyActive issueId={issueId} parentId={source.id} avatarType="member" avatarId={userId}
            draftKey={`topic:${issueId}:${source.id}`} placeholder={t(($) => $.comment.topic_placeholder)}
            onSubmit={(...args) => onReply(source.id, ...args)}
            onAccepted={() => {
              follow.current = true;
              if (list.current) list.current.scrollTop = list.current.scrollHeight;
            }} />
        </div>
      </DialogContent>
    </Dialog>
  );
}
