"use client";

import { createContext, use, useEffect, useRef, type ReactNode } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type ProjectChatActivity } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import { isProjectWorkbenchEnabled } from "@multica/core/feature-flags";
import { useCurrentWorkspace } from "@multica/core/paths";
import { notificationPreferenceOptions } from "@multica/core/notification-preferences/queries";
import { projectKeys } from "@multica/core/projects/queries";
import { resolveInboxSourceSlug, useOptionalWS } from "@multica/core/realtime";
import {
  claimProjectNotification,
  holdProjectNotificationFocus,
  showSystemNotification,
  systemNotificationSuppressedByFocus,
} from "@multica/core/platform";
import type { WSEventPayloadMap } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { useAppForeground } from "../../common/use-app-foreground";
import { useT } from "../../i18n";

const Replies = createContext<ProjectChatActivity[]>([]);

export function ProjectActivityProvider({ children }: { children: ReactNode }) {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const user = useAuthStore(s => s.user?.id);
  const enabled = !!user && !!wsId && isProjectWorkbenchEnabled(workspace);
  const qc = useQueryClient();
  const foreground = useAppForeground();
  const { t } = useT("projects");
  const replies = useQuery({
    queryKey: [...projectKeys.replies(wsId), user],
    queryFn: () => api.projectChatActivity({ workspaceId: wsId }),
    enabled,
  });

  useEffect(() => {
    return foreground && user ? holdProjectNotificationFocus(user) : undefined;
  }, [foreground, user]);

  // Only live events can show a banner. Refreshes on navigation and reconnect
  // restore unread state, including when the system notification is muted.
  const ws = useOptionalWS();
  useEffect(() => ws?.subscribe("chat:project_activity", async (event) => {
    const { workspace_id, chat_session_id, message_id } = event as WSEventPayloadMap["chat:project_activity"];
    if (!workspace_id || !chat_session_id || !message_id || !user) return;
    void qc.invalidateQueries({ queryKey: projectKeys.replies(workspace_id) });
    try {
      if (!await claimProjectNotification(user, message_id)) return;
      const slug = await resolveInboxSourceSlug(qc, workspace_id);
      if (!slug) return;
      const { preferences } = await qc.fetchQuery({
        ...notificationPreferenceOptions(workspace_id, slug),
        staleTime: 0,
      });
      if (preferences.system_notifications === "muted" || preferences.chat_replies === "muted") return;
      const [target] = await api.projectChatActivity({ workspaceId: workspace_id }, chat_session_id);
      if (!target || target.session_id !== chat_session_id || target.archived || target.message_id !== message_id ||
          useAuthStore.getState().user?.id !== user || systemNotificationSuppressedByFocus()) return;
      const status = target.failed ? t(($) => $.lead_failed) : t(($) => $.lead_reply);
      showSystemNotification({
        slug,
        itemId: `project:${message_id}`,
        chatSessionId: chat_session_id,
        projectId: target.project_id,
        title: target.title,
        body: status,
      });
    } catch {
      // No banner if current permissions or preferences cannot be established.
    }
  }), [qc, t, user, ws]);

  return <Replies value={enabled && replies.isSuccess ? replies.data : []}>{children}</Replies>;
}

export function useHasUnlistedReplies(visible: string[]) {
  return use(Replies).some(row => !visible.includes(row.project_id));
}

export function useHasProjectReply(projectId: string) {
  return use(Replies).some(row => row.project_id === projectId);
}

export function ProjectReplyMark({ projectId, exclude, className }: {
  projectId?: string;
  exclude?: string[];
  /** Places the dot: a row-end slot, or an icon corner. Inline by default. */
  className?: string;
}) {
  const rows = use(Replies);
  const { t } = useT("projects");
  const matching = rows.filter(row => (!projectId || row.project_id === projectId) && !exclude?.includes(row.project_id));
  if (!matching.length) return null;
  const failed = matching.some(row => row.unread_failure);
  const label = failed ? t(($) => $.lead_failed) : t(($) => $.lead_reply);
  return (
    <span role="img" aria-label={label} title={label} data-project-reply={failed ? "failed" : "unread"}
      className={cn("relative flex shrink-0 items-center justify-center before:absolute before:-inset-1", className)}>
      <span className={cn("size-1.5 rounded-full", failed ? "bg-destructive/60 dark:bg-destructive/80" : "bg-brand")} />
    </span>
  );
}

// A virtualized row may mount long after the unread query resolves. Observe
// just that persisted row, never the streaming placeholder or hidden pane.
export function useReadProjectReply(wsId: string, session: string, visible: boolean) {
  const root = useRef<HTMLElement>(null);
  const qc = useQueryClient();
  const foreground = useAppForeground();
  const id = use(Replies).find(row => row.session_id === session)?.message_id;
  useEffect(() => {
    const pane = root.current;
    if (!pane || !foreground || !visible || !id) return;
    let active = true;
    const observer = new IntersectionObserver(entries => {
      if (!active) return;
      if (!entries.some(entry => entry.isIntersecting && entry.intersectionRect.height > 0)) return;
      active = false;
      changes.disconnect();
      observer.disconnect();
      void api.readProjectReply(wsId, session, id).then(() => {
        void qc.invalidateQueries({ queryKey: projectKeys.replies(wsId) });
      }).catch(() => { /* Leave unread on failure. */ });
    });
    const attach = () => {
      const row = pane.querySelector(`[data-chat-message="${CSS.escape(id)}"]`);
      if (row) observer.observe(row);
    };
    const changes = new MutationObserver(attach);
    changes.observe(pane, { childList: true, subtree: true, attributes: true, attributeFilter: ["data-chat-message"] });
    attach();
    return () => { active = false; changes.disconnect(); observer.disconnect(); };
  }, [foreground, id, qc, session, visible, wsId]);
  return root;
}
