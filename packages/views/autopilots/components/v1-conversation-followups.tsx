"use client";

import { useMemo, useRef } from "react";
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
import { Spinner } from "@multica/ui/components/ui/spinner";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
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

// Reveal per-row actions on hover/focus while remaining touch-accessible.
const rowIntent =
  "opacity-0 transition-opacity group-hover/row:opacity-100 group-focus-within/row:opacity-100 [@media(hover:none)]:opacity-100";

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
      className="group/row flex h-11 items-center justify-between gap-4 border-b border-surface-border/70 px-[var(--page-padding-x,var(--space-md,1rem))] transition-colors hover:bg-surface-hover/50"
    >
      <AppLink href={href} className="flex min-w-0 flex-1 items-center gap-2.5">
        <span className="shrink-0">
          {silentDismissed ? (
            <BellOff aria-hidden="true" className="size-3.5 text-success" />
          ) : wakeup.is_project_main ? (
            <Layers aria-hidden="true" className="size-3.5 text-brand" />
          ) : (
            <MessageSquare aria-hidden="true" className="size-3.5 text-muted-foreground" />
          )}
        </span>
        <TruncatedTooltip content={wakeup.title}>
          <span className="min-w-0 truncate text-label font-medium text-foreground">
            {wakeup.title}
          </span>
        </TruncatedTooltip>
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
              <span aria-hidden="true" className="text-faint-foreground">·</span>
              <TruncatedTooltip content={wakeup.last_check_note}>
                <span className="truncate">{wakeup.last_check_note}</span>
              </TruncatedTooltip>
            </>
          )}
        </span>
      </AppLink>

      <div className="flex shrink-0 items-center gap-2">
        {report === "failed" && (
          <Button
            variant="ghost"
            size="xs"
            className="whitespace-nowrap"
            disabled={retry.isPending}
            onClick={() =>
              retry.mutate(
                { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                { onError: () => toast.error(tChat(($) => $.wakeup.retry_failed)) },
              )
            }
          >
            {retry.isPending ? <Spinner aria-hidden className="size-3" /> : <RotateCcw aria-hidden className="size-3" />}
            <span>{tChat(($) => $.wakeup.retry)}</span>
          </Button>
        )}
        {active && (
          <div className={cn("flex items-center gap-1", fire.isPending || cancel.isPending ? "opacity-100" : rowIntent)}>
            <Button
              variant="ghost"
              size="xs"
              className="min-w-[60px] justify-center whitespace-nowrap text-muted-foreground hover:text-foreground"
              disabled={fire.isPending || cancel.isPending}
              onClick={() =>
                fire.mutate(
                  { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                  { onError: () => toast.error(tChat(($) => $.wakeup.wake_failed)) },
                )
              }
            >
              {fire.isPending ? <Spinner aria-hidden className="size-3" /> : tChat(($) => $.wakeup.wake)}
            </Button>
            <IconButton
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground hover:text-foreground"
              disabled={cancel.isPending}
              label={tChat(($) => $.wakeup.cancel)}
              onClick={() =>
                cancel.mutate(
                  { sessionId: wakeup.chat_session_id, wakeupId: wakeup.id },
                  { onError: () => toast.error(tChat(($) => $.wakeup.cancel_failed)) },
                )
              }
            >
              <X aria-hidden className="size-3.5" />
            </IconButton>
          </div>
        )}
        {deadline && (
          <span className="inline-flex min-w-[72px] items-center justify-end gap-1 whitespace-nowrap text-right text-caption tabular-nums text-muted-foreground">
            {active && <Clock aria-hidden="true" className="size-3 shrink-0" />}
            <span>{deadline}</span>
          </span>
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
  showSectionLabel = false,
  className,
}: ConversationFollowupFilters & {
  rows?: ChatWakeup[];
  showSectionLabel?: boolean;
  className?: string;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const scrollRef = useRef<HTMLDivElement>(null);
  const fadeStyle = useScrollFade(scrollRef, 16, "vertical");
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
      className={cn("flex min-h-0 flex-col", className)}
    >
      {showSectionLabel && (
        <div className="flex shrink-0 items-center justify-between border-b border-surface-border/70 px-[var(--page-padding-x,var(--space-md,1rem))] pt-3 pb-1.5">
          <span className="text-micro font-medium tabular-nums text-muted-foreground">
            {t(($) => $.automation.followups.conversations_heading, { count: rows.length })}
          </span>
        </div>
      )}
      <div ref={scrollRef} style={fadeStyle} className="min-h-0 flex-1 overflow-y-auto">
        {rows.map((w) => (
          <ChatFollowupRow key={w.id} wakeup={w} />
        ))}
      </div>
    </div>
  );
}
