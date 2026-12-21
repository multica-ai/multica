"use client";

/**
 * HtmlBlockPreview — a fenced ```html block rendered in place (MUL-7649).
 *
 * The HTML runs in a sandboxed iframe inside the shared DynamicBlock frame and
 * takes its own content's height, reported by the bridge in
 * utils/html-block-document.ts, instead of a fixed 480px that left short
 * charts floating in blank space. An uncaught script error replaces the
 * preview with an explanation; fullscreen still shows whatever did render.
 *
 * The laid-out height is also handed up to the frame (`onBodyHeightChange`),
 * so the collapse clip decision lands in the same paint the height arrives: a
 * tall document is clipped at the collapse point immediately instead of
 * painting unclamped for a frame and then folding back — that total-height
 * shock wave is what virtualized timelines render as flicker when a scroll
 * jump lands on the block. The enlarged surface draws no extra height either:
 * while the dialog is open the in-place footprint stays at the collapse clamp
 * (the dialog is fixed-position, so it fills itself regardless of the inline
 * clip), and the bridge re-reports after close so the collapse decision
 * tracks the document that is actually shown.
 *
 * Reached through RichFenceBlock (rich-content/rich-code-block.tsx) for closed
 * fences, and from the editable code block's NodeView (MUL-9760), which hands
 * in its own editable source through `editing`.
 */

import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { cn } from "@multica/ui/lib/utils";
import { HtmlPreviewSurface } from "./html-preview-surface";
import { useT } from "../i18n";
import { CodeBlockIframe } from "./code-block-iframe";
import {
  DYNAMIC_BLOCK_CHROME_PX,
  DYNAMIC_BLOCK_COLLAPSE_AT_PX,
  DYNAMIC_BLOCK_GENERATING_BODY_PX,
  DYNAMIC_BLOCK_MIN_BODY_PX,
  DynamicBlock,
  DynamicBlockSkeleton,
  dynamicBlockChromePx,
  useValueWhileVisible,
  type DynamicBlockEditing,
  type DynamicBlockError,
} from "./dynamic-block";
import { useThemeVersion } from "./hooks/use-theme-version";
import { usePreviewReady } from "./hooks/use-preview-ready";
import { readEmbedTheme } from "../common/embed-theme";
import {
  HTML_BLOCK_EMBED_OPTIONS,
  HTML_BLOCK_MESSAGE_KEY,
  INITIAL_HTML_BLOCK_HEIGHT,
  NO_HTML_BLOCK_THEME,
  buildHtmlBlockDocument,
  htmlBlockTheme,
  mentionsThemeTokens,
  nextHtmlBlockHeight,
  readHtmlBlockMessage,
} from "./utils/html-block-document";
import { hashSource } from "./utils/source-hash";

const HEIGHT_CACHE_PREFIX = "multica:html-block:height:";

// A document that never reports (a Content-Security-Policy in the author's
// HTML can block the bridge) is shown at the old fixed height, scrolling
// inside, once it has loaded and stayed silent this long.
const BRIDGE_TIMEOUT_MS = 1000;
const UNMEASURED_HEIGHT_PX = DYNAMIC_BLOCK_COLLAPSE_AT_PX;

function readCachedHeight(html: string): number | null {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.sessionStorage.getItem(HEIGHT_CACHE_PREFIX + hashSource(html));
    const height = raw == null ? Number.NaN : Number(raw);
    return Number.isFinite(height) && height > 0 ? height : null;
  } catch {
    return null;
  }
}

function writeCachedHeight(html: string, height: number): void {
  if (typeof window === "undefined") return;
  try {
    window.sessionStorage.setItem(HEIGHT_CACHE_PREFIX + hashSource(html), String(height));
  } catch {
    // Quota exceeded or storage disabled: the block still renders, it just
    // reserves the default height next time.
  }
}

function bodyHeightPx(contentHeight: number): number {
  return Math.max(contentHeight, DYNAMIC_BLOCK_MIN_BODY_PX);
}

/** Reserved height before any render: the title bar plus the minimum body. */
export const HTML_BLOCK_DEFAULT_RESERVED_PX = DYNAMIC_BLOCK_CHROME_PX + DYNAMIC_BLOCK_MIN_BODY_PX;

/**
 * Height the near-viewport lazy shell (rich-content/lazy-rich-block.tsx)
 * reserves: the collapsed height this exact HTML had earlier in the session,
 * else the same minimum as the mounted preview's skeleton.
 *
 * NOT safe to call during render (reads sessionStorage); see
 * useReservedHeightPx in rich-content/rich-code-block.tsx.
 */
export function reservedHtmlBlockHeightPx(html: string, title?: string | null): number {
  const chromePx = dynamicBlockChromePx(title);
  const cached = readCachedHeight(html);
  if (cached == null) return chromePx + DYNAMIC_BLOCK_MIN_BODY_PX;
  return chromePx + Math.min(bodyHeightPx(cached), DYNAMIC_BLOCK_COLLAPSE_AT_PX);
}

