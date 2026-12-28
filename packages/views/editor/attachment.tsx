"use client";

/**
 * Attachment — single unified renderer for every attachment surface.
 *
 * Takes one attachment-shaped input (a full record, a URL-only reference, or
 * an in-flight upload) and dispatches by PreviewKind:
 *
 *   - image  → ImageAttachmentView (figure + hover toolbar + lightbox via
 *              the shared AttachmentPreviewModal)
 *   - others → AttachmentCard (icon + filename + Eye/Download row), or
 *              AttachmentFileCard in the card layout
 *
 * An HTML file is a file like any other (MUL-7649): it shows as a card and
 * opens in the viewer. HTML meant to be read in place is written as a
 * ```html block in the body, which renders as a dynamic block.
 *
 * Call sites:
 *   - extensions/file-card.tsx FileCardView (Tiptap NodeView)
 *   - extensions/image-view.tsx ImageView (Tiptap NodeView)
 *   - rich-content/rich-content.tsx (markdown img + fileCard div renderers,
 *     serving Chat, Issue descriptions and Comments through one renderer)
 *   - issues/components/comment-card.tsx AttachmentList (standalone fallback)
 *
 * The component owns its own preview modal and download dispatcher — callers
 * just pass `attachment` and (for editor surfaces) optional editor chrome
 * hints (selected, editable, onDelete).
 */

import {
  Download,
  Eye,
  Image as ImageIcon,
  Loader2,
  Link as LinkIcon,
  Maximize2,
  Trash2,
} from "@multica/ui/icons";
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type MouseEvent,
  type ReactNode,
} from "react";
import { autoUpdate, computePosition, flip, hide, offset, shift } from "@floating-ui/dom";
import { toast } from "sonner";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { api } from "@multica/core/api";
import { useConfigStore } from "@multica/core/config";
import type { Attachment as AttachmentRecord } from "@multica/core/types";
import { isImeComposing } from "@multica/core/utils";
import {
  attachmentDownloadPath,
  attachmentIdFromDownloadURL,
  attachmentIdFromLocalUploadURL,
  attachmentIdFromStorageURL,
} from "@multica/core/types/attachment-url";
import { useT } from "../i18n";
import { DeferredTooltip } from "../common/deferred-tooltip";
import {
  ContextMenuScopeSubmenu,
  findContextMenuScope,
  useContextMenuScope,
  useScopeSubmenuFocus,
  type ResolvedContextMenuScope,
} from "../common/context-menu-scope";
import { dropdownPrimitives } from "../common/menu-primitives";
import { CLOSED_ROW_MENU, yieldsToTextMenu, type RowMenuState } from "../common/point-menu";
import { useAttachmentDownloadResolver } from "./attachment-download-context";
import { useAttachmentPreview } from "./attachment-preview-modal";
import { usePreviewSequence } from "./preview-sequence-context";
import { useImageThumbnails } from "./image-thumbnails-context";
import { OriginalImageMenu } from "./original-image-menu";
import {
  isObjectURL,
  useAttachmentThumbnailURL,
  useResignedInlineMedia,
} from "./hooks/use-inline-media-url";
import { useDownloadAttachment } from "./use-download-attachment";
import { AttachmentCard, AttachmentFileCard } from "./attachment-card";
import { useAttachmentDownloadState } from "./hooks/use-attachment-download-state";
import { canOpenPreview, getPreviewKind, type PreviewKind } from "./utils/preview";
import { imageDimensions } from "./utils/image-metadata";
import "./styles/attachment.css";

// Public API

export type AttachmentInput =
  // Server response in hand — full record. Used by AttachmentList and any
  // caller iterating a server-returned attachments[] array.
  | { kind: "record"; attachment: AttachmentRecord }
  // Markdown / Tiptap inline: only a URL + filename. Resolves to a full
  // record via the surrounding AttachmentDownloadProvider when available;
  // otherwise renders in URL-only mode (media types still preview from URL,
  // text types fall back to a download CTA).
  | {
      kind: "url";
      url: string;
      filename: string;
      contentType?: string;
      /** Editor in-flight state. Renders a loader placeholder. */
      uploading?: boolean;
      /**
       * Intrinsic pixel dimensions. Rendered as `<img width height>` so the
       * browser reserves the box before the image decodes — prevents the
       * layout shift that would otherwise push the caret out of view on paste.
       */
      width?: number;
      height?: number;
      /** User-chosen display width (px) from editor edge drag-resize. */
      displayWidth?: number;
      /** Optional inline caption (Markdown image `title`). */
      caption?: string;
      /**
       * Structural hint from the call site: "this slot is definitionally an
       * image / file / ...". Bypasses `getPreviewKind` autodetect, which
       * needs a filename or content-type and falls back to the file-card
       * chrome when neither is available. Required for callers that KNOW
       * the kind from context (markdown `![]()` is always an image; Tiptap
       * image NodeView is always an image) but receive only a URL with an
       * empty `alt`/`filename`.
       */
      forceKind?: PreviewKind;
    };

