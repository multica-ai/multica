"use client";
import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { AnimatePresence, motion } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { toast } from "sonner";
import { useReducedMotion } from "@multica/core/appearance";
import { usePresenceClip } from "@multica/ui/hooks/use-presence-clip";
import { Check, CheckCircle2, MessageSquare, RotateCcw, Trash2, X } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { SubmitButton } from "@multica/ui/components/common/submit-button";
import {
  UI_EASE_IN,
  UI_EASE_OUT,
  UI_INDICATOR_SPRING,
  UI_MOTION_DURATION,
  UI_SPRING_GENTLE,
} from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { clientErrorMessage } from "@multica/core/api";
import { useAuthStore } from "@multica/core/auth";
import {
  docTaskRunsOptions,
  useCreateDocComment,
  useDeleteDocComment,
  useSetDocCommentResolved,
} from "@multica/core/docs";
import { useWorkspaceId } from "@multica/core/hooks";
import type { DocComment, DocTaskRun } from "@multica/core/types";
import { useActorName } from "@multica/core/workspace/hooks";
import { ContentEditor, ReadonlyContent, type ContentEditorRef } from "../../editor";
import { ActorAvatar } from "../../common/actor-avatar";
import { ActionShortcutKeycaps } from "../../common/shortcut-keycaps";
import { QUIET_SEND_CLASS } from "../../issues/components/composer-frame";
import { useT, useTimeAgo } from "../../i18n";
import type { DocAnchor } from "./doc-comment-anchors";
import { DocThreadRun, docThreadRuns } from "./doc-thread-runs";

export interface DocThread {
  root: DocComment;
  replies: DocComment[];
}

/** Discussions in creation order, each with its replies in order. */
export function groupDocThreads(comments: readonly DocComment[]): DocThread[] {
  const threads = new Map<string, DocThread>();
  for (const c of comments) if (!c.parentId) threads.set(c.id, { root: c, replies: [] });
  for (const c of comments) if (c.parentId) threads.get(c.parentId)?.replies.push(c);
  return [...threads.values()];
}

const HEIGHT_INITIAL = { opacity: 0, height: 0 };
const HEIGHT_OPEN = { opacity: 1, height: "auto" };
const HEIGHT_EXIT_QUOTE = {
  opacity: 0,
  height: 0,
  transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN },
};
const HEIGHT_EXIT_REVEAL = { opacity: 0, height: 0 };
const HEIGHT_EXIT_THREAD = {
  opacity: 0,
  height: 0,
  transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_IN },
};

function DraftQuoteBar({
  quote,
  reduceMotion,
  onClear,
}: {
  quote: string;
  reduceMotion: boolean;
  onClear: () => void;
}) {
  const { t } = useT("docs");
  const { isPresent, clipping, markSettled } = usePresenceClip(reduceMotion);
  return (
    <motion.div
      data-composer-quote
      inert={!isPresent || undefined}
      initial={reduceMotion ? false : HEIGHT_INITIAL}
      animate={HEIGHT_OPEN}
      exit={reduceMotion ? undefined : HEIGHT_EXIT_QUOTE}
      transition={{ duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT }}
      onAnimationComplete={(definition) => {
        if (definition === HEIGHT_OPEN) markSettled();
      }}
      className={cn("flow-root", clipping && "overflow-hidden", !isPresent && "pointer-events-none")}
    >
      <div className="mb-1 flex items-center gap-2 border-b border-border/70 pb-1.5 pt-1">
        <span aria-hidden className="my-0.5 w-0.5 shrink-0 self-stretch rounded-full bg-warning" />
        <p className="min-w-0 flex-1 line-clamp-2 text-caption text-muted-foreground">{quote}</p>
        <IconButton
          size="icon-xs"
          variant="ghost"
          label={t(($) => $.comments.clear_quote)}
          className="shrink-0 text-muted-foreground"
          onMouseDown={(e) => e.preventDefault()}
          onClick={onClear}
        >
          <X />
        </IconButton>
      </div>
    </motion.div>
  );
}

