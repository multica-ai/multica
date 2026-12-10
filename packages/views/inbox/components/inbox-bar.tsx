"use client";

import { useId, type ComponentProps, type ReactNode } from "react";
import { LayoutGroup, motion, useIsPresent } from "motion/react";
import { useReducedMotion } from "@multica/core/appearance";
import { Archive, ArchiveRestore } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION, UI_SPRING_GENTLE } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import type { ShortcutActionId } from "@multica/core/shortcuts";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { useT } from "../../i18n";

export function InboxBarFooter({ className, children }: { className: string; children: ReactNode }) {
  const layoutId = useId();
  const reduceMotion = useReducedMotion();
  const isPresent = useIsPresent();

  return (
    <LayoutGroup id={layoutId}>
      <motion.div
        className={className}
        inert={!isPresent || undefined}
        exit={
          reduceMotion
            ? { opacity: 0, transition: { duration: 0 } }
            : { opacity: 0, y: 6, transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }
        }
      >
        <div className="flex justify-center px-3 py-2 empty:hidden max-md:pe-chat-launcher">
          {children}
        </div>
      </motion.div>
    </LayoutGroup>
  );
}

/**
 * The footer toolbar for an issue the Inbox page has open: the one place its
 * notification lives, whatever state that is in. Open, it offers what resolves
 * it, the issue's own actions first, then the notification's. Settled
 * (archived, snoozed), it says so, with the way back and the way on, in the
 * same place.
 *
 * Its host is the `@container/inbox-bar`, so labels give way by the room
 * the group actually has: the issue's values and
 * the notification's keycaps first, then the notification's names. The
 * tooltips keep both.
 */
export function InboxBar({ settled = false, children }: { settled?: boolean; children: ReactNode }) {
  const reduceMotion = useReducedMotion();
  return (
    <motion.div
      role={settled ? "status" : "toolbar"}
      data-inbox-bar={settled ? "settled" : "open"}
      layoutId={reduceMotion ? undefined : "inbox-bar-pill"}
      layout={reduceMotion ? false : "size"}
      initial={reduceMotion ? false : { opacity: 0, y: 8 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{
        duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast,
        ease: UI_EASE_OUT,
        layout: reduceMotion ? { duration: 0 } : UI_SPRING_GENTLE,
      }}
      className="pointer-events-auto flex min-w-0 max-w-full items-center rounded-lg border bg-background px-2 py-1.5 shadow-floating"
    >
      <motion.div
        key={settled ? "settled" : "open"}
        layout={reduceMotion ? false : "position"}
        initial={reduceMotion ? false : { opacity: 0 }}
        animate={{ opacity: 1 }}
        transition={{ duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
        className="flex min-w-0 items-center gap-1"
      >
        {children}
      </motion.div>
    </motion.div>
  );
}

/**
 * A group turned off in Settings stays mounted but unseen and unreachable by
 * pointer or screen reader: its shortcuts (E, H, ⇧E, Z) still answer, and the
 * menus they open still rise from where it would be.
 */
export function InboxBarVisibility({ hidden, children }: { hidden: boolean; children: ReactNode }) {
  return hidden ? <div className="invisible">{children}</div> : children;
}

/**
 * The open notification's group: the issue's actions, then the notification's
 * own (`children`), its filled action followed only by `…`.
 */
export function InboxOpenBar({
  issueActions,
  children,
}: {
  /** Left out where the viewer cannot change the issue. */
  issueActions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <InboxBar>
      {issueActions}
      {issueActions && <InboxBarSeparator />}
      {children}
    </InboxBar>
  );
}

/**
 * What happened to a settled notification, in a word; `hint` says the rest on
 * hover, and to a screen reader with the word. A narrow group keeps only the
 * icon, so without a hint the tooltip carries the word itself.
 */
export function InboxBarStatus({ icon, label, hint }: { icon: ReactNode; label: ReactNode; hint?: ReactNode }) {
  const status = (
    <span className="flex min-w-0 items-center gap-1.5 px-1.5 text-caption text-muted-foreground">
      <span aria-hidden className="flex shrink-0 [&_svg]:size-3.5">
        {icon}
      </span>
      <span className="min-w-0 truncate @max-[32rem]/inbox-bar:sr-only">{label}</span>
      {hint && <span className="sr-only">{hint}</span>}
    </span>
  );
  return (
    <TooltipHint label={hint ?? label} side="top">
      {status}
    </TooltipHint>
  );
}

export function InboxBarSeparator() {
  return <span aria-hidden className="mx-1 h-4 w-px shrink-0 bg-border" />;
}

/**
 * A notification action in the group, named, with its shortcut beside it. A
 * narrow group drops the shortcut, then the name; the tooltip keeps both.
 */
export function InboxBarButton({
  icon,
  label,
  shortcut,
  variant = "ghost",
  className,
  ...props
}: Omit<ComponentProps<typeof Button>, "children"> & {
  icon: ReactNode;
  label: string;
  shortcut?: ShortcutActionId;
}) {
  return (
    <TooltipHint label={label} shortcut={shortcut && <ActionShortcutKeycaps action={shortcut} />} side="top">
      <Button
        variant={variant}
        size="sm"
        aria-label={label}
        className={cn("shrink-0", variant === "ghost" && "text-muted-foreground", className)}
        {...props}
      >
        {icon}
        <span className="@max-[32rem]/inbox-bar:hidden">{label}</span>
        {shortcut && <InboxBarKeycaps action={shortcut} />}
      </Button>
    </TooltipHint>
  );
}

/** A shortcut beside its action's name, the first thing a narrow group drops. */
export function InboxBarKeycaps({ action }: { action: ShortcutActionId }) {
  return (
    <span className="flex @max-[40rem]/inbox-bar:hidden">
      <ActionShortcutKeycaps action={action} />
    </span>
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

/**
 * An archived notification's group: the way back into the Inbox, which says
 * where it is on its own, then `more` last, as in every state of the group.
 */
export function InboxArchivedBar({ onRestore, more }: { onRestore: () => void; more?: ReactNode }) {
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
      {more}
    </InboxBar>
  );
}