export interface AttachmentProps {
  attachment: AttachmentInput;
  /** Editor hint — when true, the image toolbar exposes Trash. */
  editable?: boolean;
  /** Editor hint — applies the "selected" visual to the image figure. */
  selected?: boolean;
  /** Editor hint — wired to Tiptap deleteNode(). */
  onDelete?: () => void;
  /** Editor hint — wired to Tiptap updateAttributes({ displayWidth }). */
  onResize?: (width: number | null) => void;
  /** Editor hint — wired to Tiptap updateAttributes({ title }). */
  onCaptionChange?: (caption: string) => void;
  /** Editor hint — return focus to the document after pressing Enter in caption. */
  onCaptionEnter?: () => void;
  /**
   * "block" (default) renders each kind at full width, as a body renders it.
   * "card" is the form a list of standalone attachments lays out: an image
   * keeps its full size up to a height cap, any other file becomes a card.
   */
  layout?: "block" | "card";
  /** Card layout only — rendered after the file name, e.g. a version badge. */
  badge?: ReactNode;
  className?: string;
}

interface Normalized {
  filename: string;
  contentType: string;
  url: string;
  attachmentId?: string;
  record?: AttachmentRecord;
  uploading: boolean;
  width?: number;
  height?: number;
  displayWidth?: number;
  caption?: string;
}

function recordImageFields(
  record: AttachmentRecord | undefined,
): Pick<Normalized, "width" | "height"> {
  if (!record) return {};
  const dims = imageDimensions(record);
  return {
    width: dims?.width,
    height: dims?.height,
  };
}

function normalize(
  input: AttachmentInput,
  resolve: (url: string) => AttachmentRecord | undefined,
  cdnDomain: string,
  cdnSigned: boolean,
): Normalized {
  if (input.kind === "record") {
    return {
      filename: input.attachment.filename,
      contentType: input.attachment.content_type,
      url: absolutizeMediaURL(
        pickInlineMediaURL(input.attachment, input.attachment.url, cdnDomain, cdnSigned),
      ),
      attachmentId: input.attachment.id,
      record: input.attachment,
      uploading: false,
      ...recordImageFields(input.attachment),
    };
  }
  const record = input.url ? resolve(input.url) : undefined;
  const fromRecord = recordImageFields(record);
  const ownSize = input.width !== undefined || input.height !== undefined;
  return {
    filename: input.filename || record?.filename || "",
    contentType: input.contentType || record?.content_type || "",
    // When the markdown URL resolved to an attachment record, swap to
    // the record's freshly-loadable URL. The persisted markdown URL
    // (`/api/attachments/<id>/download` for new content; raw stored URL
    // for legacy) is correct as a stable reference but doesn't
    // necessarily load as a native <img>/<video> resource for every
    // client — token-mode clients can't attach an Authorization header
    // to bare /api/* fetches, and a CloudFront-signed `download_url`
    // is the only working media src in that mode. `pickInlineMediaURL`
    // picks the URL with embedded credentials when one exists and
    // falls back to the input URL otherwise so legacy / unresolved
    // markdown stays on its existing path. See MUL-3130 review.
    //
    // After picking the credential-bearing URL we run the absolutize
    // pass so a site-relative `/api/attachments/...` or `/uploads/...`
    // path becomes a proper origin-bearing URL when the renderer's
    // document origin doesn't proxy /api or /uploads to the API host
    // (Electron desktop, mobile webview). Web with a same-origin
    // proxy keeps `apiBaseUrl=""` and the helper is a no-op there.
    // See MUL-3192 — quick-create modal regressed because the freshly-
    // uploaded image URL stayed site-relative and Electron's renderer
    // origin (file://) couldn't load it.
    url: absolutizeMediaURL(
      record ? pickInlineMediaURL(record, input.url, cdnDomain, cdnSigned) : input.url,
    ),
    attachmentId: record?.id,
    record,
    uploading: !!input.uploading,
    width: ownSize ? input.width : fromRecord.width,
    height: ownSize ? input.height : fromRecord.height,
    displayWidth: input.displayWidth,
    caption: input.caption,
  };
}

