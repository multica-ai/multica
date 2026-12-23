"use client";

import { AnimatePresence, motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { MessageCircle } from "@multica/ui/icons";
import { useQuery } from "@tanstack/react-query";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useChatStore } from "@multica/core/chat";
import {
  chatSessionsOptions,
  countUnreadChatSessions,
  hasPendingChatTasksOptions,
} from "@multica/core/chat/queries";
import { useWorkspaceId } from "@multica/core/hooks";
import { createLogger } from "@multica/core/logger";
import { useShortcut } from "@multica/core/shortcuts";
import {
  Tooltip,
  TooltipTrigger,
  TooltipContent,
} from "@multica/ui/components/ui/tooltip";
import { useIsMobile } from "@multica/ui/hooks/use-mobile";
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";
import { useIsChatFabSuppressed } from "../floating-chat-visibility";

const logger = createLogger("chat.ui");

/**
 * The floating launcher. From `md` up the bottom bar carries quick chat, so
 * this is the launcher for narrow windows only.
 */
export function ChatFab() {
  const { t } = useT("chat");
  const isMobile = useIsMobile();
  const wsId = useWorkspaceId();
  const isOpen = useChatStore((s) => s.isOpen);
  const toggle = useChatStore((s) => s.toggle);
  // The keyboard route to this button is only useful if it's discoverable, so
  // the tooltip carries the current binding (Settings → Shortcuts can rebind or
  // clear it, hence the null case).
  const shortcut = useShortcut("toggleChat");
  const { data: sessions = [] } = useQuery(chatSessionsOptions(wsId));
  // FAB only needs a boolean "is anything running", and only while it shows
  // and the window is closed (when open, ChatWindow owns the detailed pending
  // query). Gating on `enabled` keeps the minimised button off the
  // per-message aggregate hot path entirely (MUL-4159).
  const { data: hasPending } = useQuery({
    ...hasPendingChatTasksOptions(wsId),
    enabled: !isOpen && isMobile,
  });

  const reduceMotion = useReducedMotion();
  const suppressed = useIsChatFabSuppressed();
  const visible = !isOpen && isMobile && !suppressed;

  const unreadSessionCount = countUnreadChatSessions(sessions);
  const isRunning = hasPending?.has_pending ?? false;

  const handleClick = () => {
    logger.info("fab.click (open chat)", { unreadSessionCount, isRunning });
    toggle();
  };

  // Tooltip text carries the running/unread state on hover; the FAB itself no
  // longer shows an unread-count badge (it duplicated the chat tab's, MUL-4374).
  const tooltip = isRunning
    ? t(($) => $.fab.running)
    : unreadSessionCount > 0
      ? t(($) => $.fab.unread, { count: unreadSessionCount })
      : t(($) => $.fab.default);

  return (
    <AnimatePresence initial={false}>
      {visible && (
        <motion.div
          key="chat-fab"
          initial={reduceMotion ? false : { opacity: 0, scale: 0.85 }}
          animate={{
            opacity: 1,
            scale: 1,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
          }}
          exit={
            reduceMotion
              ? { opacity: 0, transition: { duration: 0 } }
              : {
                  opacity: 0,
                  scale: 0.85,
                  transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
                }
          }
          className="absolute bottom-[var(--chat-launcher-inset)] right-[var(--chat-launcher-inset)] z-50"
        >
          <Tooltip>
            <TooltipTrigger
              onClick={handleClick}
              aria-label={tooltip}
              className={cn(
                // Geometry comes from the shared tokens so the clearance pages
                // reserve for this corner is derived from the same numbers.
                "flex size-[var(--chat-launcher-size)] touch-manipulation items-center justify-center rounded-full bg-surface-raised text-muted-foreground shadow-floating ring-1 ring-surface-border outline-none transition-[background-color,color,box-shadow] hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring active:bg-surface-hover",
                // Impulse the button itself while a chat task is running — no
                // outer ring to keep things calm.
                isRunning && "animate-chat-impulse",
              )}
            >
              <MessageCircle className="size-5" />
            </TooltipTrigger>
            <TooltipContent side="top" sideOffset={10}>
              {tooltip}
              {shortcut ? <ShortcutKeycaps shortcut={shortcut} className="ml-1.5" /> : null}
            </TooltipContent>
          </Tooltip>
        </motion.div>
      )}
    </AnimatePresence>
  );
}
