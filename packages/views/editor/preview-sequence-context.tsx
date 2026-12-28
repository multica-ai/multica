"use client";

/**
 * PreviewSequenceProvider — prev / next for the attachments of ONE surface
 * (MUL-5752, MUL-7642).
 *
 * A surface that can hold several attachments (an issue: description + every
 * comment; a chat session: every message) mounts this once with the ordered
 * sequence built by `collectPreviewSequence`. Opening any previewable
 * attachment inside — an image, a PDF, a Markdown report, an HTML file —
 * opens the shared viewer at its real position so the reader can page through
 * the rest of the surface's files.
 *
 * Why one provider instead of per-attachment state: `<Attachment>` owns a
 * private `useAttachmentPreview()` modal, which is right for a lone file but
 * cannot know what comes next. The provider hosts a single modal above every
 * attachment, so navigation state has exactly one owner.
 *
 * Two behaviours worth stating up front, both from the product brief:
 *
 *   - The sequence is FROZEN when the modal opens. New comments and streaming
 *     agent output keep arriving while a preview is open; recomputing live
 *     would shift "3 / 7" under the reader mid-look.
 *   - Boundaries DISABLE, they don't wrap. First file: no previous. Last
 *     file: no next.
 *
 * Attachments outside the sequence (an in-flight upload in a composer, a file
 * in a surface with no provider) are not an error: `openAt` reports false and
 * the caller falls back to its own single-file preview.
 *
 * A surface that knows more about its files than the sequence does (the issue
 * page: which comment a file came from, its earlier versions) supplies
 * `describeItem`, and `onOpenOverview` for a grid of everything (MUL-7649).
 * The viewer stays generic — it only renders the slots it is handed.
 */

import {
  createContext,
  use,
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type Dispatch,
  type ReactNode,
  type SetStateAction,
} from "react";
import { toast } from "sonner";
import {
  collectAttachmentSequence,
  indexOfImageKey,
  type ImageSequenceBlock,
  type ImageSequenceItem,
} from "@multica/core/attachments/image-sequence";
import type { Attachment } from "@multica/core/types";
import { useT } from "../i18n";
import {
  AttachmentPreviewModal,
  PreviewImagePrefetch,
  type PreviewCopyLinkAction,
  type PreviewLocateAction,
  type PreviewSource,
} from "./attachment-preview-modal";
import { ImageReplyContext } from "./image-reply";
import type { PreviewDock } from "./preview-dock";
import { canOpenPreview, getPreviewKind } from "./utils/preview";

/**
 * The sequence a web / desktop surface pages through: every attachment the
 * viewer can open, in render order.
 */
export function collectPreviewSequence(
  blocks: ReadonlyArray<ImageSequenceBlock | null | undefined>,
): ImageSequenceItem[] {
  return collectAttachmentSequence(blocks, ({ contentType, filename, hasRecord }) =>
    canOpenPreview(getPreviewKind(contentType, filename), hasRecord),
  );
}

/**
 * What the host surface adds to the viewer for the file on screen. Every
 * field is optional; the viewer renders the matching control only when set.
 */
export interface PreviewItemDetails {
  /** Rendered after the file name, e.g. a version switcher. */
  titleAccessory?: ReactNode;
  /** Body of the info panel, toggled with the top-bar button or `I`. */
  info?: ReactNode;
  /** Take the reader to where the file was posted. The viewer closes first. */
  locate?: PreviewLocateAction;
  /** Copy a link to the file. Unlike `locate`, the viewer stays open. */
  copyLink?: PreviewCopyLinkAction;
}

/** Handed to `describeItem` so its controls can move within the session. */
export interface PreviewSequenceControls {
  /** The frozen sequence this session pages through. */
  items: ReadonlyArray<ImageSequenceItem>;
  /** Move to `key`; false when it is not part of this session. */
  goTo: (key: string) => boolean;
  /**
   * Close the viewer. For controls in the info panel that take the reader
   * elsewhere on the page, which the viewer would otherwise cover.
   */
  close: () => void;
}

