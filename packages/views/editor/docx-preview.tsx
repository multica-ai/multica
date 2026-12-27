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

// The slice of docx-preview's parsed document this file touches (the library
// types it as `any`).
interface DocxNode {
  type?: string;
  children?: DocxNode[];
  className?: string;
  styleName?: string;
  id?: string;
  anchor?: string;
  charType?: string;
  text?: string;
  fieldRun?: boolean;
  break?: string;
  pageBreakBefore?: boolean;
  sectionProps?: { type?: string };
  props?: { type?: string };
}

interface DocxStyle {
  id?: string;
  name?: string | null;
  basedOn?: string | null;
}

interface DocxRelationship {
  id: string;
  type: string;
  target: string;
  targetMode?: string;
}

interface ParsedDocx {
  documentPart?: { body?: DocxNode; rels?: DocxRelationship[] | null };
  stylesPart?: { styles?: DocxStyle[] };
  parts?: { rootElement?: DocxNode; notes?: DocxNode[] }[];
}

const HYPERLINK_RELATIONSHIP =
  "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink";
const HEADING_CLASS_PREFIX = "multica-docx-heading-";

function rootNodes(document: ParsedDocx): DocxNode[] {
  const roots: DocxNode[] = [];
  if (document.documentPart?.body) roots.push(document.documentPart.body);
  for (const part of document.parts ?? []) {
    if (part.rootElement) roots.push(part.rootElement);
    if (part.notes) roots.push(...part.notes);
  }
  return roots;
}

function forEachNode(node: DocxNode, visit: (node: DocxNode) => void) {
  visit(node);
  for (const child of node.children ?? []) forEachNode(child, visit);
}

/**
 * Word writes many links as `HYPERLINK` fields (begin / instruction /
 * separate / result / end runs) rather than `<w:hyperlink>` elements, and
 * docx-preview renders only the field's result text. Wrap each field's result
 * runs in a hyperlink node pointing at a relationship added for its target, so
 * it renders, is checked and opens like any other link. Fields that span
 * paragraphs are left as text.
 */
function linkHyperlinkFields(document: ParsedDocx) {
  if (!document.documentPart) return;
  // Field-only documents need no relationships file until we add a link.
  const rels = (document.documentPart.rels ??= []);
  let nextId = 0;
  const linkFields = (container: DocxNode) => {
    const children = container.children;
    if (!children) return;
    const open: { instruction: string; resultStart: number | null }[] = [];
    const wraps: { start: number; end: number; target: string; anchor: string }[] = [];
    children.forEach((child, index) => {
      if (child.type !== "run" || !child.fieldRun) return;
      for (const part of child.children ?? []) {
        if (part.type === "complexField" && part.charType === "begin") {
          open.push({ instruction: "", resultStart: null });
        } else if (part.type === "instruction" && open.length) {
          open[open.length - 1]!.instruction += part.text ?? "";
        } else if (part.type === "complexField" && part.charType === "separate" && open.length) {
          open[open.length - 1]!.resultStart = index + 1;
        } else if (part.type === "complexField" && part.charType === "end" && open.length) {
          const field = open.pop()!;
          const match = /^\s*HYPERLINK\b(.*)$/is.exec(field.instruction);
          if (!match || field.resultStart === null || field.resultStart >= index) continue;
          const args = match[1]!;
          const target = /^\s*"([^"]*)"/.exec(args)?.[1] ?? /^\s*([^\s\\"]+)/.exec(args)?.[1] ?? "";
          const anchor = /\\l\s+"([^"]*)"/.exec(args)?.[1] ?? "";
          if (target || anchor) {
            wraps.push({ start: field.resultStart, end: index, target, anchor });
          }
        }
      }
    });
    // Wrap from the back so earlier indexes stay valid; a field nested in
    // another link's result keeps only the innermost link.
    let limit = children.length;
    for (const wrap of wraps.sort((a, b) => b.start - a.start)) {
      if (wrap.end > limit) continue;
      limit = wrap.start;
      const link: DocxNode = { type: "hyperlink", children: children.slice(wrap.start, wrap.end) };
      if (wrap.target) {
        link.id = `multica-field-link-${nextId++}`;
        rels.push({
          id: link.id,
          type: HYPERLINK_RELATIONSHIP,
          target: wrap.target,
          targetMode: "External",
        });
      }
      if (wrap.anchor) link.anchor = wrap.anchor;
      children.splice(wrap.start, wrap.end - wrap.start, link);
    }
  };
  for (const root of rootNodes(document)) forEachNode(root, linkFields);
}

/**
 * Word headings come out as styled paragraphs. Mark paragraphs whose style is
 * (or derives from) a built-in "heading N" style so they can be exposed as
 * headings to assistive technology after rendering.
 */
