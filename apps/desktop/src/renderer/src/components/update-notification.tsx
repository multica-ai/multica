import { useCallback, useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Button } from "@multica/ui/components/ui/button";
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
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
} from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { isQuietMoment } from "@multica/views/common/quiet-moment";
import { useT } from "@multica/views/i18n";
import { RAIL_ICON_BUTTON_CLASS } from "@multica/views/layout";
import type { UpdatePromptState } from "../../../shared/updater-types";

/** Short settle window before opening so transient clicks/focus transitions finish. */
export const UPDATE_PROMPT_SETTLE_MS = 1000;
/** Retry interval while the user is typing, reading a modal, or has the window hidden. */
export const UPDATE_PROMPT_RETRY_MS = 5000;

type OpenSource = "auto" | "manual";

// Downloads run silently in the background (main process has
// autoDownload=true). Once downloaded, the prompt opens proactively once per
// version in the active window during a quiet moment; deferring or closing it
// folds it back into the persistent green-dot entry in AppRail.
function changelogUrl(version: string): string {
  return `https://multica.ai/changelog#release-${version.replace(/\./g, "-")}`;
}

function UpdatePromptCardBody({
  version,
  label,
  titleId,
  inPopover,
  onClose,
  onLater,
}: {
  version: string;
  label: string;
  titleId?: string;
  inPopover: boolean;
  onClose: () => void;
  onLater: () => void;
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
      <div className="flex items-start gap-2.5 pr-6">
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
          <Button
            variant="default"
            size="sm"
            onClick={() => window.updater.installUpdate()}
          >
            {t(($) => $.desktop.updates.banner_restart)}
          </Button>
        </div>
      </div>
    </>
  );
}

/**
 * Fallback floating prompt for compact windows (< md) where AppRail is hidden.
 * Clears the bottom-right floating chat launcher via `above-chat-launcher`.
 */
function CompactUpdatePrompt({
  version,
  label,
  prefersReducedMotion,
  onClose,
  onLater,
}: {
  version: string;
  label: string;
  prefersReducedMotion: boolean;
  onClose: () => void;
  onLater: () => void;
}) {
  const isPresent = useIsPresent();
  const titleId = useId();

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") onClose();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  return (
    <motion.section
      role="region"
      aria-labelledby={titleId}
      data-slot="update-notification-compact"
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
      className={cn(
        "fixed right-3 left-3 z-popover above-chat-launcher rounded-xl bg-surface-raised p-3.5 text-popover-foreground shadow-floating ring-1 ring-floating-border sm:left-auto sm:w-80",
        !isPresent && "pointer-events-none",
      )}
    >
      <UpdatePromptCardBody
        version={version}
        label={label}
        titleId={titleId}
        inPopover={false}
        onClose={onClose}
        onLater={onLater}
      />
    </motion.section>
  );
}

