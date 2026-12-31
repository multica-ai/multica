import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
  type ReactNode,
} from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { useChatStore } from "@multica/core/chat";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useIsGuest } from "@multica/core/permissions";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Button } from "@multica/ui/components/ui/button";
import {
  CORNER_NOTICE_WIDTH_CLASS,
  CornerNoticeCard,
  useCornerNoticeStackSlot,
} from "@multica/ui/components/ui/corner-notice";
import {
  Popover,
  PopoverContent,
  PopoverDescription,
  PopoverTitle,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useIsCompact } from "@multica/ui/hooks/use-mobile";
import { ArrowDownToLine, ArrowUpRight, RefreshCw, X } from "@multica/ui/icons";
import {
  UI_CLIP_UNTIL_SETTLED,
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
} from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { isFloatingChatRouteSuppressed } from "@multica/views/chat/floating-chat-visibility";
import {
  createQuietTypingTracker,
  isQuietMoment,
  QUIET_TYPING_WINDOW_MS,
} from "@multica/views/common/quiet-moment";
import { useT } from "@multica/views/i18n";
import {
  RAIL_ICON_BUTTON_CLASS,
  V1_RAIL_DOT_CLASS,
  V1_UNREAD_DOT_SLOT_CLASS,
} from "@multica/views/layout";
import { useNavigation } from "@multica/views/navigation";
import type { UpdatePromptState } from "../../../shared/updater-types";

/** Short settle window before opening so transient clicks/focus transitions finish. */
export const UPDATE_PROMPT_SETTLE_MS = 1000;
/** Retry interval while the user is typing, reading a modal, or another card holds the corner. */
export const UPDATE_PROMPT_RETRY_MS = 5000;
/** Safety upper bound to release the corner if a throttled window pauses exit rAF. */
const EXIT_RELEASE_FALLBACK_MS = Math.round(UI_MOTION_DURATION.micro * 1000) + 40;

/**
 * Surfaces whose click should NOT permanently dismiss the Stage 1 bottom-right
 * card on wide windows — e.g. opening Floating Chat (which temporarily yields
 * and restores the card) or clicking an undo toast.
 */
const OUTSIDE_DISMISS_EXCLUSION_SELECTOR = [
  "[data-slot='chat-bar']",
  "[data-chat-anchor]",
  "[data-chat-anchor-trigger]",
  "[data-mc='chat-window']",
  "[data-sonner-toast]",
  "[data-mc='toaster']",
  "[data-modal-surface]",
  "[data-slot='dialog-overlay']",
  "[data-slot='alert-dialog-overlay']",
  "[data-slot='sheet-overlay']",
  "[role='dialog'][aria-modal='true']",
  "[role='alertdialog']",
].join(", ");

interface UpdatePromptContextValue {
  version: string | null;
  shouldAutoOpen: boolean;
  isDeferred: boolean;
  dismiss: (forceDismiss?: boolean) => void;
  install: () => void;
}

const DEFAULT_CONTEXT: UpdatePromptContextValue = {
  version: null,
  shouldAutoOpen: false,
  isDeferred: false,
  dismiss: () => {},
  install: () => {},
};

const UpdatePromptContext =
  createContext<UpdatePromptContextValue>(DEFAULT_CONTEXT);

export function useUpdatePromptSafe(): UpdatePromptContextValue {
  return useContext(UpdatePromptContext);
}

// Downloads run silently in the background (main process has autoDownload=true).
// Stage 1: once downloaded, the active window shows a bottom-right corner card
// during a quiet moment (shared with What's New / Star / Trial corner cards),
// while AppRail stays clean.
// Stage 2: deferring or closing folds the update into a persistent green-dot
// entry in AppRail across all windows (and into the compact nav drawer below
// md). Clicking the rail icon opens a local confirmation popover beside it.
function changelogUrl(version: string): string {
  return `https://multica.ai/changelog#release-${version.replace(/\./g, "-")}`;
}