interface PreviewSequenceApi {
  /** File currently visible beside its source. */
  activeKey?: string;
  /**
   * Open the shared viewer at `key` — the attachment id, or the URL as written
   * in the body for references that don't resolve to a record.
   *
   * Returns false when the surface cannot handle this key. A resolved link
   * outside the sequence may still open by itself in the same dock.
   */
  openAt: (key: string, options?: OpenAtOptions) => boolean;
}

export interface OpenAtOptions {
  /**
   * The reader asked for this exact file (a link that names it), so a load
   * failure must not quietly show them a different one: stay on it and say
   * it failed, instead of skipping to the next loadable image.
   */
  stayOnError?: boolean;
  /** Fresh metadata for a pasted link outside the page's own sequence. */
  linkedAttachment?: Attachment;
  editing?: boolean;
}

const NO_SEQUENCE: PreviewSequenceApi = { openAt: () => false };

const PreviewSequenceContext = createContext<PreviewSequenceApi>(NO_SEQUENCE);

/**
 * Returns the surrounding surface's viewer, or a no-op handle when there is
 * no provider. Always safe to call — `openAt` reporting false is the
 * documented "not part of a sequence" answer, not a failure.
 */
export function usePreviewSequence(): PreviewSequenceApi {
  return use(PreviewSequenceContext);
}

function toPreviewSource(item: ImageSequenceItem): PreviewSource {
  if (item.attachment) return { kind: "full", attachment: item.attachment };
  return {
    kind: "url",
    url: item.url,
    filename: item.filename,
    // A body image's `filename` is its markdown caption — prose with no
    // extension to read — so say what it is instead of letting the modal
    // re-derive it (MUL-7518). A file card's name is a real filename.
    forceKind: item.imageByConstruction ? "image" : undefined,
  };
}

function previewKind(item: ImageSequenceItem) {
  if (item.imageByConstruction && !item.attachment) return "image";
  return getPreviewKind(item.attachment?.content_type ?? "", item.filename || item.url);
}

function isImageItem(item: ImageSequenceItem): boolean {
  return previewKind(item) === "image";
}

interface Session {
  dockHost?: HTMLElement;
  closing?: boolean;
  canReply?: boolean;
  linked?: boolean;
  /** Snapshot taken at open time — see the freeze note in the file header. */
  items: ImageSequenceItem[];
  index: number;
  /** The file opened with `stayOnError`; a load failure keeps it on screen. */
  pinnedKey?: string;
}

