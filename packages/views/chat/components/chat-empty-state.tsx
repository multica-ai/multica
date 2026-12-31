"use client";

import { selectConversationStarters } from "@multica/core/agents";
import type { Agent, Squad } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { useT } from "../../i18n";
import {
  ConversationStarterList,
  useFallbackConversationStarters,
} from "./conversation-starter-list";

export function EmptyState({
  agent,
  squad,
  hasSessions = true,
  onPickPrompt,
}: {
  agent: Agent | null;
  squad?: Squad;
  hasSessions?: boolean;
  onPickPrompt: (prompt: string) => void;
}) {
  const { t } = useT("chat");
  const description = (squad ?? agent)?.description?.trim();
  const fallbackStarters = useFallbackConversationStarters();
  const { starters } = selectConversationStarters(
    squad ? undefined : agent?.conversation_starters,
    fallbackStarters,
  );

  return (
    <div
      data-slot="chat-draft-hero"
      className="flex min-h-0 flex-1 flex-col items-center justify-center-safe gap-6 overflow-y-auto px-6 py-10"
    >
      <div className="flex max-w-md flex-col items-center gap-3 text-center">
        {agent && (
          <ActorAvatar
            actorType={squad ? "squad" : "agent"}
            actorId={squad?.id ?? agent.id}
            size="2xl"
            className="ring-1 ring-inset ring-border/80 shadow-surface"
          />
        )}
        <div className="space-y-1.5">
          <h3 className="text-title font-semibold tracking-tight text-foreground">
            {agent
              ? t(($) => $.empty_state.chat_with_named, { name: squad?.name ?? agent.name })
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
