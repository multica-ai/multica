"use client";

import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { createPortal } from "react-dom";
import { AnimatePresence, motion } from "motion/react";
import { toast } from "sonner";
import {
  ListTree,
  MessageSquareText,
  Search,
  X,
} from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { useActorName } from "@multica/core/workspace/hooks";
import { isDeletedComment } from "@multica/core/issues/comment-deletion";
import { isImeComposing } from "@multica/core/utils";
import { useCommentBodyFoldStore, useCommentDraftStore, type CommentDraftKey } from "@multica/core/issues/stores";
import type { TimelineEntry } from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { copyText } from "@multica/ui/lib/clipboard";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { ActorAvatar } from "../../common/actor-avatar";
import { ReadonlyContent } from "../../editor";
import { DocOutline, MIN_OUTLINE_HEADINGS, useDocOutline } from "../../docs/components/doc-outline";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { useInPageFind } from "../hooks/use-in-page-find";
import { estimateCommentMetrics } from "../utils/comment-body-metrics";
import { FindBar } from "./find-bar";
import { CommentMcpBadge } from "./comment-mcp-badge";
import type { AnnotationComposerSlot } from "./annotation-composer";
import { useCommentAnnotations } from "./use-comment-annotations";

const READER_HEADING_SELECTOR = "h1, h2, h3";

export interface CommentReaderModalProps {
  open: boolean;
  entry: TimelineEntry | null;
  issueId: string;
  draftKey: CommentDraftKey;
  currentUserId?: string;
  onClose: () => void;
  /** Close the reader and focus the thread's reply composer. */
  onFocusReply?: () => void;
  /** Close the reader and scroll/flash this comment in the timeline. */
  onLocate?: (commentId: string) => void;
  /** Called when the user selects an annotation in the draft list belonging to another comment. */
  onEditExternalAnnotation?: (annotationId: string) => void;
  /** Called before opening an annotation editor (e.g. expand folded resolved thread so ReplyInput mounts). */
  onEnsureReplyMounted?: () => void;
  /** Hands the active annotation composer slot up to ReplyInput for direct Cmd+Enter send & recipients. */
  onAnnotationComposerChange?: (composer: AnnotationComposerSlot | undefined) => void;
  /** Optional standalone attachments renderer so this file stays acyclic with comment-card.tsx. */
  renderAttachments?: (entry: TimelineEntry) => ReactNode;
}

