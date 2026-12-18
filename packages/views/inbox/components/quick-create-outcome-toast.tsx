"use client";

// Bottom-right reminder when an agent finishes (or fails) a "create with
// agent" request. The inbox row and the desktop notification already exist;
// this covers the user who is looking at the app when it lands.

import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type MouseEvent } from "react";
import { toast } from "sonner";
import { useQueryClient } from "@tanstack/react-query";
import { useWSEvent } from "@multica/core/realtime";
import { api } from "@multica/core/api";
import { inboxKeys } from "@multica/core/inbox/queries";
import { paths, issueRouteRef, useCurrentWorkspace } from "@multica/core/paths";
import type { InboxItem } from "@multica/core/types";
import { CircleAlert, CircleCheck, TriangleAlert, X } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useAppForeground } from "../../common/use-app-foreground";
import { useT } from "../../i18n";
import { useNavigation } from "../../navigation";
import { getInboxDisplayTitle } from "./inbox-display";
import { inboxTabHref } from "./inbox-view";

/**
 * How long the reminder stays. The clock stops while it is hovered, while the
 * page is hidden, and while sonner keeps it off screen (it shows 3 at a time).
 */
export const QUICK_CREATE_TOAST_MS = 15_000;

type Tone = "done" | "failed" | "unconfirmed";

const TONE: Record<Tone, { icon: typeof CircleCheck; color: string }> = {
  done: { icon: CircleCheck, color: "text-success" },
  failed: { icon: CircleAlert, color: "text-destructive" },
  unconfirmed: { icon: TriangleAlert, color: "text-warning" },
};

function toneOf(type: InboxItem["type"]): Tone | null {
  if (type === "quick_create_done") return "done";
  if (type === "quick_create_failed") return "failed";
  if (type === "quick_create_unconfirmed") return "unconfirmed";
  return null;
}

export interface QuickCreateToastProps {
  tone: Tone;
  heading: string;
  subject: string;
  actionLabel: string;
  dismissLabel: string;
  durationMs?: number;
  onOpen: () => void;
  onDismiss: () => void;
}

// Rendered under <Toaster />, outside the app's providers: no context hooks,
// every string arrives translated and navigation arrives as a callback.
export function QuickCreateToast({
  tone,
  heading,
  subject,
  actionLabel,
  dismissLabel,
  durationMs = QUICK_CREATE_TOAST_MS,
  onOpen,
  onDismiss,
}: QuickCreateToastProps) {
  const { icon: Icon, color } = TONE[tone];
  const rectRef = useRef<SVGRectElement>(null);
  const [hovered, setHovered] = useState(false);
  const [hidden, setHidden] = useState(
    () => typeof document !== "undefined" && document.visibilityState === "hidden",
  );
  // Sonner mounts every toast but only shows the newest few; the rest wait
  // with data-visible="false" and must not spend their 15 seconds unseen.
  const rootRef = useRef<HTMLDivElement>(null);
  const [offstage, setOffstage] = useState(false);
  const paused = hovered || hidden || offstage;
  const pausedRef = useRef(paused);
  pausedRef.current = paused;
  const animRef = useRef<Animation | null>(null);
  const dismissRef = useRef(onDismiss);
  dismissRef.current = onDismiss;

  useEffect(() => {
    const onVisibility = () => setHidden(document.visibilityState === "hidden");
    document.addEventListener("visibilitychange", onVisibility);
    return () => document.removeEventListener("visibilitychange", onVisibility);
  }, []);

  useEffect(() => {
    const slot = rootRef.current?.closest("[data-sonner-toast]");
    if (!slot || typeof MutationObserver === "undefined") return;
    const read = () => setOffstage(slot.getAttribute("data-visible") === "false");
    read();
    const observer = new MutationObserver(read);
    observer.observe(slot, { attributes: true, attributeFilter: ["data-visible"] });
    return () => observer.disconnect();
  }, []);

  // The border drains over `durationMs`; the toast closes when it is empty,
  // so what the user sees and when it leaves cannot drift apart.
  useEffect(() => {
    const rect = rectRef.current;
    if (!rect || typeof rect.animate !== "function") {
      // No Web Animations API (tests, very old engines): plain timer.
      const timer = window.setTimeout(() => dismissRef.current(), durationMs);
      return () => window.clearTimeout(timer);
    }
    const anim = rect.animate(
      [{ strokeDashoffset: 0 }, { strokeDashoffset: 100 }],
      { duration: durationMs, easing: "linear", fill: "forwards" },
    );
    if (pausedRef.current) anim.pause();
    animRef.current = anim;
    anim.onfinish = () => dismissRef.current();
    return () => {
      anim.onfinish = null;
      anim.cancel();
      animRef.current = null;
    };
  }, [durationMs]);

  useEffect(() => {
    const anim = animRef.current;
    if (!anim) return;
    if (paused) anim.pause();
    else if (anim.playState === "paused") anim.play();
  }, [paused]);

  const open = (e: MouseEvent | KeyboardEvent) => {
    e.stopPropagation();
    onOpen();
  };

  return (
    <div
      ref={rootRef}
      role="link"
      tabIndex={0}
      data-testid="quick-create-toast"
      data-paused={paused ? "true" : "false"}
      onClick={open}
      onKeyDown={(e) => {
        // Keys pressed on the inner buttons bubble here; only the toast
        // itself, when focused, opens on Enter / Space.
        if (e.target !== e.currentTarget) return;
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          open(e);
        }
      }}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      className="relative w-[360px] cursor-pointer overflow-hidden rounded-lg border bg-popover p-4 text-popover-foreground shadow-floating outline-none hover:bg-accent/40 focus-visible:ring-2 focus-visible:ring-ring"
    >
      <svg
        aria-hidden
        className={cn("pointer-events-none absolute inset-0 size-full", color)}
      >
        <rect
          ref={rectRef}
          x="1"
          y="1"
          rx="7"
          pathLength={100}
          strokeDasharray="100"
          strokeDashoffset="0"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          style={{ width: "calc(100% - 2px)", height: "calc(100% - 2px)" }}
        />
      </svg>
      <div className="flex items-start gap-2">
        <Icon className={cn("mt-0.5 size-4 shrink-0", color)} />
        <span className="min-w-0 flex-1 line-clamp-2 break-words text-body font-medium">{heading}</span>
        <button
          type="button"
          aria-label={dismissLabel}
          className="-m-1 rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground"
          onClick={(e) => {
            e.stopPropagation();
            onDismiss();
          }}
        >
          <X className="size-3.5" />
        </button>
      </div>
      {subject && (
        <div className="ml-6 mt-1 line-clamp-2 break-words text-body text-muted-foreground">{subject}</div>
      )}
      <button
        type="button"
        className="ml-6 mt-2 text-body text-primary hover:underline"
        onClick={open}
      >
        {actionLabel}
      </button>
    </div>
  );
}