function markHeadingParagraphs(document: ParsedDocx) {
  const styles = new Map(
    (document.stylesPart?.styles ?? []).filter((s) => s.id).map((s) => [s.id!, s]),
  );
  const levelOf = (styleId: string | undefined): number | null => {
    const seen = new Set<string>();
    let style = styleId ? styles.get(styleId) : undefined;
    while (style && !seen.has(style.id!)) {
      seen.add(style.id!);
      const level = /^heading\s*([1-9])$/i.exec(style.name ?? "")?.[1];
      if (level) return Number(level);
      style = style.basedOn ? styles.get(style.basedOn) : undefined;
    }
    return null;
  };
  for (const root of rootNodes(document)) {
    forEachNode(root, (node) => {
      if (node.type !== "paragraph") return;
      const level = levelOf(node.styleName);
      if (level === null) return;
      const heading = `${HEADING_CLASS_PREFIX}${level}`;
      node.className = node.className ? `${node.className} ${heading}` : heading;
    });
  }
}

function normalizePageBreaks(body: DocxNode | undefined) {
  if (!body?.children) return;
  // Word stores each section's start type at its end. Read backwards so we
  // can force a page boundary before a new same-sized, non-continuous section.
  let nextType = body.props?.type;
  for (let i = body.children.length - 1; i >= 0; i--) {
    const paragraph = body.children[i]!;
    if (!paragraph.sectionProps) continue;
    const startsNewPage = nextType !== "continuous" && nextType !== "nextColumn";
    if (startsNewPage && !body.children[i + 1]?.pageBreakBefore) {
      const runs = (paragraph.children ??= []);
      if (runs.at(-1)?.children?.at(-1)?.break !== "page") {
        runs.push({ type: "run", children: [{ type: "break", break: "page" }] });
      }
    }
    nextType = paragraph.sectionProps.type;
  }

  // A saved break immediately after a hard break records that same boundary.
  let afterPageBreak = false;
  for (const paragraph of body.children) {
    if (paragraph.type !== "paragraph") {
      afterPageBreak = false;
      continue;
    }
    if (paragraph.pageBreakBefore) afterPageBreak = true;
    for (const run of paragraph.children ?? []) {
      if (run.type !== "run") {
        if (run.children?.length) afterPageBreak = false;
        continue;
      }
      if (!run.children?.length) continue;
      if (afterPageBreak && run.children[0]?.break === "lastRenderedPageBreak") run.children.shift();
      afterPageBreak = run.children.at(-1)?.break === "page";
    }
  }
}

async function renderDocxInto(doc: Document, data: ArrayBuffer, signal: AbortSignal): Promise<void> {
  await assertZipUnpackBudget(data);
  const { parseAsync, renderDocument } = await import("docx-preview");
  if (signal.aborted) return;
  const body = doc.getElementById("docx-body");
  const styles = doc.getElementById("docx-styles");
  if (!body || !styles) throw new Error("DOCX preview frame is not ready");
  const options = {
    className: "docx",
    inWrapper: true,
    breakPages: true,
    // Split pages where Word last paginated the document, so a multi-page
    // file shows its pages (and a header/footer per page) rather than one
    // long sheet. Files saved without these markers break only at explicit
    // page and section breaks.
    ignoreLastRenderedPageBreak: false,
    // Images and fonts become data: URLs, which the frame's CSP admits and
    // which are released with the frame (blob: URLs would outlive it).
    useBase64URL: true,
    // altChunk parts are arbitrary HTML the library would load into a nested
    // frame; comments and tracked changes are review UI, not the document.
    renderAltChunks: false,
    renderComments: false,
    renderChanges: false,
  };
  const parsed = (await parseAsync(data, options)) as ParsedDocx;
  if (signal.aborted) return;
  normalizePageBreaks(parsed.documentPart?.body);
  linkHyperlinkFields(parsed);
  markHeadingParagraphs(parsed);
  const nodes = await renderDocument(parsed, options);
  if (signal.aborted) return;
  styles.replaceChildren(...nodes.filter((node) => node.nodeName === "STYLE"));
  body.replaceChildren(...nodes.filter((node) => node.nodeName !== "STYLE"));

  for (const anchor of doc.querySelectorAll("a[href]")) {
    const href = anchor.getAttribute("href") ?? "";
    if (!href.startsWith("#") && !SAFE_EXTERNAL_HREF.test(href)) {
      anchor.removeAttribute("href");
    }
  }
  for (let level = 1; level <= 9; level++) {
    for (const paragraph of doc.querySelectorAll(`.${HEADING_CLASS_PREFIX}${level}`)) {
      paragraph.setAttribute("role", "heading");
      paragraph.setAttribute("aria-level", String(level));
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
    const controller = new AbortController();
    const { signal } = controller;
    setState({ status: "loading" });
    renderDocxInto(frameDoc, data, signal).then(
      () => {
        if (!signal.aborted) setState({ status: "ready" });
      },
      (error: unknown) => {
        if (signal.aborted) return;
        setState({
          status: error instanceof PreviewBudgetExceededError ? "too_large" : "error",
        });
      },
    );
    return () => controller.abort();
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