function UpdateRailEntry({
  version,
  open,
  lastOpenSource,
  isCompact,
  prefersReducedMotion,
  onOpenChange,
  onClose,
  onLater,
}: {
  version: string;
  open: boolean;
  lastOpenSource: OpenSource;
  isCompact: boolean;
  prefersReducedMotion: boolean;
  onOpenChange: (nextOpen: boolean) => void;
  onClose: () => void;
  onLater: () => void;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();
  const label = t(($) => $.desktop.updates.banner_title);
  const popoverOpen = open && !isCompact;

  return (
    <>
      <motion.div
        data-slot="update-notification-entry"
        inert={!isPresent}
        initial={prefersReducedMotion ? false : { opacity: 0, scale: 0.9 }}
        animate={{
          opacity: 1,
          scale: 1,
          transition: {
            duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.fast,
            ease: UI_EASE_OUT,
          },
        }}
        exit={{
          opacity: 0,
          scale: prefersReducedMotion ? 1 : 0.9,
          transition: {
            duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.micro,
            ease: UI_EASE_IN,
          },
        }}
        className={cn(
          "flex items-center justify-center",
          !isPresent && "pointer-events-none",
        )}
      >
        <Popover open={popoverOpen} onOpenChange={onOpenChange} modal={false}>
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
                className="pointer-events-none absolute top-1.5 right-1.5 size-2 rounded-full bg-success ring-2 ring-app-shell group-data-popup-open/update:ring-sidebar-accent"
              />
            </PopoverTrigger>
          </TooltipHint>
          <PopoverContent
            side="right"
            align="end"
            sideOffset={8}
            initialFocus={lastOpenSource === "auto" ? false : undefined}
            finalFocus={lastOpenSource === "auto" ? false : undefined}
            data-slot="update-notification"
            className="relative w-80 p-3.5 shadow-floating"
          >
            <UpdatePromptCardBody
              version={version}
              label={label}
              inPopover
              onClose={onClose}
              onLater={onLater}
            />
          </PopoverContent>
        </Popover>
      </motion.div>
      {typeof document !== "undefined" &&
        createPortal(
          <AnimatePresence initial={false}>
            {open && isCompact && (
              <CompactUpdatePrompt
                key="update-notification-compact"
                version={version}
                label={label}
                prefersReducedMotion={prefersReducedMotion}
                onClose={onClose}
                onLater={onLater}
              />
            )}
          </AnimatePresence>,
          document.body,
        )}
    </>
  );
}

export function UpdateNotification() {
  const prefersReducedMotion = useReducedMotion();
  const isCompact = useIsCompact();
  const [promptState, setPromptState] = useState<UpdatePromptState>({
    version: null,
    shouldAutoOpen: false,
  });
  const [open, setOpen] = useState(false);
  // Kept separate from `open` so `finalFocus={false}` remains intact through
  // Popover unmount/focus-return cleanup when an auto-opened prompt closes.
  const [lastOpenSource, setLastOpenSource] = useState<OpenSource>("manual");
  const openRef = useRef(false);
  openRef.current = open;
  const lastOpenSourceRef = useRef<OpenSource>("manual");
  lastOpenSourceRef.current = lastOpenSource;
  const versionRef = useRef<string | null>(null);
  versionRef.current = promptState.version;

  useEffect(() => {
    const updater = window.updater;
    if (!updater) return;
    let mounted = true;
    let receivedPromptState = false;

    const applyPromptState = (next: UpdatePromptState) => {
      if (
        openRef.current &&
        lastOpenSourceRef.current === "auto" &&
        (!next.shouldAutoOpen || versionRef.current !== next.version)
      ) {
        setOpen(false);
      }
      setPromptState(next);
    };

    const hasPromptStateChannel = typeof updater.onPromptState === "function";
    const cleanupPromptState = hasPromptStateChannel
      ? updater.onPromptState((state) => {
          receivedPromptState = true;
          applyPromptState(state);
        })
      : undefined;

    const cleanupDownloaded =
      !hasPromptStateChannel && typeof updater.onUpdateDownloaded === "function"
        ? updater.onUpdateDownloaded((info) => {
            // Fallback when talking to an older preload bridge or partial mock
            // that only exposes `onUpdateDownloaded`.
            receivedPromptState = true;
            applyPromptState({ version: info.version, shouldAutoOpen: true });
          })
        : undefined;

    if (typeof updater.getPromptState === "function") {
      void updater
        .getPromptState()
        .then((state) => {
          if (mounted && !receivedPromptState && state.version !== null) {
            applyPromptState(state);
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
            applyPromptState({ version: download.version, shouldAutoOpen: true });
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

  useEffect(() => {
    if (
      promptState.version === null ||
      !promptState.shouldAutoOpen ||
      open
    ) {
      return;
    }

    let timer: number | undefined;
    const schedule = (delayMs: number) => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        if (isQuietMoment()) {
          setLastOpenSource("auto");
          setOpen(true);
        } else {
          schedule(UPDATE_PROMPT_RETRY_MS);
        }
      }, delayMs);
    };

    const onVisibilityChange = () => {
      if (document.visibilityState === "visible") {
        schedule(UPDATE_PROMPT_SETTLE_MS);
      }
    };

    schedule(UPDATE_PROMPT_SETTLE_MS);
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => {
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibilityChange);
    };
  }, [promptState.version, promptState.shouldAutoOpen, open]);

  const closePrompt = useCallback(
    (forceDismiss: boolean) => {
      setOpen(false);
      if (
        promptState.version !== null &&
        (forceDismiss || promptState.shouldAutoOpen)
      ) {
        const version = promptState.version;
        setPromptState({ version, shouldAutoOpen: false });
        void window.updater?.dismissPrompt?.(version)?.catch(() => {
          // Already folded into the rail locally; ignore transient IPC errors.
        });
      }
    },
    [promptState.version, promptState.shouldAutoOpen],
  );

  const handleClose = useCallback(() => closePrompt(false), [closePrompt]);
  const handleLater = useCallback(() => closePrompt(true), [closePrompt]);

  const handleOpenChange = useCallback(
    (nextOpen: boolean) => {
      if (nextOpen) {
        setLastOpenSource("manual");
        setOpen(true);
      } else {
        closePrompt(false);
      }
    },
    [closePrompt],
  );

  return (
    <AnimatePresence initial={false}>
      {promptState.version !== null && (
        <UpdateRailEntry
          key="update-notification"
          version={promptState.version}
          open={open}
          lastOpenSource={lastOpenSource}
          isCompact={isCompact}
          prefersReducedMotion={prefersReducedMotion}
          onOpenChange={handleOpenChange}
          onClose={handleClose}
          onLater={handleLater}
        />
      )}
    </AnimatePresence>
  );
}
