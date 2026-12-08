import { useEffect, useState } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { Button } from "@multica/ui/components/ui/button";
import { RefreshCw, X } from "@multica/ui/icons";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_MOTION_DURATION,
} from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "@multica/views/i18n";

// Downloads run silently in the background (main process has
// autoDownload=true). The renderer only renders UI once the package is fully
// downloaded and waiting for a restart.
type UpdateState =
  | { status: "idle" }
  | { status: "ready"; version: string };

function changelogUrl(version: string): string {
  return `https://multica.ai/changelog#release-${version.replace(/\./g, "-")}`;
}

function UpdateNotificationCard({
  version,
  prefersReducedMotion,
  onDismiss,
}: {
  version: string;
  prefersReducedMotion: boolean;
  onDismiss: () => void;
}) {
  const { t } = useT("settings");
  const isPresent = useIsPresent();

  return (
    <motion.section
      role="status"
      aria-live="polite"
      data-slot="update-notification"
      inert={!isPresent}
      initial={prefersReducedMotion ? false : { opacity: 0, y: 8 }}
      animate={{
        opacity: 1,
        y: 0,
        transition: {
          duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.fast,
          ease: UI_EASE_OUT,
        },
      }}
      exit={{
        opacity: 0,
        y: prefersReducedMotion ? 0 : 6,
        transition: {
          duration: prefersReducedMotion ? 0 : UI_MOTION_DURATION.micro,
          ease: UI_EASE_IN,
        },
      }}
      // Anchored bottom-left clear of AppRail (56px) and AppBottomBar (32px) so
      // it never collides with bottom-right Sonner toasts or FloatingChat.
      className={cn(
        "fixed bottom-4 left-4 z-40 w-80 max-w-[calc(100vw-2rem)] rounded-card bg-surface-raised p-4 text-popover-foreground shadow-[var(--floating-shadow)] ring-1 ring-floating-border md:bottom-10 md:left-16",
        !isPresent && "pointer-events-none",
      )}
    >
      <Button
        variant="ghost"
        size="icon-xs"
        onClick={onDismiss}
        className="absolute top-2 right-2 text-muted-foreground"
        aria-label={t(($) => $.desktop.updates.banner_dismiss)}
      >
        <X aria-hidden="true" />
      </Button>

      <div className="flex items-start gap-3">
        <div className="mt-0.5 rounded-md bg-success/10 p-1.5">
          <RefreshCw aria-hidden="true" className="size-4 text-success" />
        </div>
        <div className="min-w-0 flex-1 pr-4">
          <p className="text-body font-medium">
            {t(($) => $.desktop.updates.banner_title)}
          </p>
          <p className="mt-0.5 text-caption text-muted-foreground">
            {t(($) => $.desktop.updates.banner_body, { version })}
          </p>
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
    </motion.section>
  );
}

export function UpdateNotification() {
  const prefersReducedMotion = useReducedMotion();
  const [state, setState] = useState<UpdateState>({ status: "idle" });
  const [dismissed, setDismissed] = useState(false);

  useEffect(() => {
    const cleanup = window.updater.onUpdateDownloaded((info) => {
      setState({ status: "ready", version: info.version });
      setDismissed(false);
    });
    return cleanup;
  }, []);

  const visible = state.status === "ready" && !dismissed;

  return (
    <AnimatePresence>
      {visible && (
        <UpdateNotificationCard
          key="update-notification"
          version={state.version}
          prefersReducedMotion={prefersReducedMotion}
          onDismiss={() => setDismissed(true)}
        />
      )}
    </AnimatePresence>
  );
}