function Composer({
  placeholder,
  submitLabel,
  defaultValue = "",
  pending: controlledPending,
  autoFocus,
  focusRequest = 0,
  visible = true,
  quote,
  onClearQuote,
  onDraftChange,
  registerClearer,
  onSubmit,
  onCancel,
  className = "mt-3",
}: {
  placeholder: string;
  submitLabel: string;
  defaultValue?: string;
  /** Caller-owned in-flight state so a composer that unmounts and remounts cannot double-submit. */
  pending?: boolean;
  autoFocus?: boolean;
  focusRequest?: number;
  visible?: boolean;
  quote?: string;
  onClearQuote?: () => void;
  onDraftChange?: (markdown: string) => void;
  /** Registers a clearer for caller-owned submission lifecycles (e.g. reply drafts surviving fold/reopen). */
  registerClearer?: (clearIfMatches: (expectedContent: string) => void) => () => void;
  onSubmit: (content: string) => Promise<unknown>;
  onCancel?: () => void;
  className?: string;
}) {
  const { t } = useT("docs");
  const reduceMotion = useReducedMotion();
  const ref = useRef<ContentEditorRef>(null);
  const handledFocusRef = useRef(0);
  const [empty, setEmpty] = useState(!defaultValue.trim());
  const [localPending, setLocalPending] = useState(false);
  const isPending = controlledPending ?? localPending;
  useEffect(() => {
    if (autoFocus && visible) ref.current?.focus();
  }, [autoFocus, visible]);
  useEffect(() => {
    if (visible && focusRequest > handledFocusRef.current) {
      handledFocusRef.current = focusRequest;
      ref.current?.focus();
    }
  }, [visible, focusRequest]);
  useEffect(() => {
    if (!registerClearer) return;
    return registerClearer((expectedContent) => {
      if ((ref.current?.getMarkdown().trim() ?? "") === expectedContent) {
        ref.current?.clearContent();
        setEmpty(true);
      }
    });
  }, [registerClearer]);
  const submit = () => {
    const submitted = ref.current?.getMarkdown() ?? "";
    const content = submitted.trim();
    if (!content || isPending) return;
    if (controlledPending !== undefined) {
      void onSubmit(content);
      return;
    }
    setLocalPending(true);
    onSubmit(content).then(
      () => {
        // The editor stays writable while the request is in flight.
        if (ref.current?.getMarkdown() === submitted) {
          ref.current.clearContent();
          setEmpty(true);
          onDraftChange?.("");
        }
        setLocalPending(false);
      },
      (err: unknown) => {
        // A refused request carries the server's reason; say it.
        const reason = clientErrorMessage(err);
        toast.error(t(($) => $.comments.errors.save), reason ? { description: reason } : undefined);
        setLocalPending(false);
      },
    );
  };
  return (
    <div
      className={cn(
        "rounded-lg border border-input bg-background py-1 pr-1 pl-2.5 transition-[border-color,box-shadow] focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50 motion-reduce:transition-none",
        className,
      )}
    >
      <AnimatePresence initial={false}>
        {quote && onClearQuote && (
          <DraftQuoteBar
            key="draft-quote"
            quote={quote}
            reduceMotion={reduceMotion}
            onClear={() => {
              onClearQuote();
              ref.current?.focus();
            }}
          />
        )}
      </AnimatePresence>
      <div className="flex items-end gap-1">
        <ContentEditor
          ref={ref}
          defaultValue={defaultValue}
          placeholder={placeholder}
          mentionHideGuests
          mentionHideSquads
          onUpdate={(md) => {
            setEmpty(!md.trim());
            onDraftChange?.(md);
          }}
          onSubmit={submit}
          debounceMs={0}
          className="max-h-48 min-h-7 min-w-0 flex-1 overflow-y-auto py-1 text-body"
        />
        {onCancel && (
          <Button size="xs" variant="ghost" className="mb-0.5" onClick={onCancel}>
            {t(($) => $.comments.cancel)}
          </Button>
        )}
        <SubmitButton
          className={QUIET_SEND_CLASS}
          onClick={submit}
          disabled={empty}
          loading={isPending}
          ariaLabel={submitLabel}
          tooltip={
            <>
              {submitLabel}
              <ActionShortcutKeycaps action="send" />
            </>
          }
        />
      </div>
    </div>
  );
}

