"use client";

import { useState } from "react";
import { toast } from "sonner";
import { Check, Shield, ShieldCheck } from "@multica/ui/icons";
import { IconButton } from "@multica/ui/components/common/icon-button";
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  CHAT_PERMISSION_MODES,
  chatPermissionModeSupported,
  type ChatPermissionMode,
} from "@multica/core/chat";
import { useSetChatSessionPermissionMode } from "@multica/core/chat/mutations";
import type { ChatSession } from "@multica/core/types";
import { useT } from "../../i18n";

/**
 * The composer's permission-mode picker (the shield at the bottom-left).
 * Works in the same two modes as ChatSessionModelPicker:
 * - session bound: reads and writes `chat_session.permission_mode`, remembered
 *   for the conversation and handed to the agent when it claims a task;
 * - composing new (no session row yet): reads and writes the controller's
 *   pending pick, seeded onto the session at creation.
 *
 * An in-flight turn keeps the mode it was claimed with, so the change takes
 * effect from the next message on. Runtimes that cannot honour a mode render
 * the dropdown disabled with the reason, mirroring the model picker's
 * `supported=false` posture.
 */
export function ChatSessionPermissionPicker({
  session,
  pendingPermissionMode,
  onPendingPermissionModeChange,
  provider,
}: {
  session?: ChatSession | null;
  /** Composing-new mode: the not-yet-durable pick. */
  pendingPermissionMode?: string;
  onPendingPermissionModeChange?: (mode: string) => void;
  /** The active agent's runtime provider — decides whether any mode can be
   *  honoured at claim time. */
  provider: string | null | undefined;
}) {
  const { t } = useT("chat");
  const setMode = useSetChatSessionPermissionMode();
  const [open, setOpen] = useState(false);

  const supported = chatPermissionModeSupported(provider);

  const value = session ? session.permission_mode ?? "" : pendingPermissionMode ?? "";

  const modeLabel = (mode: ChatPermissionMode) => t(($) => $.permission[mode]);
  const modeDescription = (mode: ChatPermissionMode) => t(($) => $.permission[`${mode}_desc`]);

  const pick = async (mode: ChatPermissionMode) => {
    if (!session) {
      onPendingPermissionModeChange?.(mode);
      return;
    }
    try {
      await setMode.mutateAsync({ sessionId: session.id, mode });
    } catch {
      toast.error(t(($) => $.permission.switch_failed_toast));
    }
  };

  const active = value !== "" && value !== "default";

  return (
    <DropdownMenu open={open} onOpenChange={setOpen}>
      <DropdownMenuTrigger
        render={
          <IconButton
            data-mc="chat-permission"
            type="button"
            variant="ghost"
            size="icon-sm"
            disabled={!supported}
            label={t(($) => $.permission.tooltip)}
            className="text-muted-foreground"
          >
            {active ? <ShieldCheck /> : <Shield />}
          </IconButton>
        }
      />
      <DropdownMenuContent align="start" side="top" sideOffset={6} className="w-64">
        {!supported ? (
          <div className="px-3 py-2 text-caption text-muted-foreground">
            {t(($) => $.permission.unsupported)}
          </div>
        ) : (
          CHAT_PERMISSION_MODES.map((mode) => (
            <DropdownMenuItem
              key={mode}
              onClick={() => void pick(mode)}
              className="flex-col items-start gap-0.5"
            >
              <span className="flex w-full items-center gap-2">
                <span className="font-medium">{modeLabel(mode)}</span>
                {value === mode && <Check className="text-foreground" />}
              </span>
              <span className="text-caption text-muted-foreground">
                {modeDescription(mode)}
              </span>
            </DropdownMenuItem>
          ))
        )}
        {supported && <DropdownMenuSeparator />}
        {supported && (
          <div className="px-3 pb-1 pt-0.5 text-micro text-muted-foreground">
            {t(($) => $.permission.applies_next_turn)}
          </div>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