export function UpdatePromptProvider({ children }: { children: ReactNode }) {
  const [promptState, setPromptState] = useState<UpdatePromptState>({
    version: null,
    shouldAutoOpen: false,
    dismissed: false,
  });

  useEffect(() => {
    const updater = window.updater;
    if (!updater) return;
    let mounted = true;
    let receivedPromptState = false;

    const hasPromptStateChannel = typeof updater.onPromptState === "function";
    const cleanupPromptState = hasPromptStateChannel
      ? updater.onPromptState((state) => {
          receivedPromptState = true;
          setPromptState(state);
        })
      : undefined;

    const cleanupDownloaded =
      !hasPromptStateChannel && typeof updater.onUpdateDownloaded === "function"
        ? updater.onUpdateDownloaded((info) => {
            // Fallback when talking to an older preload bridge or partial mock
            // that only exposes `onUpdateDownloaded`.
            receivedPromptState = true;
            setPromptState({
              version: info.version,
              shouldAutoOpen: true,
              dismissed: false,
            });
          })
        : undefined;

    if (typeof updater.getPromptState === "function") {
      void updater
        .getPromptState()
        .then((state) => {
          if (mounted && !receivedPromptState && state.version !== null) {
            setPromptState(state);
          }
        })
        .catch(() => {
          // Ignore IPC errors — future push events still arrive.
        });
    } else {
      void updater
        .getDownloadState?.()
        .then((download) => {
          if (
            mounted &&
            !receivedPromptState &&
            download.status === "downloaded"
          ) {
            setPromptState({
              version: download.version,
              shouldAutoOpen: true,
              dismissed: false,
            });
          }
        })
        .catch(() => {
          // Ignore IPC errors — future push events still arrive.
        });
    }

    return () => {
      mounted = false;
      cleanupPromptState?.();
      cleanupDownloaded?.();
    };
  }, []);

  const isDeferred =
    promptState.version !== null &&
    (promptState.dismissed ?? !promptState.shouldAutoOpen);

  const dismiss = useCallback(
    (forceDismiss = false) => {
      if (promptState.version === null) return;
      const alreadyDismissed = promptState.dismissed === true;
      if (forceDismiss || promptState.shouldAutoOpen) {
        const version = promptState.version;
        setPromptState({ version, shouldAutoOpen: false, dismissed: true });
        if (!alreadyDismissed) {
          void window.updater?.dismissPrompt?.(version)?.catch(() => {
            // Already folded into the rail locally; ignore transient IPC errors.
          });
        }
      }
    },
    [promptState.version, promptState.shouldAutoOpen, promptState.dismissed],
  );

  const install = useCallback(() => {
    void window.updater?.installUpdate?.();
  }, []);

  const value = useMemo<UpdatePromptContextValue>(
    () => ({
      version: promptState.version,
      shouldAutoOpen: promptState.shouldAutoOpen,
      isDeferred,
      dismiss,
      install,
    }),
    [promptState.version, promptState.shouldAutoOpen, isDeferred, dismiss, install],
  );

  return (
    <UpdatePromptContext.Provider value={value}>
      {children}
    </UpdatePromptContext.Provider>
  );
}