function isInteractiveHeaderTarget(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest("a, button, [role='button']") !== null;
}

function Message({
  comment,
  clamp,
  actions,
  onHeaderClick,
  onDelete,
  className,
}: {
  comment: DocComment;
  /** A folded discussion shows the start of its first message only. */
  clamp?: boolean;
  /** Thread-level actions placed on the author row when the discussion has no quote header. */
  actions?: ReactNode;
  /** Clicking non-interactive space on the author row folds an expanded discussion. */
  onHeaderClick?: () => void;
  onDelete?: () => void;
  className?: string;
}) {
  const { t } = useT("docs");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  return (
    <div className={cn("group/message", className)}>
      <div
        data-thread-header={onHeaderClick ? "" : undefined}
        onClick={
          onHeaderClick
            ? (e) => {
                if (isInteractiveHeaderTarget(e.target) || window.getSelection()?.toString()) return;
                e.stopPropagation();
                onHeaderClick();
              }
            : undefined
        }
        className={cn("flex h-5 items-center gap-2", onHeaderClick && "cursor-pointer")}
      >
        <ActorAvatar actorType={comment.authorType} actorId={comment.authorId} size="sm" />
        <span className="min-w-0 truncate text-label font-medium text-foreground">
          {getActorName(comment.authorType, comment.authorId)}
        </span>
        <span className="shrink-0 text-caption text-muted-foreground">{timeAgo(comment.createdAt)}</span>
        {(onDelete || actions) && (
          <div className="-mr-1 ml-auto flex shrink-0 items-center gap-0.5">
            {onDelete && (
              <IconButton
                size="icon-xs"
                variant="ghost"
                label={t(($) => $.comments.delete)}
                className="text-muted-foreground opacity-0 transition-opacity duration-100 group-hover/message:opacity-100 focus-visible:opacity-100 motion-reduce:transition-none"
                onClick={(e) => {
                  e.stopPropagation();
                  onDelete();
                }}
              >
                <Trash2 />
              </IconButton>
            )}
            {actions}
          </div>
        )}
      </div>
      <div className={cn("mt-0.5 pl-7 text-body", clamp && "line-clamp-2")}>
        <ReadonlyContent content={comment.content} />
      </div>
    </div>
  );
}

/**
 * The quoted text a discussion is about, on one line with the discussion's
 * action. Its bar takes the colour of the highlight in the doc while the
 * highlight is painted.
 */
function Quote({
  text,
  missing,
  painted = true,
  onClick,
  children,
}: {
  text: string;
  missing?: boolean;
  painted?: boolean;
  onClick?: () => void;
  children?: ReactNode;
}) {
  const { t } = useT("docs");
  return (
    <div
      onClick={
        onClick
          ? (e) => {
              if (isInteractiveHeaderTarget(e.target) || window.getSelection()?.toString()) return;
              e.stopPropagation();
              onClick();
            }
          : undefined
      }
      className={cn("mb-2 flex min-h-6 items-center gap-2", onClick && "cursor-pointer")}
    >
      <span
        aria-hidden
        className={cn("my-1 w-0.5 shrink-0 self-stretch rounded-full", painted && !missing ? "bg-warning" : "bg-input")}
      />
      <p
        className={cn(
          "min-w-0 flex-1 text-caption text-muted-foreground",
          missing ? "truncate line-through decoration-faint-foreground" : "line-clamp-2",
        )}
      >
        {text}
      </p>
      {missing && (
        <span
          title={t(($) => $.comments.quote_missing)}
          className="shrink-0 rounded-sm bg-muted px-1.5 text-micro text-muted-foreground"
        >
          {t(($) => $.comments.quote_changed)}
        </span>
      )}
      {children && <div className="-mr-1 flex shrink-0 items-center">{children}</div>}
    </div>
  );
}