interface HtmlBlockPreviewProps {
  html: string;
  /** From the fence info string: ```html title="…". */
  title?: string | null;
  /** True while the fence is still streaming; defers iframe creation until closed. */
  generating?: boolean;
  /** Set by the editor's NodeView. */
  editing?: DynamicBlockEditing;
}

export function HtmlBlockPreview({
  html: source,
  title,
  generating = false,
  editing,
}: HtmlBlockPreviewProps) {
  const { t } = useT("editor");
  const hostRef = useRef<HTMLDivElement>(null);
  const themeVersion = useThemeVersion();
  const [srcDoc, setSrcDoc] = useState<string | null>(null);
  const [error, setError] = useState<DynamicBlockError | null>(null);
  const [fullscreen, setFullscreen] = useState(false);
  const [reloadKey, setReloadKey] = useState(0);
  // The body's laid-out height, reported by HtmlBlockBody below. The frame
  // turns it into the collapse decision in the same paint the height lands
  // (see the flicker note in the file header).
  const [bodyHeight, setBodyHeight] = useState<number | null>(null);
  const [previewReady, setPreviewReady] = useState(false);
  const [fromGenerating, setFromGenerating] = useState(generating);
  if (generating && !fromGenerating) setFromGenerating(true);
  const frameTitle = t(($) => $.code_block.html_preview);
  // While the editor shows the source, edits wait for the preview to be shown
  // (or enlarged) instead of reloading a hidden frame on every pause.
  const html = useValueWhileVisible(
    source,
    !editing || editing.view === "preview" || fullscreen,
  );

  const reload = () => {
    setError(null);
    setReloadKey((key) => key + 1);
  };

  // Built after mount: the theme tokens come from the host's computed style.
  // A theme switch rebuilds the document, which reruns its scripts — a chart
  // reads its colors when it draws, so this is the only way it can follow.
  // HTML that names no token gets the same document under every theme, so a
  // switch does not reload it and lose what was typed or toggled inside.
  const builtRef = useRef<string | null>(null);
  useEffect(() => {
    if (generating) return;
    const host = hostRef.current;
    if (!host) return;
    const theme = mentionsThemeTokens(html)
      ? htmlBlockTheme(readEmbedTheme(host, HTML_BLOCK_EMBED_OPTIONS))
      : NO_HTML_BLOCK_THEME;
    const next = buildHtmlBlockDocument(html, theme);
    if (next === builtRef.current) return;
    builtRef.current = next;
    setError(null);
    setSrcDoc(next);
  }, [generating, html, themeVersion]);

  return (
    <div ref={hostRef} className="contents">
      <DynamicBlock
        kind="html"
        title={title}
        source={source}
        generating={generating}
        previewReady={previewReady}
        error={generating ? null : error}
        fullscreen={generating ? false : fullscreen}
        onFullscreen={generating ? undefined : () => setFullscreen(true)}
        onReload={generating ? undefined : reload}
        bodyHeight={generating ? null : bodyHeight}
        editing={editing}
        preview={({ active, collapsed }) => (
          // Keyed by the content: a re-authored block restarts measurement
          // from scratch — a stale `frozen`/`loaded` from the previous
          // document must never pin or reveal the new one.
          <HtmlBlockBody
            key={html}
            html={html}
            srcDoc={srcDoc}
            title={frameTitle}
            active={active}
            fullscreen={fullscreen}
            collapsed={collapsed}
            reloadKey={reloadKey}
            initialBodyHeightPx={fromGenerating ? DYNAMIC_BLOCK_GENERATING_BODY_PX : undefined}
            onReload={reload}
            onFullscreenChange={setFullscreen}
            onBodyHeightChange={setBodyHeight}
            onReadyChange={setPreviewReady}
            onError={setError}
          />
        )}
      />
    </div>
  );
}