export function CommentReaderModal({
  open,
  entry,
  issueId,
  draftKey,
  currentUserId,
  onClose,
  onFocusReply,
  onLocate,
  onEditExternalAnnotation,
  onEnsureReplyMounted,
  onAnnotationComposerChange,
  renderAttachments,
}: CommentReaderModalProps) {
  // Keep the last entry mounted while the exit animation plays (motion.md Overlays).
  const lastEntryRef = useRef<TimelineEntry | null>(entry);
  if (entry) lastEntryRef.current = entry;
  const activeEntry = entry ?? lastEntryRef.current;

  const reduceMotion = useReducedMotion();
  const { t } = useT("issues");
  const { t: tDocs } = useT("docs");
  const locale = useLocale();
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();

  const dialogRef = useRef<HTMLDivElement>(null);
  const scrollRef = useRef<HTMLDivElement>(null);
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  const attachScrollRef = useCallback((node: HTMLDivElement | null) => {
    scrollRef.current = node;
    setScrollEl(node);
  }, []);
  const outlineRootRef = useRef<HTMLDivElement>(null);

  const [copied, setCopied] = useState(false);
  const [annotationsPopoverOpen, setAnnotationsPopoverOpen] = useState(false);
  const [outlinePopoverOpen, setOutlinePopoverOpen] = useState(false);
  const skipFocusRestoreRef = useRef(false);
  const triggerElRef = useRef<HTMLElement | null>(null);

  // Inform page-level Cmd/Ctrl+F that the reader owns keyboard find while open.
  const setActiveReader = useCommentBodyFoldStore((s) => s.setActiveReader);
  const activeEntryId = open && activeEntry ? activeEntry.id : null;
  useEffect(() => {
    if (!activeEntryId) return;
    setActiveReader(activeEntryId);
    return () => {
      if (useCommentBodyFoldStore.getState().activeReaderCommentId === activeEntryId) {
        setActiveReader(null);
      }
    };
  }, [activeEntryId, setActiveReader]);

  // Capture trigger element on open, move focus into the reader so keyboard
  // scrolling (Space/PageDown/Arrows) and Tab act on the overlay, and restore
  // focus on normal close.
  useEffect(() => {
    if (open) {
      skipFocusRestoreRef.current = false;
      triggerElRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
      const focusTarget = () => {
        const target = scrollRef.current ?? dialogRef.current;
        if (target?.isConnected && !dialogRef.current?.contains(document.activeElement)) {
          target.focus({ preventScroll: true });
        }
      };
      focusTarget();
      const raf = requestAnimationFrame(focusTarget);
      return () => cancelAnimationFrame(raf);
    }
    setAnnotationsPopoverOpen(false);
    setOutlinePopoverOpen(false);
    if (!skipFocusRestoreRef.current && triggerElRef.current?.isConnected) {
      triggerElRef.current.focus({ preventScroll: true });
    }
    triggerElRef.current = null;
    return undefined;
  }, [open]);

  const deleted = activeEntry ? isDeletedComment(activeEntry) : false;
  const content = activeEntry?.content ?? "";
  const actorName = activeEntry
    ? activeEntry.actor_name || getActorName(activeEntry.actor_type, activeEntry.actor_id)
    : "";

  const metrics = useMemo(() => estimateCommentMetrics(content), [content]);
  const metaSummary = useMemo(() => {
    if (!activeEntry) return "";
    const parts: string[] = [timeAgo(activeEntry.created_at)];
    if (metrics.roundedCount > 0) {
      const formatted = new Intl.NumberFormat(locale).format(metrics.roundedCount);
      parts.push(
        metrics.isCjkDominant
          ? t(($) => $.comment.fold.approx_chars, { value: formatted })
          : t(($) => $.comment.fold.approx_words, { value: formatted }),
      );
      parts.push(t(($) => $.comment.reader.reading_minutes, { minutes: metrics.readingMinutes }));
    }
    return parts.join(" · ");
  }, [activeEntry, timeAgo, metrics, locale, t]);

  const sources = useMemo(
    () =>
      activeEntry && !deleted
        ? [{ id: activeEntry.id, name: actorName, revision: activeEntry.revision }]
        : [],
    [activeEntry, deleted, actorName],
  );

  const readerAnnotation = useCommentAnnotations({
    issueId,
    draftKey,
    sources,
    enabled: open && !!currentUserId && !deleted && !!activeEntry,
    onOpen: onEnsureReplyMounted,
    markerZIndex: 45,
  });

  const annotations = useCommentDraftStore((s) => s.getAnnotations(draftKey));

  // Hand the active annotation composer up to ReplyInput so Cmd+Enter direct
  // send, recipient chips, and run steering stay single-sourced. Keyed on the
  // composer's semantic state so parent re-renders never loop on object identity.
  const latestComposerRef = useRef(readerAnnotation.composer);
  latestComposerRef.current = readerAnnotation.composer;
  const composerSyncKey =
    open && readerAnnotation.composer
      ? `${readerAnnotation.composer.pending.id}\0${readerAnnotation.composer.pending.note}\0${annotations.length}\0${activeEntry?.revision ?? ""}`
      : "";
  useEffect(() => {
    if (!onAnnotationComposerChange) return;
    onAnnotationComposerChange(composerSyncKey ? latestComposerRef.current : undefined);
  }, [composerSyncKey, onAnnotationComposerChange]);
  useEffect(() => {
    if (!onAnnotationComposerChange) return;
    return () => {
      onAnnotationComposerChange(undefined);
    };
  }, [onAnnotationComposerChange]);

  const readerCardRef = readerAnnotation.cardRef;
  const attachContentRef = useCallback(
    (node: HTMLDivElement | null) => {
      outlineRootRef.current = node;
      readerCardRef(node);
    },
    [readerCardRef],
  );

  const outline = useDocOutline(
    outlineRootRef,
    scrollRef,
    activeEntry ? `${activeEntry.id}:${activeEntry.revision ?? 0}:${content.length}` : undefined,
    READER_HEADING_SELECTOR,
  );
  const showOutline = !deleted && outline.headings.length >= MIN_OUTLINE_HEADINGS;

  // Scoped in-reader Cmd/Ctrl+F find.
  const find = useInPageFind({
    container: scrollEl,
    contentKey: `${activeEntry?.id ?? ""}:${content.length}`,
    enabled: open && !deleted,
  });

  const closeFind = find.closeFind;
  useEffect(() => {
    if (!open) closeFind();
  }, [open, closeFind]);

  // Layered Escape handling: nested dialog (image lightbox) -> FindBar ->
  // annotation popup / menu / popover -> close reader.
  const hasActiveOverlayRef = useRef(readerAnnotation.hasActiveOverlay);
  hasActiveOverlayRef.current = readerAnnotation.hasActiveOverlay;
  const findOpenRef = useRef(find.open);
  findOpenRef.current = find.open;
  useEffect(() => {
    if (!open) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || isImeComposing(event) || event.defaultPrevented) return;
      // Yield to any dialog mounted above this reader (e.g. AttachmentPreviewModal).
      const dialogs = document.querySelectorAll('[role="dialog"]');
      if (dialogs.length > 0 && dialogs[dialogs.length - 1] !== dialogRef.current) return;
      if (event.target instanceof Element && event.target.closest('[role="menu"], [data-reply-annotation-overlay]')) {
        return;
      }
      if (findOpenRef.current) {
        event.preventDefault();
        closeFind();
        return;
      }
      if (hasActiveOverlayRef.current || annotationsPopoverOpen || outlinePopoverOpen) {
        return;
      }
      event.preventDefault();
      onClose();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [open, onClose, closeFind, annotationsPopoverOpen, outlinePopoverOpen]);

  const handleCopy = async () => {
    if (await copyText(content)) {
      setCopied(true);
      toast.success(t(($) => $.comment.copied_toast));
      window.setTimeout(() => setCopied(false), 2000);
    }
  };

  const handleGoToReply = () => {
    skipFocusRestoreRef.current = true;
    setAnnotationsPopoverOpen(false);
    onFocusReply?.();
  };

  const handleLocate = () => {
    if (!activeEntry) return;
    skipFocusRestoreRef.current = true;
    onLocate?.(activeEntry.id);
  };

  if (typeof document === "undefined") return null;

  return createPortal(
    <AnimatePresence>
      {open && activeEntry && (
        <motion.div
          key="comment-reader-backdrop"
          className="fixed inset-0 z-40 flex items-center justify-center bg-black/35 pt-[max(1.75rem,env(safe-area-inset-top))] pr-[max(1.75rem,env(safe-area-inset-right))] pb-[max(1.75rem,env(safe-area-inset-bottom))] pl-[max(1.75rem,env(safe-area-inset-left))] backdrop-blur-[3px] dark:bg-black/60 max-md:pt-[env(safe-area-inset-top)] max-md:pr-[env(safe-area-inset-right)] max-md:pb-[env(safe-area-inset-bottom)] max-md:pl-[env(safe-area-inset-left)]"
          initial={reduceMotion ? false : { opacity: 0 }}
          animate={{
            opacity: 1,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
          }}
          exit={{
            opacity: 0,
            transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
          }}
          onMouseDown={(e) => {
            if (e.target === e.currentTarget) onClose();
          }}
        >
          <motion.div
            ref={dialogRef}
            tabIndex={-1}
            role="dialog"
            aria-modal="true"
            aria-label={t(($) => $.comment.reader.dialog_label, { name: actorName })}
            data-comment-reader-modal={activeEntry.id}
            className="flex h-full max-h-[880px] w-full max-w-[1220px] flex-col overflow-hidden rounded-2xl border border-surface-border bg-page-canvas text-foreground shadow-floating outline-none max-md:h-full max-md:max-h-none max-md:max-w-none max-md:rounded-none max-md:border-0"
            initial={reduceMotion ? false : { opacity: 0, scale: 0.97 }}
            animate={{
              opacity: 1,
              scale: 1,
              transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT },
            }}
            exit={{
              opacity: 0,
              scale: 0.98,
              transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
            }}
          >
            {/* Top Bar */}
            <header
              data-find-ignore
              className="flex h-12 shrink-0 items-center gap-2.5 border-b border-border bg-surface pr-3 pl-4 max-md:pl-3"
            >
              <ActorAvatar
                actorType={activeEntry.actor_type}
                actorId={activeEntry.actor_id}
                name={activeEntry.actor_name}
                avatarUrl={activeEntry.actor_avatar_url}
                profileRequiresDirectoryEntry
                size="sm"
              />
              <span className="shrink-0 text-body font-medium">{actorName}</span>
              <CommentMcpBadge entry={activeEntry} currentUserId={currentUserId} />
              {metaSummary && (
                <span className="min-w-0 truncate text-caption text-muted-foreground max-sm:hidden">
                  {metaSummary}
                </span>
              )}

              <div className="ml-auto flex shrink-0 items-center gap-1">
                {annotations.length > 0 && currentUserId && (
                  <div className="mr-1 inline-flex h-7 items-center overflow-hidden rounded-md border border-brand/30 bg-brand/8 text-caption font-medium">
                    <Popover open={annotationsPopoverOpen} onOpenChange={setAnnotationsPopoverOpen}>
                      <PopoverTrigger
                        render={
                          <button
                            type="button"
                            className="inline-flex h-full cursor-pointer items-center gap-1.5 px-2.5 text-foreground transition-colors hover:bg-brand/12 focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
                          />
                        }
                      >
                        <span className="size-1.5 rounded-full bg-brand" aria-hidden />
                        <span>{t(($) => $.reply.annotations.count, { count: annotations.length })}</span>
                      </PopoverTrigger>
                      <PopoverContent
                        side="bottom"
                        align="end"
                        className="w-80 max-w-[calc(100vw-16px)]"
                        aria-label={t(($) => $.reply.annotations.count, { count: annotations.length })}
                      >
                        <div className="flex max-h-72 flex-col gap-2 overflow-y-auto">
                          {annotations.map((ann, index) => (
                            <div key={ann.id} className="flex items-start gap-1">
                              <span
                                aria-hidden="true"
                                className="mt-1 flex size-6 shrink-0 items-center justify-center rounded-md bg-muted text-caption tabular-nums"
                              >
                                {index + 1}
                              </span>
                              <button
                                type="button"
                                aria-label={t(($) => $.reply.annotations.edit, { number: index + 1 })}
                                className="min-w-0 flex-1 cursor-pointer rounded-sm p-1 text-left text-body hover:bg-accent focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                                onClick={() => {
                                  setAnnotationsPopoverOpen(false);
                                  if (ann.sourceCommentId === activeEntry.id) {
                                    readerAnnotation.editAnnotation(ann.id, true);
                                  } else {
                                    skipFocusRestoreRef.current = true;
                                    onEditExternalAnnotation?.(ann.id);
                                  }
                                }}
                              >
                                <blockquote className="max-h-24 overflow-y-auto border-l-2 border-border pl-2 break-words whitespace-pre-wrap text-muted-foreground">
                                  {ann.quote}
                                </blockquote>
                                {ann.note && (
                                  <p className="mt-1 break-words whitespace-pre-wrap">{ann.note}</p>
                                )}
                              </button>
                              <IconButton
                                variant="ghost"
                                size="icon-sm"
                                label={t(($) => $.reply.annotations.remove, { number: index + 1 })}
                                onClick={() =>
                                  useCommentDraftStore.getState().removeAnnotation(draftKey, ann.id)
                                }
                              >
                                <X />
                              </IconButton>
                            </div>
                          ))}
                        </div>
                      </PopoverContent>
                    </Popover>
                    {onFocusReply && (
                      <>
                        <span className="h-3.5 w-px bg-brand/25" aria-hidden />
                        <button
                          type="button"
                          onClick={handleGoToReply}
                          className="inline-flex h-full cursor-pointer items-center px-2.5 font-semibold text-brand transition-colors hover:bg-brand/12 focus-visible:outline-2 focus-visible:outline-solid focus-visible:-outline-offset-2 focus-visible:outline-ring"
                        >
                          {t(($) => $.comment.reader.go_to_reply)}
                        </button>
                      </>
                    )}
                  </div>
                )}

                {showOutline && (
                  <Popover open={outlinePopoverOpen} onOpenChange={setOutlinePopoverOpen}>
                    <PopoverTrigger
                      render={
                        <IconButton
                          variant="ghost"
                          size="icon-sm"
                          className="text-muted-foreground min-[1080px]:hidden"
                          label={tDocs(($) => $.outline)}
                        >
                          <ListTree />
                        </IconButton>
                      }
                    />
                    <PopoverContent side="bottom" align="end" className="w-64 p-2">
                      <div className="mb-1.5 px-2 text-micro font-medium text-muted-foreground">
                        {tDocs(($) => $.outline)}
                      </div>
                      <ul className="max-h-72 overflow-y-auto">
                        {outline.headings.map((heading, idx) => {
                          const minLevel = Math.min(...outline.headings.map((h) => h.level));
                          return (
                            <li key={`${idx}:${heading.text}`}>
                              <button
                                type="button"
                                onClick={() => {
                                  setOutlinePopoverOpen(false);
                                  outline.scrollTo(heading);
                                }}
                                className="block w-full cursor-pointer truncate rounded-md py-1.5 pr-2 text-left text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground"
                                style={{ paddingLeft: 8 + (heading.level - minLevel) * 12 }}
                              >
                                {heading.text}
                              </button>
                            </li>
                          );
                        })}
                      </ul>
                    </PopoverContent>
                  </Popover>
                )}

                {!deleted && (
                  <>
                    <IconButton
                      variant="ghost"
                      size="icon-sm"
                      className={cn("text-muted-foreground", find.open && "bg-surface-selected text-foreground")}
                      label={t(($) => $.comment.reader.find_action)}
                      onClick={() => (find.open ? find.closeFind() : find.openFind())}
                    >
                      <Search />
                    </IconButton>
                    <IconButton
                      variant="ghost"
                      size="icon-sm"
                      className="text-muted-foreground"
                      label={t(($) => $.comment.copy_action)}
                      onClick={handleCopy}
                    >
                      <CopyCheckIcon copied={copied} />
                    </IconButton>
                  </>
                )}

                {onLocate && (
                  <IconButton
                    variant="ghost"
                    size="icon-sm"
                    className="text-muted-foreground"
                    label={t(($) => $.comment.reader.locate_action)}
                    onClick={handleLocate}
                  >
                    <MessageSquareText />
                  </IconButton>
                )}

                <span className="mx-1 h-4 w-px bg-border" aria-hidden />

                <IconButton
                  variant="ghost"
                  size="icon-sm"
                  className="text-muted-foreground"
                  label={t(($) => $.comment.reader.close_action)}
                  onClick={onClose}
                >
                  <X />
                </IconButton>
              </div>
            </header>

            {/* Body: Optional Left Outline + Centered Reading Column */}
            <div className="relative flex min-h-0 flex-1 overflow-hidden">
              {showOutline && (
                <aside
                  data-find-ignore
                  className="hidden w-56 shrink-0 overflow-y-auto py-7 pr-4 pl-6 min-[1080px]:block"
                >
                  <div className="mb-2.5 pl-3 text-micro font-medium text-muted-foreground">
                    {tDocs(($) => $.outline)}
                  </div>
                  <DocOutline
                    headings={outline.headings}
                    scrollRef={scrollRef}
                    onSelect={outline.scrollTo}
                    className="static max-h-none"
                  />
                </aside>
              )}

              <div className="relative flex min-w-0 flex-1 flex-col overflow-hidden">
                <AnimatePresence>
                  {find.open && (
                    <FindBar find={find} className="absolute top-3 right-6 z-20" />
                  )}
                </AnimatePresence>

                <div
                  ref={attachScrollRef}
                  tabIndex={-1}
                  className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-12 pt-7 pb-14 outline-none max-md:px-4 max-md:pt-5 max-md:pb-10"
                >
                  {deleted ? (
                    <div className="mx-auto flex max-w-md flex-col items-center justify-center gap-3 py-20 text-center">
                      <p className="text-body text-muted-foreground">
                        {t(($) => $.comment.deleted_placeholder)}
                      </p>
                      <Button variant="outline" size="sm" onClick={onClose}>
                        {t(($) => $.comment.reader.close_action)}
                      </Button>
                    </div>
                  ) : (
                    <div
                      ref={attachContentRef}
                      {...readerAnnotation.captureProps}
                      className="mx-auto w-full max-w-[710px]"
                    >
                      <div
                        tabIndex={currentUserId ? 0 : undefined}
                        role="group"
                        aria-label={t(($) => $.reply.annotations.source_label, { name: actorName })}
                        data-comment-content={activeEntry.id}
                        className="text-body leading-relaxed text-foreground outline-none"
                      >
                        <ReadonlyContent content={content} attachments={activeEntry.attachments} />
                      </div>
                      {renderAttachments && (
                        <div className="mt-4">{renderAttachments(activeEntry)}</div>
                      )}
                      {readerAnnotation.popup}
                      {!onAnnotationComposerChange && readerAnnotation.composer?.render()}
                    </div>
                  )}
                </div>
              </div>
            </div>
          </motion.div>
        </motion.div>
      )}
    </AnimatePresence>,
    document.body,
  );
}
