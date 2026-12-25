"use client";

import { useCallback, useEffect, useId, useRef } from "react";
import { useChatStore } from "@multica/core/chat";
import {
  confirmDesktopInstallation,
  isDesktopOS,
  isSameDesktopHandoffPathname,
  launchDesktopDeepLink,
  setDesktopAutoOpenPreference,
  useDesktopHandoffNoticeStore,
  type DesktopHandoffNotice,
} from "@multica/core/desktop-handoff";
import { useWorkspacePaths } from "@multica/core/paths";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import { Button } from "@multica/ui/components/ui/button";
import {
  CORNER_NOTICE_WIDTH_CLASS,
  useCornerCardClearance,
  useCornerNoticeStackSlot,
} from "@multica/ui/components/ui/corner-notice";
import { X } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "@multica/views/i18n";
import { useNavigation } from "@multica/views/navigation";
import { detectWebOS } from "@/platform/client-os";

function pathnameOf(path: string): string {
  const hashIdx = path.indexOf("#");
  const withoutHash = hashIdx === -1 ? path : path.slice(0, hashIdx);
  const queryIdx = withoutHash.indexOf("?");
  return queryIdx === -1 ? withoutHash : withoutHash.slice(0, queryIdx);
}

function DesktopHandoffCardSurface({
  notice,
  titleId,
  onClose,
}: {
  notice: DesktopHandoffNotice;
  titleId: string;
  onClose: () => void;
}) {
  const { t } = useT("common");
  const isPrompt = notice.mode === "prompt";

  const handleDisableAutoOpen = () => {
    setDesktopAutoOpenPreference(false);
    onClose();
  };

  const handleOpenInDesktop = () => {
    const os = detectWebOS();
    if (isDesktopOS(os)) {
      confirmDesktopInstallation({
        os,
        version: notice.desktopVersion,
        kind: notice.kind,
        source: "open_click",
      });
    }
    if (isPrompt) {
      useDesktopHandoffNoticeStore.getState().show({
        ...notice,
        mode: "opening",
      });
    }
    launchDesktopDeepLink(notice.deepLinkUrl);
  };

  return (
    <div className="mc-notice-card relative h-full">
      <div className="mc-notice-body relative p-4">
        <div className="flex items-start justify-between gap-2">
          <h2
            id={titleId}
            dir="auto"
            className="text-body-lg font-medium leading-6 text-foreground text-balance"
          >
            {isPrompt
              ? t(($) => $.desktop_handoff.prompt_title)
              : t(($) => $.desktop_handoff.opening_title)}
          </h2>
          <button
            type="button"
            aria-label={t(($) => $.desktop_handoff.close)}
            onClick={(e) => {
              e.stopPropagation();
              onClose();
            }}
            className="grid size-6 shrink-0 cursor-pointer place-items-center rounded-md text-muted-foreground outline-none transition-colors duration-100 hover:bg-surface-hover hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            <X className="size-3.5" />
          </button>
        </div>

        <p
          dir="auto"
          className="mt-1 pr-6 text-label leading-5 text-muted-foreground text-pretty"
        >
          {isPrompt
            ? t(($) => $.desktop_handoff.prompt_body)
            : t(($) => $.desktop_handoff.opening_body)}
        </p>

        <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
          <button
            type="button"
            onClick={handleDisableAutoOpen}
            className="cursor-pointer whitespace-nowrap rounded-md px-0.5 py-1 text-label font-medium text-muted-foreground outline-none transition-colors duration-100 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring"
          >
            {isPrompt
              ? t(($) => $.desktop_handoff.dont_ask_again)
              : t(($) => $.desktop_handoff.disable_auto_open)}
          </button>
          <Button
            type="button"
            variant={isPrompt ? "default" : "outline"}
            size="sm"
            className="whitespace-nowrap"
            onClick={handleOpenInDesktop}
          >
            {isPrompt
              ? t(($) => $.desktop_handoff.open_in_desktop)
              : t(($) => $.desktop_handoff.try_again)}
          </Button>
        </div>
      </div>
    </div>
  );
}

/**
 * Corner card rendered inside the authenticated workspace DashboardLayout.
 * Participates in the shared bottom-right corner notice stack so it never
 * overlaps toasts, TrialWelcomeCard, StarPrompt, or the chat launcher.
 */