function RevealInner({
  reduceMotion,
  onShown,
  children,
}: {
  reduceMotion: boolean;
  onShown?: () => void;
  children: ReactNode;
}) {
  const { isPresent, clipping, markSettled } = usePresenceClip(reduceMotion);
  return (
    <motion.div
      inert={!isPresent || undefined}
      initial={reduceMotion ? false : HEIGHT_INITIAL}
      animate={HEIGHT_OPEN}
      exit={reduceMotion ? undefined : HEIGHT_EXIT_REVEAL}
      transition={{ duration: reduceMotion ? 0 : 0.18, ease: UI_EASE_OUT }}
      onAnimationComplete={(def) => {
        if (def === HEIGHT_OPEN) {
          markSettled();
          onShown?.();
        }
      }}
      className={cn("flow-root", clipping && "overflow-hidden", !isPresent && "pointer-events-none")}
    >
      {children}
    </motion.div>
  );
}

/** Height reveal for the parts of a discussion that only an open card shows. */
function Reveal({
  show,
  children,
  onShown,
}: {
  show: boolean;
  children: ReactNode;
  onShown?: () => void;
}) {
  const reduceMotion = useReducedMotion();
  return (
    <AnimatePresence initial={false}>
      {show && (
        <RevealInner key="reveal" reduceMotion={reduceMotion} onShown={onShown}>
          {children}
        </RevealInner>
      )}
    </AnimatePresence>
  );
}

function ReplySummary({ replies }: { replies: DocComment[] }) {
  const { t } = useT("docs");
  const timeAgo = useTimeAgo();
  const last = replies[replies.length - 1];
  if (!last) return null;
  const authors = [
    ...new Map(replies.map((c) => [`${c.authorType}:${c.authorId}`, c])).values(),
  ].slice(0, 3);
  return (
    <div className="mt-2 flex items-center gap-1.5 pl-7 text-caption text-muted-foreground">
      <span className="flex shrink-0 items-center -space-x-1">
        {authors.map((c) => (
          <span key={`${c.authorType}:${c.authorId}`} className="inline-flex rounded-full ring-2 ring-card">
            <ActorAvatar actorType={c.authorType} actorId={c.authorId} size="xs" />
          </span>
        ))}
      </span>
      <span className="font-medium text-foreground">
        {t(($) => $.comments.replies, { count: replies.length })}
      </span>
      <span>· {timeAgo(last.createdAt)}</span>
    </div>
  );
}

