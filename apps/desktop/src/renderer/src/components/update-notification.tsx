import { useEffect, useState } from "react";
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
import { ArrowDownToLine, RefreshCw } from "@multica/ui/icons";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
} from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "@multica/views/i18n";
import { RAIL_ICON_BUTTON_CLASS } from "@multica/views/layout";

// Downloads run silently in the background (main process has
// autoDownload=true). The rail entry appears quietly once the package is
// downloaded and waiting for a restart, expanding into a right-anchored
// popover on click so it never obstructs page content, toasts, or chat.
function changelogUrl(version: string): string {
  return `https://multica.ai/changelog#release-${version.replace(/\./g, "-")}`;
}

function UpdateRailEntry({
  version,
  prefersReducedMotion,
}: {
  version: string;
  prefersReducedMotion: boolean;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();
  const [open, setOpen] = useState(false);
  const label = t(($) => $.desktop.updates.banner_title);

  return (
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
      className={cn("flex items-center justify-center", !isPresent && "pointer-events-none")}
    >
      <Popover open={open} onOpenChange={setOpen}>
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
          data-slot="update-notification"
          className="w-72 p-3.5"
        >
          <div className="flex items-start gap-2.5">
            <div className="mt-0.5 shrink-0 rounded-md bg-success/10 p-1.5">
              <RefreshCw aria-hidden="true" className="size-4 text-success" />
            </div>
            <div className="min-w-0 flex-1">
              <PopoverTitle className="text-body font-medium">
                {label}
              </PopoverTitle>
              <PopoverDescription className="mt-0.5 text-caption">
                {t(($) => $.desktop.updates.banner_body, { version })}
              </PopoverDescription>
              <div className="mt-3 flex items-center gap-1.5">
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() =>
                    window.desktopAPI.openExternal(changelogUrl(version))
                  }
                >
                  {t(($) => $.desktop.updates.banner_changelog)}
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
          </div>
        </PopoverContent>
      </Popover>
    </motion.div>
  );
}

export function UpdateNotification() {
  const prefersReducedMotion = useReducedMotion();
  const [readyVersion, setReadyVersion] = useState<string | null>(null);

  useEffect(() => {
    const updater = window.updater;
    if (!updater) return;
    let mounted = true;
    let receivedEvent = false;
    const cleanup = updater.onUpdateDownloaded?.((info) => {
      receivedEvent = true;
      setReadyVersion(info.version);
    });
    void updater
      .getDownloadState?.()
      .then((download) => {
        if (mounted && !receivedEvent && download.status === "downloaded") {
          setReadyVersion(download.version);
        }
      })
      .catch(() => {
        // Ignore IPC errors — future onUpdateDownloaded events still arrive.
      });
    return () => {
      mounted = false;
      cleanup?.();
    };
  }, []);

  return (
    <AnimatePresence initial={false}>
      {readyVersion !== null && (
        <UpdateRailEntry
          key="update-notification"
          version={readyVersion}
          prefersReducedMotion={prefersReducedMotion}
        />
      )}
    </AnimatePresence>
  );
}