function UpdatePromptCardBody({
  version,
  label,
  titleId,
  inPopover,
  onClose,
  onLater,
  onInstall,
}: {
  version: string;
  label: string;
  titleId?: string;
  inPopover: boolean;
  onClose: () => void;
  onLater: () => void;
  onInstall: () => void;
}) {
  const { t } = useT("settings");

  return (
    <>
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t(($) => $.desktop.updates.banner_dismiss)}
        onClick={onClose}
        className="absolute top-2 right-2 text-muted-foreground"
      >
        <X />
      </Button>
      <div className="flex items-start gap-2 pr-6">
        <div className="mt-0.5 shrink-0 rounded-md bg-success/10 p-1.5">
          <RefreshCw aria-hidden="true" className="size-4 text-success" />
        </div>
        <div className="min-w-0 flex-1">
          {inPopover ? (
            <>
              <PopoverTitle className="text-body font-semibold">
                {label}
              </PopoverTitle>
              <PopoverDescription className="mt-0.5 text-caption">
                {t(($) => $.desktop.updates.banner_body, { version })}
              </PopoverDescription>
            </>
          ) : (
            <>
              <h2 id={titleId} className="text-body font-semibold">
                {label}
              </h2>
              <p className="mt-0.5 text-caption text-muted-foreground">
                {t(($) => $.desktop.updates.banner_body, { version })}
              </p>
            </>
          )}
        </div>
      </div>
      <div className="mt-3 flex flex-wrap items-center justify-between gap-2">
        <Button
          variant="link"
          size="sm"
          className="h-auto px-0 text-caption font-normal text-muted-foreground hover:text-foreground"
          onClick={() => window.desktopAPI.openExternal(changelogUrl(version))}
        >
          {t(($) => $.desktop.updates.banner_changelog)}
          <ArrowUpRight aria-hidden="true" className="size-3" />
        </Button>
        <div className="flex items-center gap-1.5">
          <Button variant="ghost" size="sm" onClick={onLater}>
            {t(($) => $.desktop.updates.banner_later)}
          </Button>
          <Button variant="default" size="sm" onClick={onInstall}>
            {t(($) => $.desktop.updates.banner_restart)}
          </Button>
        </div>
      </div>
    </>
  );
}

function CornerUpdateCardSurface({
  version,
  label,
  launcherVisible,
  dismissOnOutsideClick,
  prefersReducedMotion,
  onClose,
  onLater,
  onInstall,
}: {
  version: string;
  label: string;
  launcherVisible: boolean;
  dismissOnOutsideClick: boolean;
  prefersReducedMotion: boolean;
  onClose: () => void;
  onLater: () => void;
  onInstall: () => void;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();
  const titleId = useId();
  const cardRef = useRef<HTMLElement>(null);

  const stackSlot = useCornerNoticeStackSlot("update", 0, cardRef, isPresent);

  useEffect(() => {
    if (!isPresent || !stackSlot.isFront) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) {
        return;
      }
      event.preventDefault();
      onClose();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isPresent, stackSlot.isFront, onClose]);

  // On wide windows (>= md), clicking outside the card folds it into AppRail
  // just like the previous Popover did, while ignoring temporary-yield
  // triggers (opening Floating Chat, interacting with a Sonner toast).
  useEffect(() => {
    if (!isPresent || !stackSlot.isFront || !dismissOnOutsideClick) return;
    const onPointerDown = (event: PointerEvent) => {
      if (event.pointerType === "mouse" && event.button !== 0) return;
      const target = event.target;
      if (!(target instanceof Node)) return;
      if (cardRef.current?.contains(target)) return;
      if (
        target instanceof Element &&
        target.closest(OUTSIDE_DISMISS_EXCLUSION_SELECTOR)
      ) {
        return;
      }
      onClose();
    };
    document.addEventListener("pointerdown", onPointerDown, true);
    return () => document.removeEventListener("pointerdown", onPointerDown, true);
  }, [isPresent, stackSlot.isFront, dismissOnOutsideClick, onClose]);

  return (
    <motion.section
      ref={cardRef}
      role="region"
      aria-labelledby={titleId}
      aria-live="polite"
      data-slot="update-notification-corner"
      data-depth={stackSlot.depth}
      inert={!isPresent}
      initial={prefersReducedMotion ? false : { opacity: 0, y: 8, scale: 0.98 }}
      animate={{
        opacity: 1,
        y: 0,
        scale: 1,
        transition: {
          duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.fast,
          ease: UI_EASE_OUT,
        },
      }}
      exit={{
        opacity: 0,
        y: prefersReducedMotion ? 0 : 6,
        scale: prefersReducedMotion ? 1 : 0.98,
        transition: {
          duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.micro,
          ease: UI_EASE_IN,
        },
      }}
      style={stackSlot.style}
      className={cn(
        "mc-notice-stack-card absolute right-[var(--chat-launcher-inset)]",
        CORNER_NOTICE_WIDTH_CLASS,
        launcherVisible ? "above-chat-launcher" : "bottom-[var(--chat-launcher-inset)]",
        !isPresent && "pointer-events-none",
      )}
    >
      <CornerNoticeCard
        badge={t(($) => $.desktop.updates.title)}
        badgeTone="success"
        pattern="orbit"
        titleId={titleId}
        title={label}
        body={t(($) => $.desktop.updates.banner_body, { version })}
        closeLabel={t(($) => $.desktop.updates.banner_dismiss)}
        onClose={onClose}
        footerLeading={
          <Button
            variant="link"
            size="sm"
            className="h-auto px-0 text-caption font-normal text-muted-foreground hover:text-foreground"
            onClick={() => window.desktopAPI.openExternal(changelogUrl(version))}
          >
            {t(($) => $.desktop.updates.banner_changelog)}
            <ArrowUpRight aria-hidden="true" className="size-3" />
          </Button>
        }
        footerActions={
          <>
            <Button variant="ghost" size="sm" onClick={onLater}>
              {t(($) => $.desktop.updates.banner_later)}
            </Button>
            <Button
              variant="outline"
              size="sm"
              className="mc-toast-btn border-0 text-caption"
              onClick={onInstall}
            >
              {t(($) => $.desktop.updates.banner_restart)}
            </Button>
          </>
        }
      />
    </motion.section>
  );
}

