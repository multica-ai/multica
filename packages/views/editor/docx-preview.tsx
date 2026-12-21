"use client";

/**
 * DocxPreview — Word `.docx` viewer powered by `docx-preview`, which lays the
 * document out as pages and keeps its fonts, sizes, colors, alignment,
 * indentation, underlines, tables, images, headers and footers.
 *
 * The library writes document-supplied values straight into CSS and builds
 * links from the document's relationships, so its output never touches the
 * app's DOM. It renders into a `srcdoc` frame that is sandboxed without
 * scripts and whose CSP only admits inline styles plus in-memory (data:)
 * images and fonts: the document's styles cannot reach the page, nothing it
 * references is fetched, and nothing in it runs. The frame stays same-origin
 * so this component can render into it, size it to the pages and handle its
 * links and keys from the outside.
 */

import { useEffect, useRef, useState, type MouseEvent } from "react";
import { Loader2 } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { assertZipUnpackBudget, PreviewBudgetExceededError } from "./utils/zip-budget";

const FRAME_CSP =
  "default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:";

// Pages sit on the viewer's own backdrop rather than the library's gray
// wrapper, and the wrapper takes the pages' width so the frame can be sized
// to it.
const FRAME_CSS = `
html, body { margin: 0; background: transparent; }
#docx-body > .docx-wrapper {
  background: transparent;
  padding: 24px 24px 0;
  width: max-content;
}
#docx-body > .docx-wrapper > section.docx {
  margin-bottom: 24px;
  box-shadow: 0 1px 3px rgb(0 0 0 / 0.3);
}
`;

const FRAME_SRCDOC = `<!doctype html><html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="${FRAME_CSP}"><style>${FRAME_CSS}</style></head><body><div id="docx-styles"></div><div id="docx-body"></div></body></html>`;

const SAFE_EXTERNAL_HREF = /^(?:https?:|mailto:)/i;

type RenderState =
  | { status: "loading" }
  | { status: "ready" }
  | { status: "too_large" }
  | { status: "error" };

async function renderDocxInto(doc: Document, data: ArrayBuffer): Promise<void> {
  await assertZipUnpackBudget(data);
  const { renderAsync } = await import("docx-preview");
  const body = doc.getElementById("docx-body");
  const styles = doc.getElementById("docx-styles");
  if (!body || !styles) throw new Error("DOCX preview frame is not ready");
  await renderAsync(data, body, styles, {
    className: "docx",
    inWrapper: true,
    breakPages: true,
    ignoreLastRenderedPageBreak: true,
    // Images and fonts become data: URLs, which the frame's CSP admits and
    // which are released with the frame (blob: URLs would outlive it).
    useBase64URL: true,
    // altChunk parts are arbitrary HTML the library would load into a nested
    // frame; comments and tracked changes are review UI, not the document.
    renderAltChunks: false,
    renderComments: false,
    renderChanges: false,
  });
  for (const anchor of doc.querySelectorAll("a[href]")) {
    const href = anchor.getAttribute("href") ?? "";
    if (!href.startsWith("#") && !SAFE_EXTERNAL_HREF.test(href)) {
      anchor.removeAttribute("href");
    }
  }
}

