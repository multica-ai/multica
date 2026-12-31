/**
 * Chat sessions list-level realtime — Layer 3.
 *
 * Mounted globally in workspace `_layout.tsx` via `<RealtimeSubscriptions />`.
 * Keeps the chatKeys.sessions(wsId) cache fresh regardless of which tab
 * the user is on — so when they DO open Chat tab, the dropdown / sheet
 * already reflects reality (latest titles, has_unread flags, deletions).
 *
 * Events handled here are listing-level — per-session events (chat:message,
 * the task lifecycle) belong in `use-chat-session-realtime.ts` because they
 * target a specific session id known only inside the chat screen.
 *
 * `task:message` is the exception. Its payload carries no session id, and the
 * timeline it feeds is keyed by run, so a run keeps collecting its steps here
 * while another session, a new chat or another screen is showing.
 */
import { useQueryClient } from "@tanstack/react-query";
import { refetchChatSessionsAfterCommit } from "@multica/core/chat/session-list";
import { chatKeys, isTaskMessageTimelineHeld } from "@/data/queries/chat";
import { useWSSubscriptions } from "@/lib/use-ws-subscriptions";
import {
  appendTaskMessage,
  dropSessionFromList,
  patchSessionListAfterRename,
} from "./chat-ws-updaters";

export function useChatSessionsRealtime() {
  const qc = useQueryClient();

  useWSSubscriptions(
    (ws, wsId) => {
      const invalidateSessions = () =>
        qc.invalidateQueries({ queryKey: chatKeys.sessions(wsId) });

      return [
        // chat:done flips `has_unread` server-side; refetch so the dot shows
        // even when the user isn't in the chat screen.
        ws.on("chat:done", invalidateSessions),
        // Cancellation may delete a queued prompt or append "Stopped.", both
        // of which change the session preview.
        ws.on("task:cancelled", invalidateSessions),
        ws.on("chat:cancel_finalized", invalidateSessions),
        // chat:session_read clears the unread flag (could be triggered from
        // web/desktop on the same account).
        ws.on("chat:session_read", invalidateSessions),
        // A channel /new creates a visible session without navigating this
        // device; refresh the list and leave the current screen untouched.
        ws.on("chat:session_created", (payload) => {
          if (payload.workspace_id === wsId) {
            void refetchChatSessionsAfterCommit(qc, chatKeys.sessions(wsId));
          }
        }),
        // chat:session_updated has no formal payload type yet — server
        // emits {chat_session_id, title?, updated_at?}. Narrow inline.
        ws.on("chat:session_updated", (p) => {
          const payload = p as {
            chat_session_id: string;
            title?: string;
            updated_at?: string;
          };
          patchSessionListAfterRename(qc, wsId, payload);
        }),
        ws.on("chat:session_deleted", (payload) => {
          dropSessionFromList(qc, wsId, payload);
        }),
        ws.on("task:message", (payload) => {
          if (!isTaskMessageTimelineHeld(qc, payload.task_id)) return;
          appendTaskMessage(qc, payload);
        }),
        // Reconnect: we may have missed events while disconnected.
        ws.onReconnect(invalidateSessions),
      ];
    },
    [qc],
  );
}
