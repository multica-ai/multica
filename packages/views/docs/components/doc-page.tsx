"use client";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useQuery } from "@tanstack/react-query";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import {
  History,
  Link as LinkIcon,
  MessageSquare,
  MoreHorizontal,
  FolderInput,
  Trash2,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Skeleton } from "@multica/ui/components/ui/skeleton";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@multica/ui/components/ui/tooltip";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import {
  docDetailOptions,
  docTreeOptions,
  docCommentsOptions,
  folderAncestry,
  holdLiveDoc,
  isDocNotFound,
} from "@multica/core/docs";
import { useAuthStore } from "@multica/core/auth";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWS } from "@multica/core/realtime";
import { useWorkspacePaths } from "@multica/core/paths";
import { useActorName } from "@multica/core/workspace/hooks";
import { isImeComposing } from "@multica/core/utils";
import type { Doc } from "@multica/core/types";
import {
  ContentEditor,
  ReadonlyContent,
  useEditorUpload,
  type ContentEditorRef,
} from "../../editor";
import { ActorAvatar } from "../../common/actor-avatar";
import { rendersAsPlainText } from "../../rich-content/markdown-limit";
import { BreadcrumbHeader } from "../../layout/breadcrumb-header";
import { AppLink, useNavigation } from "../../navigation";
import { useT, useTimeAgo } from "../../i18n";
import { USER_SCROLL_EVENTS, useRestoredScrollRef } from "../../platform/scroll-restoration";
import { useDocDraft } from "./use-doc-draft";
import { useDocCollab, type DocCollaborator } from "./use-doc-collab";
import { findDocSession, liveEditingOff, peekDocLive, prefetchDocLive } from "./doc-live-session";
import { useLiveDocTitle } from "./use-live-doc-title";
import { DocOutline, MIN_OUTLINE_HEADINGS, useDocOutline } from "./doc-outline";
import { DocCommentsPanel, groupDocThreads } from "./doc-comments-panel";
import { captureDocAnchor, type DocAnchor } from "./doc-comment-anchors";
import { useDocCommentHighlights } from "./use-doc-comment-highlights";
import { MoveDialog } from "./move-dialog";
import { DeleteDocDialog } from "./doc-tree";
import { useCanDeleteDoc } from "./use-can-delete-doc";
import { DocNotFound } from "./doc-not-found";

/** How long the page waits for the doc's live session info before showing
 *  the doc without it. The two requests leave together, so this is rarely
 *  reached. */
const LIVE_INFO_WAIT_MS = 1000;

/**
 * Whether the page knows how the doc opens: solo, or live with the saved
 * state to show at once. Waiting for that briefly lets the doc appear in its
 * editor in one paint instead of as a static copy swapped out later. Once
 * settled it stays so for the doc: the editor consumes what settled it, and
 * falling back to the skeleton would unmount the editor.
 */
function useLiveInfoSettled(docId: string): boolean {
  const { collabUrl } = useWS();
  const userId = useAuthStore((s) => s.user?.id ?? "");
  const [settledDoc, setSettledDoc] = useState<string | null>(null);
  const settled =
    settledDoc === docId ||
    liveEditingOff.has(collabUrl) ||
    peekDocLive(collabUrl, docId, userId) !== undefined ||
    !!findDocSession(collabUrl, docId, userId)?.getState().ready;
  if (settled && settledDoc !== docId) setSettledDoc(docId);
  useEffect(() => {
    if (settled) return;
    let cancelled = false;
    const done = () => {
      if (!cancelled) setSettledDoc(docId);
    };
    prefetchDocLive(collabUrl, docId, userId).then(done, done);
    const wait = setTimeout(done, LIVE_INFO_WAIT_MS);
    return () => {
      cancelled = true;
      clearTimeout(wait);
    };
  }, [settled, collabUrl, docId, userId]);
  return settled;
}