function ThreadCard({
  docId,
  thread,
  runs,
  active,
  missing,
  replyDraft,
  replyPending,
  onReplyDraftChange,
  registerReplyClearer,
  onSubmitReply,
  onActivate,
  onDeactivate,
  onResolvedChange,
}: {
  docId: string;
  thread: DocThread;
  /** Agent runs to show on this discussion; see docThreadRuns. */
  runs: DocTaskRun[];
  active: boolean;
  missing: boolean;
  replyDraft: string;
  replyPending: boolean;
  onReplyDraftChange: (markdown: string) => void;
  registerReplyClearer: (threadId: string, clearIfMatches: (expectedContent: string) => void) => () => void;
  onSubmitReply: (content: string) => Promise<unknown>;
  onActivate: () => void;
  onDeactivate: () => void;
  onResolvedChange: (resolved: boolean) => void;
}) {
  const { t } = useT("docs");
  const timeAgo = useTimeAgo();
  const { getActorName } = useActorName();
  const userId = useAuthStore((s) => s.user?.id);
  const resolve = useSetDocCommentResolved(docId);
  const remove = useDeleteDocComment(docId);
  const ref = useRef<HTMLDivElement>(null);
  const resolved = !!thread.root.resolvedAt;
  const hasQuote = thread.root.anchorQuote.trim().length > 0;
  const registerClearer = useCallback(
    (clearIfMatches: (expectedContent: string) => void) =>
      registerReplyClearer(thread.root.id, clearIfMatches),
    [registerReplyClearer, thread.root.id],
  );
  const scrollIntoView = () => ref.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  useEffect(() => {
    if (active) ref.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [active]);
  const own = (c: DocComment) => c.authorType === "member" && c.authorId === userId;
  const del = (c: DocComment) =>
    remove.mutateAsync(c.id).catch(() => toast.error(t(($) => $.comments.errors.delete)));
  // The card moves to the other tab once this settles, so the follow-up hangs
  // off the request rather than this component.
  const setResolved = (value: boolean) =>
    resolve.mutateAsync({ commentId: thread.root.id, resolved: value }).then(
      () => onResolvedChange(value),
      () => toast.error(t(($) => $.comments.errors.resolve)),
    );
  const action = resolved ? (
    <Button
      size="xs"
      variant="ghost"
      className="text-muted-foreground"
      disabled={resolve.isPending}
      onClick={(e) => {
        e.stopPropagation();
        void setResolved(false);
      }}
    >
      <RotateCcw />
      {t(($) => $.comments.reopen)}
    </Button>
  ) : (
    <Button
      size="xs"
      variant="ghost"
      // A folded card keeps the action out of the way until it is pointed at
      // or tabbed to; the open card always shows it.
      className={cn(
        "text-muted-foreground",
        !active &&
          "pointer-events-none opacity-0 transition-opacity duration-100 group-hover/thread:pointer-events-auto group-hover/thread:opacity-100 focus-visible:pointer-events-auto focus-visible:opacity-100 motion-reduce:transition-none",
      )}
      disabled={resolve.isPending}
      onClick={(e) => {
        e.stopPropagation();
        void setResolved(true);
      }}
    >
      <Check />
      {t(($) => $.comments.resolve)}
    </Button>
  );
  return (
    <div
      ref={ref}
      role="group"
      aria-label={hasQuote ? thread.root.anchorQuote : t(($) => $.comments.doc_comment_label)}
      data-thread-id={thread.root.id}
      tabIndex={active ? undefined : 0}
      // Clicks inside the open discussion (its reply box, its buttons) must not
      // scroll the doc back to the quote.
      onClick={() => {
        if (!active) onActivate();
      }}
      onKeyDown={(e) => {
        if (active || e.target !== e.currentTarget) return;
        if (e.key === "Enter" || e.key === " ") {
          e.preventDefault();
          onActivate();
        }
      }}
      className={cn(
        "group/thread rounded-lg border bg-card p-3 outline-none transition-[border-color,box-shadow] focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-offset-2 focus-visible:outline-ring motion-reduce:transition-none",
        active ? "border-input shadow-menu" : "cursor-pointer hover:border-input",
      )}
    >
      {hasQuote && (
        <Quote
          text={thread.root.anchorQuote}
          missing={missing}
          painted={!resolved || active}
          onClick={active ? onDeactivate : undefined}
        >
          {action}
        </Quote>
      )}
      <Message
        comment={thread.root}
        clamp={!active}
        actions={hasQuote ? undefined : action}
        onHeaderClick={active ? onDeactivate : undefined}
        onDelete={own(thread.root) ? () => void del(thread.root) : undefined}
      />
      <Reveal show={active} onShown={scrollIntoView}>
        {thread.replies.map((c) => (
          <Message
            key={c.id}
            comment={c}
            className="mt-3"
            onDelete={own(c) ? () => void del(c) : undefined}
          />
        ))}
      </Reveal>
      {runs.map((run) => (
        <DocThreadRun key={run.id} docId={docId} run={run} />
      ))}
      {!active && <ReplySummary replies={thread.replies} />}
      {resolved ? (
        <div className="mt-2 flex items-center gap-1.5 pl-7 text-caption text-muted-foreground">
          <CheckCircle2 className="size-3.5 shrink-0" />
          <span className="truncate">
            {t(($) => $.comments.resolved_by, {
              name: getActorName(thread.root.resolvedByType ?? "member", thread.root.resolvedById ?? ""),
            })}
            {thread.root.resolvedAt && ` · ${timeAgo(thread.root.resolvedAt)}`}
          </span>
        </div>
      ) : (
        <Reveal show={active} onShown={scrollIntoView}>
          <Composer
            defaultValue={replyDraft}
            pending={replyPending}
            onDraftChange={onReplyDraftChange}
            registerClearer={registerClearer}
            placeholder={t(($) => $.comments.reply_placeholder)}
            submitLabel={t(($) => $.comments.reply)}
            onSubmit={onSubmitReply}
          />
        </Reveal>
      )}
    </div>
  );
}

const NO_RUNS: DocTaskRun[] = [];

/**
 * The doc's discussions, beside the text. Open and resolved discussions sit
 * on separate tabs; the docked composer at the bottom starts a document-level
 * discussion or attaches a selected passage when one was quoted. Only the
 * selected discussion unfolds.
 */
function ThreadPresenceSlot({
  children,
  reduceMotion,
}: {
  children: ReactNode;
  reduceMotion: boolean;
}) {
  const { isPresent, clipping, markSettled } = usePresenceClip(reduceMotion);
  return (
    <motion.div
      inert={!isPresent || undefined}
      initial={reduceMotion ? false : HEIGHT_INITIAL}
      animate={HEIGHT_OPEN}
      exit={reduceMotion ? undefined : HEIGHT_EXIT_THREAD}
      transition={reduceMotion ? { duration: 0 } : UI_SPRING_GENTLE}
      onAnimationComplete={(definition) => {
        if (definition === HEIGHT_OPEN) markSettled();
      }}
      className={cn("flow-root", clipping && "overflow-hidden", !isPresent && "pointer-events-none")}
    >
      {children}
    </motion.div>
  );
}

export function DocCommentsPanel({
  docId,
  threads,
  missing,
  activeId,
  draft,
  focusRequest = 0,
  onActivate,
  onDeactivate,
  onDraftDone,
  onClearDraft,
  onClose,
}: {
  docId: string;
  threads: DocThread[];
  missing: ReadonlySet<string>;
  activeId: string | null;
  draft: DocAnchor | null;
  focusRequest?: number;
  onActivate: (id: string) => void;
  onDeactivate: () => void;
  onDraftDone: (createdId: string | null, submittedDraft: DocAnchor | null) => void;
  onClearDraft?: () => void;
  onClose: () => void;
}) {
  const { t } = useT("docs");
  const reduceMotion = useReducedMotion();
  const tabIndicatorId = useId();
  const create = useCreateDocComment(docId);
  const wsId = useWorkspaceId();
  const { data: runs = NO_RUNS } = useQuery(docTaskRunsOptions(wsId, docId));
  const [tab, setTab] = useState<"open" | "resolved">("open");
  // Per-thread reply drafts and in-flight state live on the panel rather than
  // on the reply Composer, which unmounts whenever a card folds and remounts
  // on reopen. A monotonic edit revision per thread lets a settling request
  // clear only the exact draft it submitted — never a newer edit written while
  // it was in flight — and blocks duplicate sends across fold/reopen.
  const replyDraftsRef = useRef(new Map<string, string>());
  const replyDraftRevRef = useRef(new Map<string, number>());
  const replyClearersRef = useRef(new Map<string, (expectedContent: string) => void>());
  const pendingReplyIdsRef = useRef(new Set<string>());
  const [pendingReplyIds, setPendingReplyIds] = useState<ReadonlySet<string>>(() => new Set());
  const mountedRef = useRef(true);
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  const draftDocRef = useRef(docId);
  if (draftDocRef.current !== docId) {
    draftDocRef.current = docId;
    replyDraftsRef.current.clear();
    replyDraftRevRef.current.clear();
    replyClearersRef.current.clear();
    pendingReplyIdsRef.current.clear();
  }
  useEffect(() => {
    setPendingReplyIds(new Set());
  }, [docId]);
  const createRef = useRef(create);
  createRef.current = create;
  const registerReplyClearer = useCallback(
    (threadId: string, clearIfMatches: (expectedContent: string) => void) => {
      replyClearersRef.current.set(threadId, clearIfMatches);
      return () => {
        // Only remove our own registration so an exiting Composer's unmount
        // cannot wipe a freshly reopened Composer's clearer.
        if (replyClearersRef.current.get(threadId) === clearIfMatches) {
          replyClearersRef.current.delete(threadId);
        }
      };
    },
    [],
  );
  const updateReplyDraft = useCallback((threadId: string, md: string) => {
    const prev = replyDraftsRef.current.get(threadId) ?? "";
    if (md === prev) return;
    if (md.trim()) replyDraftsRef.current.set(threadId, md);
    else replyDraftsRef.current.delete(threadId);
    replyDraftRevRef.current.set(threadId, (replyDraftRevRef.current.get(threadId) ?? 0) + 1);
  }, []);
  const submitReply = useCallback(
    (threadId: string, content: string) => {
      if (!content || pendingReplyIdsRef.current.has(threadId)) return Promise.resolve();
      const originDocId = docId;
      const prev = replyDraftsRef.current.get(threadId) ?? "";
      if (prev.trim() !== content) {
        replyDraftsRef.current.set(threadId, content);
      }
      const submittedRev = replyDraftRevRef.current.get(threadId) ?? 0;
      pendingReplyIdsRef.current.add(threadId);
      setPendingReplyIds(new Set(pendingReplyIdsRef.current));
      return createRef.current
        .mutateAsync({ content, parentId: threadId })
        .then(
          () => {
            if (!mountedRef.current || draftDocRef.current !== originDocId) return;
            if ((replyDraftRevRef.current.get(threadId) ?? 0) === submittedRev) {
              replyDraftsRef.current.delete(threadId);
              replyClearersRef.current.get(threadId)?.(content);
            }
          },
          (err: unknown) => {
            const reason = clientErrorMessage(err);
            toast.error(
              t(($) => $.comments.errors.save),
              reason ? { description: reason } : undefined,
            );
          },
        )
        .finally(() => {
          if (!mountedRef.current || draftDocRef.current !== originDocId) return;
          pendingReplyIdsRef.current.delete(threadId);
          setPendingReplyIds(new Set(pendingReplyIdsRef.current));
        });
    },
    [docId, t],
  );
  const open = threads.filter((th) => !th.root.resolvedAt);
  const resolved = threads.filter((th) => th.root.resolvedAt);
  const activeResolved = !!activeId && resolved.some((th) => th.root.id === activeId);
  useEffect(() => {
    if (activeResolved) setTab("resolved");
  }, [activeResolved]);
  useEffect(() => {
    if (draft) setTab("open");
  }, [draft]);
  useEffect(() => {
    if (focusRequest > 0) setTab("open");
  }, [focusRequest]);
  const shown = tab === "open" ? open : resolved;
  const clearDraft = onClearDraft ?? (() => onDraftDone(null, draft));
  return (
    <aside
      aria-label={t(($) => $.comments.title)}
      className="flex w-[360px] shrink-0 flex-col border-l bg-background"
    >
      <div className="flex h-11 shrink-0 items-center gap-1.5 border-b px-3">
        <MessageSquare className="size-4 text-muted-foreground" />
        <span className="text-body font-medium">{t(($) => $.comments.title)}</span>
        <div role="tablist" className="ml-auto flex gap-0.5 text-caption">
          {(["open", "resolved"] as const).map((key) => {
            const active = tab === key;
            return (
              <button
                key={key}
                type="button"
                role="tab"
                aria-selected={active}
                onClick={() => setTab(key)}
                className={cn(
                  "relative rounded-md px-2 py-1 transition-colors",
                  active ? "text-foreground" : "text-muted-foreground hover:text-foreground",
                )}
              >
                {active && (
                  <motion.span
                    aria-hidden="true"
                    layoutId={`doc-comments-tab-${tabIndicatorId}`}
                    transition={reduceMotion ? { duration: 0 } : UI_INDICATOR_SPRING}
                    className="pointer-events-none absolute inset-0 rounded-md bg-surface-selected"
                  />
                )}
                <span className="relative z-10">
                  {key === "open"
                    ? t(($) => $.comments.open, { count: open.length })
                    : t(($) => $.comments.resolved, { count: resolved.length })}
                </span>
              </button>
            );
          })}
        </div>
        <IconButton size="icon-xs" variant="ghost" label={t(($) => $.comments.close)} onClick={onClose}>
          <X />
        </IconButton>
      </div>
      <div
        className={cn(
          "min-h-0 flex-1 overflow-x-hidden overflow-y-auto scrollbar-gutter-panel [--sb-pad:0.75rem] py-3",
          shown.length === 0 ? "flex flex-col items-center justify-center" : "space-y-2.5",
        )}
      >
        <AnimatePresence initial={false}>
          {shown.map((thread) => (
            <ThreadPresenceSlot key={thread.root.id} reduceMotion={reduceMotion}>
              <ThreadCard
                docId={docId}
                thread={thread}
                runs={docThreadRuns(runs, thread.root.id)}
                active={thread.root.id === activeId}
                missing={missing.has(thread.root.id)}
                replyDraft={replyDraftsRef.current.get(thread.root.id) ?? ""}
                replyPending={pendingReplyIds.has(thread.root.id)}
                onReplyDraftChange={(md) => updateReplyDraft(thread.root.id, md)}
                registerReplyClearer={registerReplyClearer}
                onSubmitReply={(content) => submitReply(thread.root.id, content)}
                onActivate={() => onActivate(thread.root.id)}
                onDeactivate={onDeactivate}
                onResolvedChange={(resolved) => {
                  // Resolving keeps you on the open list for the next discussion;
                  // reopening brings the discussion back to it.
                  if (!resolved) {
                    setTab("open");
                    onActivate(thread.root.id);
                  } else if (thread.root.id === activeId) {
                    onDeactivate();
                  }
                }}
              />
            </ThreadPresenceSlot>
          ))}
        </AnimatePresence>
        {shown.length === 0 && (
          <p className="max-w-[260px] px-2 py-6 text-center text-caption leading-relaxed text-muted-foreground">
            {tab === "open" ? t(($) => $.comments.empty_open) : t(($) => $.comments.empty_resolved)}
          </p>
        )}
      </div>
      {/* Keep the composer mounted while peeking at Resolved so an in-progress draft survives tab switches. */}
      <div hidden={tab !== "open"} data-doc-comment-composer className="shrink-0 border-t bg-background p-3">
        <Composer
          className=""
          autoFocus={!!draft}
          focusRequest={focusRequest}
          visible={tab === "open"}
          quote={draft?.quote}
          onClearQuote={clearDraft}
          placeholder={
            draft ? t(($) => $.comments.new_placeholder) : t(($) => $.comments.doc_placeholder)
          }
          submitLabel={t(($) => $.comments.submit)}
          onSubmit={(content) => {
            const submittedDraft = draft;
            return create
              .mutateAsync(
                submittedDraft
                  ? {
                      content,
                      anchorQuote: submittedDraft.quote,
                      anchorPrefix: submittedDraft.prefix,
                      anchorSuffix: submittedDraft.suffix,
                    }
                  : { content },
              )
              .then((c) => onDraftDone(c.id, submittedDraft));
          }}
        />
      </div>
    </aside>
  );
}