export function PreviewSequenceProvider({
  items,
  dock,
  scope,
  editableBlockId,
  fullscreen,
  describeItem,
  onOpenOverview,
  onOpened,
  onClosed,
  children,
}: {
  items: ReadonlyArray<ImageSequenceItem>;
  dock?: PreviewDock;
  scope?: string;
  /** The issue description is an always-on editor, even while reading. */
  editableBlockId?: string;
  /** The surface is already in an overview or following a deliverable link. */
  fullscreen?: boolean;
  describeItem?: (
    item: ImageSequenceItem,
    controls: PreviewSequenceControls,
  ) => PreviewItemDetails | undefined;
  /**
   * Show every file at once. The viewer closes and hands over the key it was
   * showing, so the overview can offer a way back to it.
   */
  onOpenOverview?: (currentKey: string) => void;
  /**
   * `openAt` opened the viewer. Called synchronously, inside `openAt`, so a
   * host can tell a handoff into the viewer from the reader leaving.
   */
  onOpened?: () => void;
  /** The viewer finished closing, by any means. */
  onClosed?: () => void;
  children: ReactNode;
}) {
  // A fullscreen image can cover a docked PDF. Keep independent snapshots
  // so neither the iframe nor its reading position changes underneath it.
  const [docked, setDocked] = useState<Session | null>(null);
  const [overlay, setOverlay] = useState<Session | null>(null);
  // Keep the reader's preference between files and across both viewers.
  const [infoOpen, setInfoOpen] = useState(false);
  const allowReply = !!use(ImageReplyContext) && !fullscreen;
  const itemsRef = useRef(items);
  itemsRef.current = items;
  const onOpenedRef = useRef(onOpened);
  onOpenedRef.current = onOpened;

  const startDock = fullscreen ? undefined : dock?.start;
  const closeDock = dock?.close;
  useEffect(() => () => closeDock?.(), [scope, closeDock]);
  const [previousScope, setPreviousScope] = useState(scope);
  if (previousScope !== scope) {
    setPreviousScope(scope);
    setDocked(null);
    setOverlay(null);
  }

  const openAt = useCallback<PreviewSequenceApi["openAt"]>((key, options) => {
    const linked = options?.linkedAttachment;
    if (linked && !startDock && !allowReply) return false;
    const snapshot = linked
      ? collectPreviewSequence([{ attachments: [linked] }])
      : [...itemsRef.current];
    const index = indexOfImageKey(snapshot, key);
    if (index < 0) return false;
    const item = snapshot[index]!;
    const reading = !options?.editing || (!!editableBlockId && item.blockId === editableBlockId);
    const dockHost = reading && isDocument(item) ? startDock?.(item.filename) : null;
    const canReply = reading && allowReply && isImageItem(item);
    if (linked && !dockHost && !canReply) return false;
    const show = dockHost ? setDocked : setOverlay;
    show({
      dockHost: dockHost ?? undefined,
      canReply,
      linked: !!linked,
      items: snapshot,
      index,
      pinnedKey: options?.stayOnError ? key : undefined,
    });
    onOpenedRef.current?.();
    return true;
  }, [startDock, editableBlockId, allowReply]);

  const activeKey = docked && dock?.active && !dock.collapsed && !dock.details
    ? docked.items[docked.index]?.key
    : undefined;
  const value = useMemo(() => ({ openAt, activeKey }), [openAt, activeKey]);
  const shared = { describeItem, onOpenOverview, onClosed, openAt, infoOpen, setInfoOpen };
  return (
    <PreviewSequenceContext.Provider value={value}>
      {children}
      {docked && dock && (
        <SessionViewer {...shared} session={docked} setSession={setDocked} dock={dock} covered={!!overlay} />
      )}
      {overlay && <SessionViewer {...shared} session={overlay} setSession={setOverlay} />}
    </PreviewSequenceContext.Provider>
  );
}

function isDocument(item: ImageSequenceItem) {
  const kind = previewKind(item);
  return kind === "markdown" || kind === "pdf";
}