export function DocPage({ docId }: { docId: string }) {
  const wsId = useWorkspaceId();
  const { t } = useT("docs");
  const query = useQuery(docDetailOptions(wsId, docId));
  const liveSettled = useLiveInfoSettled(docId);
  // Also when it was open: a refetch answered 404 once someone deleted it.
  if (isDocNotFound(query.error)) return <DocNotFound docId={docId} />;
  if (!query.data || !liveSettled)
    return (
      <DocPageSkeleton docId={docId}>
        {query.isError ? (
          <Button onClick={() => void query.refetch()}>
            {t(($) => $.editor.retry)}
          </Button>
        ) : null}
      </DocPageSkeleton>
    );
  return <DocEditor key={`${wsId}:${docId}`} doc={query.data} />;
}

const DOC_TITLE_CLASS = "text-display-sm font-semibold leading-snug wrap-anywhere";
const BREADCRUMB_FOLDER_CLASS = "min-w-0 max-w-48 truncate";

/**
 * Single-paragraph title input that wraps and grows with its text instead of
 * clipping inside a single line. Uses a CSS grid pseudo-element mirror so the
 * height matches the wrapped text on first paint and across resizes without
 * extra DOM text nodes.
 */
function DocTitleInput({
  value,
  placeholder,
  ariaLabel,
  autoFocus,
  onChange,
  onBlur,
}: {
  value: string;
  placeholder: string;
  ariaLabel: string;
  autoFocus?: boolean;
  onChange: (value: string) => void;
  onBlur?: () => void;
}) {
  return (
    <div
      data-replicated-value={value || placeholder}
      className={cn(
        "grid whitespace-pre-wrap",
        DOC_TITLE_CLASS,
        "after:invisible after:pointer-events-none after:col-start-1 after:row-start-1 after:min-w-0 after:content-[attr(data-replicated-value)]",
      )}
    >
      <textarea
        aria-label={ariaLabel}
        rows={1}
        value={value}
        autoFocus={autoFocus}
        maxLength={300}
        placeholder={placeholder}
        onKeyDown={(e) => {
          if (
            (e.key === "Enter" || e.key === "Escape") &&
            !isImeComposing(e.nativeEvent)
          ) {
            e.preventDefault();
            e.currentTarget.blur();
          }
        }}
        onChange={(e) => onChange(e.target.value.replace(/[\r\n]+/g, " "))}
        onBlur={onBlur}
        className={cn(
          "col-start-1 row-start-1 h-full min-w-0 w-full resize-none overflow-hidden border-0 bg-transparent p-0 whitespace-pre-wrap outline-none placeholder:text-muted-foreground",
          DOC_TITLE_CLASS,
        )}
      />
    </div>
  );
}

function DocBodySkeleton({ className }: { className?: string }) {
  return (
    <div className={cn("space-y-3", className)}>
      <Skeleton className="h-4 w-full" />
      <Skeleton className="h-4 w-11/12" />
      <Skeleton className="h-4 w-4/5" />
      <Skeleton className="h-4 w-2/3" />
    </div>
  );
}

/**
 * The editor's frame while the doc loads: the header and reading column sit
 * where the loaded page puts them, so nothing moves when the content lands.
 * The tree already knows the title and folder, so those show for real.
 */