export function DashboardDesktopHandoffCard() {
  const notice = useDesktopHandoffNoticeStore((s) => s.notice);
  const dismiss = useDesktopHandoffNoticeStore((s) => s.dismiss);
  const titleId = useId();
  const cardRef = useRef<HTMLElement>(null);
  const chatOpen = useChatStore((s) => s.isOpen);
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname } = useNavigation();
  const wsPaths = useWorkspacePaths();
  const corner = useSessionPromptStore((s) => s.corner);
  const cornerStack = useSessionPromptStore((s) => s.cornerStack);

  const chatPath = wsPaths.chat();
  const onChatRoute = pathname === chatPath || pathname.startsWith(`${chatPath}/`);
  const launcherVisible = floatingChatEnabled && !chatOpen && !onChatRoute;

  // Dismiss when the user navigates inside the workspace to another page,
  // while ignoring in-place canonical rewrites of the same issue (UUID or
  // lowercase identifier → MUL-123).
  const sourcePathname = notice ? pathnameOf(notice.sourcePath) : null;
  useEffect(() => {
    if (!notice || !sourcePathname) return;
    if (!isSameDesktopHandoffPathname(sourcePathname, pathname)) dismiss();
  }, [notice, sourcePathname, pathname, dismiss]);

  const active = Boolean(notice);
  useEffect(() => {
    const store = useSessionPromptStore.getState();
    if (!active) store.releaseCorner("desktop-handoff");
    else if (store.canClaimCorner("desktop-handoff")) {
      store.claimCorner("desktop-handoff");
    }
  }, [active, corner, cornerStack]);
  useEffect(
    () => () => useSessionPromptStore.getState().releaseCorner("desktop-handoff"),
    [],
  );

  const inStack =
    corner !== null &&
    corner !== "whats-new" &&
    corner !== "tour" &&
    (corner === "desktop-handoff" || cornerStack.includes("desktop-handoff"));
  const visible = Boolean(notice && inStack && !chatOpen);
  const stackSlot = useCornerNoticeStackSlot(
    "desktop-handoff",
    0,
    cardRef,
    visible,
  );

  const handleClose = useCallback(() => {
    dismiss();
  }, [dismiss]);

  useEffect(() => {
    if (!visible || !stackSlot.isFront) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) {
        return;
      }
      event.preventDefault();
      handleClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visible, stackSlot.isFront, handleClose]);

  if (!visible || !notice) return null;

  return (
    <section
      ref={cardRef}
      aria-labelledby={titleId}
      aria-live={stackSlot.isFront ? "polite" : undefined}
      aria-hidden={!stackSlot.isFront || undefined}
      inert={!stackSlot.isFront ? true : undefined}
      data-slot="desktop-handoff-card"
      data-depth={stackSlot.depth}
      style={stackSlot.style}
      className={cn(
        "mc-notice-stack-card absolute right-[var(--chat-launcher-inset)]",
        CORNER_NOTICE_WIDTH_CLASS,
        stackSlot.isFront
          ? "animate-in fade-in-0 slide-in-from-bottom-2 duration-200 ease-ui-out motion-reduce:animate-none"
          : "animate-in fade-in-0 duration-200 ease-ui-out motion-reduce:animate-none",
        launcherVisible
          ? "above-chat-launcher"
          : "bottom-[var(--chat-launcher-inset)]",
      )}
    >
      <DesktopHandoffCardSurface
        notice={notice}
        titleId={titleId}
        onClose={handleClose}
      />
    </section>
  );
}

/**
 * Corner card rendered on `/login` when an unauthenticated visit from a
 * confirmed desktop browser auto-opened Desktop and bounced here with `?next=`.
 */
export function LoginDesktopHandoffCard() {
  const notice = useDesktopHandoffNoticeStore((s) => s.notice);
  const dismiss = useDesktopHandoffNoticeStore((s) => s.dismiss);
  const titleId = useId();
  const cardRef = useRef<HTMLElement>(null);
  const visible = Boolean(notice);

  useCornerCardClearance(cardRef, visible);

  useEffect(() => {
    if (!visible) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) {
        return;
      }
      event.preventDefault();
      dismiss();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [visible, dismiss]);

  if (!visible || !notice) return null;

  return (
    <section
      ref={cardRef}
      aria-labelledby={titleId}
      aria-live="polite"
      data-slot="desktop-handoff-card"
      className={cn(
        "fixed right-4 bottom-4 z-50",
        CORNER_NOTICE_WIDTH_CLASS,
        "animate-in fade-in-0 slide-in-from-bottom-2 duration-200 ease-ui-out motion-reduce:animate-none",
      )}
    >
      <DesktopHandoffCardSurface
        notice={notice}
        titleId={titleId}
        onClose={dismiss}
      />
    </section>
  );
}