// absolutizeMediaURL is the legacy-compat fallback for old markdown bodies
// that persisted a site-relative `/api/attachments/<id>/download` or
// `/uploads/<key>` URL.
//
// The current (post-MUL-3192) write path persists an absolute URL chosen
// server-side by `buildMarkdownURL` (see server/internal/handler/file.go),
// so new content already loads natively on every client. This helper only
// matters for content written BEFORE MUL-3192 — those bodies still carry
// the old relative shape, and rendering them on a surface whose document
// origin is NOT the API host (Electron desktop, mobile webview) needs the
// API base URL pinned in at render time.
//
// On web, `api.getBaseUrl()` is empty (the Next.js rewrite proxies /api/*
// to the API host server-side), so this is a no-op there.
//
// http(s)://, blob:, and data: URLs are passed through unchanged — they
// already carry their own origin.
function absolutizeMediaURL(rawUrl: string): string {
  if (!rawUrl) return rawUrl;
  if (/^https?:\/\//i.test(rawUrl)) return rawUrl;
  if (/^blob:/i.test(rawUrl) || /^data:/i.test(rawUrl)) return rawUrl;
  if (!rawUrl.startsWith("/")) return rawUrl;
  // The api singleton is a Proxy that returns `undefined` for any property
  // access before `setApiInstance()` runs (boot ordering, SSR). Optional
  // chaining lets us cope with that without throwing — pre-init renders
  // simply keep the site-relative path.
  const baseUrl = (api.getBaseUrl?.() ?? "").replace(/\/+$/, "");
  if (!baseUrl) return rawUrl;
  return `${baseUrl}${rawUrl}`;
}

// pickInlineMediaURL chooses a URL usable by native media loads, which cannot
// attach the API client's Authorization header. Signed download URLs are suitable
// for rendering but must not replace durable Markdown references.
//
// Use known public/CDN URLs directly only when cdn_signed is false; unsigned URLs
// on a private CDN fail even when the domain matches. Historical local uploads
// use the authenticated API. Otherwise prefer the server's markdown_url,
// then legacy storage URLs, then the original input.
function pickInlineMediaURL(
  record: AttachmentRecord,
  fallback: string,
  cdnDomain: string,
  cdnSigned: boolean,
): string {
  const dl = record.download_url ?? "";
  if (
    /^https?:\/\//i.test(dl) &&
    /[?&](Signature|X-Amz-Signature|Key-Pair-Id|Expires|X-Amz-Expires)=/i.test(dl)
  ) {
    return dl;
  }
  if (attachmentIdFromLocalUploadURL(record.url)) return attachmentDownloadPath(record.id);
  if (!cdnSigned && storageURLMatchesCdnDomain(record.url, cdnDomain)) return record.url;
  if (record.markdown_url) return record.markdown_url;
  if (record.url) return record.url;
  return fallback;
}

function storageURLMatchesCdnDomain(rawURL: string, cdnDomain: string): boolean {
  const expected = normalizeHost(cdnDomain);
  if (!rawURL || !expected) return false;
  try {
    const u = new URL(rawURL);
    if (u.protocol !== "http:" && u.protocol !== "https:") return false;
    if (normalizeHost(u.hostname) !== expected) return false;
    return !hasExpiringSignatureQuery(u.searchParams);
  } catch {
    return false;
  }
}

function normalizeHost(host: string): string {
  return host.trim().toLowerCase().replace(/\.$/, "");
}

function hasExpiringSignatureQuery(q: URLSearchParams): boolean {
  for (const key of [
    "Signature",
    "X-Amz-Signature",
    "Key-Pair-Id",
    "Expires",
    "X-Amz-Expires",
  ]) {
    if (q.has(key)) return true;
  }
  return false;
}

// Dispatcher

export function Attachment({
  attachment,
  editable,
  selected,
  onDelete,
  onResize,
  onCaptionChange,
  onCaptionEnter,
  layout = "block",
  badge,
  className,
}: AttachmentProps) {
  const { t } = useT("editor");
  const copyLink = useCopyAttachmentLink();
  const { resolveAttachment, openByUrl, isLoading: attachmentsLoading } = useAttachmentDownloadResolver();
  const cdnDomain = useConfigStore((s) => s.cdnDomain);
  const cdnSigned = useConfigStore((s) => s.cdnSigned);
  const download = useDownloadAttachment();
  const preview = useAttachmentPreview();
  const sequence = usePreviewSequence();

  const state = normalize(attachment, resolveAttachment, cdnDomain, cdnSigned);
  const forceKind =
    attachment.kind === "url" ? attachment.forceKind : undefined;
  const kind =
    forceKind ??
    (state.filename || state.contentType
      ? getPreviewKind(state.contentType, state.filename)
      : null);
  // Where the surface asks for thumbnails, a large image paints the server's
  // downscaled copy and never loads its original; a failed thumbnail falls
  // back to the original.
  const preferThumbnails = useImageThumbnails();
  const [failedThumbnail, setFailedThumbnail] = useState<string | null>(null);
  const thumbnailPath = state.record?.thumbnail_url ?? "";
  const wantsThumbnail =
    kind === "image" &&
    preferThumbnails &&
    !editable &&
    !state.uploading &&
    !!state.attachmentId &&
    !!thumbnailPath &&
    failedThumbnail !== thumbnailPath;
  const thumbnail = useAttachmentThumbnailURL(
    state.attachmentId ?? "",
    thumbnailPath,
    wantsThumbnail,
  );
  const showThumbnail = wantsThumbnail && !thumbnail.failed;
  // When the surrounding issue's attachment list is still loading, hold managed
  // inline image URLs briefly until the batch metadata arrives with signed
  // download_urls and intrinsic dimensions — prevents premature N+1 re-sign
  // requests and double downloads (MUL-10893).
  const awaitingRecord =
    kind === "image" &&
    attachment.kind === "url" &&
    !state.uploading &&
    !state.record &&
    attachmentsLoading &&
    (attachmentIdFromDownloadURL(attachment.url) !== undefined ||
      attachmentIdFromLocalUploadURL(attachment.url) !== undefined ||
      attachmentIdFromStorageURL(attachment.url, cdnDomain) !== undefined);
  // An image that reaches the reader without a pixel size keeps one box for as
  // long as it is mounted: loading, failing, or a record that arrives later (a
  // streamed reply gets its attachments when it settles) must not move the text
  // around it. A chosen display width alone does not give the height, so it
  // only sets the width of that box. An editor lets the image find its own
  // shape, to resize it.
  const imageKey = attachment.kind === "url" ? attachment.url : attachment.attachment.id;
  const [boxedKey, setBoxedKey] = useState<string | null>(null);
  const lacksSize = !(state.width && state.height);
  if (
    kind === "image" && lacksSize && !editable && !state.uploading && !awaitingRecord &&
    boxedKey !== imageKey
  ) {
    setBoxedKey(imageKey);
  }
  const boxed = !editable && boxedKey === imageKey;
  // The picked URL may still be the auth-gated API endpoint (reopened drafts
  // whose persisted record has no signed download_url). Upgrade it to a
  // freshly signed URL on clients that can't load the endpoint natively, or —
  // on deployments that have no signed URL to give — to an object URL built
  // from the authenticated byte fetch. Only the image branch renders a native
  // resource load, so only it opts into that byte fetch.
  const { url: mediaUrl, pending: mediaPending } = useResignedInlineMedia(
    state.attachmentId,
    state.url,
    kind === "image",
    { enabled: !showThumbnail && !awaitingRecord },
  );
  // Never hand an unauthenticated /api/attachments/<id>/download URL to <img>
  // while the upgrade is still in flight: on token-mode / cross-origin clients
  // it immediately 401s, marks `data-loaded`, and flashes a broken-image icon
  // before the signed/blob URL arrives (MUL-10893).
  const imageSrc = awaitingRecord
    ? ""
    : showThumbnail
      ? thumbnail.url
      : mediaPending
        ? ""
        : mediaUrl;
  const [imageMenu, setImageMenu] = useState<RowMenuState>(CLOSED_ROW_MENU);
  const [outerScope, setOuterScope] = useState<ResolvedContextMenuScope["submenu"]>(null);
  const outerScopeFocus = useScopeSubmenuFocus(outerScope);
  // Object URLs are session-local, so anything that hands a URL to the user or
  // to another surface keeps the durable pick instead.
  const shareUrl = !mediaUrl || isObjectURL(mediaUrl) ? state.url : mediaUrl;

  // Identity this attachment has in the surrounding surface's sequence: the
  // attachment id once the URL resolves to a record, otherwise the URL as the
  // renderer received it — the same pair `collectAttachmentSequence` keys on.
  const sequenceKey =
    state.attachmentId ?? (attachment.kind === "url" ? attachment.url : "");

  const previewed = sequence.activeKey === sequenceKey;
  const openPreview = () => {
    // Inside an issue / chat, a file opens the surface's shared viewer at its
    // real position so the reader can page through the rest. Anything the
    // sequence doesn't know — a composer's in-flight upload, a surface with no
    // provider — falls through to the single-file preview below.
    if (kind) {
      const opened = editable
        ? sequence.openAt(sequenceKey, { editing: true })
        : sequence.openAt(sequenceKey);
      if (opened) return;
    }
    if (state.record) {
      preview.tryOpen({
        kind: "full",
        attachment: {
          ...state.record,
          download_url: mediaUrl || state.record.download_url,
        },
      });
      return;
    }
    if (mediaUrl) {
      preview.tryOpen({
        kind: "url",
        url: isObjectURL(mediaUrl) ? state.url : mediaUrl,
        filename: state.filename,
        // This dispatcher has already decided what the slot is — from the
        // call site's `forceKind`, or from a content-type the modal's
        // URL-only source doesn't carry. Hand that answer over instead of
        // letting the modal re-guess from `filename`, which for a body image
        // is the markdown caption (MUL-7518).
        forceKind: kind ?? undefined,
      });
    }
  };

  const handleDownload = () => {
    // A CDN storage URL that didn't resolve against this surface's
    // attachments (e.g. an image quoted from another comment) still names
    // its attachment id, so re-sign it instead of opening the bare URL,
    // which a signed CDN rejects outside the app.
    const attachmentId =
      state.attachmentId ??
      attachmentIdFromDownloadURL(shareUrl) ??
      attachmentIdFromLocalUploadURL(shareUrl) ??
      attachmentIdFromStorageURL(shareUrl, cdnDomain);
    if (attachmentId) {
      return download(attachmentId);
    }
    if (shareUrl) return openByUrl(shareUrl);
  };

  const canPreview =
    kind === "image"
      ? !!(mediaUrl || state.url)
      : !!shareUrl && canOpenPreview(kind, !!state.attachmentId);
  const canDownload = !!shareUrl || !!state.attachmentId;
  // Read-only content offers these on right-click too; an editor keeps its
  // edit menu.
  const scopeRef = useContextMenuScope(() => {
    if (editable || state.uploading) return null;
    const contentActions = [
      canPreview && {
        key: "preview",
        icon: <Eye className="size-3.5" />,
        label: t(($) => $.attachment.preview),
        onSelect: openPreview,
      },
      canDownload && {
        key: "download",
        icon: <Download className="size-3.5" />,
        label: t(($) => $.image.download),
        onSelect: () => void handleDownload(),
      },
      shareUrl && {
        key: "copy-link",
        icon: <LinkIcon className="size-3.5" />,
        label: t(($) => $.image.copy_link),
        onSelect: () => void copyLink(shareUrl),
      },
    ].filter((item) => !!item);
    return { contentActions };
  }, { content: !editable });

  if (kind === "image") {
    const openImageMenu = (event: MouseEvent<HTMLElement>) => {
      if (yieldsToTextMenu(event.target as Element)) return;
      event.preventDefault();
      // The comment around the image, read when the menu opens.
      setOuterScope(findContextMenuScope(event.currentTarget.parentElement).submenu);
      setImageMenu({ open: true, point: { x: event.clientX, y: event.clientY } });
    };
    return (
      <>
        <ImageAttachmentView
          src={imageSrc}
          linkUrl={shareUrl}
          alt={state.filename}
          uploading={state.uploading}
          width={boxed ? undefined : state.width}
          height={boxed ? undefined : state.height}
          boxed={boxed}
          displayWidth={state.displayWidth}
          caption={state.caption}
          editable={editable}
          selected={selected}
          onView={openPreview}
          onDownload={handleDownload}
          onDelete={onDelete}
          onResize={onResize}
          onCaptionChange={onCaptionChange}
          onCaptionEnter={onCaptionEnter}
          onError={showThumbnail ? () => setFailedThumbnail(thumbnailPath) : undefined}
          onContextMenu={showThumbnail ? openImageMenu : undefined}
          scopeRef={scopeRef}
          className={cn(layout === "card" && "image-standalone", className)}
        />
        {showThumbnail && imageMenu.point && (
          <OriginalImageMenu
            attachmentId={state.attachmentId!}
            link={shareUrl}
            menu={imageMenu}
            onOpenChange={(open) => setImageMenu((current) => ({ ...current, open }))}
            onView={openPreview}
            onDownload={() => void handleDownload()}
            trailing={
              <ContextMenuScopeSubmenu
                submenu={outerScopeFocus.submenu}
                primitives={dropdownPrimitives}
              />
            }
            finalFocus={outerScopeFocus.finalFocus}
          />
        )}
        {preview.modal}
      </>
    );
  }

  if (layout === "card") {
    return (
      <>
        <AttachmentFileCard
          previewed={previewed}
          filename={state.filename}
          contentType={state.contentType}
          sizeBytes={state.record?.size_bytes}
          // Same gate as the row's Eye button: text kinds need the record.
          canPreview={canPreview}
          canDownload={canDownload}
          scopeRef={scopeRef}
          uploading={state.uploading}
          badge={badge}
          onPreview={openPreview}
          onDownload={handleDownload}
          onDelete={editable ? onDelete : undefined}
        />
        {preview.modal}
      </>
    );
  }

  return (
    <>
      <AttachmentCard
        previewed={previewed}
        filename={state.filename}
        contentType={state.contentType}
        attachmentId={state.attachmentId}
        href={shareUrl || undefined}
        uploading={state.uploading}
        onPreview={openPreview}
        onDownload={handleDownload}
        onDelete={editable ? onDelete : undefined}
        scopeRef={scopeRef}
      />
      {preview.modal}
    </>
  );
}

function useCopyAttachmentLink() {
  const { t } = useT("editor");
  return async (url: string) => {
    if (await copyText(url)) {
      toast.success(t(($) => $.image.link_copied));
    } else {
      toast.error(t(($) => $.image.copy_link_failed));
    }
  };
}

// ImageAttachmentView — inline image with hover toolbar
//
// DOM and styling are intentionally a direct port of the original
// extensions/image-view.tsx <figure> structure. Shared visual styles live in
// styles/attachment.css under `.image-figure / .image-content / .image-toolbar`
// so standalone surfaces (chat messages, AttachmentList) get identical visuals
// without depending on the editor stylesheet being imported elsewhere.

interface ImageAttachmentViewProps {
  src: string;
  /**
   * URL handed to the user by Copy Link. Splits from `src` only when `src` is
   * a session-local object URL (proxy-mode byte fallback) — pasting a `blob:`
   * URL anywhere outside this renderer resolves to nothing.
   */
  linkUrl: string;
  alt: string;
  uploading: boolean;
  width?: number;
  height?: number;
  /** Pixel size unknown: hold the fixed box, whatever loads into it. */
  boxed?: boolean;
  displayWidth?: number;
  caption?: string;
  editable?: boolean;
  selected?: boolean;
  onView: () => void;
  onDownload: () => void | Promise<unknown>;
  onDelete?: () => void;
  onResize?: (width: number | null) => void;
  onCaptionChange?: (caption: string) => void;
  onCaptionEnter?: () => void;
  /** Called when `src` fails to load. */
  onError?: () => void;
  /** Replaces the host's right-click menu on the image. */
  onContextMenu?: (event: MouseEvent<HTMLElement>) => void;
  /** Registers the image with the right-click menu. */
  scopeRef?: (element: HTMLElement | null) => void;
  className?: string;
}

const IMAGE_MIN_WIDTH = 160;

function ImageAttachmentView({
  src,
  linkUrl,
  alt,
  uploading,
  width,
  height,
  boxed,
  displayWidth,
  caption,
  editable,
  selected,
  onView,
  onDownload,
  onDelete,
  onResize,
  onCaptionChange,
  onCaptionEnter,
  onError,
  onContextMenu,
  scopeRef,
  className,
}: ImageAttachmentViewProps) {
  const { t } = useT("editor");
  const copyLink = useCopyAttachmentLink();
  const handleCopyLink = () => copyLink(linkUrl);
  const figureRef = useRef<HTMLSpanElement>(null);
  const toolbarRef = useRef<HTMLSpanElement>(null);
  const [toolbarActivation, setToolbarActivation] = useState<"hover-or-focus" | "touch" | null>(null);
  const showToolbar = () => setToolbarActivation((activation) => activation ?? "hover-or-focus");
  const hideToolbarIfIdle = (event?: "pointerleave" | "blur") => {
    const figure = figureRef.current;
    if (!figure) return;
    const hovered = event !== "pointerleave" && figure.matches(":hover");
    const keyboardFocused = event !== "blur" && figure.querySelector(":focus-visible") !== null;
    setToolbarActivation((activation) => {
      // A touch tap emits pointerleave as soon as the finger lifts.
      if (activation === "touch") return event === "blur" ? null : activation;
      return hovered || keyboardFocused ? activation : null;
    });
  };
  // Chromium can omit pointerleave when the hovered download button becomes disabled.
  const { downloading, handleDownload } = useAttachmentDownloadState(() =>
    onDownload()?.finally(hideToolbarIfIdle),
  );
  const hasToolbar = !uploading && !!src;
  const toolbarOpen = hasToolbar && (toolbarActivation !== null || downloading);

  useEffect(() => {
    const figure = figureRef.current;
    if (toolbarActivation !== "touch" || !figure) return;

    const onOutsidePointerDown = (event: PointerEvent) => {
      if (!event.composedPath().includes(figure)) {
        setToolbarActivation((activation) => activation === "touch" ? null : activation);
      }
    };
    const ownerDocument = figure.ownerDocument;
    ownerDocument.addEventListener("pointerdown", onOutsidePointerDown, true);
    return () => ownerDocument.removeEventListener("pointerdown", onOutsidePointerDown, true);
  }, [toolbarActivation]);

  useEffect(() => {
    const figure = figureRef.current;
    const toolbar = toolbarRef.current;
    if (!toolbarOpen || !figure || !toolbar) return;

    const boundary = { padding: 4, altBoundary: true };
    let active = true;
    toolbar.dataset.placement = "pending";
    const cleanup = autoUpdate(figure, toolbar, () => {
      void computePosition(figure, toolbar, {
        strategy: "fixed",
        placement: "top",
        middleware: [
          offset(4),
          flip({ ...boundary, crossAxis: false }),
          shift(({ rects }) => ({
            ...boundary,
            // After trying both sides, a tall figure can spare room for reachable controls.
            crossAxis: rects.reference.height >= rects.floating.height * 2,
          })),
          hide(),
        ],
      }).then(({ x, y, placement, middlewareData }) => {
        if (!active) return;
        toolbar.style.setProperty("--image-toolbar-x", `${x}px`);
        toolbar.style.setProperty("--image-toolbar-y", `${y}px`);
        toolbar.dataset.placement = middlewareData.hide?.referenceHidden ? "pending" : placement;
      });
    });
    return () => {
      active = false;
      cleanup();
      delete toolbar.dataset.placement;
    };
  }, [toolbarOpen]);

  // Click on figure opens the preview only in non-editor / non-uploading
  // surfaces — inside the editor we let ProseMirror own the click for
  // selection / cursor placement and route preview through the explicit
  // Maximize button. The CSS rule `.image-figure[data-clickable="true"] {
  // cursor: zoom-in }` keys off this same flag for the cursor affordance.
  const clickable = !editable && !uploading;

  // An image that has not loaded has no size of its own (the figure shrinks
  // to it), so its box is reserved up front: from its pixel size when known,
  // otherwise as a fixed-ratio placeholder. Once anything has painted, the
  // placeholder follows the image, unless the box is fixed (`boxed`).
  const [loadedSrc, setLoadedSrc] = useState<string | null>(null);
  const loaded = !!src && loadedSrc === src;
  const [failedSrc, setFailedSrc] = useState<string | null>(null);
  const failed = !!src && failedSrc === src;
  const imgRef = useCallback((img: HTMLImageElement | null) => {
    if (img?.complete && img.naturalWidth > 0) setLoadedSrc(src);
  }, [src]);

  // Edge drag-resize state (editable surfaces only).
  const [dragState, setDragState] = useState<{ width: number; pct: number } | null>(null);
  const [captionDraft, setCaptionDraft] = useState(caption ?? "");
  const [captionFocused, setCaptionFocused] = useState(false);
  const resizeCleanupRef = useRef<(() => void) | null>(null);

  useEffect(() => {
    return () => {
      resizeCleanupRef.current?.();
      resizeCleanupRef.current = null;
    };
  }, []);

  useEffect(() => {
    if (!captionFocused) setCaptionDraft(caption ?? "");
  }, [caption, captionFocused]);

  const canResize = !!editable && !uploading && !!onResize;
  const startResize = (side: "left" | "right", event: React.PointerEvent<HTMLSpanElement>) => {
    if (!canResize || !figureRef.current) return;
    event.preventDefault();
    event.stopPropagation();
    resizeCleanupRef.current?.();
    const handle = event.currentTarget;
    handle.setPointerCapture?.(event.pointerId);
    const startX = event.clientX;
    const figureRect = figureRef.current.getBoundingClientRect();
    const startWidth = figureRect.width;
    const initialWidth = Math.round(startWidth);
    const parentWidth =
      figureRef.current.parentElement?.getBoundingClientRect().width || startWidth;
    const maxWidth = Math.max(IMAGE_MIN_WIDTH, Math.round(parentWidth));
    let latestWidth = initialWidth;
    let moved = false;

    const cleanup = () => {
      window.removeEventListener("pointermove", onMove);
      window.removeEventListener("pointerup", onPointerUp);
      window.removeEventListener("pointercancel", onPointerCancel);
      if (resizeCleanupRef.current === cleanup) {
        resizeCleanupRef.current = null;
      }
    };

    const onMove = (moveEvent: PointerEvent) => {
      const dx = moveEvent.clientX - startX;
      if (!moved && Math.abs(dx) < 2) return;
      moved = true;
      // Figures are centered inside `.image-node`, so pulling one edge grows
      // both sides equally (2× delta keeps the edge pinned under the cursor).
      const signed = side === "right" ? dx * 2 : -dx * 2;
      latestWidth = Math.round(
        Math.min(maxWidth, Math.max(IMAGE_MIN_WIDTH, startWidth + signed)),
      );
      const pct = Math.min(100, Math.max(1, Math.round((latestWidth / maxWidth) * 100)));
      setDragState({ width: latestWidth, pct });
    };

    const onPointerUp = () => {
      cleanup();
      setDragState(null);
      if (moved && latestWidth !== initialWidth) {
        onResize?.(latestWidth);
      }
    };

    const onPointerCancel = () => {
      cleanup();
      setDragState(null);
    };

    resizeCleanupRef.current = cleanup;
    window.addEventListener("pointermove", onMove);
    window.addEventListener("pointerup", onPointerUp);
    window.addEventListener("pointercancel", onPointerCancel);
  };

  const activeWidth = dragState?.width ?? displayWidth;
  const sized = !!width && !!height;
  const pending = boxed || ((!loaded || failed) && !sized && !activeWidth);
  const sizeStyle: CSSProperties | undefined = (() => {
    const vars: Record<string, string> = {};
    if (sized) {
      vars["--image-width"] = `${width}px`;
      vars["--image-aspect"] = `${width! / height!}`;
    }
    if (activeWidth) {
      vars["--image-display-width"] = `${activeWidth}px`;
    }
    return Object.keys(vars).length > 0 ? (vars as CSSProperties) : undefined;
  })();

  const showCaptionEditor = !!editable && !uploading && !!onCaptionChange && (selected || captionFocused || !!captionDraft);
  const showReadonlyCaption = !editable && !!caption;

  // DOM mirrors the original ReadonlyImage (span-only chain so it stays
  // valid HTML5 when rendered inside a markdown <p>). In editor surfaces
  // the NodeViewWrapper still emits its own outer .image-node div around
  // this — the duplicate `image-node` class is harmless.
  return (
    <span ref={scopeRef} className="image-node" onContextMenu={onContextMenu}>
      <span
        ref={figureRef}
        className={cn(
          "image-figure",
          selected && editable && "image-selected",
          dragState && "image-resizing",
          className,
        )}
        data-clickable={clickable || undefined}
        data-sized={sized || undefined}
        data-display-sized={activeWidth ? "" : undefined}
        data-pending={pending || undefined}
        data-boxed={boxed || undefined}
        data-failed={failed || undefined}
        data-loading={!loaded || undefined}
        style={sizeStyle}
        contentEditable={false}
        onClick={clickable ? onView : undefined}
        onPointerEnter={(event) => {
          if (!editable || event.pointerType !== "touch") showToolbar();
        }}
        onPointerUp={(event) => {
          if (editable && hasToolbar && event.pointerType === "touch") setToolbarActivation("touch");
        }}
        onPointerLeave={() => hideToolbarIfIdle("pointerleave")}
        onFocus={showToolbar}
        onBlur={(event) => {
          if (!event.currentTarget.contains(event.relatedTarget)) hideToolbarIfIdle("blur");
        }}
      >
        <img
          ref={imgRef}
          src={src || undefined}
          alt={src ? alt : ""}
          aria-label={!src && alt ? alt : undefined}
          width={width}
          height={height}
          loading="lazy"
          decoding="async"
          data-loaded={loaded || undefined}
          className={cn("image-content", uploading && "image-uploading")}
          draggable={false}
          onLoad={() => {
            setLoadedSrc(src);
            setFailedSrc(null);
          }}
          onError={() => {
            setLoadedSrc(src);
            setFailedSrc(src);
            onError?.();
          }}
        />
        {failed && (
          <span className="image-failed">
            <ImageIcon className="size-4 shrink-0" aria-hidden="true" />
            <span className="image-failed-label">{t(($) => $.image.load_failed)}</span>
          </span>
        )}
        {uploading && (
          <>
            <span className="image-upload-pill" aria-live="polite">
              <Spinner className="size-3 text-muted-foreground" />
              <span>{t(($) => $.upload.in_progress)}</span>
            </span>
            <span className="upload-progress-bar" aria-hidden="true">
              <span className="upload-progress-bar-fill" />
            </span>
          </>
        )}
        {canResize && (
          <>
            <span
              role="separator"
              aria-orientation="vertical"
              aria-label={t(($) => $.image.resize_left)}
              className="image-resize-handle image-resize-handle-left"
              onPointerDown={(event) => startResize("left", event)}
            />
            <span
              role="separator"
              aria-orientation="vertical"
              aria-label={t(($) => $.image.resize_right)}
              className="image-resize-handle image-resize-handle-right"
              onPointerDown={(event) => startResize("right", event)}
            />
          </>
        )}
        {dragState && (
          <span className="image-width-badge" aria-live="polite">
            {t(($) => $.image.resize_badge, {
              width: dragState.width,
              percent: dragState.pct,
            })}
          </span>
        )}
        {hasToolbar && (
          <span
            ref={toolbarRef}
            className="image-toolbar"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => e.stopPropagation()}
          >
            <DeferredTooltip
              content={t(($) => $.image.view)}
              trigger={
                <button type="button" onClick={onView} aria-label={t(($) => $.image.view)}>
                  <Maximize2 className="size-3.5" />
                </button>
              }
            />
            <DeferredTooltip
              content={t(($) => $.image.download)}
              trigger={
                <button
                  type="button"
                  onClick={handleDownload}
                  disabled={downloading}
                  aria-busy={downloading}
                  aria-label={t(($) => $.image.download)}
                >
                  {downloading ? (
                    <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
                  ) : (
                    <Download className="size-3.5" />
                  )}
                </button>
              }
            />
            <DeferredTooltip
              content={t(($) => $.image.copy_link)}
              trigger={
                <button type="button" onClick={handleCopyLink} aria-label={t(($) => $.image.copy_link)}>
                  <LinkIcon className="size-3.5" />
                </button>
              }
            />
            {editable && onDelete && (
              <DeferredTooltip
                content={t(($) => $.image.delete)}
                trigger={
                  <button type="button" onClick={onDelete} aria-label={t(($) => $.image.delete)}>
                    <Trash2 className="size-3.5" />
                  </button>
                }
              />
            )}
          </span>
        )}
      </span>
      {showCaptionEditor && (
        <span className="image-caption-wrap" contentEditable={false}>
          <input
            type="text"
            value={captionDraft}
            placeholder={t(($) => $.image.caption_placeholder)}
            aria-label={t(($) => $.image.caption_label)}
            className="image-caption-input"
            onMouseDown={(event) => event.stopPropagation()}
            onClick={(event) => event.stopPropagation()}
            onPaste={(event) => event.stopPropagation()}
            onCopy={(event) => event.stopPropagation()}
            onCut={(event) => event.stopPropagation()}
            onDrop={(event) => event.stopPropagation()}
            onFocus={() => setCaptionFocused(true)}
            onChange={(event) => setCaptionDraft(event.target.value)}
            onBlur={() => {
              setCaptionFocused(false);
              const trimmed = captionDraft.trim();
              if (trimmed !== (caption ?? "")) {
                onCaptionChange?.(trimmed);
              }
            }}
            onKeyDown={(event) => {
              event.stopPropagation();
              if (isImeComposing(event)) return;
              if (event.key === "Enter") {
                event.preventDefault();
                const trimmed = captionDraft.trim();
                if (trimmed !== (caption ?? "")) {
                  onCaptionChange?.(trimmed);
                }
                event.currentTarget.blur();
                onCaptionEnter?.();
              } else if (event.key === "Escape") {
                event.preventDefault();
                setCaptionDraft(caption ?? "");
                event.currentTarget.blur();
              }
            }}
          />
        </span>
      )}
      {showReadonlyCaption && (
        <span className="image-caption-text">{caption}</span>
      )}
    </span>
  );
}
