"use client";

/**
 * DynamicBlock — the frame shared by every fence that renders in place
 * (MUL-7649): ```html previews and ```mermaid diagrams.
 *
 * A dynamic block sits in the message body as a quiet, flat hairline canvas
 * (MUL-11755). A dedicated borderless top bar keeps actions outside the
 * preview body so interactive HTML controls are never covered on desktop or
 * touch; untitled previews hide placeholder kind text at rest. Long HTML
 * previews keep their disclosure below the interactive surface. Loading
 * and error states live inside the same frame.
 *
 * The kinds supply only the preview; the frame owns the chrome, the source
 * view and the error panel.
 *
 * The editor draws the same frame (MUL-9760); see DynamicBlockEditing for what
 * differs there.
 */

import {
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
  type ReactNode,
  type Ref,
} from "react";
import { prefersReducedMotion, useReducedMotion } from "@multica/core/appearance";
import {
  AppWindow,
  ChevronDown,
  CodeXml,
  Eye,
  Maximize2,
  RotateCw,
  TriangleAlert,
  Workflow,
} from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { Tooltip, TooltipContent, TooltipTrigger } from "@multica/ui/components/ui/tooltip";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { ShimmerText } from "@multica/ui/components/common/shimmer-text";
import { copyText } from "@multica/ui/lib/clipboard";
import { isImeComposing } from "@multica/core/utils";
import { UI_EASE_OUT_CSS, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { CodeBlockStatic } from "./code-block-static";
import { HTML_BLOCK_MESSAGE_KEY } from "./utils/html-block-document";
import { usePreviewReady } from "./hooks/use-preview-ready";

export type DynamicBlockKind = "html" | "mermaid";

/** Source view and fitted diagram budget. */
export const DYNAMIC_BLOCK_COLLAPSE_AT_PX = 480;
// The disclosure row is part of the collapsed budget, including in lazy
// placeholders and while fullscreen. A document that fits needs no row.
export const HTML_BLOCK_COLLAPSE_AT_PX = 720;
const HTML_DISCLOSURE_PX = 48;
export const HTML_BLOCK_CLIP_PX = HTML_BLOCK_COLLAPSE_AT_PX - HTML_DISCLOSURE_PX;
/** Floor for a preview body, so a loading or near-empty block keeps a shape. */
export const DYNAMIC_BLOCK_MIN_BODY_PX = 120;
/** Calm fixed height while a dynamic block is still streaming in Chat/Transcript. */
export const DYNAMIC_BLOCK_GENERATING_BODY_PX = 156;
/** Title bar (32px) plus the frame's top and bottom borders. */
export const DYNAMIC_BLOCK_CHROME_PX = 34;

// Kind names are identifiers (the fence language), not translatable copy.
const KIND_LABEL: Record<DynamicBlockKind, string> = {
  html: "HTML",
  mermaid: "Mermaid",
};

const KIND_ICON: Record<DynamicBlockKind, typeof AppWindow> = {
  html: AppWindow,
  mermaid: Workflow,
};

// Highlighting language for the source view. Mermaid has no lowlight grammar.
const SOURCE_LANGUAGE: Record<DynamicBlockKind, string | undefined> = {
  html: "xml",
  mermaid: undefined,
};

export interface DynamicBlockError {
  message: string;
  /** 1-based source line, when the error carries one. */
  line?: number;
}

export type DynamicBlockView = "preview" | "source";

/**
 * The block inside the editor (Docs, an issue description being edited). It
 * is the read-only frame with three differences: the source view is
 * ProseMirror's own editable `<pre>`, the title can be renamed in place, and
 * the NodeView owns the view, because it has to keep the caret out of a
 * source the preview is hiding.
 */
export interface DynamicBlockEditing {
  /**
   * The editable source. Mounted for the block's whole life and only hidden
   * behind the preview: ProseMirror owns its DOM, and unmounting it would
   * break editing.
   */
  source: ReactNode;
  view: DynamicBlockView;
  onViewChange: (view: DynamicBlockView) => void;
  /** Writes the title back to the fence; absent while the editor is read-only. */
  onTitleChange?: (title: string) => void;
  /** The block is node-selected: outline it and keep its actions up. */
  selected?: boolean;
}

/**
 * `value` while `visible`, else the last value that was shown. A hidden
 * preview is not rebuilt on every keystroke in the source; it catches up the
 * moment it is shown again.
 */
export function useValueWhileVisible<T>(value: T, visible: boolean): T {
  const [shown, setShown] = useState(value);
  if (visible && shown !== value) setShown(value);
  return visible ? value : shown;
}

interface DynamicBlockProps {
  kind: DynamicBlockKind;
  /** From the fence info string (```html title="…"). Falls back to the kind name. */
  title?: string | null;
  /** The fence body: shown in the source view and copied by the copy button. */
  source: string;
  error?: DynamicBlockError | null;
  /** Shows the fullscreen button when set. */
  onFullscreen?: () => void;
  /** Reloads the current preview when the kind supports it. */
  onReload?: () => void;
  /** Reveals the mounted preview while its surface is enlarged. */
  fullscreen?: boolean;
  /** Focus returns here when the kind's fullscreen surface closes. */
  fullscreenButtonRef?: Ref<HTMLButtonElement>;
  /**
   * The rendered content. It stays mounted while the source view is showing,
   * so switching back is instant; `active` says whether it is on screen.
   * `collapsed` lets HTML reserve its clipped footprint during fullscreen.
   */
  preview: (options: { active: boolean; collapsed: boolean }) => ReactNode;
  /** Reported HTML height. Clip in the same render to avoid a tall frame
   * flashing at full height and displacing a virtualized timeline. */
  bodyHeight?: number | null;
  /**
   * True while this block's fence is still open in a streaming response.
   * Keeps the same DynamicBlock frame mounted in place with a quiet skeleton
   * preview and optional Source peek, then transitions into the real preview
   * once the closing fence arrives (MUL-11654).
   */
  generating?: boolean;
  /**
   * True once the rendered preview has measured its real height after a
   * `generating` → preview handoff, allowing the frame to ease monotonically
   * from the generating height to the finished size without intermediate jumps.
   */
  previewReady?: boolean;
  /** Set inside the editor. */
  editing?: DynamicBlockEditing;
  className?: string;
}

export function DynamicBlock({
  kind,
  title,
  source,
  error,
  onFullscreen,
  onReload,
  fullscreen = false,
  fullscreenButtonRef,
  preview,
  bodyHeight,
  generating = false,
  previewReady = true,
  editing,
  className,
}: DynamicBlockProps) {
  const { t } = useT("editor");
  const [ownView, setOwnView] = useState<DynamicBlockView>("preview");
  const view = editing?.view ?? ownView;
  usePreviewReady(view === "source" || !!error);
  const setView = editing?.onViewChange ?? setOwnView;
  const [fromGenerating, setFromGenerating] = useState(generating);
  if (generating && !fromGenerating) setFromGenerating(true);
  const [copied, setCopied] = useState(false);
  const [reloadSpinCount, setReloadSpinCount] = useState(0);
  const [expanded, setExpanded] = useState(false);
  const active = view === "preview" && !error;
  const overflowing = active && kind === "html" && (bodyHeight ?? 0) > HTML_BLOCK_COLLAPSE_AT_PX;
  const collapsed = overflowing && !expanded;
  const Icon = KIND_ICON[kind];
  const kindLabel = KIND_LABEL[kind];
  const trimmedTitle = title?.trim();
  const hasTitle = Boolean(trimmedTitle);
  // Untitled previews keep the dedicated h-8 bar above the preview body so
  // actions never cover interactive HTML or shift prose on hover, while hiding
  // any placeholder kind title at rest (MUL-11755).
  const untitledPreview = !hasTitle && view === "preview";
  // The actions stay up while they carry state the reader has to see: the
  // source view (Preview is how to get back), copy confirmation, and during
  // live generation (so the source peek stays discoverable). In the editor
  // they also stay up on a node-selected block, which has no hover.
  const actionsPinned = generating || view === "source" || copied || !!editing?.selected;
  // Chrome inside a NodeView must not be editable text; the source must be.
  const chromeEditable = editing ? false : undefined;

  const handleCopy = async () => {
    if (await copyText(source)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  const revealClasses =
    !actionsPinned &&
    "group-focus-within/dynamic-block:opacity-100 group-hover/dynamic-block:opacity-100 [@media(hover:hover)]:opacity-0";

  return (
    <div
      data-dynamic-block={kind}
      data-dynamic-block-generating={generating ? "" : undefined}
      data-dynamic-block-untitled={untitledPreview ? "" : undefined}
      // Read by the editor's arrow keys (CodeBlockExtension).
      data-dynamic-block-view={editing ? view : undefined}
      // No outer margin: the lazy shell around the block owns that spacing.
      className={cn(
        // A scroll container here would absorb the header's scroll margin
        // before it reaches the timeline on collapse.
        "group/dynamic-block relative flex flex-col overflow-clip rounded-lg border border-border/90 bg-surface dark:border-surface-border/85",
        error && view === "preview" && "border-destructive/35",
        editing?.selected && "outline-2 outline-offset-2 outline-brand",
        className,
      )}
    >
      <div
        data-dynamic-block-header=""
        contentEditable={chromeEditable}
        suppressContentEditableWarning
        className={cn(
          "flex h-8 items-center gap-1.5 pr-1.5 pl-3",
          view === "source" && "border-b border-border/75 dark:border-surface-border/75",
        )}
      >
        {!untitledPreview && (
          <Icon aria-hidden className="size-3.5 shrink-0 text-faint-foreground" />
        )}
        {editing?.onTitleChange ? (
          <DynamicBlockTitleInput
            title={trimmedTitle ?? null}
            kindLabel={kindLabel}
            onChange={editing.onTitleChange}
            buttonClassName={untitledPreview ? cn("transition-[opacity,color,background-color] duration-150 ease-ui-out motion-reduce:transition-none", revealClasses) : undefined}
          />
        ) : !untitledPreview ? (
          <TruncatedTooltip content={trimmedTitle}>
            <span className="min-w-0 truncate text-caption font-medium text-muted-foreground">
              {trimmedTitle || kindLabel}
            </span>
          </TruncatedTooltip>
        ) : null}
        <span className="flex-1" />
        {/* Actions stay in their dedicated top row above the preview body so
            they never occlude interactive HTML controls on desktop or touch,
            and fade in on hover or focus without shifting surrounding prose. */}
        <div
          data-dynamic-block-actions=""
          className={cn(
            "flex shrink-0 items-center gap-0.5 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none",
            revealClasses,
          )}
        >
          {/* One persistent button element across Preview <-> Source so keyboard
              focus stays on the toggle for repeated Enter/Space switches. */}
          <Tooltip disabled={view === "source"}>
            <TooltipTrigger
              render={
                <Button
                  type="button"
                  variant={view === "source" ? "secondary" : "ghost"}
                  size={view === "source" ? "xs" : "icon-xs"}
                  aria-label={view === "source" ? undefined : t(($) => $.dynamic_block.source)}
                  className={
                    view === "source"
                      ? undefined
                      : "text-muted-foreground [@media(pointer:coarse)]:size-7"
                  }
                  onClick={() => setView(view === "source" ? "preview" : "source")}
                />
              }
            >
              {view === "source" ? (
                <>
                  <Eye aria-hidden className="size-3.5" />
                  {t(($) => $.dynamic_block.preview)}
                </>
              ) : (
                <CodeXml className="size-3.5" />
              )}
            </TooltipTrigger>
            <TooltipContent side="top">
              {t(($) => $.dynamic_block.source)}
            </TooltipContent>
          </Tooltip>
          {!generating && view === "preview" && onReload && (
            <IconButton
              type="button"
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground [@media(pointer:coarse)]:size-7"
              onClick={() => {
                setReloadSpinCount((n) => n + 1);
                onReload();
              }}
              label={t(($) => $.attachment.reload)}
            >
              <RotateCw
                style={{ rotate: `${reloadSpinCount * 360}deg` }}
                className="size-3.5 transition-[rotate] duration-200 ease-ui-out motion-reduce:transition-none"
              />
            </IconButton>
          )}
          {!generating && onFullscreen && (
            <IconButton
              ref={fullscreenButtonRef}
              type="button"
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground [@media(pointer:coarse)]:size-7"
              onClick={onFullscreen}
              label={t(($) => $.code_block.fullscreen)}
            >
              <Maximize2 className="size-3.5" />
            </IconButton>
          )}
          {(!generating || (view === "source" && source.length > 0)) && (
            <IconButton
              type="button"
              variant="ghost"
              size="icon-xs"
              className="text-muted-foreground [@media(pointer:coarse)]:size-7"
              onClick={handleCopy}
              label={t(($) => $.dynamic_block.copy_source)}
            >
              <CopyCheckIcon copied={copied} className="size-3.5" />
            </IconButton>
          )}
        </div>
      </div>
      <div
        data-dynamic-block-preview=""
        hidden={!fullscreen && view !== "preview"}
        inert={!fullscreen && view !== "preview"}
        contentEditable={chromeEditable}
        suppressContentEditableWarning
      >
        {generating ? (
          <DynamicBlockGenerating kind={kind} />
        ) : (
          <>
            {error && view === "preview" && (
              <DynamicBlockErrorPanel
                kind={kind}
                error={error}
                onViewSource={() => setView("source")}
              />
            )}
            <div hidden={!!error && !fullscreen}>
              <PreviewBody animate={fromGenerating && active && previewReady}>
                {kind === "html" ? (
                  <HtmlDisclosure
                    collapsed={collapsed}
                    overflowing={overflowing}
                    onExpandedChange={setExpanded}
                  >
                    {preview({ active, collapsed })}
                  </HtmlDisclosure>
                ) : (
                  <SelfCollapsingBody>
                    {preview({ active, collapsed: false })}
                  </SelfCollapsingBody>
                )}
              </PreviewBody>
            </div>
          </>
        )}
      </div>
      {editing ? (
        // display:none rather than a 1px visually-hidden box, where the
        // source would wrap every character onto its own line: tens of
        // thousands of pixels of layout for a chart. The NodeView keeps the
        // caret out while it is hidden. Shown, it does not collapse: the
        // caret must never sit in a clipped line.
        <div data-dynamic-block-source="" hidden={view !== "source"}>
          {editing.source}
        </div>
      ) : (
        view === "source" && (
          <div data-dynamic-block-source="">
            <SelfCollapsingBody>
              <CodeBlockStatic
                language={SOURCE_LANGUAGE[kind]}
                body={source}
                className="!m-0 !rounded-none !bg-muted"
              />
            </SelfCollapsingBody>
          </div>
        )
      )}
    </div>
  );
}

/**
 * The editor's title: reads like the read-only title, renames in place on
 * click. Enter or leaving the field saves; Escape keeps the old title. A blank
 * title removes the attribute, hiding the label at rest in preview.
 */
function DynamicBlockTitleInput({
  title,
  kindLabel,
  onChange,
  buttonClassName,
}: {
  title: string | null;
  kindLabel: string;
  onChange: (title: string) => void;
  buttonClassName?: string;
}) {
  const { t } = useT("editor");
  const [draft, setDraft] = useState<string | null>(null);
  // Escape unmounts the field, which blurs it; the blur must not save.
  const discarded = useRef(false);

  const commit = (value: string) => {
    setDraft(null);
    if (discarded.current) {
      discarded.current = false;
      return;
    }
    const next = value.trim();
    if (next !== (title ?? "")) onChange(next);
  };

  if (draft != null) {
    return (
      <input
        autoFocus
        value={draft}
        placeholder={kindLabel}
        aria-label={t(($) => $.dynamic_block.title)}
        onFocus={(event) => event.currentTarget.select()}
        onChange={(event) => setDraft(event.target.value)}
        onBlur={(event) => commit(event.currentTarget.value)}
        onKeyDown={(event) => {
          if (isImeComposing(event)) return;
          if (event.key === "Enter") {
            event.preventDefault();
            event.currentTarget.blur();
          } else if (event.key === "Escape") {
            // Escape cancels the rename only; it must not also close or
            // leave whatever surface holds the editor.
            event.preventDefault();
            event.stopPropagation();
            discarded.current = true;
            event.currentTarget.blur();
          }
        }}
        className="-mx-1 h-6 min-w-0 flex-1 rounded-sm bg-transparent px-1 text-caption font-medium text-foreground outline-none ring-1 ring-ring placeholder:text-muted-foreground"
      />
    );
  }

  return (
    <TooltipHint label={title ? t(($) => $.dynamic_block.rename) : t(($) => $.dynamic_block.add_title)}>
      <button
        type="button"
        onClick={() => setDraft(title ?? "")}
        className={cn(
          "-mx-1 min-w-0 truncate rounded-sm px-1 text-left text-caption font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring motion-reduce:transition-none",
          buttonClassName,
        )}
      >
        {title || t(($) => $.dynamic_block.add_title)}
      </button>
    </TooltipHint>
  );
}

/** The read-only source and diagram use a one-way disclosure. */
function useSmoothExpandStyle(collapsed: boolean, innerRef: React.RefObject<HTMLDivElement | null>) {
  const prevCollapsedRef = useRef(collapsed);
  const [animatingHeight, setAnimatingHeight] = useState<number | null>(null);

  useLayoutEffect(() => {
    const wasCollapsed = prevCollapsedRef.current;
    prevCollapsedRef.current = collapsed;
    if (!wasCollapsed || collapsed) return;
    if (prefersReducedMotion()) return;
    const el = innerRef.current;
    const targetHeight = el?.scrollHeight ?? 0;
    if (targetHeight <= DYNAMIC_BLOCK_COLLAPSE_AT_PX) return;
    setAnimatingHeight(DYNAMIC_BLOCK_COLLAPSE_AT_PX);
    const frame = requestAnimationFrame(() => {
      setAnimatingHeight(targetHeight);
    });
    return () => cancelAnimationFrame(frame);
  }, [collapsed, innerRef]);

  useEffect(() => {
    if (animatingHeight === null) return;
    const timer = window.setTimeout(() => setAnimatingHeight(null), 240);
    return () => window.clearTimeout(timer);
  }, [animatingHeight]);

  const maxHeight = collapsed
    ? DYNAMIC_BLOCK_COLLAPSE_AT_PX
    : animatingHeight !== null
      ? animatingHeight
      : undefined;

  return {
    style: maxHeight !== undefined ? { maxHeight } : undefined,
    onTransitionEnd: (e: React.TransitionEvent<HTMLDivElement>) => {
      if (e.target === e.currentTarget && e.propertyName === "max-height" && !collapsed) {
        setAnimatingHeight(null);
      }
    },
  };
}

/** Ease once from the streaming placeholder to the final inline footprint,
 * including any disclosure row. Never animate a historical mount. */
function PreviewBody({ animate, children }: { animate: boolean; children: ReactNode }) {
  const containerRef = useRef<HTMLDivElement>(null);
  const settled = useRef(false);

  useLayoutEffect(() => {
    if (!animate || settled.current) return;
    settled.current = true;
    const el = containerRef.current;
    if (!el?.animate || prefersReducedMotion()) return;
    const height = el.offsetHeight;
    if (!height || height === DYNAMIC_BLOCK_GENERATING_BODY_PX) return;
    const animation = el.animate(
      [{ height: `${DYNAMIC_BLOCK_GENERATING_BODY_PX}px` }, { height: `${height}px` }],
      { duration: UI_MOTION_DURATION.standard * 1000, easing: UI_EASE_OUT_CSS },
    );
    return () => animation.cancel();
  }, [animate]);

  return <div ref={containerRef} className="overflow-clip">{children}</div>;
}

/**
 * Keep the live iframe mounted at its document height. Only the clip changes,
 * and only an explicit toggle animates (never a virtualized row mounting).
 */
function HtmlDisclosure({
  collapsed,
  overflowing,
  onExpandedChange,
  children,
}: {
  collapsed: boolean;
  overflowing: boolean;
  onExpandedChange: (expanded: boolean) => void;
  children: ReactNode;
}) {
  const { t } = useT("editor");
  const id = useId();
  const clipRef = useRef<HTMLDivElement>(null);
  const navigation = useRef(false);

  // Browsers can scroll overflow:hidden to reveal a Tab stop or fragment.
  // Lift the clip and let the sandbox position the target in the outer page.
  useLayoutEffect(() => {
    if (collapsed || !navigation.current) return;
    navigation.current = false;
    clipRef.current?.querySelector("iframe")?.contentWindow?.postMessage(
      { [HTML_BLOCK_MESSAGE_KEY]: 1, type: "reveal" },
      "*",
    );
  }, [collapsed]);

  function toggle() {
    const clip = clipRef.current;
    if (!clip) return;
    const from = clip.offsetHeight;
    const to = collapsed ? clip.scrollHeight : HTML_BLOCK_CLIP_PX;
    onExpandedChange(collapsed);
    if (!collapsed) {
      // Align only the toolbar. An already visible toolbar stays put even
      // when the expanded document extends well past the viewport.
      clip.closest("[data-dynamic-block]")
        ?.querySelector("[data-dynamic-block-header]")
        ?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    }
    if (!prefersReducedMotion() && clip.animate) {
      clip.animate(
        [{ maxHeight: `${from}px` }, { maxHeight: `${to}px` }],
        { duration: UI_MOTION_DURATION.standard * 1000, easing: UI_EASE_OUT_CSS },
      );
    }
  }

  return (
    <>
      <div
        id={id}
        ref={clipRef}
        className="overflow-hidden"
        data-collapsed={collapsed ? "" : undefined}
        style={{ maxHeight: collapsed ? HTML_BLOCK_CLIP_PX : undefined }}
        onScroll={(event) => {
          if (collapsed && event.currentTarget.scrollTop > 0) {
            navigation.current = true;
            onExpandedChange(true);
          }
        }}
      >
        {children}
      </div>
      {overflowing && (
        <div className="flex items-center justify-center" style={{ height: HTML_DISCLOSURE_PX }}>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="text-muted-foreground"
            aria-controls={id}
            aria-expanded={!collapsed}
            onClick={toggle}
          >
            <ChevronDown
              className={cn(
                "transition-transform duration-200 ease-ui-out motion-reduce:transition-none",
                !collapsed && "rotate-180",
              )}
            />
            {collapsed ? t(($) => $.dynamic_block.show_all) : t(($) => $.dynamic_block.show_less)}
          </Button>
        </div>
      )}
    </>
  );
}

/** Read-only source and diagram fallback measure their own rendered height. */
function SelfCollapsingBody({ children }: { children: ReactNode }) {
  const { t } = useT("editor");
  const contentRef = useRef<HTMLDivElement>(null);
  const [contentHeight, setContentHeight] = useState(0);
  const [expanded, setExpanded] = useState(false);

  const measure = useCallback(() => {
    const el = contentRef.current;
    if (el) setContentHeight(el.offsetHeight);
  }, []);

  useLayoutEffect(() => {
    const el = contentRef.current;
    if (!el) return;
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [measure]);

  const collapsed = !expanded && contentHeight > DYNAMIC_BLOCK_COLLAPSE_AT_PX;
  const expandProps = useSmoothExpandStyle(collapsed, contentRef);

  return (
    <div
      className="relative overflow-hidden transition-[max-height] duration-200 ease-ui-out motion-reduce:transition-none"
      data-collapsed={collapsed ? "" : undefined}
      style={expandProps.style}
      onTransitionEnd={expandProps.onTransitionEnd}
    >
      <div ref={contentRef}>{children}</div>
      {collapsed && (
        <>
          <div className="pointer-events-none absolute inset-x-0 bottom-0 h-24 bg-gradient-to-b from-transparent to-surface" />
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="absolute bottom-3 left-1/2 -translate-x-1/2 bg-surface shadow-surface"
            onClick={() => setExpanded(true)}
          >
            <ChevronDown />
            {t(($) => $.dynamic_block.show_all)}
          </Button>
        </>
      )}
    </div>
  );
}

function DynamicBlockErrorPanel({
  kind,
  error,
  onViewSource,
}: {
  kind: DynamicBlockKind;
  error: DynamicBlockError;
  onViewSource: () => void;
}) {
  const { t } = useT("editor");
  const [copied, setCopied] = useState(false);
  const detail = error.line
    ? t(($) => $.dynamic_block.error_at_line, { message: error.message, line: error.line })
    : error.message;

  const handleCopyError = async () => {
    if (await copyText(detail)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  return (
    <div role="alert" className="flex gap-3 p-5 text-label">
      <TriangleAlert aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />
      <div className="min-w-0 flex-1">
        <div className="font-semibold">
          {kind === "html"
            ? t(($) => $.dynamic_block.error_html)
            : t(($) => $.dynamic_block.error_mermaid)}
        </div>
        {/* The parser or script message is the only clue about what to fix. */}
        {detail && (
          <div className="mt-0.5 font-mono text-caption break-words whitespace-pre-wrap text-muted-foreground">
            {detail}
          </div>
        )}
        <div className="mt-2.5 flex flex-wrap gap-2">
          <Button type="button" variant="outline" size="sm" onClick={onViewSource}>
            <CodeXml />
            {t(($) => $.dynamic_block.view_source)}
          </Button>
          <Button type="button" variant="outline" size="sm" onClick={handleCopyError}>
            <CopyCheckIcon copied={copied} />
            {t(($) => $.dynamic_block.copy_error)}
          </Button>
        </div>
      </div>
    </div>
  );
}

/**
 * Loading state for a preview body: a quiet page outline at the height the
 * block will most likely take, so the finished render does not move the page.
 */
export function DynamicBlockSkeleton({ className }: { className?: string }) {
  const { t } = useT("editor");
  return (
    <div className={cn("flex h-full flex-col gap-3 px-5 py-[18px]", className)}>
      <div className="h-3 w-[38%] rounded-sm bg-muted" />
      <div className="min-h-3 flex-1 rounded-sm bg-muted" />
      <div className="flex items-center gap-1.5 text-caption text-muted-foreground">
        <Spinner aria-hidden className="size-3.5" />
        {t(($) => $.dynamic_block.rendering)}
      </div>
    </div>
  );
}

/**
 * Generating state for a dynamic block whose fence is still open in a live
 * stream: shares the exact skeleton geometry as `DynamicBlockSkeleton` at a
 * calm fixed height so switching from generating → rendering → preview stays
 * visually continuous (MUL-11654).
 */
function DynamicBlockGenerating({ kind }: { kind: DynamicBlockKind }) {
  const { t } = useT("editor");
  const reduceMotion = useReducedMotion();
  const label =
    kind === "html"
      ? t(($) => $.dynamic_block.generating_html)
      : t(($) => $.dynamic_block.generating_mermaid);
  return (
    <div
      className="flex flex-col gap-3 px-5 py-[18px]"
      style={{ height: DYNAMIC_BLOCK_GENERATING_BODY_PX }}
      aria-live="polite"
    >
      <div className="h-3 w-[38%] rounded-sm bg-muted" />
      <div className="min-h-3 flex-1 rounded-sm bg-muted" />
      <div className="flex items-center gap-1.5 text-caption text-muted-foreground">
        <Spinner aria-hidden className="size-3.5" />
        <ShimmerText active={!reduceMotion}>{label}</ShimmerText>
      </div>
    </div>
  );
}