function SessionViewer({
  session, setSession, dock, covered, describeItem, onOpenOverview, onClosed, openAt, infoOpen, setInfoOpen,
}: Pick<Parameters<typeof PreviewSequenceProvider>[0], "describeItem" | "onOpenOverview" | "onClosed"> & {
  session: Session;
  infoOpen: boolean;
  setInfoOpen: Dispatch<SetStateAction<boolean>>;
  setSession: Dispatch<SetStateAction<Session | null>>;
  dock?: PreviewDock;
  covered?: boolean;
  openAt: PreviewSequenceApi["openAt"];
}) {
  const { t } = useT("editor");
  const open = !session.closing;
  const close = () => setSession({ ...session, closing: true });
  // Fullscreen keeps the page's original sequence. In a split pane only
  // documents page in place. The file menu still offers every kind.
  const files = session.items;
  const split = !!dock;
  const items = useMemo(() => split ? files.filter(isDocument) : files, [files, split]);
  const current = files[session.index]!;
  const index = dock ? items.indexOf(current) : session.index;
  const select = useCallback((next: number) => {
    const item = files[next]!;
    if (dock && !isDocument(item)) return openAt(item.key);
    if (dock) dock.setFilename(item.filename);
    setSession((prev) => prev && { ...prev, index: next });
    return true;
  }, [files, dock, openAt, setSession]);

  // Images that failed to load this session. Kept out of navigation so a
  // deleted image can't trap the reader on a broken frame, and so the
  // auto-skip below can't bounce between two dead images forever. The ref is
  // the synchronous truth (an <img> can report failure more than once before
  // React re-renders); the state copy exists to drive that re-render.
  const brokenRef = useRef<Set<string>>(new Set());
  const [broken, setBroken] = useState<ReadonlySet<string>>(brokenRef.current);
  // Direction of the last move, so a load failure keeps skipping the way the
  // reader was already going.
  const directionRef = useRef<1 | -1>(1);

  const [snapshot, setSnapshot] = useState(files);
  if (snapshot !== files) {
    setSnapshot(files);
    brokenRef.current = new Set();
    setBroken(brokenRef.current);
    directionRef.current = 1;
  }
  const step = useCallback(
    (delta: 1 | -1, skip: ReadonlySet<string>) => {
      for (let i = index + delta; i >= 0 && i < items.length; i += delta) {
        if (!skip.has(items[i]!.key)) return i;
      }
      return -1;
    },
    [index, items],
  );
  const go = (delta: 1 | -1) => {
    const next = step(delta, brokenRef.current);
    if (next < 0) return;
    directionRef.current = delta;
    select(files.indexOf(items[next]!));
  };

  // A frame that fails to decode is skipped rather than left on screen: the
  // attachment was deleted, or its signed URL outlived the session. Advance
  // the way the reader was heading, then the other way, and only give up (and
  // leave the broken frame visible) when nothing loadable is left.
  const handleImageError = useCallback(() => {
    const failed = current;
    if (!failed || brokenRef.current.has(failed.key)) return;

    brokenRef.current = new Set(brokenRef.current).add(failed.key);
    setBroken(brokenRef.current);
    // The file the reader asked for by name: stay and show the failure on the
    // stage rather than swapping in a different image.
    if (failed.key === session.pinnedKey) return;
    toast.error(t(($) => $.image.unavailable));

    const forward = directionRef.current;
    const next = step(forward, brokenRef.current);
    const target =
      next >= 0
        ? next
        : step(forward === 1 ? -1 : 1, brokenRef.current);
    if (target >= 0) select(target);
  }, [current, session.pinnedKey, select, step, t]);

  const prevIndex = step(-1, broken);
  const nextIndex = step(1, broken);
  const goTo = (key: string) => {
    const next = indexOfImageKey(files, key);
    if (next < 0) return false;
    if (next === session.index) return true;
    directionRef.current = next > session.index ? 1 : -1;
    return select(next);
  };
  const details = session.linked ? undefined : describeItem?.(current, { items: files, goTo, close });
  const locate = details?.locate;
  return (
    <>
      <AttachmentPreviewModal
        source={toPreviewSource(current)}
        dock={dock}
        dockHost={session.dockHost}
        covered={covered}
        canReply={session.canReply}
        files={dock && files.length > 1 ? { names: files.map((item) => item.filename), select } : undefined}
        open={open}
        onClose={close}
        onExitComplete={() => {
          dock?.close();
          setSession(null);
          onClosed?.();
        }}
        onImageError={handleImageError}
        imageFailed={current.key === session.pinnedKey && broken.has(current.key)}
        titleAccessory={details?.titleAccessory}
        info={
          details?.info
            ? { content: details.info, open: infoOpen, onToggle: () => setInfoOpen((v) => !v) }
            : undefined
        }
        locate={
          locate
            ? {
                label: locate.label,
                onSelect: () => {
                  close();
                  locate.onSelect();
                },
              }
            : undefined
        }
        copyLink={details?.copyLink}
        onOpenOverview={
          onOpenOverview && !session.linked
            ? () => {
                close();
                onOpenOverview(current.key);
              }
            : undefined
        }
        sequence={
          items.length > 1
            ? {
                index,
                total: items.length,
                onPrev: prevIndex >= 0 ? () => go(-1) : undefined,
                onNext: nextIndex >= 0 ? () => go(1) : undefined,
              }
            : undefined
        }
      />
      {/* Warm the immediate image neighbours while a preview is open, so
          paging swaps from cache instead of waiting a network round-trip.
          Other kinds load on arrival — a PDF or a video is not worth
          fetching speculatively. Keyed mounts: moving re-targets the
          prefetch to the new neighbours. */}
      {open && prevIndex >= 0 && isImageItem(items[prevIndex]!) && (
        <PreviewImagePrefetch
          key={items[prevIndex]!.key}
          source={toPreviewSource(items[prevIndex]!)}
        />
      )}
      {open && nextIndex >= 0 && isImageItem(items[nextIndex]!) && (
        <PreviewImagePrefetch
          key={items[nextIndex]!.key}
          source={toPreviewSource(items[nextIndex]!)}
        />
      )}
    </>
  );
}
