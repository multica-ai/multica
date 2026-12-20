"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { useInfiniteQuery, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUp, Loader2, MoreHorizontal, Sparkles, Square } from "@multica/ui/icons";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { cn } from "@multica/ui/lib/utils";
import { toast } from "sonner";
import { api } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import {
  chatKeys,
  chatMessagesPageOptions,
  pendingChatTaskOptions,
  usePendingChatTurnPolling,
  useTaskMessages,
} from "@multica/core/chat/queries";
import type { ChatMessage, ChatMessagesPage, Project } from "@multica/core/types";
import type { InfiniteData } from "@tanstack/react-query";
import { RichContent } from "../../rich-content";
import { ProjectIcon } from "./project-icon";
import { ProjectWorkbenchLeadPicker } from "./project-workbench-lead-picker";

interface ProjectWorkbenchChatProps {
  project: Project;
  sessionId: string;
  onSwapLeadAgent: (agentId: string) => void;
  swappingLead?: boolean;
  menu?: ReactNode;
}

function projectTagline(project: Project): string {
  const desc = project.description?.trim();
  if (!desc) {
    return "Discuss goals, break work into issues, and review automatic progress updates here.";
  }
  const titleLower = project.title.trim().toLowerCase();
  const firstLine = desc
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line.length > 0 && !line.startsWith("#"))
    .map((line) => line.replace(/^[-*]\s*/, "").trim())
    .find((line) => line.length > 0 && line.toLowerCase() !== titleLower);
  if (!firstLine) {
    return "Discuss goals, break work into issues, and review automatic progress updates here.";
  }
  return firstLine.length > 140 ? `${firstLine.slice(0, 137)}...` : firstLine;
}

/**
 * Left pane of the dual-pane Project workbench (MUL-11612):
 * Clean 1:1 conversation with the Project's Lead Agent inspired by Cursor
 * Project's calm breathing room, backed by Multica's native chat session,
 * streaming task timeline, and realtime WebSocket sync.
 */
