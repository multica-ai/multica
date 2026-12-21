"use client";

import { cn } from "@multica/ui/lib/utils";
import { selectConversationStarters } from "@multica/core/agents";
import type { Agent } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import {
  ConversationStarterList,
  useFallbackConversationStarters,
} from "./conversation-starter-list";

/**
 * Centered Draft Hero shown before the first message of a conversation (U1).
 * Keeps generous breathing room, calm typographic hierarchy, and clean starter
 * pills without boxed card chrome.
 */
export function EmptyState({
  agent,
  hasSessions = true,
  compact = false,
  onPickPrompt,
}: {
  agent: Agent | null;
  hasSessions?: boolean;
  /** Compact stack directly above a centered new-chat composer (full-page U1). */
  compact?: boolean;
  onPickPrompt: (prompt: string) => void;
}) {
  const { t } = useT("chat");
  const description = agent?.description?.trim();
  const fallbackStarters = useFallbackConversationStarters();
  const { starters } = selectConversationStarters(
    agent?.conversation_starters,
    fallbackStarters,
  );

  return (
    <div
      data-slot="chat-draft-hero"
      className={cn(
        "flex flex-col items-center gap-6 px-6",
        compact
          ? "shrink-0 py-6"
          : "min-h-0 flex-1 justify-center-safe overflow-y-auto py-10",
      )}
    >
      <div className="flex max-w-md flex-col items-center gap-3 text-center">
        {agent && (
          <ActorAvatar
            actorType="agent"
            actorId={agent.id}
            size="2xl"
            className="ring-1 ring-inset ring-border/80 shadow-surface"
          />
        )}
        <div className="space-y-1.5">
          <h3 className="text-title-md font-semibold tracking-tight text-foreground">
            {agent
              ? t(($) => $.empty_state.chat_with_named, { name: agent.name })
              : t(($) => $.empty_state.first_time_title)}
          </h3>
          {description && (
            <p className="text-body leading-relaxed text-muted-foreground">
              {description}
            </p>
          )}
          {!hasSessions && (
            <p className="text-body leading-relaxed text-muted-foreground">
              {t(($) => $.empty_state.first_time_actions)}
            </p>
          )}
        </div>
      </div>
      {agent ? (
        <div
          className="w-full max-w-md space-y-2"
          aria-label={t(($) => $.conversation_starters.aria_label)}
        >
          <ConversationStarterList starters={starters} onPick={onPickPrompt} />
        </div>
      ) : null}
    </div>
  );
}