export function DocxPreview({
  data,
  onBackdropClick,
  onErrorFallback,
  onTooLargeFallback,
}: {
  data: ArrayBuffer;
  onBackdropClick: (e: MouseEvent) => void;
  onErrorFallback: () => React.ReactNode;
  onTooLargeFallback?: () => React.ReactNode;
}) {
  const { t } = useT("editor");
  const stageRef = useRef<HTMLDivElement>(null);
  const frameRef = useRef<HTMLIFrameElement>(null);
  const [frameDoc, setFrameDoc] = useState<Document | null>(null);
  const [state, setState] = useState<RenderState>({ status: "loading" });
  const [size, setSize] = useState<{ width: number; height: number } | null>(null);
  const [stageWidth, setStageWidth] = useState<number | null>(null);

  useEffect(() => {
    const stage = stageRef.current;
    if (!stage || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => setStageWidth(stage.clientWidth));
    observer.observe(stage);
    return () => observer.disconnect();
  }, []);

  useEffect(() => {
    if (!frameDoc) return;
    let cancelled = false;
    setState({ status: "loading" });
    renderDocxInto(frameDoc, data).then(
      () => {
        if (!cancelled) setState({ status: "ready" });
      },
      (error: unknown) => {
        if (cancelled) return;
        setState({
          status: error instanceof PreviewBudgetExceededError ? "too_large" : "error",
        });
      },
    );
    return () => {
      cancelled = true;
    };
  }, [frameDoc, data]);

  // Size the frame to the pages so the stage, not the frame, scrolls: the
  // viewer's wheel, backdrop and layout keep working around the document.
  useEffect(() => {
    if (state.status !== "ready" || !frameDoc) return;
    const wrapper = frameDoc.querySelector<HTMLElement>("#docx-body > .docx-wrapper");
    if (!wrapper) return;
    const measure = () =>
      setSize({
        width: Math.ceil(wrapper.scrollWidth),
        height: Math.ceil(wrapper.scrollHeight),
      });
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(wrapper);
    return () => observer.disconnect();
  }, [state.status, frameDoc]);

  // The frame runs no scripts, so its links and keys are handled here:
  // internal links scroll to their bookmark, external ones open in a new
  // tab, and keys reach the viewer's shortcuts (Escape, arrows) as if the
  // reader had pressed them on the frame element.
  useEffect(() => {
    const frame = frameRef.current;
    if (!frameDoc || !frame) return;
    const onClick = (e: globalThis.MouseEvent) => {
      const anchor = (e.target as Element | null)?.closest?.("a");
      if (!anchor) return;
      e.preventDefault();
      const href = anchor.getAttribute("href") ?? "";
      if (href.startsWith("#")) {
        const id = decodeURIComponent(href.slice(1));
        frameDoc.getElementById(id)?.scrollIntoView({ block: "start" });
      } else if (SAFE_EXTERNAL_HREF.test(href)) {
        window.open(href, "_blank", "noopener,noreferrer");
      }
    };
    const onKeyDown = (e: KeyboardEvent) => {
      const forwarded = new KeyboardEvent("keydown", {
        key: e.key,
        code: e.code,
        location: e.location,
        repeat: e.repeat,
        isComposing: e.isComposing,
        altKey: e.altKey,
        ctrlKey: e.ctrlKey,
        metaKey: e.metaKey,
        shiftKey: e.shiftKey,
        bubbles: true,
        cancelable: true,
      });
      if (!frame.dispatchEvent(forwarded)) e.preventDefault();
    };
    frameDoc.addEventListener("click", onClick);
    frameDoc.addEventListener("keydown", onKeyDown);
    return () => {
      frameDoc.removeEventListener("click", onClick);
      frameDoc.removeEventListener("keydown", onKeyDown);
    };
  }, [frameDoc]);

  if (state.status === "too_large") {
    return <>{onTooLargeFallback ? onTooLargeFallback() : onErrorFallback()}</>;
  }

  if (state.status === "error") {
    return <>{onErrorFallback()}</>;
  }

  const ready = state.status === "ready" && size !== null;
  // Pages keep their real size and shrink to fit a stage narrower than them
  // (split view, phones), the way Word's own viewers zoom to page width.
  const scale = size && stageWidth ? Math.min(1, stageWidth / size.width) : 1;

  return (
    <div
      ref={stageRef}
      className="relative h-full overflow-y-auto overflow-x-hidden"
      onClick={onBackdropClick}
    >
      {!ready && (
        <div className="dark absolute inset-0 flex items-center justify-center gap-2 text-body text-muted-foreground">
          <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
          {t(($) => $.attachment.preview_loading)}
        </div>
      )}
      <div
        className={cn("mx-auto", !ready && "invisible")}
        style={size ? { width: size.width * scale, height: size.height * scale } : undefined}
      >
        <iframe
          ref={frameRef}
          title={t(($) => $.attachment.docx_frame_title)}
          data-testid="docx-preview"
          sandbox="allow-same-origin"
          srcDoc={FRAME_SRCDOC}
          onLoad={() => setFrameDoc(frameRef.current?.contentDocument ?? null)}
          className="block origin-top-left border-0"
          style={
            size
              ? {
                  width: size.width,
                  height: size.height,
                  transform: scale < 1 ? `scale(${scale})` : undefined,
                }
              : undefined
          }
        />
      </div>
    </div>
  );
}