const noopSubscribe = () => () => {};

function useChatStateSafe<T>(
  selector: (state: { isOpen: boolean; floatingChatEnabled: boolean }) => T,
  fallback: T,
): T {
  return useSyncExternalStore(
    typeof useChatStore.subscribe === "function" ? useChatStore.subscribe : noopSubscribe,
    () => (typeof useChatStore.getState === "function" ? selector(useChatStore.getState()) : fallback),
    () => fallback,
  );
}

/**
 * Stage 1 proactive bottom-right card inside MainCanvas. Coordinates with
 * What's New, Star Prompt, Trial Welcome, and Floating Chat via the shared
 * bottom-right corner slot.
 */
export function UpdatePromptCornerCard() {
  const { t } = useT("settings");
  const prefersReducedMotion = useReducedMotion();
  const isCompact = useIsCompact();
  const { version, shouldAutoOpen, dismiss, install } = useUpdatePromptSafe();
  const chatOpen = useChatStateSafe((s) => s.isOpen, false);
  const floatingChatEnabled = useChatStateSafe((s) => s.floatingChatEnabled, false);
  const { pathname } = useNavigation();
  const chatPath = useWorkspacePaths().chat();
  const guest = useIsGuest(useCurrentWorkspace()?.id);

  // Mirror `FloatingChat`'s own mount gates so navigating onto `/chat` (or
  // disabling floating chat) immediately stops treating `chatOpen` as covering
  // the bottom-right corner.
  const floatingChatSuppressed =
    guest || !floatingChatEnabled || isFloatingChatRouteSuppressed(pathname, chatPath);
  const floatingChatVisible = chatOpen && !floatingChatSuppressed;
  const launcherVisible = !chatOpen && !floatingChatSuppressed;

  const [showing, setShowing] = useState(false);
  const showingRef = useRef(false);
  showingRef.current = showing;
  const versionRef = useRef<string | null>(null);
  versionRef.current = version;
  const shouldAutoOpenRef = useRef(false);
  shouldAutoOpenRef.current = shouldAutoOpen;
  const floatingChatVisibleRef = useRef(false);
  floatingChatVisibleRef.current = floatingChatVisible;
  const reportedShownVersionRef = useRef<string | null>(null);

  const cardVisible =
    version !== null && shouldAutoOpen && showing && !floatingChatVisible;

  // Report `markPromptShown` whenever the card is actually visible on screen
  // for a version — including when a newer version replaces an already-open card.
  useEffect(() => {
    if (version === null) {
      reportedShownVersionRef.current = null;
      return;
    }
    if (!cardVisible || reportedShownVersionRef.current === version) return;
    reportedShownVersionRef.current = version;
    void window.updater?.markPromptShown?.(version)?.catch(() => {
      // Ignore transient IPC errors — the card is already visible locally.
    });
  }, [cardVisible, version]);
  const cardVisibleRef = useRef(false);
  cardVisibleRef.current = cardVisible;
  // Tracks whether AnimatePresence currently has a mounted corner card whose
  // exit animation must finish before releasing the shared corner slot.
  const mountedInCornerRef = useRef(false);
  const exitFallbackTimerRef = useRef<number | null>(null);
  if (cardVisible) {
    mountedInCornerRef.current = true;
    if (exitFallbackTimerRef.current !== null) {
      window.clearTimeout(exitFallbackTimerRef.current);
      exitFallbackTimerRef.current = null;
    }
  }

  const clearExitFallback = useCallback(() => {
    if (exitFallbackTimerRef.current !== null) {
      window.clearTimeout(exitFallbackTimerRef.current);
      exitFallbackTimerRef.current = null;
    }
  }, []);

  const releaseCornerSlot = useCallback(() => {
    clearExitFallback();
    mountedInCornerRef.current = false;
    const store = useSessionPromptStore.getState();
    store.setUpdateExiting(false);
    store.releaseCorner("update");
    store.setUpdatePending(false);
  }, [clearExitFallback]);

  const scheduleExitReleaseFallback = useCallback(() => {
    clearExitFallback();
    exitFallbackTimerRef.current = window.setTimeout(() => {
      exitFallbackTimerRef.current = null;
      if (
        !showingRef.current ||
        !shouldAutoOpenRef.current ||
        versionRef.current === null
      ) {
        releaseCornerSlot();
      }
    }, prefersReducedMotion ? 0 : EXIT_RELEASE_FALLBACK_MS);
  }, [clearExitFallback, prefersReducedMotion, releaseCornerSlot]);

  // Reserve higher priority in `useSessionPromptStore` before sibling corner
  // cards run their effects, and release immediately only when no exit
  // animation is playing; otherwise `onExitComplete` (with a throttled-rAF
  // fallback) releases once the card has left the corner.
  useLayoutEffect(() => {
    const store = useSessionPromptStore.getState();
    if (version !== null && shouldAutoOpen) {
      clearExitFallback();
      store.setUpdateExiting(false);
      store.setUpdatePending(true);
      return;
    }
    if (showingRef.current) {
      setShowing(false);
    }
    if (!mountedInCornerRef.current) {
      releaseCornerSlot();
    } else {
      store.setUpdateExiting(true);
      scheduleExitReleaseFallback();
    }
  }, [
    version,
    shouldAutoOpen,
    clearExitFallback,
    releaseCornerSlot,
    scheduleExitReleaseFallback,
  ]);

  useEffect(() => {
    return () => {
      releaseCornerSlot();
    };
  }, [releaseCornerSlot]);

  useEffect(() => {
    if (version === null || !shouldAutoOpen || showing) return;

    let timer: number | undefined;
    const tracker = createQuietTypingTracker(() => {
      schedule(UPDATE_PROMPT_SETTLE_MS);
    });

    const clearTimer = () => {
      if (timer !== undefined) {
        window.clearTimeout(timer);
        timer = undefined;
      }
    };

    const isSurfaceReady = () => {
      if (!tracker.isQuiet(QUIET_TYPING_WINDOW_MS)) return false;
      if (!isQuietMoment()) return false;
      if (floatingChatVisibleRef.current) return false;
      const session = useSessionPromptStore.getState();
      if (session.surveyPending) return false;
      if (!session.canClaimCorner("update")) return false;
      return true;
    };

    const schedule = (delayMs: number) => {
      clearTimer();
      const quietWait = tracker.msUntilQuiet(QUIET_TYPING_WINDOW_MS);
      const effectiveDelay = Math.max(delayMs, quietWait);
      timer = window.setTimeout(() => {
        timer = undefined;
        if (!isSurfaceReady()) {
          schedule(UPDATE_PROMPT_RETRY_MS);
          return;
        }
        if (!useSessionPromptStore.getState().claimCorner("update")) {
          schedule(UPDATE_PROMPT_RETRY_MS);
          return;
        }
        setShowing(true);
      }, effectiveDelay);
    };

    const wake = () => {
      if (document.visibilityState === "visible") {
        schedule(UPDATE_PROMPT_SETTLE_MS);
      }
    };

    const unsubSession = useSessionPromptStore.subscribe((state, prev) => {
      if (
        (prev.surveyPending && !state.surveyPending) ||
        (prev.corner !== null && state.corner === null)
      ) {
        wake();
      }
    });

    const unsubChat =
      typeof useChatStore.subscribe === "function"
        ? useChatStore.subscribe((state, prev) => {
            if (prev.isOpen && !state.isOpen) {
              wake();
            }
          })
        : undefined;

    schedule(UPDATE_PROMPT_SETTLE_MS);
    window.addEventListener("focusout", wake, { passive: true });
    document.addEventListener("visibilitychange", wake);

    return () => {
      clearTimer();
      tracker.dispose();
      unsubSession();
      unsubChat?.();
      window.removeEventListener("focusout", wake);
      document.removeEventListener("visibilitychange", wake);
    };
  }, [version, shouldAutoOpen, showing, floatingChatVisible]);

  const handleExitComplete = useCallback(() => {
    clearExitFallback();
    mountedInCornerRef.current = false;
    // Only release the corner slot once Stage 1 is genuinely over. When the
    // card exited temporarily because Floating Chat opened over the corner,
    // keep holding `corner = "update"` so it restores cleanly when chat closes.
    if (
      !showingRef.current ||
      !shouldAutoOpenRef.current ||
      versionRef.current === null
    ) {
      releaseCornerSlot();
    }
  }, [clearExitFallback, releaseCornerSlot]);

  const handleDefer = useCallback(() => {
    setShowing(false);
    dismiss(true);
    if (!mountedInCornerRef.current) {
      releaseCornerSlot();
    } else {
      scheduleExitReleaseFallback();
    }
  }, [dismiss, releaseCornerSlot, scheduleExitReleaseFallback]);

  const label = t(($) => $.desktop.updates.banner_title);

  return (
    <AnimatePresence initial={false} onExitComplete={handleExitComplete}>
      {cardVisible && (
        <CornerUpdateCardSurface
          key={`update-corner-${version}`}
          version={version}
          label={label}
          launcherVisible={launcherVisible}
          dismissOnOutsideClick={!isCompact}
          prefersReducedMotion={prefersReducedMotion}
          onClose={handleDefer}
          onLater={handleDefer}
          onInstall={install}
        />
      )}
    </AnimatePresence>
  );
}