function HtmlBlockBody({
  html,
  srcDoc,
  title,
  active,
  fullscreen,
  collapsed,
  reloadKey,
  initialBodyHeightPx,
  onReload,
  onFullscreenChange,
  onBodyHeightChange,
  onReadyChange,
  onError,
}: {
  html: string;
  srcDoc: string | null;
  title: string;
  active: boolean;
  fullscreen: boolean;
  /** The frame is clipping the inline body at the collapse point. */
  collapsed: boolean;
  reloadKey: number;
  /** Height held during iframe load when upgrading from a generating block. */
  initialBodyHeightPx?: number;
  onReload: () => void;
  onFullscreenChange: (open: boolean) => void;
  onBodyHeightChange: (height: number) => void;
  onReadyChange: (ready: boolean) => void;
  onError: (error: DynamicBlockError) => void;
}) {
  const iframeRef = useRef<HTMLIFrameElement>(null);
  const [measured, setMeasured] = useState(INITIAL_HTML_BLOCK_HEIGHT);
  const [cachedHeight, setCachedHeight] = useState<number | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [timedOut, setTimedOut] = useState(false);

  useLayoutEffect(() => {
    setMeasured(INITIAL_HTML_BLOCK_HEIGHT);
    setLoaded(false);
    setTimedOut(false);
    setCachedHeight(readCachedHeight(html));
  }, [html, srcDoc, reloadKey]);

  // The listener is registered once; these refs give it the current values.
  const activeRef = useRef(active);
  const onErrorRef = useRef(onError);
  useLayoutEffect(() => {
    // A full-size document's bridge must not overwrite its inline height.
    activeRef.current = active && !fullscreen;
    onErrorRef.current = onError;
  });

  useEffect(() => {
    if (!active || fullscreen) return;
    // Fullscreen reports were ignored, but the bridge deduplicated them.
    // Ask again after inline layout is restored, even if its height is unchanged.
    iframeRef.current?.contentWindow?.postMessage(
      { [HTML_BLOCK_MESSAGE_KEY]: 1, type: "measure" },
      "*",
    );
  }, [active, fullscreen]);

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      // Only this block's own frame; every block shares the window.
      const frame = iframeRef.current;
      if (!frame || event.source !== frame.contentWindow) return;
      const message = readHtmlBlockMessage(event.data);
      if (!message) return;
      if (message.type === "error") {
        onErrorRef.current({ message: message.message, line: message.line || undefined });
        return;
      }
      // A hidden frame lays out at zero width; what it reports is not its
      // height. It reports again once it is shown and resized back.
      if (activeRef.current) {
        setMeasured((previous) =>
          nextHtmlBlockHeight(message.interaction ? INITIAL_HTML_BLOCK_HEIGHT : previous, message.height),
        );
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, []);

  const height = measured.height;
  useEffect(() => {
    if (height != null && height > 0) writeCachedHeight(html, height);
  }, [html, height]);

  useEffect(() => {
    if (!loaded || height != null) return;
    const timer = setTimeout(() => setTimedOut(true), BRIDGE_TIMEOUT_MS);
    return () => clearTimeout(timer);
  }, [loaded, height]);

  const ready = height != null || timedOut;
  usePreviewReady(ready);
  const pendingBodyHeight = initialBodyHeightPx ?? DYNAMIC_BLOCK_MIN_BODY_PX;
  const bodyHeight = bodyHeightPx(
    height ??
      (timedOut
        ? UNMEASURED_HEIGHT_PX
        : initialBodyHeightPx != null
          ? initialBodyHeightPx
          : (cachedHeight ?? pendingBodyHeight)),
  );

  // Hand the laid-out height up to the frame so its collapse clip applies in
  // the same paint the height lands — a layout effect keeps any intermediate
  // (unclipped) frame from painting. See the flicker note in the file header.
  const onBodyHeightChangeRef = useRef(onBodyHeightChange);
  const onReadyChangeRef = useRef(onReadyChange);
  useLayoutEffect(() => {
    onBodyHeightChangeRef.current = onBodyHeightChange;
    onReadyChangeRef.current = onReadyChange;
  });
  useLayoutEffect(() => {
    onBodyHeightChangeRef.current(bodyHeight);
  }, [bodyHeight]);
  useLayoutEffect(() => {
    onReadyChangeRef.current(ready);
  }, [ready]);

  return (
    <HtmlPreviewSurface
      open={fullscreen}
      // While enlarged, the wrapper holds the block's in-place footprint. A
      // collapsed body keeps showing its clamp there — reserving the full
      // document height would re-expand the timeline for as long as the
      // dialog is open, the same total-height jump this file exists to
      // prevent. The dialog itself is fixed-position: it fills its own box
      // and is untouched by the inline clip.
      inlineHeight={
        active ? (collapsed ? Math.min(bodyHeight, DYNAMIC_BLOCK_COLLAPSE_AT_PX) : bodyHeight) : 0
      }
      onOpenChange={onFullscreenChange}
      onReload={onReload}
      title={title}
    >
      <div
        className="relative"
        style={{ height: fullscreen ? "100%" : bodyHeight }}
      >
        {srcDoc != null && (
          <CodeBlockIframe
            key={reloadKey}
            ref={iframeRef}
            html={srcDoc}
            title={title}
            heightClassName="h-full"
            // The frame is the block's body, so it draws no border of its own.
            // Transparent lets a document without a background sit on the
            // block's surface.
            className={cn(
              "block rounded-none border-0 bg-transparent",
              !ready && !fullscreen && "invisible",
            )}
            onLoad={() => setLoaded(true)}
          />
        )}
        {!ready && !fullscreen && (
          <div className="absolute inset-0">
            <DynamicBlockSkeleton />
          </div>
        )}
      </div>
    </HtmlPreviewSurface>
  );
}
