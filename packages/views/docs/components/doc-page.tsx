"use client";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useReducedMotion } from "@multica/core/appearance";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import {
  AppWindow,
  Copy,
  ExternalLink,
  Globe,
  History,
  Link as LinkIcon,
  Lock,
  MessageSquare,
  Monitor,
  MoreHorizontal,
  FolderInput,
  Trash2,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { DOC_READING_GUTTER, READING_COLUMN } from "../../layout/reading-column";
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
  docKeys,
  docTreeOptions,
  docCommentsOptions,
  folderAncestry,
  holdLiveDoc,
  isDocNotFound,
} from "@multica/core/docs";
import { useAuthStore } from "@multica/core/auth";
import { useRecentVisitsStore } from "@multica/core/command-bar";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWS } from "@multica/core/realtime";
import { useWorkspacePaths } from "@multica/core/paths";
import {
  createShortcutChord,
  isPortalLayerShortcutTarget,
  isShortcutRecorderTarget,
  shortcutMatchesEvent,
} from "@multica/core/shortcuts";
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
import { ShortcutKeycaps } from "../../common/shortcut-keycaps";
import { rendersAsPlainText } from "../../rich-content/markdown-limit";
import { BreadcrumbHeader } from "../../layout/breadcrumb-header";
import { useV1DocsTreeVisible } from "../../layout/v1-docs-tree-column";
import { AppLink, useNavigation } from "../../navigation";
import { useRestoredScrollRef } from "../../platform/scroll-restoration";
import { useLocale, useT, useTimeAgo } from "../../i18n";
import { useDocDraft } from "./use-doc-draft";
import { useDocCollab, type DocCollaborator } from "./use-doc-collab";
import { findDocSession, liveEditingOff, peekDocLive, prefetchDocLive } from "./doc-live-session";
import { useLiveDocTitle } from "./use-live-doc-title";
import { DocOutline, MIN_OUTLINE_HEADINGS, useDocOutline } from "./doc-outline";
import { DocCommentsPanel, groupDocThreads } from "./doc-comments-panel";
import {
  DOC_COMMENT_MAX_QUOTE,
  captureDocAnchor,
  docAnchorTooLong,
  type DocAnchor,
} from "./doc-comment-anchors";
import { useDocCommentHighlights } from "./use-doc-comment-highlights";
import { FindBar } from "../../issues/components/find-bar";
import { useInPageFind } from "../../issues/hooks/use-in-page-find";
import { useDuplicateDoc } from "./use-duplicate-doc";
import { MoveDialog } from "./move-dialog";
import {
  ConfirmVisibilityChangeDialog,
  DocVisibilityPopover,
  type VisibilityChangeTarget,
} from "./doc-visibility-controls";
import { DeleteDocDialog } from "./doc-tree";
import { useCanDeleteDoc, useCanReclaimDoc } from "./use-can-delete-doc";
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