/**
 * - `rail`: icon on the classic AppRail.
 * - `v1-rail`: icon on the collapsed Multica 1.0 rail, with its smaller dot.
 * - `v1-row`: labelled row aligned with the expanded Multica 1.0 sidebar. The
 *   bottom dock has no spare width for another icon at the 200px minimum.
 */
type UpdateRailEntryVariant = "rail" | "v1-rail" | "v1-row";

function UpdateRailEntryButton({
  variant,
  version,
  open,
  prefersReducedMotion,
  onOpenChange,
  onClose,
  onLater,
  onInstall,
}: {
  variant: UpdateRailEntryVariant;
  version: string;
  open: boolean;
  prefersReducedMotion: boolean;
  onOpenChange: (nextOpen: boolean) => void;
  onClose: () => void;
  onLater: () => void;
  onInstall: () => void;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();
  const label = t(($) => $.desktop.updates.banner_title);
  const isRow = variant === "v1-row";
  // The row takes its height gradually, so the list above it does not jump.
  const hidden = isRow
    ? { opacity: 0, height: 0, overflow: "hidden" }
    : { opacity: 0, scale: prefersReducedMotion ? 1 : 0.9 };

  return (
    <motion.div
      data-slot="update-notification-entry"
      inert={!isPresent}
      initial={prefersReducedMotion ? false : hidden}
      animate={{
        opacity: 1,
        ...(isRow ? { height: "auto", ...UI_CLIP_UNTIL_SETTLED } : { scale: 1 }),
        transition: {
          duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.fast,
          ease: UI_EASE_OUT,
        },
      }}
      exit={{
        ...hidden,
        transition: {
          duration: prefersReducedMotion
            ? 0
            : isRow
              ? UI_MOTION_DURATION.fast
              : UI_MOTION_DURATION.micro,
          ease: isRow ? UI_EASE_OUT : UI_EASE_IN,
        },
      }}
      className={cn(
        !isRow && "flex items-center justify-center",
        !isPresent && "pointer-events-none",
      )}
    >
      <Popover open={open} onOpenChange={onOpenChange} modal={false}>
        {isRow ? (
          // The gap below is part of the animated height.
          <div className="pb-1.5">
            <TruncatedTooltip
              content={label}
              side="right"
              labelSelector='[data-slot="update-ready-label"]'
            >
              <PopoverTrigger
                data-slot="update-notification-trigger"
                className="flex h-7 w-full cursor-pointer items-center gap-2 rounded-nav-item px-2 text-left text-label text-sidebar-foreground transition-colors outline-none hover:bg-sidebar-accent/60 hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring data-popup-open:bg-sidebar-accent data-popup-open:text-sidebar-accent-foreground"
              >
                <span className="flex size-4 shrink-0 items-center justify-center">
                  <ArrowDownToLine aria-hidden="true" className="size-[15px] text-muted-foreground" />
                </span>
                <span data-slot="update-ready-label" className="min-w-0 flex-1 truncate">
                  {label}
                </span>
                <span aria-hidden="true" className={V1_UNREAD_DOT_SLOT_CLASS}>
                  <span data-slot="update-ready-dot" className="size-1.5 rounded-full bg-success" />
                </span>
              </PopoverTrigger>
            </TruncatedTooltip>
          </div>
        ) : (
          <TooltipHint label={label} side="right">
            <PopoverTrigger
              aria-label={label}
              data-slot="update-notification-trigger"
              className={cn(RAIL_ICON_BUTTON_CLASS, "group/update text-foreground")}
            >
              <ArrowDownToLine aria-hidden="true" />
              <span
                aria-hidden="true"
                data-slot="update-ready-dot"
                className={cn(
                  variant === "v1-rail"
                    ? V1_RAIL_DOT_CLASS
                    : "absolute top-1.5 right-1.5 size-2 rounded-full ring-2 ring-app-shell",
                  "pointer-events-none bg-success group-data-popup-open/update:ring-sidebar-accent",
                )}
              />
            </PopoverTrigger>
          </TooltipHint>
        )}
        <PopoverContent
          side="right"
          align="end"
          sideOffset={8}
          data-slot="update-notification"
          className="relative w-[min(20rem,calc(100vw-4.5rem))] p-4 shadow-floating"
        >
          <UpdatePromptCardBody
            version={version}
            label={label}
            inPopover
            onClose={onClose}
            onLater={onLater}
            onInstall={onInstall}
          />
        </PopoverContent>
      </Popover>
    </motion.div>
  );
}

/**
 * Stage 2 persistent AppRail entry. Appears only after the user defers/dismisses
 * the proactive bottom-right card (keeping Stage 1 free of duplicate cues), and
 * opens a local confirmation popover right beside the rail icon on click.
 */
export function UpdateRailEntry({ variant = "rail" }: { variant?: UpdateRailEntryVariant }) {
  const prefersReducedMotion = useReducedMotion();
  const { version, isDeferred, dismiss, install } = useUpdatePromptSafe();
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (!isDeferred) {
      setOpen(false);
    }
  }, [isDeferred, version]);

  const handleClose = useCallback(() => {
    setOpen(false);
  }, []);

  const handleLater = useCallback(() => {
    setOpen(false);
    dismiss(true);
  }, [dismiss]);

  return (
    <AnimatePresence initial={false}>
      {version !== null && isDeferred && (
        <UpdateRailEntryButton
          key="update-notification-rail"
          variant={variant}
          version={version}
          open={open}
          prefersReducedMotion={prefersReducedMotion}
          onOpenChange={setOpen}
          onClose={handleClose}
          onLater={handleLater}
          onInstall={install}
        />
      )}
    </AnimatePresence>
  );
}
