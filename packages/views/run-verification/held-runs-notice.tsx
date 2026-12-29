"use client";

import { useEffect, useId, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { useChatStore } from "@multica/core/chat";
import { useModalStore } from "@multica/core/modals";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { runVerificationOptions } from "@multica/core/run-verification";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import { Button } from "@multica/ui/components/ui/button";
import {
  CORNER_NOTICE_WIDTH_CLASS,
  CornerNoticeCard,
  useCornerNoticeStackSlot,
} from "@multica/ui/components/ui/corner-notice";
import { cn } from "@multica/ui/lib/utils";
import { isFloatingChatRouteSuppressed } from "../chat/floating-chat-visibility";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";

/**
 * Tells the viewer that runs of theirs wait for their two-step verification,
 * wherever they are in the app. Dismissed, it returns with the next held run.
 */
export function HeldRunsNotice() {
  const { t } = useT("agents");
  const titleId = useId();
  const cardRef = useRef<HTMLElement>(null);
  const wsId = useCurrentWorkspace()?.id ?? "";
  const { role } = useCurrentMember(wsId);
  const { data } = useQuery(runVerificationOptions(wsId, role !== null && role !== "guest"));
  const [dismissed, setDismissed] = useState<readonly string[]>([]);
  const chatOpen = useChatStore((s) => s.isOpen);
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname } = useNavigation();
  const paths = useWorkspacePaths();
  const { corner, cornerStack, updatePending, updateExiting } = useSessionPromptStore();

  const runs = data?.held_runs ?? [];
  const wanted = runs.some((run) => !dismissed.includes(run.task_id));
  // Joins the corner's stack like the trial card, and yields to what holds it alone.
  useEffect(() => {
    const store = useSessionPromptStore.getState();
    if (wanted) store.claimCorner("held-runs");
    else store.releaseCorner("held-runs");
  }, [corner, cornerStack, wanted, updatePending, updateExiting]);
  useEffect(() => () => useSessionPromptStore.getState().releaseCorner("held-runs"), []);

  // The chat page's composer is in this corner, and a held chat says so itself.
  const onChatPage = isFloatingChatRouteSuppressed(pathname, paths.chat());
  const visible = wanted && !chatOpen && !onChatPage && cornerStack.includes("held-runs");
  const slot = useCornerNoticeStackSlot("held-runs", -1, cardRef, visible);
  if (!visible) return null;

  return (
    <section
      ref={cardRef}
      aria-labelledby={titleId}
      aria-live={slot.isFront ? "polite" : undefined}
      aria-hidden={!slot.isFront || undefined}
      inert={!slot.isFront ? true : undefined}
      data-slot="held-runs-notice"
      data-depth={slot.depth}
      style={slot.style}
      className={cn(
        "mc-notice-stack-card absolute right-[var(--chat-launcher-inset)] animate-in fade-in-0 duration-200 ease-ui-out motion-reduce:animate-none",
        CORNER_NOTICE_WIDTH_CLASS,
        slot.isFront && "slide-in-from-bottom-2",
        floatingChatEnabled ? "above-chat-launcher" : "bottom-[var(--chat-launcher-inset)]",
      )}
    >
      <CornerNoticeCard
        badge={t(($) => $.held_runs.waiting)}
        badgeTone="warning"
        pattern="none"
        titleId={titleId}
        title={t(($) => $.held_runs.notice, { count: runs.length })}
        closeLabel={t(($) => $.held_runs.dismiss)}
        onClose={() => setDismissed(runs.map((run) => run.task_id))}
        footerActions={
          <Button size="sm" onClick={() => useModalStore.getState().open("held-runs")}>
            {t(($) => $.held_runs.review)}
          </Button>
        }
      />
    </section>
  );
}