function DocPageSkeleton({
  docId,
  children,
}: {
  docId: string;
  children?: React.ReactNode;
}) {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const summary = tree?.docs.find((d) => d.id === docId);
  const ancestors = folderAncestry(tree?.folders ?? [], summary?.folderId ?? null);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <BreadcrumbHeader
        segments={[
          { href: p.docs(), label: t(($) => $.kb) },
          ...ancestors.map((f) => ({
            href: p.docFolder(f.id),
            label: f.title,
            className: BREADCRUMB_FOLDER_CLASS,
          })),
        ]}
        leaf={
          summary ? (
            <span className="min-w-0 truncate">{summary.title || t(($) => $.untitled)}</span>
          ) : (
            <Skeleton className="h-4 w-32" />
          )
        }
      />
      <div className="@container min-h-0 flex-1 overflow-auto">
        <div aria-busy className="mx-auto max-w-4xl px-6 py-8 @3xl:px-16">
          {children ?? (
            <>
              {summary ? (
                <div className={DOC_TITLE_CLASS}>
                  {summary.title || (
                    <span className="text-muted-foreground">{t(($) => $.untitled)}</span>
                  )}
                </div>
              ) : (
                <Skeleton className="h-8 w-2/3" />
              )}
              <div className="mt-3 mb-8 flex items-center gap-2">
                <Skeleton className="size-4 rounded-full" />
                <Skeleton className="h-3.5 w-40" />
              </div>
              <DocBodySkeleton />
            </>
          )}
        </div>
      </div>
    </div>
  );
}
function DocEditor({ doc }: { doc: Doc }) {
  const { t } = useT("docs");
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const { getActorName } = useActorName();
  const timeAgo = useTimeAgo();
  // With live editing on, the shared document holds the body and saves
  // itself; only the title goes through the API. Until the page knows which
  // mode it is in, nothing is saved: the body is shown read-only and a typed
  // title is held.
  const collab = useDocCollab(doc.id, doc.content);
  const live = collab.mode === "live" ? collab : null;
  const solo = collab.mode === "solo";
  const { draft, status, dirty, change, retry, reload, setAside } = useDocDraft(doc, solo);
  const liveTitle = useLiveDocTitle(doc, !!live);
  // The live editor appears once its Tiptap instance exists; until then the
  // static copy stands in, so the body never goes blank.
  const [editorReadyFor, setEditorReadyFor] = useState<number | null>(null);
  const showLiveEditor = !!live?.ready && editorReadyFor === live.generation;
  useEffect(() => {
    if (solo) {
      const title = liveTitle.take();
      const content = collab.carried ?? null;
      if (title !== null || content !== null) {
        change({ ...(title !== null ? { title } : {}), ...(content !== null ? { content } : {}) });
      }
    } else if (live) {
      setAside();
    }
    // Once per mode change: the handlers are recreated every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [solo, !!live]);
  // The body reaches the draft after a pause in typing: writing it on every
  // keystroke serialized the whole doc and stored it each time (MUL-10424).
  // Whatever needs the draft whole first hands it over: a page closed or
  // reloaded inside that pause, and loading the latest copy after a conflict,
  // which would otherwise leave the editor holding text the draft never got.
  const soloEditor = useRef<ContentEditorRef>(null);
  const changeRef = useRef(change);
  changeRef.current = change;
  const flushSoloEditor = useCallback(() => {
    const content = soloEditor.current?.flushPendingUpdate();
    if (content != null) changeRef.current({ content });
  }, []);
  useEffect(() => {
    if (!solo) return;
    window.addEventListener("pagehide", flushSoloEditor);
    return () => window.removeEventListener("pagehide", flushSoloEditor);
  }, [solo, flushSoloEditor]);
  const liveSynced = !!live?.synced;
  useEffect(() => (liveSynced ? holdLiveDoc(doc.id) : undefined), [liveSynced, doc.id]);
  const [moving, setMoving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const canDelete = useCanDeleteDoc()(doc);
  const ancestors = folderAncestry(tree?.folders ?? [], doc.folderId);
  const author = getActorName(doc.updatedByType, doc.updatedById);
  const { getShareableUrl, searchParams } = useNavigation();
  const copyLink = () => {
    void copyText(getShareableUrl(p.docDetail(doc.id))).then((ok) => {
      if (ok) toast.success(t(($) => $.link_copied));
    });
  };
  const { uploadWithToast } = useEditorUpload();
  const uploadFile = useCallback((file: File) => uploadWithToast(file), [uploadWithToast]);
  const scrollRef = useRef<HTMLDivElement>(null);
  const [scrollEl, setScrollEl] = useState<HTMLDivElement | null>(null);
  // Desktop remounts the page on a tab switch; this puts the reader back where
  // they were. A doc too long to format shows short loading lines until its
  // editor is ready, which can take longer than a restore holds: until the
  // body is in, the scroller stays unmarked, so a tab switch keeps the saved
  // offset instead of the clamped one, and the offset is applied once the body
  // lands. Scrolling the page in the meantime keeps the reader where they are.
  // Once landed it stays marked; a later fallback to loading lines is held
  // in place below.
  const scrollKey = `doc:${doc.id}`;
  const tooLongToFormat = useMemo(() => rendersAsPlainText(doc.content), [doc.content]);
  const bodyShown = solo || showLiveEditor || !tooLongToFormat;
  const [bodyLanded, setBodyLanded] = useState(bodyShown);
  if (bodyShown && !bodyLanded) setBodyLanded(true);
  const [scrolledFirst, setScrolledFirst] = useState(false);
  const restoreScrollRef = useRestoredScrollRef(scrollKey, { disabled: scrolledFirst });
  useEffect(() => {
    if (!scrollEl || bodyLanded) return;
    const onInput = () => setScrolledFirst(true);
    for (const type of USER_SCROLL_EVENTS) scrollEl.addEventListener(type, onInput, { passive: true });
    return () => {
      for (const type of USER_SCROLL_EVENTS) scrollEl.removeEventListener(type, onInput);
    };
  }, [scrollEl, bodyLanded]);
  const restoreTarget = bodyLanded ? scrollEl : null;
  useLayoutEffect(() => {
    if (!restoreTarget) return;
    restoreScrollRef(restoreTarget);
    return () => restoreScrollRef(null);
  }, [restoreTarget, restoreScrollRef]);
  // A rebuilt live session puts a long doc back to loading lines. Hold the
  // page's height meanwhile so the reader's place survives, both for a tab
  // switch in the meantime and for the body's return.
  const lastTopRef = useRef(0);
  const contentRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!scrollEl) return;
    const onScroll = () => {
      lastTopRef.current = scrollEl.scrollTop;
    };
    scrollEl.addEventListener("scroll", onScroll, { passive: true });
    return () => scrollEl.removeEventListener("scroll", onScroll);
  }, [scrollEl]);
  const holdingPlace = bodyLanded && !bodyShown;
  useLayoutEffect(() => {
    const content = contentRef.current;
    if (!holdingPlace || !scrollEl || !content) return;
    const top = lastTopRef.current;
    content.style.minHeight = `${top + scrollEl.clientHeight}px`;
    if (scrollEl.scrollTop !== top) scrollEl.scrollTop = top;
    return () => {
      content.style.minHeight = "";
    };
  }, [holdingPlace, scrollEl]);
  // The same element is the outline's scroller.
  const attachScroller = useCallback((el: HTMLDivElement | null) => {
    scrollRef.current = el;
    setScrollEl(el);
  }, []);
  const bodyRef = useRef<HTMLDivElement>(null);
  // Changes when the body switches between the static copy and an editor.
  const bodyKey = solo ? "solo" : showLiveEditor ? live!.generation : "static";
  const outline = useDocOutline(bodyRef, scrollRef, bodyKey);
  const showOutline = outline.headings.length >= MIN_OUTLINE_HEADINGS;

  const reduceMotion = useReducedMotion();
  // Discussions. A link from the inbox names one with ?thread=.
  const { data: comments } = useQuery(docCommentsOptions(wsId, doc.id));
  const threads = useMemo(() => groupDocThreads(comments ?? []), [comments]);
  const linkedThread = searchParams.get("thread");
  const [commentsOpen, setCommentsOpen] = useState(!!linkedThread);
  const [activeThread, setActiveThread] = useState<string | null>(linkedThread);
  const [newAnchor, setNewAnchor] = useState<DocAnchor | null>(null);
  useEffect(() => {
    if (!linkedThread) return;
    setCommentsOpen(true);
    setActiveThread(linkedThread);
  }, [linkedThread]);
  const openThreads = threads.filter((th) => !th.root.resolvedAt);
  const anchored = useMemo(
    () =>
      threads
        .filter((th) => !th.root.resolvedAt || th.root.id === activeThread)
        .map((th) => ({
          id: th.root.id,
          quote: th.root.anchorQuote,
          prefix: th.root.anchorPrefix,
          suffix: th.root.anchorSuffix,
        })),
    [threads, activeThread],
  );
  const highlights = useDocCommentHighlights(bodyRef, anchored, activeThread, bodyKey);
  const activateThread = (id: string) => {
    setActiveThread(id);
    setCommentsOpen(true);
    highlights.reveal(id);
  };
  const commentAction = useMemo(
    () => ({
      label: t(($) => $.comments.add),
      onSelect: () => {
        const root = bodyRef.current?.querySelector<HTMLElement>(".ProseMirror");
        const anchor = root ? captureDocAnchor(root, window.getSelection()) : null;
        if (!anchor) return false;
        setNewAnchor(anchor);
        setActiveThread(null);
        setCommentsOpen(true);
        return true;
      },
    }),
    [t],
  );
  // A click inside highlighted text opens its discussion; a click anywhere
  // else in the text lets go of the open one.
  const onBodyClick = () => {
    const selection = window.getSelection();
    if (!selection?.isCollapsed || !selection.anchorNode) return;
    const id = highlights.threadAt(selection.anchorNode, selection.anchorOffset);
    if (id) {
      setActiveThread(id);
      setCommentsOpen(true);
    } else {
      setActiveThread(null);
    }
  };
  const titleValue = solo ? draft.title : liveTitle.value;
  const headerTitle = titleValue.trim() || t(($) => $.untitled);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <BreadcrumbHeader
        segments={[
          { href: p.docs(), label: t(($) => $.kb) },
          ...ancestors.map((f) => ({
            href: p.docFolder(f.id),
            label: f.title,
            className: BREADCRUMB_FOLDER_CLASS,
          })),
        ]}
        leaf={
          <TruncatedTooltip content={headerTitle} side="bottom" focusable>
            <span className="min-w-0 truncate">{headerTitle}</span>
          </TruncatedTooltip>
        }
        actions={
          <>
            {live ? (
              <LiveStatus
                connected={live.connected}
                synced={live.synced}
                slow={live.slow}
                collaborators={live.collaborators}
                titleFailed={liveTitle.failed}
                onRetryTitle={liveTitle.retry}
              />
            ) : collab.mode === "checking" ? null : (
            <span role="status" className="px-1 text-caption text-muted-foreground">
              {status === "error" ? (
                <Button size="xs" variant="ghost" onClick={() => void retry()}>
                  {t(($) => $.editor.save_failed)}
                </Button>
              ) : status === "saving" || (dirty && status === "saved") ? (
                t(($) => $.editor.saving)
              ) : status !== "conflict" ? (
                t(($) => $.editor.saved)
              ) : null}
            </span>
            )}
            <TooltipHint label={t(($) => $.comments.title)} side="bottom">
              <Button
                size={openThreads.length > 0 ? "sm" : "icon-sm"}
                variant="ghost"
                aria-pressed={commentsOpen}
                className={cn(
                  "text-muted-foreground",
                  openThreads.length > 0 && "px-2",
                  commentsOpen && "bg-surface-selected text-foreground",
                )}
                onClick={() => setCommentsOpen((open) => !open)}
              >
                <MessageSquare className="size-4" />
                <span className="sr-only">{t(($) => $.comments.title)}</span>
                {openThreads.length > 0 && (
                  <span className="text-caption tabular-nums">{openThreads.length}</span>
                )}
              </Button>
            </TooltipHint>
            <DropdownMenu>
              <DropdownMenuTrigger
                render={
                  <Button
                    size="icon-sm"
                    variant="ghost"
                    aria-label={t(($) => $.actions.more)}
                  />
                }
              >
                <MoreHorizontal className="size-4" />
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onClick={copyLink}>
                  <LinkIcon />
                  {t(($) => $.actions.copy_link)}
                </DropdownMenuItem>
                <DropdownMenuItem render={<AppLink href={p.docHistory(doc.id)} />}>
                  <History />
                  {t(($) => $.actions.history)}
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem onClick={() => setMoving(true)}>
                  <FolderInput />
                  {t(($) => $.actions.move)}
                </DropdownMenuItem>
                {canDelete && (
                  <DropdownMenuItem
                    variant="destructive"
                    onClick={() => setDeleting(true)}
                  >
                    <Trash2 />
                    {t(($) => $.actions.delete)}
                  </DropdownMenuItem>
                )}
              </DropdownMenuContent>
            </DropdownMenu>
          </>
        }
      />
      {solo && status === "conflict" && (
        <div
          role="alert"
          className="flex flex-wrap items-center gap-2 border-b bg-warning/10 px-6 py-2 text-body"
        >
          <span className="flex-1">
            {t(($) => $.editor.conflict, { name: author })}
          </span>
          <Button
            size="sm"
            onClick={() => {
              flushSoloEditor();
              void reload();
            }}
          >
            {t(($) => $.editor.reload)}
          </Button>
        </div>
      )}
      <div className="relative flex min-h-0 flex-1 overflow-hidden">
      <div
        ref={attachScroller}
        data-tab-scroll-root={bodyLanded ? scrollKey : undefined}
        className="@container min-h-0 min-w-0 flex-1 overflow-auto"
      >
        <div ref={contentRef} className="flex min-h-full">
          <div className="min-w-0 flex-1">
            <div className="mx-auto max-w-4xl px-6 py-8 @3xl:px-16">
              {draft.backup && (
                <details className="mb-5 rounded-md border p-3 text-body">
                  <summary className="cursor-pointer">
                    {t(($) => $.editor.draft)}
                  </summary>
                  <textarea
                    aria-label={t(($) => $.editor.draft)}
                    readOnly
                    value={`${draft.backup.title}\n\n${draft.backup.content}`}
                    className="mt-2 min-h-40 w-full resize-y rounded-md bg-muted p-2 font-mono text-caption"
                  />
                </details>
              )}
              <DocTitleInput
                ariaLabel={t(($) => $.editor.title_label)}
                value={titleValue}
                // A doc just created from the tree is blank: start in its title.
                autoFocus={!doc.title && !doc.content}
                placeholder={t(($) => $.untitled)}
                onChange={(title) =>
                  solo ? change({ title }) : liveTitle.change(title)
                }
                onBlur={solo ? undefined : liveTitle.blur}
              />
              <div className="mt-3 mb-8 flex items-center gap-2 text-caption text-muted-foreground">
                <ActorAvatar
                  actorType={doc.updatedByType}
                  actorId={doc.updatedById}
                  size="xs"
                />
                <span className="truncate">{author}</span>
                <span aria-hidden>·</span>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <AppLink
                        href={p.docHistory(doc.id)}
                        className="shrink-0 underline-offset-3 decoration-faint-foreground hover:text-foreground hover:underline"
                      />
                    }
                  >
                    <time dateTime={doc.updatedAt}>
                      {t(($) => $.edited, { time: timeAgo(doc.updatedAt) })}
                    </time>
                  </TooltipTrigger>
                  <TooltipContent side="bottom">
                    {new Date(doc.updatedAt).toLocaleString()}
                    <span className="text-muted-foreground">{t(($) => $.view_history)}</span>
                  </TooltipContent>
                </Tooltip>
              </div>
              <motion.div
                key={doc.id}
                ref={bodyRef}
                onClick={onBodyClick}
                initial={reduceMotion ? false : { opacity: 0 }}
                animate={{ opacity: 1 }}
                transition={{ duration: reduceMotion ? 0 : 0.12, ease: UI_EASE_OUT }}
              >
                {!solo ? (
                  <>
                    {!showLiveEditor &&
                      // A doc too long to format would stand in as its raw
                      // text: nothing like what the editor then shows, and a
                      // layout of all of it while the editor is loading.
                      (tooLongToFormat ? (
                        <DocBodySkeleton className="min-h-80" />
                      ) : (
                        <ReadonlyContent content={doc.content} className="min-h-80" />
                      ))}
                    {live?.ready && (
                      <div hidden={!showLiveEditor}>
                        <ContentEditor
                          key={live.generation}
                          collaboration={live.collaboration}
                          onReady={() => setEditorReadyFor(live.generation)}
                          selectionAction={commentAction}
                          placeholder={t(($) => $.editor.placeholder)}
                          enableSlashCommands
                          slashCommandMode="blocks"
                          showBlockHandles
                          onUploadFile={uploadFile}
                          className="min-h-80"
                        />
                      </div>
                    )}
                  </>
                ) : (
                <ContentEditor
                  ref={soloEditor}
                  selectionAction={commentAction}
                  value={draft.content}
                  onUpdate={(content) => change({ content })}
                  flushPendingOnUnmount
                  placeholder={t(($) => $.editor.placeholder)}
                  enableSlashCommands
                  slashCommandMode="blocks"
                  showBlockHandles
                  onUploadFile={uploadFile}
                  className="min-h-80"
                />
                )}
              </motion.div>
            </div>
          </div>
          {/* The discussions panel takes the right side; the outline yields. */}
          {showOutline && !commentsOpen && (
            <aside className="hidden w-56 shrink-0 py-8 pr-6 @5xl:block">
              <DocOutline
                headings={outline.headings}
                scrollRef={scrollRef}
                onSelect={outline.scrollTo}
              />
            </aside>
          )}
        </div>
      </div>
      <AnimatePresence initial={false}>
        {commentsOpen && (
          <DocCommentsDrawer key="doc-comments-panel" reduceMotion={reduceMotion}>
            <DocCommentsPanel
              docId={doc.id}
              threads={threads}
              missing={highlights.missing}
              activeId={activeThread}
              draft={newAnchor}
              onActivate={activateThread}
              onDeactivate={() => setActiveThread(null)}
              onDraftDone={(id) => {
                setNewAnchor(null);
                if (id) setActiveThread(id);
              }}
              onClose={() => {
                setCommentsOpen(false);
                setNewAnchor(null);
              }}
            />
          </DocCommentsDrawer>
        )}
      </AnimatePresence>
      </div>
      <MoveDialog
        target={moving ? { kind: "doc", id: doc.id, title: doc.title } : null}
        onOpenChange={setMoving}
      />
      <DeleteDocDialog
        target={deleting ? { kind: "doc", item: doc } : null}
        onOpenChange={setDeleting}
      />
    </div>
  );
}