/**
 * Listens for quick-create outcomes addressed to this user and shows the
 * reminder. Mounted once per app shell; renders nothing itself.
 *
 * Only for the workspace on screen (other workspaces keep their inbox row),
 * and only while the app is in front: in the background the existing system
 * notification already covers it, so a toast would say it twice.
 */
export function QuickCreateOutcomeToasts() {
  const { t } = useT("inbox");
  const qc = useQueryClient();
  const navigation = useNavigation();
  const current = useCurrentWorkspace();
  const foreground = useAppForeground();
  const deps = useRef({ t, navigation, current, foreground });
  deps.current = { t, navigation, current, foreground };

  const onInboxNew = useCallback(
    (payload: unknown) => {
      const item = (payload as { item?: InboxItem } | null)?.item;
      if (!item) return;
      const tone = toneOf(item.type);
      if (!tone) return;
      const { t: tr, navigation: nav, current: ws, foreground: inFront } = deps.current;
      if (!ws || ws.id !== item.workspace_id || !inFront) return;

      const p = paths.workspace(ws.slug);
      const identifier = item.issue_identifier || item.details?.identifier || "";
      const href =
        tone === "done" && item.issue_id
          ? p.issueDetail(issueRouteRef({ id: item.issue_id, identifier }))
          : inboxTabHref(p, "inbox", item.issue_id ?? item.id);
      const subject = getInboxDisplayTitle(item);
      const heading =
        tone === "done"
          ? tr(($) => $.quick_create_toast.created, { identifier, title: subject })
          : tone === "failed"
            ? tr(($) => $.quick_create_toast.failed)
            : tr(($) => $.quick_create_toast.unconfirmed);
      const actionLabel =
        tone === "done"
          ? tr(($) => $.quick_create_toast.open_issue)
          : tone === "failed"
            ? tr(($) => $.quick_create_toast.view_reason)
            : tr(($) => $.quick_create_toast.view_details);
      const markRead = () => {
        void api
          .markInboxRead(item.id)
          .then(() => {
            void qc.invalidateQueries({ queryKey: inboxKeys.all(item.workspace_id) });
            void qc.invalidateQueries({ queryKey: inboxKeys.unreadSummary() });
          })
          .catch(() => {
            // The row stays unread; the inbox still shows it.
          });
      };
      // One toast per notification: several requests finishing close together
      // stack instead of replacing each other.
      const toastId = `quick-create:${item.id}`;
      toast.custom(
        () => (
          <QuickCreateToast
            tone={tone}
            heading={heading}
            subject={tone === "done" ? "" : subject}
            actionLabel={actionLabel}
            dismissLabel={tr(($) => $.quick_create_toast.dismiss)}
            onOpen={() => {
              nav.push(href);
              markRead();
              toast.dismiss(toastId);
            }}
            onDismiss={() => toast.dismiss(toastId)}
          />
        ),
        // The toast times itself (see QuickCreateToast), so sonner must not.
        { id: toastId, duration: Number.POSITIVE_INFINITY, unstyled: true },
      );
    },
    [qc],
  );

  useWSEvent("inbox:new", onInboxNew);
  return null;
}
