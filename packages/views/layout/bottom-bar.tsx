"use client";

import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { TriangleAlert } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { useChatStore } from "@multica/core/chat";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useIsMobile, useIsTouchWeb, isDesktopApp } from "@multica/ui/hooks/use-mobile";
import { cn } from "@multica/ui/lib/utils";
import { TrialStatus } from "../billing/trial-status";
import { ChatBar } from "../chat/components/chat-bar";
import { isFloatingChatRouteSuppressed } from "../chat/floating-chat-visibility";
import { useT } from "../i18n";
import { AppLink, useNavigation } from "../navigation";
import { RuntimeQuotaStatus } from "../runtimes/components/bottom-bar-quota";
import { useAppShell } from "./app-shell-context";
import { useTeamAgentStatus } from "./panels/team-status";
import { RealtimeConnectionStatus } from "./realtime-status";

function StuckTasksPill({
  href,
  label,
  reduceMotion,
}: {
  href: string;
  label: string;
  reduceMotion: boolean;
}) {
  const isPresent = useIsPresent();
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : { opacity: 0, y: 4, scale: 0.96 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
      }}
      exit={{
        opacity: 0,
        y: reduceMotion ? 0 : 4,
        scale: reduceMotion ? 1 : 0.96,
        transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
      }}
      className="flex min-w-0"
    >
      <AppLink
        href={href}
        className="inline-flex h-[22px] min-w-0 items-center gap-1.5 rounded-md bg-page-canvas pr-2 pl-1.5 text-caption font-medium text-foreground ring-1 ring-surface-border outline-none transition-colors hover:bg-surface-hover focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
      >
        <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-warning" />
        <span className="truncate">{label}</span>
      </AppLink>
    </motion.div>
  );
}

/**
 * Work that cannot start because its runtime is offline. Links to Team,
 * which names the agents. Keeps the left slot occupied when there is no alert
 * so quick chat stays on the right.
 */
function TeamStatus({ wsId }: { wsId: string }) {
  const { t } = useT("layout");
  const reduceMotion = useReducedMotion();
  const p = useWorkspacePaths();
  const shell = useAppShell();
  const { stuck, byAgent } = useTeamAgentStatus(wsId);
  const teamHref = shell?.spaceHref("team", p.agents()) ?? p.agents();
  const waitingTasks = stuck.reduce(
    (total, agent) => total + (byAgent.get(agent.id)?.queuedCount ?? 0),
    0,
  );

  return (
    <div className="flex min-w-0 items-center gap-1">
      <AnimatePresence initial={false}>
        {waitingTasks > 0 && (
          <StuckTasksPill
            key="stuck-tasks-pill"
            href={teamHref}
            label={t(($) => $.panels.team.stuck, { count: waitingTasks })}
            reduceMotion={reduceMotion}
          />
        )}
      </AnimatePresence>
    </div>
  );
}

/**
 * The bar under the content card: workspace status (the plan trial, then
 * stuck work, then runtime quota) on the left, quick chat on the right. It
 * sits on the app shell, in the strip the card's bottom margin used to take.
 * Below `md` there is no bar and quick chat is the floating launcher; on
 * touch-primary (`pointer: coarse`) web viewports from `md` up (foldables,
 * landscape phones, tablets) the bar stays hidden to preserve vertical space
 * and the permanent left rail carries the Chat tab instead. The Electron
 * Desktop app keeps the bar from `md` up regardless of pointer type.
 */
export function AppBottomBar() {
  const { t } = useT("layout");
  const wsId = useCurrentWorkspace()?.id;
  const isMobile = useIsMobile();
  const touchWeb = useIsTouchWeb();
  const desktopApp = isDesktopApp();
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname } = useNavigation();
  const chatPath = useWorkspacePaths().chat();
  // Chat and team status are about agents, and the trial about billing, none
  // of which a guest (MUL-9420) has access to.
  const guest = useIsGuest(wsId);

  if (!wsId || isMobile || touchWeb) return null;
  // Same gates as the floating window: the Settings preference, and the Chat
  // tab, which already shows the conversation full-page.
  const showChat = floatingChatEnabled && !isFloatingChatRouteSuppressed(pathname, chatPath);

  return (
    <footer
      aria-label={t(($) => $.bottom_bar.label)}
      data-slot="app-bottom-bar"
      data-mc="bottom-bar"
      // pr: the card's mr-2 plus a gutter that puts the last icon on the same
      // column as the page header's trailing action.
      className={cn(
        "hidden h-8 shrink-0 items-center justify-between gap-4 pr-[18px] pl-3 md:flex",
        !desktopApp && "pointer-coarse:hidden",
      )}
    >
      <div className="flex min-w-0 items-center gap-1">
        {!guest && <RealtimeConnectionStatus />}
        {!guest && <TrialStatus wsId={wsId} />}
        {!guest && <TeamStatus wsId={wsId} />}
        {!guest && <RuntimeQuotaStatus wsId={wsId} />}
      </div>
      {!guest && showChat && <ChatBar />}
    </footer>
  );
}
