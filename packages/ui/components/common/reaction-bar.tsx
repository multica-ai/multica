"use client";

import type { Ref } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { NumberFlow } from "@multica/ui/components/ui/number-flow";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
  UI_SPRING_SNAPPY,
} from "@multica/ui/lib/motion";
import { useUIReducedMotion } from "@multica/ui/lib/reduced-motion";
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

function ReactionPill({
  ref,
  group,
  onToggle,
  getActorName,
  reduceMotion,
}: {
  ref?: Ref<HTMLSpanElement>;
  group: GroupedReaction;
  onToggle: (emoji: string) => void;
  getActorName: (type: string, id: string) => string;
  reduceMotion: boolean;
}) {
  const isPresent = useIsPresent();
  return (
    <motion.span
      ref={ref}
      layout={reduceMotion ? false : "position"}
      inert={!isPresent}
      initial={reduceMotion ? false : { opacity: 0, scale: 0.85 }}
      animate={{
        opacity: 1,
        scale: 1,
        transition: reduceMotion
          ? { duration: 0 }
          : { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        scale: reduceMotion ? 1 : 0.85,
        transition: reduceMotion
          ? { duration: 0 }
          : { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
      transition={reduceMotion ? { duration: 0 } : { layout: UI_SPRING_SNAPPY }}
      className="inline-flex"
    >
      <Tooltip>
        <TooltipTrigger
          render={
            <button
              type="button"
              onClick={() => onToggle(group.emoji)}
              className={cn(
                "inline-flex items-center gap-1 rounded-md border px-2 py-0.5 text-caption transition-[background-color,border-color,color,scale] duration-100 ease-ui-out hover:bg-brand/15 active:scale-95 motion-reduce:transition-none motion-reduce:active:scale-100",
                group.reacted
                  ? "border-brand/30 bg-brand/8 text-brand"
                  : "border-brand/10 bg-brand/4 text-muted-foreground",
              )}
            >
              <span>{group.emoji}</span>
              <NumberFlow value={group.count} className="leading-none" />
            </button>
          }
        />
        <TooltipContent side="top">
          {group.actors.map((a) => getActorName(a.type, a.id)).join(", ")}
        </TooltipContent>
      </Tooltip>
    </motion.span>
  );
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
  const reduceMotion = useUIReducedMotion();

  if (!showPicker && grouped.length === 0) return null;

  return (
    <div className={cn("relative flex flex-wrap items-center gap-1.5", className)}>
      <AnimatePresence initial={false} mode="popLayout">
        {grouped.map((g) => (
          <ReactionPill
            key={g.emoji}
            group={g}
            onToggle={onToggle}
            getActorName={getActorName}
            reduceMotion={reduceMotion}
          />
        ))}
      </AnimatePresence>
      {showPicker && (
        <motion.span
          layout={reduceMotion ? false : "position"}
          transition={reduceMotion ? { duration: 0 } : { layout: UI_SPRING_SNAPPY }}
          className="inline-flex"
        >
          <QuickEmojiPicker onSelect={onToggle} />
        </motion.span>
      )}
    </div>
  );
}

export { ReactionBar, type ReactionBarProps, type ReactionItem };
