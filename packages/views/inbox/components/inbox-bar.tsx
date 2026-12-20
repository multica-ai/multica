"use client";

import type { ComponentProps, ReactNode } from "react";
import { motion } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { Archive, ArchiveRestore, CheckCircle2 } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { ShortcutActionId } from "@multica/core/shortcuts";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";

/**
 * The notification actions in the header of an issue (or plain notification)
 * the Inbox page has open: the one place its notification lives, whatever
 * state that is in. Open, it offers Snooze and Archive. Settled (archived,
 * snoozed), it says so, with the way back and the way on, in the same slot.
 *
 * It sits inline in the page header (`@container/issue-header`) rather than
 * floating over the timeline, so it never covers content or crowds the
 * composer. Shortcuts live in tooltips rather than on button faces, matching
 * the rest of the header.
 */
export function InboxBar({ settled = false, children }: { settled?: boolean; children: ReactNode }) {
  const reduceMotion = useReducedMotion();
  return (
    <motion.div
      key={settled ? "settled" : "open"}
      role={settled ? "status" : "toolbar"}
      data-inbox-bar={settled ? "settled" : "open"}
      initial={reduceMotion ? false : { opacity: 0 }}
      animate={{ opacity: 1 }}
      transition={{ duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
      className="flex min-w-0 items-center gap-1"
    >
      {children}
    </motion.div>
  );
}

/** The open notification's header actions (Snooze, Archive). */
export function InboxOpenBar({ children }: { children: ReactNode }) {
  return <InboxBar>{children}</InboxBar>;
}

/**
 * What happened to a settled notification, in a word; `hint` says the rest on
 * hover, and to a screen reader with the word. A narrow header keeps only the
 * icon, so without a hint the tooltip carries the word itself.
 */
export function InboxBarStatus({ icon, label, hint }: { icon: ReactNode; label: ReactNode; hint?: ReactNode }) {
  const status = (
    <span className="flex min-w-0 items-center gap-1.5 px-1.5 text-caption text-muted-foreground">
      <span aria-hidden className="flex shrink-0 [&_svg]:size-3.5">
        {icon}
      </span>
      <span className="min-w-0 truncate @max-[46rem]/issue-header:sr-only">{label}</span>
      {hint && <span className="sr-only">{hint}</span>}
    </span>
  );
  return (
    <TooltipHint label={hint ?? label} side="bottom">
      {status}
    </TooltipHint>
  );
}

/**
 * A notification action in the header, with its shortcut in the tooltip.
 * Secondary actions drop their label as the header narrows; the primary filled
 * action keeps its label down to compact phone widths.
 */
export function InboxBarButton({
  icon,
  label,
  tooltipLabel,
  shortcut,
  iconOnly = false,
  variant = "ghost",
  className,
  ...props
}: Omit<ComponentProps<typeof Button>, "children"> & {
  icon: ReactNode;
  label: string;
  /** Optional longer tooltip text when the button face uses a compact label. */
  tooltipLabel?: string;
  shortcut?: ShortcutActionId;
  /** Render as a compact icon button (label moves exclusively to tooltip + aria-label). */
  iconOnly?: boolean;
}) {
  const collapseLabelClass =
    variant === "default" ? "@max-[28rem]/issue-header:hidden" : "@max-[36rem]/issue-header:hidden";
  return (
    <TooltipHint label={tooltipLabel ?? label} shortcut={shortcut && <ActionShortcutKeycaps action={shortcut} />} side="bottom">
      <Button
        variant={variant}
        size={iconOnly ? "icon-sm" : "sm"}
        aria-label={tooltipLabel ?? label}
        className={cn("shrink-0", variant === "ghost" && "text-muted-foreground", className)}
        {...props}
      >
        {icon}
        {!iconOnly && <span className={collapseLabelClass}>{label}</span>}
      </Button>
    </TooltipHint>
  );
}

/** Finishes the issue and archives its notification in one step. */
export function InboxMarkDoneButton({ onClick }: { onClick: () => void }) {
  const { t } = useT("inbox");
  return (
    <InboxBarButton
      icon={<CheckCircle2 className="text-success" />}
      label={t(($) => $.detail.mark_done)}
      tooltipLabel={t(($) => $.context_menu.mark_done_archive)}
      shortcut="markDoneArchiveInboxItem"
      variant="outline"
      onClick={onClick}
    />
  );
}

/** Archiving is how an open notification is done with, so it leads. */
export function InboxArchiveButton({ onClick }: { onClick: () => void }) {
  const { t } = useT("inbox");
  return (
    <InboxBarButton
      icon={<Archive />}
      label={t(($) => $.context_menu.archive)}
      shortcut="archiveInboxItem"
      variant="default"
      onClick={onClick}
    />
  );
}

/** An archived notification's header action: the way back into the Inbox. */
export function InboxArchivedBar({ onRestore }: { onRestore: () => void }) {
  const { t } = useT("inbox");
  return (
    <InboxBar settled>
      <span className="sr-only">{t(($) => $.kept.archived)}</span>
      <InboxBarButton
        icon={<ArchiveRestore />}
        label={t(($) => $.detail.restore)}
        shortcut="archiveInboxItem"
        variant="default"
        onClick={onRestore}
      />
    </InboxBar>
  );
}