function DocCommentsDrawer({
  reduceMotion,
  children,
}: {
  reduceMotion: boolean;
  children: React.ReactNode;
}) {
  const isPresent = useIsPresent();
  // The doc column takes its new width in one step and only the drawer moves:
  // animating the width would lay out the whole doc on every frame. On the way
  // out the drawer leaves the flow at once and slides off above the doc.
  return (
    <motion.div
      inert={!isPresent}
      initial={reduceMotion ? false : { x: "100%" }}
      animate={{ x: 0, transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ x: "100%", transition: { duration: reduceMotion ? 0 : UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
      className={cn("flex h-full shrink-0", !isPresent && "absolute inset-y-0 right-0")}
    >
      {children}
    </motion.div>
  );
}

function LiveStatus({
  connected,
  synced,
  slow,
  collaborators,
  titleFailed,
  onRetryTitle,
}: {
  connected: boolean;
  synced: boolean;
  slow: boolean;
  collaborators: DocCollaborator[];
  titleFailed: boolean;
  onRetryTitle: () => void;
}) {
  const { t } = useT("docs");
  return (
    <span role="status" className="flex items-center gap-2 px-1 text-caption text-muted-foreground">
      {collaborators.length > 0 && (
        <span className="flex -space-x-1" aria-label={t(($) => $.editor.editing_now)}>
          {collaborators.slice(0, 5).map((c) => (
            <Tooltip key={c.key}>
              <TooltipTrigger
                render={
                  <span
                    data-collaborator={c.name}
                    className="rounded-full ring-2"
                    style={{ ["--tw-ring-color" as string]: c.color }}
                  />
                }
              >
                <ActorAvatar actorType={c.kind} actorId={c.id} size="xs" />
              </TooltipTrigger>
              <TooltipContent>{c.name}</TooltipContent>
            </Tooltip>
          ))}
          {collaborators.length > 5 && (
            <Tooltip>
              <TooltipTrigger
                render={
                  <span
                    data-collaborators-more
                    className="flex h-5 min-w-5 items-center justify-center rounded-full bg-muted px-1 text-caption ring-2 ring-background"
                  />
                }
              >
                +{collaborators.length - 5}
              </TooltipTrigger>
              <TooltipContent>
                {collaborators
                  .slice(5)
                  .map((c) => c.name)
                  .join(", ")}
              </TooltipContent>
            </Tooltip>
          )}
        </span>
      )}
      {titleFailed ? (
        <Button size="xs" variant="ghost" onClick={onRetryTitle}>
          {t(($) => $.editor.title_save_failed)}
        </Button>
      ) : connected && synced ? (
        <span className="flex items-center gap-1">
          <span aria-hidden className="size-1.5 rounded-full bg-success" />
          {t(($) => $.editor.live)}
        </span>
      ) : synced ? (
        t(($) => $.editor.reconnecting)
      ) : slow ? (
        t(($) => $.editor.connecting)
      ) : null}
    </span>
  );
}
