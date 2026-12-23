"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  AlarmClock,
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
import { useCancelChatWakeup, useFireChatWakeup, useRetryChatWakeup } from "@multica/core/chat/mutations";
import { myChatWakeupsOptions } from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { projectListOptions } from "@multica/core/projects/queries";
import { useActorName } from "@multica/core/workspace/hooks";
import type { ChatWakeup, Project } from "@multica/core/types";
import { ActorAvatar } from "../../common/actor-avatar";
import { formatDeadlineClock, wakeupReportState } from "../../chat/components/chat-wakeups";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { AppLink } from "../../navigation";

export type FollowupSourceFilter = "all" | "conversations" | "issues";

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
  const paths = useWorkspacePaths();
  const { getActorName } = useActorName();
  const cancel = useCancelChatWakeup();
  const fire = useFireChatWakeup();
  const retry = useRetryChatWakeup();

  const href = conversationHref(paths, wakeup);
  const active = wakeup.status === "active";
  const report = wakeupReportState(wakeup);
  const progress = wakeup.progress;
  const deadline = formatDeadlineClock(
    wakeup.kind === "at" ? wakeup.fire_at : wakeup.expires_at,
    locale,
  );
  const sourceLabel = wakeup.is_project_main
    ? `${t(($) => $.automation.carriers.project_chat)} · ${wakeup.project_title || wakeup.chat_session_title || ""}`
    : `${t(($) => $.automation.carriers.agent_chat)} · ${getActorName("agent", wakeup.agent_id)}`;

  return (
    <div
      data-slot="v1-chat-followup-row"
      className="flex items-center justify-between gap-4 px-4 py-2.5 transition-colors hover:bg-surface-hover/50"
    >
      <AppLink href={href} className="flex min-w-0 flex-1 items-start gap-2.5">
        <span className="mt-0.5 shrink-0">
          {wakeup.is_project_main ? (
            <Layers className="size-3.5 text-brand" />
          ) : (
            <MessageSquare className="size-3.5 text-muted-foreground" />
          )}
        </span>
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <span className="truncate text-label font-medium text-foreground">
              {wakeup.title}
            </span>
            {progress && progress.total > 0 && (
              <span className="shrink-0 rounded-full bg-muted px-1.5 py-0.5 text-micro font-medium tabular-nums text-foreground">
                {progress.ready}/{progress.total}
              </span>
            )}
          </div>
          <div className="mt-0.5 flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-caption text-muted-foreground">
            <span className="inline-flex items-center gap-1">
              {!wakeup.is_project_main && (
                <ActorAvatar actorType="agent" actorId={wakeup.agent_id} size="xs" />
              )}
              <span className="truncate">{sourceLabel}</span>
            </span>
            <span aria-hidden className="text-faint-foreground">·</span>
            <span>{tChat(($) => $.wakeup.kind[wakeup.kind])}</span>
          </div>
        </div>
      </AppLink>

      <div className="flex shrink-0 items-center gap-2">
        {deadline && (
          <span className="inline-flex items-center gap-1 text-caption tabular-nums text-muted-foreground">
            <Clock className="size-3 shrink-0" />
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

/**
 * Surfaces active Conversation & Project follow-ups (chat_wakeup) and recent
 * silent-dismissal transparency logs inside the unified Multica 1.0 Follow-ups view.
 */
export function V1ConversationFollowups({
  sourceFilter,
}: {
  sourceFilter: FollowupSourceFilter;
}) {
  const { t } = useT("autopilots");
  const wsId = useWorkspaceId();
  const paths = useWorkspacePaths();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();

  const { data: chatWakeups = [] } = useQuery({
    ...myChatWakeupsOptions(wsId),
    enabled: !!wsId,
  });
  const { data: projects = [] } = useQuery({
    ...projectListOptions(wsId),
    enabled: !!wsId,
  });

  const activeFollowups = useMemo(
    () =>
      chatWakeups
        .filter((w) => w.status === "active")
        .sort((a, b) => Date.parse(a.expires_at) - Date.parse(b.expires_at)),
    [chatWakeups],
  );

  const silentEntries = useMemo(() => {
    const items: Array<{
      id: string;
      title: string;
      source: string;
      note: string;
      at: string;
      href: string;
    }> = [];

    for (const w of chatWakeups) {
      if (w.end_reason === "silent_dismissed") {
        items.push({
          id: `wakeup-${w.id}`,
          title: w.title,
          source: w.is_project_main
            ? w.project_title || t(($) => $.automation.carriers.project_chat)
            : getActorName("agent", w.agent_id),
          note: w.last_check_note || t(($) => $.automation.followups.silent_default_note),
          at: w.ended_at ?? w.updated_at,
          href: conversationHref(paths, w),
        });
      }
    }

    for (const p of projects as Project[]) {
      if (
        !p.archived_at &&
        p.checkin_last_checked_at &&
        (p.checkin_last_outcome === "skipped_no_change" ||
          (p.checkin_last_outcome === "triggered" && p.checkin_last_note))
      ) {
        if (p.checkin_last_outcome === "skipped_no_change") {
          items.push({
            id: `checkin-${p.id}`,
            title: `${p.title} · ${t(($) => $.automation.routines.project_checkin_title)}`,
            source: p.title,
            note: p.checkin_last_note || t(($) => $.automation.followups.checkin_no_change_note),
            at: p.checkin_last_checked_at,
            href: paths.projectDetail(p.id),
          });
        }
      }
    }

    return items.sort((a, b) => Date.parse(b.at) - Date.parse(a.at)).slice(0, 8);
  }, [chatWakeups, projects, paths, getActorName, t]);

  const showConversations = sourceFilter === "all" || sourceFilter === "conversations";
  if (!showConversations && silentEntries.length === 0) return null;

  return (
    <div className="flex flex-col gap-4 border-b border-surface-border px-5 py-4">
      {showConversations && (
        <section>
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
              <AlarmClock className="size-3.5 text-brand" />
              <span>
                {t(($) => $.automation.followups.conversations_heading, {
                  count: activeFollowups.length,
                })}
              </span>
            </span>
            <span className="text-micro text-faint-foreground">
              {t(($) => $.automation.followups.conversations_hint)}
            </span>
          </div>

          {activeFollowups.length === 0 ? (
            <div className="rounded-lg border border-dashed border-surface-border bg-surface/30 px-4 py-3 text-caption text-muted-foreground">
              {t(($) => $.automation.followups.conversations_empty)}
            </div>
          ) : (
            <div className="divide-y divide-surface-border/70 overflow-hidden rounded-lg border border-surface-border bg-surface/40">
              {activeFollowups.map((w) => (
                <ChatFollowupRow key={w.id} wakeup={w} />
              ))}
            </div>
          )}
        </section>
      )}

      {silentEntries.length > 0 && (
        <section>
          <div className="mb-2 flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
              <BellOff className="size-3.5 text-success" />
              <span>{t(($) => $.automation.followups.silent_heading)}</span>
            </span>
            <span className="text-micro text-faint-foreground">
              {t(($) => $.automation.followups.silent_hint)}
            </span>
          </div>
          <div className="divide-y divide-surface-border/60 overflow-hidden rounded-lg border border-surface-border/80 bg-surface/25">
            {silentEntries.map((entry) => (
              <AppLink
                key={entry.id}
                href={entry.href}
                className="flex items-start justify-between gap-4 px-4 py-2.5 transition-colors hover:bg-surface-hover/40"
              >
                <div className="min-w-0 flex-1">
                  <div className="flex items-center gap-2">
                    <span className="truncate text-caption font-medium text-foreground/90">
                      {entry.title}
                    </span>
                    <span className="shrink-0 text-micro text-faint-foreground">
                      {entry.source}
                    </span>
                  </div>
                  <p className="mt-0.5 truncate text-caption text-muted-foreground">
                    {entry.note}
                  </p>
                </div>
                <span className="shrink-0 text-micro tabular-nums text-faint-foreground">
                  {timeAgo(entry.at)}
                </span>
              </AppLink>
            ))}
          </div>
        </section>
      )}
    </div>
  );
}
