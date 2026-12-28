"use client";

import { toast } from "sonner";
import { useSetChatSessionModel } from "@multica/core/chat/mutations";
import type { ChatSession } from "@multica/core/types";
import { ModelPicker } from "../../agents/components/inspector/model-picker";
import { useT } from "../../i18n";

/**
 * Session model override for the composer. Works in two modes:
 * - session bound: reads and writes `chat_session.model` (the running
 *   conversation, including task-bound ones);
 * - composing new (no session row yet): reads and writes the controller's
 *   pending pick, which is seeded onto the session at creation so the model
 *   is selectable the moment a chat opens, before any message is sent.
 */
export function ChatSessionModelPicker({
  session,
  pendingModel,
  onPendingModelChange,
  runtimeId,
}: {
  session?: ChatSession | null;
  /** Composing-new mode: the not-yet-durable pick. */
  pendingModel?: string | null;
  onPendingModelChange?: (model: string | null) => void;
  runtimeId: string | null;
}) {
  const setModel = useSetChatSessionModel();
  const { t } = useT("chat");

  const value = session ? session.model ?? "" : pendingModel ?? "";

  return (
    <ModelPicker
      runtimeId={runtimeId}
      runtimeOnline={Boolean(runtimeId)}
      value={value}
      onChange={async (model) => {
        if (!session) {
          onPendingModelChange?.(model || null);
          return;
        }
        try {
          await setModel.mutateAsync({ sessionId: session.id, model: model || null });
        } catch {
          toast.error(t(($) => $.header.model_switch_failed));
        }
      }}
    />
  );
}