export function DocPage({
  docId,
  restoreScroll = false,
  onDelete,
}: {
  docId: string;
  restoreScroll?: boolean;
  onDelete?: () => void;
}) {
  const wsId = useWorkspaceId();
  const { t } = useT("docs");
  const query = useQuery(docDetailOptions(wsId, docId));
  const liveSettled = useLiveInfoSettled(docId);
  const loadedDocId = query.data?.id ?? null;
  useEffect(() => {
    if (!wsId || !loadedDocId) return;
    useRecentVisitsStore.getState().recordVisit(wsId, { type: "doc", id: loadedDocId });
  }, [wsId, loadedDocId]);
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
  return (
    <DocEditor
      key={`${wsId}:${docId}`}
      doc={query.data}
      restoreScroll={restoreScroll}
      onDelete={onDelete}
    />
  );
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
  const docsTreeVisible = useV1DocsTreeVisible();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const summary = tree?.docs.find((d) => d.id === docId);
  const ancestors = folderAncestry(tree?.folders ?? [], summary?.folderId ?? null);
  const isPrivate = summary?.visibility === "private";
  return (
    <div className="flex h-full min-h-0 flex-col">
      <BreadcrumbHeader
        leading={docsTreeVisible ? false : undefined}
        segments={[
          {
            href: p.docs(),
            label: isPrivate ? (
              <span className="inline-flex items-center gap-1.5">
                <Lock className="size-3.5 text-faint-foreground" />
                <span>{t(($) => $.visibility.private)}</span>
              </span>
            ) : (
              t(($) => $.kb)
            ),
          },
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
      <div className="@container min-h-0 flex-1 overflow-auto [scrollbar-gutter:stable_both-edges]">
        <div aria-busy className={cn(READING_COLUMN, DOC_READING_GUTTER, "py-[var(--detail-page-padding-y,2rem)]")}>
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
// Count Unicode code points just like fieldlimit.DocLiveMaxChars. Most
// drafts fit even in UTF-16 units, so they need no scan.
const LIVE_MAX_CHARS = 65_536;
// Mod+Shift+M stays free on macOS/Windows/Linux across both Web and Desktop
// (unlike Mod+Alt+M, which macOS reserves for Minimize All).
export const DOC_COMMENT_SHORTCUT = createShortcutChord("M", { primary: true, shift: true });
const DRAFT_HIGHLIGHT_ID = "__doc_comment_draft__";
function overLiveLimit(text: string) {
  if (text.length <= LIVE_MAX_CHARS) return false;
  let count = 0;
  for (const _char of text) if (++count > LIVE_MAX_CHARS) return true;
  return false;
}

function DocEditor({
  doc,
  restoreScroll,
  onDelete,
}: {
  doc: Doc;
  restoreScroll: boolean;
  onDelete?: () => void;
}) {
  const { t } = useT("docs");
  const { t: tCommon } = useT("common");
  const { t: tEditor } = useT("editor");
  const locale = useLocale();
  const p = useWorkspacePaths();
  const wsId = useWorkspaceId();
  const docsTreeVisible = useV1DocsTreeVisible();
  const { data: tree } = useQuery(docTreeOptions(wsId));
  const { getActorName, isActorLoading } = useActorName();
  const timeAgo = useTimeAgo();
  // With live editing on, the shared document holds the body and saves
  // itself; only the title goes through the API. Until the page knows which
  // mode it is in, nothing is saved: the body is shown read-only and a typed
  // title is held.
  const collab = useDocCollab(doc.id, doc.content);
  const live = collab.mode === "live" ? collab : null;
  const solo = collab.mode === "solo";
  const { draft, status, tooLong, dirty, change, retry, saveOnLeave, reload, setAside } =
    useDocDraft(doc, solo);
  const liveTitle = useLiveDocTitle(doc, !!live);
  const queryClient = useQueryClient();
  const lastSynced = useRef<Doc | null>(null);
  if (live?.synced) lastSynced.current = doc;
  const longDraft = useMemo(() => solo && overLiveLimit(draft.content), [solo, draft.content]);
  // The live editor appears once its Tiptap instance exists; until then the
  // static copy stands in, so the body never goes blank.
  const [editorReadyFor, setEditorReadyFor] = useState<number | null>(null);
  const showLiveEditor = !!live?.ready && editorReadyFor === live.generation;
  useEffect(() => {
    if (solo) {
      const title = liveTitle.take();
      const content = collab.carried ?? null;
      if (title !== null || content !== null) {
        // An API write may have ended the live session. Never submit the
        // old editor's text against a newer revision received while offline.
        change(
          { ...(title !== null ? { title } : {}), ...(content !== null ? { content } : {}) },
          lastSynced.current ?? doc,
        );
      }
      if (lastSynced.current) {
        lastSynced.current = null;
        void queryClient.invalidateQueries({ queryKey: docKeys.detail(wsId, doc.id) });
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
  const liveEditor = useRef<ContentEditorRef>(null);
  const changeRef = useRef(change);
  changeRef.current = change;
  const flushSoloEditor = useCallback(() => {
    const content = soloEditor.current?.flushPendingUpdate();
    if (content != null) changeRef.current({ content });
  }, []);
  useEffect(() => {
    if (!solo) return;
    const onClose = () => {
      flushSoloEditor();
      saveOnLeave();
    };
    // Safari closes one of several tabs without a `pagehide`.
    window.addEventListener("beforeunload", onClose);
    window.addEventListener("pagehide", onClose);
    return () => {
      window.removeEventListener("beforeunload", onClose);
      window.removeEventListener("pagehide", onClose);
    };
  }, [solo, flushSoloEditor, saveOnLeave]);
  const liveSynced = !!live?.synced;
  useEffect(() => (liveSynced ? holdLiveDoc(doc.id) : undefined), [liveSynced, doc.id]);
  const [moving, setMoving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [visibilityTarget, setVisibilityTarget] =
    useState<VisibilityChangeTarget | null>(null);
  const canDelete = useCanDeleteDoc()(doc);
  const canReclaim = useCanReclaimDoc()(doc);
  const isPrivate = doc.visibility === "private";
  const ancestors = folderAncestry(tree?.folders ?? [], doc.folderId);
  const author = getActorName(doc.updatedByType, doc.updatedById);
  const navigation = useNavigation();
  const { getShareableUrl, searchParams } = navigation;
  const copyLink = () => {
    void copyText(getShareableUrl(p.docDetail(doc.id))).then((ok) => {
      if (ok) toast.success(t(($) => $.link_copied));
    });
  };
  const duplicateDoc = useDuplicateDoc();
  const duplicate = () =>
    void duplicateDoc(doc, {
      title: solo ? draft.title : liveTitle.value,
      // A solo draft may not be saved yet; live edits are saved on request.
      ...(solo ? { content: soloEditor.current?.flushPendingUpdate() ?? draft.content } : {}),
    });
  const { uploadWithToast } = useEditorUpload();
  const uploadFile = useCallback((file: File) => uploadWithToast(file), [uploadWithToast]);
  const scrollRef = useRef<HTMLDivElement>(null);
  const [scrollElement, setScrollElement] = useState<HTMLDivElement | null>(null);
  const restoreScrollRef = useRestoredScrollRef("doc-body");
  const attachScrollRef = useCallback(
    (element: HTMLDivElement | null) => {
      scrollRef.current = element;
      setScrollElement(element);
      if (restoreScroll) restoreScrollRef(element);
    },
    [restoreScroll, restoreScrollRef],
  );
  const bodyRef = useRef<HTMLDivElement>(null);
  // Changes when the body switches between the static copy and an editor.
  const bodyKey = solo ? "solo" : showLiveEditor ? live!.generation : "static";
  const outline = useDocOutline(bodyRef, scrollRef, bodyKey);
  const showOutline = outline.headings.length >= MIN_OUTLINE_HEADINGS;
  // Searches the body only: everything else in the scroll container opts out
  // with data-find-ignore.
  const find = useInPageFind({ container: scrollElement, contentKey: bodyKey });

  const reduceMotion = useReducedMotion();
  // Discussions. A link from the inbox names one with ?thread=.
  const { data: comments } = useQuery(docCommentsOptions(wsId, doc.id));
  const threads = useMemo(() => groupDocThreads(comments ?? []), [comments]);
  const linkedThread = searchParams.get("thread");
  const [commentsOpen, setCommentsOpen] = useState(!!linkedThread);
  const [activeThread, setActiveThread] = useState<string | null>(linkedThread);
  const [newAnchor, setNewAnchor] = useState<DocAnchor | null>(null);
  const newAnchorRef = useRef<DocAnchor | null>(null);
  newAnchorRef.current = newAnchor;
  const [composerFocusRequest, setComposerFocusRequest] = useState(0);
  useEffect(() => {
    if (!linkedThread) return;
    setCommentsOpen(true);
    setActiveThread(linkedThread);
  }, [linkedThread]);
  const openThreads = threads.filter((th) => !th.root.resolvedAt);
  const anchored = useMemo(() => {
    const list = threads
      .filter(
        (th) =>
          th.root.anchorQuote.trim().length > 0 &&
          (!th.root.resolvedAt || th.root.id === activeThread),
      )
      .map((th) => ({
        id: th.root.id,
        quote: th.root.anchorQuote,
        prefix: th.root.anchorPrefix,
        suffix: th.root.anchorSuffix,
      }));
    if (newAnchor) {
      list.push({
        id: DRAFT_HIGHLIGHT_ID,
        quote: newAnchor.quote,
        prefix: newAnchor.prefix,
        suffix: newAnchor.suffix,
      });
    }
    return list;
  }, [threads, activeThread, newAnchor]);
  const highlights = useDocCommentHighlights(
    bodyRef,
    anchored,
    newAnchor ? DRAFT_HIGHLIGHT_ID : activeThread,
    bodyKey,
  );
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
        // Say so before the comment is typed, not when it fails to post.
        if (docAnchorTooLong(anchor)) {
          toast.error(t(($) => $.comments.errors.quote_limit, { count: DOC_COMMENT_MAX_QUOTE }));
          return false;
        }
        setNewAnchor(anchor);
        setActiveThread(null);
        setCommentsOpen(true);
        setComposerFocusRequest((n) => n + 1);
        return true;
      },
    }),
    [t],
  );
  // Mod+Shift+M starts a comment anywhere on the doc: attaches the current text
  // selection when present, or clears any stale quote and focuses the
  // document-level composer when nothing is selected.
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (
        event.defaultPrevented ||
        isImeComposing(event) ||
        isShortcutRecorderTarget(event.target) ||
        isPortalLayerShortcutTarget(event.target)
      ) {
        return;
      }
      if (!shortcutMatchesEvent(DOC_COMMENT_SHORTCUT, event)) return;
      event.preventDefault();
      const root = bodyRef.current?.querySelector<HTMLElement>(".ProseMirror");
      const anchor = root ? captureDocAnchor(root, window.getSelection()) : null;
      if (anchor) {
        if (docAnchorTooLong(anchor)) {
          toast.error(t(($) => $.comments.errors.quote_limit, { count: DOC_COMMENT_MAX_QUOTE }));
          return;
        }
        // Collapse ProseMirror's selection (matching BubbleMenu's Comment button)
        // so the floating formatting toolbar dismisses and remote Yjs updates
        // cannot reopen it while the user writes their comment.
        soloEditor.current?.collapseSelection?.();
        liveEditor.current?.collapseSelection?.();
        window.getSelection()?.collapseToEnd();
        setNewAnchor(anchor);
      } else {
        setNewAnchor(null);
      }
      setActiveThread(null);
      setCommentsOpen(true);
      setComposerFocusRequest((n) => n + 1);
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [t]);
  // A click inside highlighted text opens its discussion; a click anywhere
  // else in the text lets go of the open one.
  const onBodyClick = () => {
    const selection = window.getSelection();
    if (!selection?.isCollapsed || !selection.anchorNode) return;
    const id = highlights.threadAt(selection.anchorNode, selection.anchorOffset);
    if (id && id !== DRAFT_HIGHLIGHT_ID) {
      setActiveThread(id);
      setCommentsOpen(true);
    } else {
      setActiveThread(null);
    }
  };
  const titleValue = solo ? draft.title : liveTitle.value;
  const headerTitle = titleValue.trim() || t(($) => $.untitled);
  // Hide open-elsewhere entries when already inside a dedicated doc window
  // (where `openInNewTab` is defined for child links, while `openDocInNewWindow`
  // is omitted). On Web (`openInNewTab` undefined) and Desktop main windows
  // (`openDocInNewWindow` defined), the matching actions stay available.
  const showOpenInNewTab =
    !navigation.openInNewTab || Boolean(navigation.openDocInNewWindow);
  const openInNewTab = () => {
    const path = p.docDetail(doc.id);
    if (navigation.openInNewTab) {
      navigation.openInNewTab(path, headerTitle, {
        activate: true,
        allowDuplicate: true,
      });
      return;
    }
    window.open(
      getShareableUrl(path),
      "_blank",
      "noopener",
    );
  };
  const openInNewWindow = navigation.openDocInNewWindow
    ? () => navigation.openDocInNewWindow?.(p.docDetail(doc.id), headerTitle)
    : undefined;
  const openInDesktop = navigation.openInDesktop
    ? () => {
        const basePath = p.docDetail(doc.id);
        const query = searchParams.toString();
        const isCurrentDoc = navigation.pathname === basePath;
        const suffix = isCurrentDoc
          ? `${query ? `?${query}` : ""}${navigation.hash ?? ""}`
          : "";
        navigation.openInDesktop?.(basePath + suffix);
      }
    : undefined;
  const docIssueCreate = useMemo(
    () => ({
      docId: doc.id,
      // The issue is shared: its backlink must not carry a private doc's title.
      docTitle: isPrivate ? tEditor(($) => $.mention.private_doc) : headerTitle,
    }),
    [doc.id, headerTitle, isPrivate, tEditor],
  );
  const settledMode = live
    ? live.connected && live.synced
      ? "live"
      : undefined
    : solo && status === "saved" && !dirty
      ? "solo"
      : undefined;
  return (
    <div className="flex h-full min-h-0 flex-col" data-doc-mode={settledMode}>
      <BreadcrumbHeader
        leading={docsTreeVisible ? false : undefined}
        segments={[
          {
            href: p.docs(),
            label: isPrivate ? (
              <span className="inline-flex items-center gap-1.5">
                <Lock className="size-3.5 text-faint-foreground" />
                <span>{t(($) => $.visibility.private)}</span>
              </span>
            ) : (
              t(($) => $.kb)
            ),
          },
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
              ) : status === "saved" ? (
                t(($) => $.editor.saved)
              ) : null}
            </span>
            )}
            {isPrivate && <DocVisibilityPopover docId={doc.id} />}
            <TooltipHint
              label={t(($) => $.comments.title)}
              shortcut={<ShortcutKeycaps shortcut={DOC_COMMENT_SHORTCUT} className="ml-1.5" />}
              side="bottom"
            >
              <Button
                size={openThreads.length > 0 ? "sm" : "icon-sm"}
                variant="ghost"
                aria-pressed={commentsOpen}
                className={cn(
                  "text-muted-foreground",
                  openThreads.length > 0 && "px-2",
                  commentsOpen && "bg-surface-selected text-foreground",
                )}
                onClick={() => {
                  const next = !commentsOpen;
                  setCommentsOpen(next);
                  if (!next) {
                    setNewAnchor(null);
                    setComposerFocusRequest(0);
                  } else if (openThreads.length === 0) {
                    setComposerFocusRequest((n) => n + 1);
                  }
                }}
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
                {(showOpenInNewTab || openInNewWindow || openInDesktop) && (
                  <>
                    {showOpenInNewTab && (
                      <DropdownMenuItem onClick={openInNewTab}>
                        <ExternalLink />
                        {t(($) => $.actions.open_in_new_tab)}
                      </DropdownMenuItem>
                    )}
                    {openInNewWindow && (
                      <DropdownMenuItem onClick={openInNewWindow}>
                        <AppWindow />
                        {t(($) => $.actions.open_in_new_window)}
                      </DropdownMenuItem>
                    )}
                    {openInDesktop && (
                      <DropdownMenuItem onClick={openInDesktop}>
                        <Monitor />
                        {tCommon(($) => $.navigation.open_in_desktop)}
                      </DropdownMenuItem>
                    )}
                    <DropdownMenuSeparator />
                  </>
                )}
                <DropdownMenuItem onClick={copyLink}>
                  <LinkIcon />
                  {t(($) => $.actions.copy_link)}
                </DropdownMenuItem>
                <DropdownMenuItem onClick={duplicate}>
                  <Copy />
                  {t(($) => $.actions.duplicate)}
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
                {isPrivate ? (
                  <DropdownMenuItem
                    onClick={() =>
                      setVisibilityTarget({
                        kind: "doc",
                        id: doc.id,
                        title: headerTitle,
                        targetFolderId: null,
                        targetVisibility: "workspace",
                      })
                    }
                  >
                    <Globe />
                    {t(($) => $.visibility.publish_to_workspace)}
                  </DropdownMenuItem>
                ) : canReclaim ? (
                  <DropdownMenuItem
                    onClick={() =>
                      setVisibilityTarget({
                        kind: "doc",
                        id: doc.id,
                        title: headerTitle,
                        targetFolderId: null,
                        targetVisibility: "private",
                      })
                    }
                  >
                    <Lock />
                    {t(($) => $.visibility.make_private)}
                  </DropdownMenuItem>
                ) : null}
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
      {longDraft && status !== "too_long" && status !== "conflict" && (
        <div role="status" className="border-b bg-muted/50 px-6 py-2 text-body text-muted-foreground">
          {t(($) => $.editor.solo_long, { max: LIVE_MAX_CHARS.toLocaleString(locale) })}
        </div>
      )}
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
      {solo && status === "too_long" && tooLong && (
        <div role="alert" className="border-b bg-warning/10 px-6 py-2 text-body">
          {tooLong.actual === undefined
            ? t(($) => $.editor.too_long_uncounted, { max: tooLong.max.toLocaleString(locale) })
            : t(($) => $.editor.too_long, {
                max: tooLong.max.toLocaleString(locale),
                actual: tooLong.actual.toLocaleString(locale),
              })}
        </div>
      )}
      <div className="relative flex min-h-0 flex-1 overflow-hidden">
      <div className="relative flex min-h-0 min-w-0 flex-1">
      <AnimatePresence initial={false}>
        {find.open && (
          <FindBar
            key="find-bar"
            find={find}
            placeholder={t(($) => $.find_placeholder)}
            className="absolute top-2 right-4 z-30"
          />
        )}
      </AnimatePresence>
      <div
        ref={attachScrollRef}
        data-tab-scroll-root={restoreScroll ? "doc-body" : undefined}
        className="@container min-h-0 min-w-0 flex-1 overflow-auto [scrollbar-gutter:stable_both-edges]"
      >
        <div className="flex min-h-full">
          <div className="min-w-0 flex-1">
            <div className={cn(READING_COLUMN, DOC_READING_GUTTER, "py-[var(--detail-page-padding-y,2rem)]")}>
              {draft.backup && (
                <details data-find-ignore className="mb-5 rounded-md border p-3 text-body">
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
              <div data-find-ignore className="mt-3 mb-[var(--detail-section-gap,2rem)] flex items-center gap-2 text-caption text-muted-foreground">
                <ActorAvatar
                  actorType={doc.updatedByType}
                  actorId={doc.updatedById}
                  size="xs"
                />
                {isActorLoading(doc.updatedByType) ? (
                  <Skeleton className="h-4 w-36" />
                ) : (
                  <>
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
                        {new Date(doc.updatedAt).toLocaleString(locale)}
                        <span className="text-muted-foreground">{t(($) => $.view_history)}</span>
                      </TooltipContent>
                    </Tooltip>
                  </>
                )}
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
                      (rendersAsPlainText(doc.content) ? (
                        <DocBodySkeleton className="min-h-80" />
                      ) : (
                        <ReadonlyContent content={doc.content} className="min-h-80" />
                      ))}
                    {live?.ready && (
                      <div hidden={!showLiveEditor} data-find-ignore={showLiveEditor ? undefined : true}>
                        <ContentEditor
                          ref={liveEditor}
                          key={live.generation}
                          collaboration={live.collaboration}
                          onReady={() => setEditorReadyFor(live.generation)}
                          selectionAction={commentAction}
                          docIssueCreate={docIssueCreate}
                          placeholder={t(($) => $.editor.placeholder)}
                          enableSlashCommands
                          slashCommandMode="blocks"
                          mentionHideGuests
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
                  docIssueCreate={docIssueCreate}
                  value={draft.content}
                  onUpdate={(content) => change({ content })}
                  flushPendingOnUnmount
                  placeholder={t(($) => $.editor.placeholder)}
                  enableSlashCommands
                  slashCommandMode="blocks"
                  mentionHideGuests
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
            <aside data-find-ignore className="hidden w-56 shrink-0 py-8 pr-6 @5xl:block">
              <DocOutline
                headings={outline.headings}
                scrollRef={scrollRef}
                onSelect={outline.scrollTo}
              />
            </aside>
          )}
        </div>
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
              focusRequest={composerFocusRequest}
              onActivate={activateThread}
              onDeactivate={() => setActiveThread(null)}
              onDraftDone={(id, submittedDraft) => {
                // Only clear the quote if the user hasn't already attached a
                // newer selection while this request was in flight.
                const nextAnchor = newAnchorRef.current === submittedDraft ? null : newAnchorRef.current;
                setNewAnchor((current) => (current === submittedDraft ? null : current));
                if (id && !nextAnchor) setActiveThread(id);
              }}
              onClearDraft={() => setNewAnchor(null)}
              onClose={() => {
                setCommentsOpen(false);
                setNewAnchor(null);
                setComposerFocusRequest(0);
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
      <ConfirmVisibilityChangeDialog
        target={visibilityTarget}
        onOpenChange={(open) => {
          if (!open) setVisibilityTarget(null);
        }}
      />
      <DeleteDocDialog
        target={deleting ? { kind: "doc", item: doc } : null}
        onOpenChange={setDeleting}
        onDeleted={onDelete}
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
  const notice = titleFailed ? (
    <Button size="xs" variant="ghost" onClick={onRetryTitle}>
      {t(($) => $.editor.title_save_failed)}
    </Button>
  ) : !connected && synced ? (
    t(($) => $.editor.reconnecting)
  ) : !synced && slow ? (
    t(($) => $.editor.connecting)
  ) : null;
  if (collaborators.length === 0 && !notice) return null;
  return (
    <span role="status" className="flex items-center gap-2 px-1 text-caption text-muted-foreground">
      {collaborators.length > 0 && (
        <span className="flex shrink-0 items-center -space-x-1" aria-label={t(($) => $.editor.editing_now)}>
          {collaborators.slice(0, 5).map((c) => (
            <Tooltip key={c.key}>
              <TooltipTrigger
                render={
                  <span
                    data-collaborator={c.name}
                    className="inline-flex rounded-full ring-2"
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
                    className="inline-flex h-4 min-w-4 items-center justify-center rounded-full bg-muted px-0.5 text-micro font-medium tabular-nums ring-2 ring-background"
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
      {notice}
    </span>
  );
}
