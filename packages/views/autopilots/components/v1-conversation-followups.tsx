"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  BellOff,
  Clock,
  Layers,
  MessageSquare,
  RotateCcw,
  X,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { cn } from "@multica/ui/lib/utils";
import { useCancelChatWakeup, useFireChatWakeup, useRetryChatWakeup } from "@multica/core/chat/mutations";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import type { ChatWakeup } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { formatDeadlineClock, wakeupReportState } from "../../chat/components/chat-wakeups";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { AppLink } from "../../navigation";

function conversationHref(
  paths: ReturnType<typeof useWorkspacePaths>,
  w: ChatWakeup,
): string {
  if (w.is_project_main && w.project_id) {
    return paths.projectDetail(w.project_id);
  }
  return `${paths.chat()}?session=${encodeURIComponent(w.chat_session_id)}`;
}

function ChatFollowupRow({ wakeup }: { wakeup: ChatWakeup }) {
  const { t } = useT("autopilots");
  const { t: tChat } = useT("chat");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const cancel = useCancelChatWakeup();
  const fire = useFireChatWakeup();
  const retry = useRetryChatWakeup();

  const href = conversationHref(paths, wakeup);
  const active = wakeup.status === "active";
  const silentDismissed = wakeup.end_reason === "silent_dismissed";
  const report = wakeupReportState(wakeup);
  const progress = wakeup.progress;
  const deadline = active
    ? formatDeadlineClock(wakeup.kind === "at" ? wakeup.fire_at : wakeup.expires_at, locale)
    : wakeup.ended_at
      ? timeAgo(wakeup.ended_at)
      : "";
  const sourceLabel = wakeup.is_project_main
    ? `${t(($) => $.automation.carriers.project_chat)} · ${wakeup.project_title || wakeup.chat_session_title || ""}`
    : `${t(($) => $.automation.carriers.agent_chat)} · ${getActorName("agent", wakeup.agent_id)}`;

  return (
    <div
      data-slot="v1-chat-followup-row"
      className="flex h-11 items-center justify-between gap-4 border-b border-surface-border/70 px-5 transition-colors hover:bg-surface-hover/50"
    >
      <AppLink href={href} className="flex min-w-0 flex-1 items-center gap-2.5">
        <span className="shrink-0">
          {silentDismissed ? (
            <BellOff className="size-3.5 text-success" />
          ) : wakeup.is_project_main ? (
            <Layers className="size-3.5 text-brand" />
          ) : (
            <MessageSquare className="size-3.5 text-muted-foreground" />
          )}
        </span>
        <span className="min-w-0 truncate text-label font-medium text-foreground">
          {wakeup.title}
        </span>
        {progress && progress.total > 0 && (
          <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-micro font-medium tabular-nums text-foreground">
            {progress.ready}/{progress.total}
          </span>
        )}
        <span className="hidden min-w-0 truncate text-caption text-muted-foreground sm:inline-flex sm:items-center sm:gap-1.5">
          {!wakeup.is_project_main && (
            <ActorAvatar actorType="agent" actorId={wakeup.agent_id} size="xs" />
          )}
          <span className="truncate">{sourceLabel}</span>
          {silentDismissed && wakeup.last_check_note && (
            <>
              <span aria-hidden className="text-faint-foreground">·</span>
              <span className="truncate">{wakeup.last_check_note}</span>
            </>
          )}
        </span>
      </AppLink>

      <div className="flex shrink-0 items-center gap-2">
        {deadline && (
          <span className="inline-flex items-center gap-1 text-caption tabular-nums text-muted-foreground">
            {active && <Clock className="size-3 shrink-0" />}
            <span>{deadline}</span>
          </span>
        )}
        {report === "failed" && (
          <Button
            variant="ghost"
            size="xs"
            disabled={retry.isPending}
            onClick={() =>
              retry.mutate(
                { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                { onError: () => toast.error(tChat(($) => $.wakeup.retry_failed)) },
              )
            }
          >
            <RotateCcw className="size-3" />
            <span>{tChat(($) => $.wakeup.retry)}</span>
          </Button>
        )}
        {active && (
          <>
            <Button
              variant="outline"
              size="xs"
              disabled={fire.isPending}
              onClick={() =>
                fire.mutate(
                  { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                  { onError: () => toast.error(tChat(($) => $.wakeup.wake_failed)) },
                )
              }
            >
              {tChat(($) => $.wakeup.wake)}
            </Button>
            <IconButton
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground"
              label={tChat(($) => $.wakeup.cancel)}
              onClick={() =>
                cancel.mutate(
                  { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                  { onError: () => toast.error(tChat(($) => $.wakeup.cancel_failed)) },
                )
              }
            >
              <X className="size-3.5" />
            </IconButton>
          </>
        )}
      </div>
    </div>
  );
}

export interface ConversationFollowupFilters {
  scope: "active" | "paused" | "disabled" | "ended" | "all";
  kind?: "all" | "event" | "at" | "recurring";
  source?: "" | "member" | "agent" | "system";
  agent_id?: string;
}

/**
 * Filters conversation follow-ups with the same scope, trigger kind, source,
 * and target-agent dimensions as workspace issue wakeups so the unified
 * Follow-ups view stays consistent across both sources.
 */
export function filterConversationFollowups(
  chatWakeups: readonly ChatWakeup[],
  filters: ConversationFollowupFilters,
): ChatWakeup[] {
  const { scope, kind = "all", source = "", agent_id = "" } = filters;
  if (scope === "paused" || scope === "disabled") return [];
  if (source === "member" || source === "system") return [];

  const matched = chatWakeups.filter((w) => {
    if (scope === "active" && w.status !== "active") return false;
    if (scope === "ended" && w.status === "active") return false;
    if (agent_id && w.agent_id !== agent_id) return false;
    if (kind === "event" && w.kind !== "condition") return false;
    if (kind === "at" && w.kind !== "at") return false;
    if (kind === "recurring" && w.kind !== "check") return false;
    return true;
  });

  if (scope === "active") {
    return matched.sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at));
  }
  if (scope === "ended") {
    return matched.sort(
      (a, b) => Date.parse(b.ended_at ?? b.updated_at) - Date.parse(a.ended_at ?? a.updated_at),
    );
  }
  return matched;
}

/**
 * Clean hairline rows for Conversation & Project follow-ups inside the unified
 * Follow-ups view. Active view shows only active waits; ended/all scopes also
 * include silently dismissed and finished items without cluttering the default view.
 */
export function V1ConversationFollowups({
  scope,
  kind = "all",
  source = "",
  agent_id = "",
  rows: externalRows,
  className,
}: ConversationFollowupFilters & {
  rows?: ChatWakeup[];
  className?: string;
}) {
  const wsId = useWorkspaceId();
  const { data: chatWakeups = [] } = useQuery({
    ...myChatWakeupsOptions(wsId),
    enabled: !!wsId && externalRows === undefined,
  });

  const rows = useMemo(
    () =>
      externalRows ??
      filterConversationFollowups(chatWakeups, { scope, kind, source, agent_id }),
    [externalRows, chatWakeups, scope, kind, source, agent_id],
  );

  if (rows.length === 0) return null;

  return (
    <div
      data-slot="v1-conversation-followups"
      className={cn("min-h-0 overflow-y-auto", className)}
    >
      {rows.map((w) => (
        <ChatFollowupRow key={w.id} wakeup={w} />
      ))}
    </div>
  );
}
