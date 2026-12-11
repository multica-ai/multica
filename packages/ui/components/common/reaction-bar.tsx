"use client";

import { useCallback, useEffect, useRef } from "react";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import { cn } from "@multica/ui/lib/utils";
import { QuickEmojiPicker } from "./quick-emoji-picker";

interface ReactionItem {
  id: string;
  actor_type: string;
  actor_id: string;
  emoji: string;
}

interface GroupedReaction {
  emoji: string;
  count: number;
  reacted: boolean;
  actors: { type: string; id: string }[];
}

function groupReactions(reactions: ReactionItem[], currentUserId?: string): GroupedReaction[] {
  const map = new Map<string, GroupedReaction>();
  for (const r of reactions) {
    let group = map.get(r.emoji);
    if (!group) {
      group = { emoji: r.emoji, count: 0, reacted: false, actors: [] };
      map.set(r.emoji, group);
    }
    group.count++;
    group.actors.push({ type: r.actor_type, id: r.actor_id });
    if (r.actor_type === "member" && r.actor_id === currentUserId) {
      group.reacted = true;
    }
  }
  return Array.from(map.values());
}

interface ReactionBarProps {
  reactions: ReactionItem[];
  currentUserId?: string;
  onToggle: (emoji: string) => void;
  getActorName: (type: string, id: string) => string;
  className?: string;
  showPicker?: boolean;
}

function ReactionBar({
  reactions,
  currentUserId,
  onToggle,
  getActorName,
  className,
  showPicker = true,
}: ReactionBarProps) {
  const grouped = groupReactions(reactions, currentUserId);
  // Only animate a brand-new pill when the user just added it from this bar.
  // Async hydration (e.g. list-cache initialData followed by detail refetch)
  // and vertical layout shifts above the bar (editor mount, scroll restore)
  // must never animate pills or the emoji trigger.
  const pendingAddedEmojiRef = useRef<string | null>(null);
  const groupedRef = useRef(grouped);
  groupedRef.current = grouped;

  const handleToggle = useCallback(
    (emoji: string) => {
      const exists = groupedRef.current.some((g) => g.emoji === emoji);
      pendingAddedEmojiRef.current = exists ? null : emoji;
      onToggle(emoji);
    },
    [onToggle],
  );

  const pendingEmoji = pendingAddedEmojiRef.current;
  useEffect(() => {
    if (pendingEmoji && grouped.some((g) => g.emoji === pendingEmoji)) {
      pendingAddedEmojiRef.current = null;
    }
  }, [grouped, pendingEmoji]);

  if (!showPicker && grouped.length === 0) return null;

  return (
    <div className={cn("flex flex-wrap items-center gap-1.5", className)}>
      {grouped.map((g) => {
        const justAdded = g.emoji === pendingEmoji;
        return (
          <Tooltip key={g.emoji}>
            <TooltipTrigger
              render={
                <button
                  type="button"
                  onClick={() => handleToggle(g.emoji)}
                  className={cn(
                    "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-caption transition-[background-color,border-color,color,scale] duration-100 ease-ui-out hover:bg-brand/15 active:scale-95 motion-reduce:transition-none motion-reduce:active:scale-100",
                    g.reacted
                      ? "border-brand/30 bg-brand/8 text-brand"
                      : "border-brand/10 bg-brand/4 text-muted-foreground",
                    justAdded && "animate-in fade-in-0 zoom-in-95 duration-150 ease-ui-out motion-reduce:animate-none",
                  )}
                >
                  <span>{g.emoji}</span>
                  <NumberFlow value={g.count} className="leading-none" />
                </button>
              }
            />
            <TooltipContent side="top">
              {g.actors.map((a) => getActorName(a.type, a.id)).join(", ")}
            </TooltipContent>
          </Tooltip>
        );
      })}
      {showPicker && <QuickEmojiPicker onSelect={handleToggle} />}
    </div>
  );
}

export { ReactionBar, type ReactionBarProps, type ReactionItem };