export function ProjectWorkbenchChat({
  project,
  sessionId,
  onSwapLeadAgent,
  swappingLead = false,
  menu,
}: ProjectWorkbenchChatProps) {
  const wsId = useWorkspaceId();
  const qc = useQueryClient();
  const [draft, setDraft] = useState("");
  const [sending, setSending] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const bottomRef = useRef<HTMLDivElement | null>(null);

  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const leadAgent = useMemo(
    () => agents.find((a) => a.id === project.lead_agent_id) ?? null,
    [agents, project.lead_agent_id],
  );

  const messagesQuery = useInfiniteQuery(chatMessagesPageOptions(sessionId));
  const pendingQuery = useQuery(pendingChatTaskOptions(sessionId));
  const pendingTask = pendingQuery.data ?? null;
  const pendingTaskId = pendingTask?.task_id ?? null;
  const isRunning =
    pendingTaskId != null &&
    (pendingTask?.status === "queued" ||
      pendingTask?.status === "dispatched" ||
      pendingTask?.status === "running" ||
      pendingTask?.status === "waiting_local_directory");

  usePendingChatTurnPolling(wsId, sessionId, isRunning ? pendingTaskId : null);
  const liveTaskMessagesQuery = useTaskMessages(pendingTaskId ?? "", isRunning, isRunning);
  const liveTaskMessages = liveTaskMessagesQuery.data ?? [];

  const messages = useMemo<ChatMessage[]>(() => {
    const pages = messagesQuery.data?.pages ?? [];
    // Pages come newest-page-first; reverse pages and keep each page chronological.
    const flat: ChatMessage[] = [];
    const seen = new Set<string>();
    for (let i = pages.length - 1; i >= 0; i--) {
      const page = pages[i];
      if (!page) continue;
      for (const msg of page.messages) {
        if (seen.has(msg.id)) continue;
        if (msg.message_kind === "onboarding_kickoff") continue;
        seen.add(msg.id);
        flat.push(msg);
      }
    }
    return flat;
  }, [messagesQuery.data]);

  const liveStreamText = useMemo(() => {
    if (!isRunning || liveTaskMessages.length === 0) return "";
    // Show the latest assistant output / tool summary while the Lead is running.
    for (let i = liveTaskMessages.length - 1; i >= 0; i--) {
      const item = liveTaskMessages[i];
      if (item && (item.type === "text" || item.type === "thinking") && item.content?.trim()) {
        return item.content.trim();
      }
    }
    return "";
  }, [isRunning, liveTaskMessages]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView({ block: "end" });
  }, [messages.length, isRunning, liveStreamText]);

  const sendMessage = useCallback(
    async (rawText: string) => {
      const content = rawText.trim();
      if (!content || sending || !sessionId) return;
      setSending(true);
      setDraft("");
      try {
        const res = await api.sendChatMessage(sessionId, content);
        if (res.message_id) {
          const optimisticMsg: ChatMessage = {
            id: res.message_id,
            chat_session_id: sessionId,
            role: "user",
            content,
            task_id: res.message_task_id ?? res.task_id,
            created_at: res.message_created_at ?? new Date().toISOString(),
            message_kind: "message",
          };
          qc.setQueryData<InfiniteData<ChatMessagesPage>>(
            chatKeys.messagesPage(sessionId),
            (old) => {
              if (!old || old.pages.length === 0) {
                return {
                  pages: [{ messages: [optimisticMsg], limit: 50, has_more: false, next_cursor: null }],
                  pageParams: [null],
                };
              }
              const first = old.pages[0]!;
              if (first.messages.some((m) => m.id === optimisticMsg.id)) return old;
              return {
                ...old,
                pages: [
                  { ...first, messages: [...first.messages, optimisticMsg] },
                  ...old.pages.slice(1),
                ],
              };
            },
          );
        }
        qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
      } catch (err) {
        setDraft(content);
        toast.error(err instanceof Error ? err.message : "Failed to send message");
      } finally {
        setSending(false);
      }
    },
    [qc, sending, sessionId],
  );

  const handleStop = useCallback(async () => {
    if (!pendingTaskId || cancelling) return;
    setCancelling(true);
    try {
      await api.cancelTaskById(pendingTaskId);
      qc.invalidateQueries({ queryKey: chatKeys.pendingTask(sessionId) });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Failed to stop run");
    } finally {
      setCancelling(false);
    }
  }, [cancelling, pendingTaskId, qc, sessionId]);

  const leadName = leadAgent?.name ?? "Lead Agent";
  const isEmpty = !messagesQuery.isLoading && messages.length === 0;
  const isArchived = Boolean(project.archived_at);

  return (
    <section
      aria-label="Project Lead Agent chat"
      data-testid="project-workbench-chat"
      className="flex h-full min-h-0 min-w-0 flex-col bg-page-canvas"
    >
      {/* Minimal 44px Header */}
      <header className="flex h-11 shrink-0 items-center justify-between border-b border-border/60 px-4">
        <div className="flex min-w-0 items-center gap-2">
          <ProjectIcon project={project} size="md" className="text-muted-foreground" />
          <span className="truncate text-label font-medium text-foreground">{project.title}</span>
        </div>

        <div className="flex shrink-0 items-center gap-1">
          <ProjectWorkbenchLeadPicker
            leadAgentId={project.lead_agent_id}
            onSelect={onSwapLeadAgent}
            disabled={swappingLead || isArchived}
            variant="swap"
          />
          {menu && (
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <button
                    type="button"
                    aria-label="Project actions"
                    className="inline-flex size-7 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none"
                  >
                    <MoreHorizontal className="size-4" />
                  </button>
                }
              />
              <DropdownMenuContent align="end">{menu}</DropdownMenuContent>
            </DropdownMenu>
          )}
        </div>
      </header>

      {/* Airy Scrollable Conversation Feed */}
      <div className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
        <div className="mx-auto flex max-w-xl flex-col">
          {/* Centered Project Emblem & Calm Intro */}
          <div className="flex flex-col items-center pt-3 pb-6 text-center">
            <div className="flex size-10 items-center justify-center rounded-xl border border-border bg-surface text-foreground">
              {project.icon ? (
                <ProjectIcon project={project} size="lg" />
              ) : (
                <Sparkles className="size-4 text-muted-foreground" />
              )}
            </div>
            <h1 className="mt-3 text-title-sm font-semibold tracking-tight text-foreground">
              {project.title}
            </h1>
            <p className="mt-1 max-w-sm text-caption leading-relaxed text-muted-foreground">
              {projectTagline(project)}
            </p>
          </div>

          <div className="mb-5 flex items-center gap-3">
            <div className="h-px flex-1 bg-border/70" />
            <span className="text-micro text-faint-foreground">{leadName}</span>
            <div className="h-px flex-1 bg-border/70" />
          </div>

          {messagesQuery.hasNextPage && (
            <div className="mb-4 flex justify-center">
              <button
                type="button"
                disabled={messagesQuery.isFetchingNextPage}
                onClick={() => messagesQuery.fetchNextPage()}
                className="rounded-md px-2.5 py-1 text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
              >
                {messagesQuery.isFetchingNextPage ? "Loading..." : "Load earlier messages"}
              </button>
            </div>
          )}

          {/* Brand-new Project calm opening */}
          {isEmpty && (
            <div className="space-y-4">
              <p className="text-body leading-relaxed text-foreground/95">
                Hi! Tell me what you want to move forward on <span className="font-medium">{project.title}</span> — I can break work into issues, coordinate execution, and keep the Overview updated as results come back.
              </p>
              {!isArchived && (
                <div className="flex flex-wrap gap-2">
                  {[
                    "Help me clarify the Overview and plan the first batch of issues",
                    "Review current issues in this project and suggest next steps",
                  ].map((starter, idx) => (
                    <button
                      key={idx}
                      type="button"
                      data-testid={`project-chat-starter-${idx}`}
                      onClick={() => void sendMessage(starter)}
                      className="rounded-lg border border-border bg-surface px-3 py-1.5 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                    >
                      {starter}
                    </button>
                  ))}
                </div>
              )}
            </div>
          )}

          {/* Message List */}
          <div className="space-y-5">
            {messages.map((msg) => {
              if (msg.message_kind === "project_notice") {
                return (
                  <div
                    key={msg.id}
                    data-testid="project-chat-notice"
                    className="flex items-center gap-3 py-1 text-caption text-muted-foreground"
                  >
                    <div className="h-px flex-1 bg-border/70" />
                    <div className="max-w-[85%] text-center">
                      <RichContent content={msg.content} />
                    </div>
                    <div className="h-px flex-1 bg-border/70" />
                  </div>
                );
              }

              if (msg.message_kind === "wakeup") {
                return (
                  <div
                    key={msg.id}
                    data-testid="project-chat-wakeup-divider"
                    className="flex items-center gap-3 py-1 text-micro text-faint-foreground"
                  >
                    <div className="h-px flex-1 bg-border/70" />
                    <span>Auto update</span>
                    <div className="h-px flex-1 bg-border/70" />
                  </div>
                );
              }

              if (msg.message_kind === "no_response") {
                return null;
              }

              if (msg.role === "user") {
                return (
                  <div key={msg.id} className="flex justify-end">
                    <div className="max-w-[85%] rounded-2xl bg-muted/70 px-3.5 py-2 text-body leading-relaxed text-foreground">
                      <RichContent content={msg.content} />
                    </div>
                  </div>
                );
              }

              return (
                <div key={msg.id} className="space-y-1.5">
                  <div className="text-body leading-relaxed text-foreground/95">
                    <RichContent content={msg.content} />
                  </div>
                </div>
              );
            })}

            {/* Live Running Indicator / Streaming Preview */}
            {isRunning && (
              <div
                data-testid="project-chat-running"
                className="space-y-2 rounded-lg border border-border/70 bg-surface/60 px-3.5 py-2.5"
              >
                <div className="flex items-center gap-2 text-caption text-muted-foreground">
                  <Loader2 className="size-3.5 animate-spin" />
                  <span>{leadName} is working...</span>
                </div>
                {liveStreamText && (
                  <div className="line-clamp-4 text-caption text-muted-foreground">
                    {liveStreamText}
                  </div>
                )}
              </div>
            )}
          </div>

          <div ref={bottomRef} />
        </div>
      </div>

      {/* Cursor-inspired Airy Pill Composer */}
      <div className="shrink-0 px-4 pt-2 pb-3">
        <div className="mx-auto max-w-xl">
          <div className="flex items-end gap-2 rounded-2xl border border-border bg-surface px-3 py-2 shadow-xs transition-colors focus-within:border-foreground/25">
            <textarea
              rows={1}
              value={draft}
              disabled={isArchived}
              data-testid="project-workbench-chat-input"
              onChange={(e) => setDraft(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
                  e.preventDefault();
                  void sendMessage(draft);
                }
              }}
              placeholder={
                isArchived
                  ? "This project is archived"
                  : `Message ${leadName} about ${project.title}...`
              }
              className="max-h-36 min-h-[28px] min-w-0 flex-1 resize-none bg-transparent py-1 text-body text-foreground placeholder:text-faint-foreground focus:outline-none disabled:opacity-50"
            />

            {isRunning && !draft.trim() ? (
              <button
                type="button"
                disabled={cancelling}
                data-testid="project-workbench-chat-stop"
                onClick={() => void handleStop()}
                aria-label="Stop"
                className="inline-flex size-7 shrink-0 items-center justify-center rounded-full bg-foreground text-background transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                <Square className="size-3 fill-current" />
              </button>
            ) : (
              <button
                type="button"
                disabled={!draft.trim() || sending || isArchived}
                data-testid="project-workbench-chat-send"
                onClick={() => void sendMessage(draft)}
                aria-label="Send"
                className={cn(
                  "inline-flex size-7 shrink-0 items-center justify-center rounded-full transition-colors",
                  draft.trim() && !sending && !isArchived
                    ? "bg-foreground text-background hover:opacity-90"
                    : "bg-muted text-faint-foreground",
                )}
              >
                <ArrowUp className="size-3.5" />
              </button>
            )}
          </div>

          <div className="mt-1.5 flex items-center justify-between px-2 text-micro text-faint-foreground">
            <span className="truncate">{leadName}</span>
            <span>Child issue updates flow back automatically</span>
          </div>
        </div>
      </div>
    </section>
  );
}
