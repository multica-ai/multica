import { Pin } from "@multica/ui/icons";
import { Card } from "@multica/ui/components/ui/card";
import { cn } from "@multica/ui/lib/utils";
import { useActorName } from "@multica/core/workspace/hooks";
import type { TimelineEntry } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT, useTimeAgo } from "../../i18n";
import { descriptionPreview } from "./description-preview";

/**
 * The issue's pinned comments, one row each, above the timeline. A row jumps
 * to its comment; the comment itself is never rendered here a second time.
 */
export function PinnedComments({
  comments,
  onJump,
}: {
  comments: TimelineEntry[];
  onJump: (commentId: string) => void;
}) {
  const { t } = useT("issues");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  if (comments.length === 0) return null;

  return (
    <Card role="region" aria-label={t(($) => $.comment.pin.list_label)} className="mt-4 !py-0 !gap-0 overflow-hidden">
      {comments.map((entry, i) => (
        <button
          key={entry.id}
          type="button"
          onClick={() => onJump(entry.id)}
          className={cn(
            "flex w-full items-center gap-2.5 px-4 py-2.5 text-left transition-colors cursor-pointer hover:bg-muted/50",
            i > 0 && "border-t border-border/50",
          )}
        >
          <Pin className="h-3.5 w-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <ActorAvatar
            actorType={entry.actor_type}
            actorId={entry.actor_id}
            name={entry.actor_name}
            avatarUrl={entry.actor_avatar_url}
            size="sm"
          />
          <span className="shrink-0 text-body font-medium">
            {entry.actor_name || getActorName(entry.actor_type, entry.actor_id)}
          </span>
          <span className="min-w-0 flex-1 truncate text-body text-muted-foreground">
            {descriptionPreview(entry.content ?? "")}
          </span>
          <span className="shrink-0 text-label text-muted-foreground">{timeAgo(entry.created_at)}</span>
        </button>
      ))}
    </Card>
  );
}
