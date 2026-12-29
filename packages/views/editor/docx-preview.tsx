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
/* The stage scrolls; the frame always shows its pages in full. */
html { overflow: hidden; }
#docx-body > .docx-wrapper {
  background: transparent;
  padding: 24px 24px 0;
  width: max-content;
}
#docx-body > .docx-wrapper > section.docx {
  margin-bottom: 24px;
  box-shadow: 0 1px 3px rgb(0 0 0 / 0.3);
}
table.multica-docx-wide-table :is(p, span) { overflow-wrap: anywhere; }
.multica-docx-tab { display: inline-block; white-space: pre; line-height: 1; }
.multica-docx-tab[data-leader] { background: left 0 top 0.8em / 0.4em 0.1em repeat-x; }
.multica-docx-tab:is([data-leader="dot"], [data-leader="middleDot"]) {
  background-image: radial-gradient(circle closest-side, currentColor 80%, transparent);
}
.multica-docx-tab[data-leader="middleDot"] { background-position-y: 0.5em; }
.multica-docx-tab[data-leader="hyphen"] {
  background-image: linear-gradient(to right, currentColor 60%, transparent 60%);
}
.multica-docx-tab:is([data-leader="underscore"], [data-leader="heavy"]) {
  background-image: linear-gradient(currentColor, currentColor);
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
  tabs?: DocxTabStop[];
  position?: DocxTablePosition;
}

// Where a floating table sits across the page. docx-preview drops this; our
// patch (patches/docx-preview@*.patch) keeps it.
interface DocxTablePosition {
  anchor?: string | null;
  align?: string | null;
  offset?: string | null;
}

interface DocxTabStop {
  position?: string;
  leader?: string | null;
  style?: string | null;
}

interface DocxStyle {
  id?: string;
  name?: string | null;
  basedOn?: string | null;
  target?: string | null;
  isDefault?: boolean;
  // Set by docx-preview while rendering, when `styles` also absorbs the
  // values of the styles this one is based on.
  cssName?: string;
  styles?: { target?: string | null; values?: Record<string, string> }[];
  paragraphProps?: { tabs?: DocxTabStop[] };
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

const TAB_CLASS = "multica-docx-tab";
const TAB_RUN_CLASS_PREFIX = "multica-docx-tab-run-";

/**
 * docx-preview prints every tab as one em space, so a table of contents loses
 * its dot leaders and right-aligned page numbers. Give each tab in a paragraph
 * with its own tab stops a run to itself, classed with the index of those
 * stops in the returned list, for `layoutTabs` to size once the pages have a
 * layout. Paragraphs without tab stops keep the em space.
 */
function markTabs(document: ParsedDocx): DocxTabStop[][] {
  const styles = new Map((document.stylesPart?.styles ?? []).map((s) => [s.id, s]));
  const defaultStyle = [...styles.values()].find((s) => s.isDefault && s.target === "p");
  const stopsOf = (paragraph: DocxNode): DocxTabStop[] => {
    const layers = [paragraph.tabs ?? []];
    const seen = new Set<DocxStyle>();
    let style = paragraph.styleName ? styles.get(paragraph.styleName) : defaultStyle;
    while (style && !seen.has(style)) {
      seen.add(style);
      layers.push(style.paragraphProps?.tabs ?? []);
      style = style.basedOn ? styles.get(style.basedOn) : undefined;
    }
    // Nearer layers win at a position; a "clear" stop removes an inherited one.
    const stops = new Map<string, DocxTabStop>();
    for (const stop of layers.reverse().flat()) {
      if (stop.position) stops.set(stop.position, stop);
    }
    return [...stops.values()]
      .filter((stop) => stop.style !== "clear" && stop.style !== "bar")
      .sort((a, b) => parseFloat(a.position!) - parseFloat(b.position!));
  };
  const stopLists: DocxTabStop[][] = [];
  for (const root of rootNodes(document)) {
    forEachNode(root, (paragraph) => {
      if (paragraph.type !== "paragraph") return;
      const stops = stopsOf(paragraph);
      if (!stops.length) return;
      const className = `${TAB_RUN_CLASS_PREFIX}${stopLists.length}`;
      stopLists.push(stops);
      const isolateTabs = (container: DocxNode) => {
        container.children = container.children?.flatMap((run) => {
          if (run.type !== "run") {
            // Text boxes hold paragraphs of their own, visited separately.
            if (run.type !== "paragraph") isolateTabs(run);
            return [run];
          }
          if (run.fieldRun || !run.children?.some((child) => child.type === "tab")) return [run];
          const pieces: DocxNode[] = [];
          for (const child of run.children) {
            const last = pieces.at(-1);
            if (child.type === "tab") {
              const own = run.className ? `${run.className} ${className}` : className;
              pieces.push({ ...run, className: own, children: [child] });
            } else if (last && last.children![0]!.type !== "tab") {
              last.children!.push(child);
            } else {
              pieces.push({ ...run, children: [child] });
            }
          }
          return pieces;
        });
      };
      isolateTabs(paragraph);
    });
  }
  return stopLists;
}

const PX_PER_PT = 96 / 72;

interface TabLine {
  paragraph: Element;
  tabs: { tab: HTMLElement; stops: DocxTabStop[] }[];
  // The manual line break that ends the line; none on a paragraph's last line.
  end?: Element;
}

function layoutTabs(body: HTMLElement, stopLists: DocxTabStop[][]) {
  // Tabs align within their own line, so a manual line break starts over.
  const lines: TabLine[] = [];
  const openLines = new Map<Element, TabLine>();
  for (const node of body.querySelectorAll(`br, [class*="${TAB_RUN_CLASS_PREFIX}"]`)) {
    const paragraph = node.closest("p");
    if (!paragraph) continue;
    let line = openLines.get(paragraph);
    if (node.nodeName === "BR") {
      if (line) line.end = node;
      openLines.delete(paragraph);
      continue;
    }
    const tab = node.querySelector("span");
    const index = new RegExp(`${TAB_RUN_CLASS_PREFIX}(\\d+)`).exec(node.className)?.[1];
    const stops = stopLists[Number(index)];
    if (!tab || !stops) continue;
    if (!line) {
      line = { paragraph, tabs: [] };
      lines.push(line);
      openLines.set(paragraph, line);
    }
    line.tabs.push({ tab, stops });
  }
  // The text between a tab and `next`, or the end of its line: its extent, and
  // whether it continues on another line.
  const textAfter = (line: TabLine, tab: Element, next?: Element) => {
    const range = line.paragraph.ownerDocument.createRange();
    range.setStartAfter(tab);
    const stopAt = next ?? line.end;
    if (stopAt) range.setEndBefore(stopAt);
    else range.setEnd(line.paragraph, line.paragraph.childNodes.length);
    const rects = [...range.getClientRects()].filter((r) => r.width > 0);
    if (!rects.length) return { width: 0, wraps: false };
    const bottom = tab.getBoundingClientRect().bottom;
    return {
      width: Math.max(...rects.map((r) => r.right)) - Math.min(...rects.map((r) => r.left)),
      wraps: rects.some((r) => r.top >= bottom),
    };
  };
  const passes = lines.reduce((most, line) => Math.max(most, line.tabs.length), 0);
  // A tab's width depends on the tabs before it in its line, not on other
  // lines: measure the nth tab of all of them, then size them together, so a
  // long table of contents costs one layout per pass instead of per line.
  for (let pass = 0; pass < passes; pass++) {
    const sized: { tab: HTMLElement; width: number; leader?: string | null }[] = [];
    for (const line of lines) {
      const current = line.tabs[pass];
      if (!current) continue;
      const { tab, stops } = current;
      const box = line.paragraph.getBoundingClientRect();
      const style = line.paragraph.ownerDocument.defaultView!.getComputedStyle(line.paragraph);
      // Stops are measured from the text margin, not the paragraph's indent.
      const origin = box.left - (parseFloat(style.marginLeft) || 0);
      const start = tab.getBoundingClientRect();
      const stop = stops.find((s) => origin + parseFloat(s.position!) * PX_PER_PT > start.left + 1);
      if (!stop) continue;
      let end = origin + parseFloat(stop.position!) * PX_PER_PT;
      const next = line.tabs[pass + 1]?.tab;
      const rest = textAfter(line, tab);
      const isRight = stop.style === "right" || stop.style === "end";
      if (isRight || stop.style === "center") {
        const text = next ? textAfter(line, tab, next) : rest;
        // Text already wrapped onto another line has no single width to align.
        if (text.wraps) continue;
        end = isRight ? Math.min(end, box.right) - text.width : end - text.width / 2;
      }
      // Without room for the rest of the line the tab would wrap it, or widen
      // the table cell around it: leave the plain space.
      if (rest.wraps ? end >= box.right : end + rest.width > box.right + 0.5) continue;
      const width = Math.floor((end - start.left) * 10) / 10;
      if (width > 0) sized.push({ tab, width, leader: stop.leader });
    }
    for (const { tab, width, leader } of sized) {
      tab.classList.add(TAB_CLASS);
      tab.style.width = `${width}px`;
      if (leader && leader !== "none") tab.dataset.leader = leader;
    }
  }
}

const WIDE_TABLE_CLASS = "multica-docx-wide-table";
const FLOATING_TABLE_CLASS_PREFIX = "multica-docx-floating-table-";

/** Class each floating table with the index of its position in the returned list. */
function markFloatingTables(document: ParsedDocx): DocxTablePosition[] {
  const positions: DocxTablePosition[] = [];
  for (const root of rootNodes(document)) {
    forEachNode(root, (table) => {
      if (table.type !== "table" || !table.position) return;
      const className = `${FLOATING_TABLE_CLASS_PREFIX}${positions.length}`;
      table.className = table.className ? `${table.className} ${className}` : className;
      positions.push(table.position);
    });
  }
  return positions;
}

/**
 * Keep tables wider than the text where Word puts them. Word breaks long
 * unspaced strings inside a cell rather than widen its column, and lets a
 * centered table extend evenly into both margins, where CSS auto margins send
 * all of the excess to the right and off the page. A floating table goes to
 * its own position, which docx-preview reduces to a left float.
 */
function fitWideTables(body: HTMLElement, positions: DocxTablePosition[]) {
  const measure = () =>
    [...body.querySelectorAll<HTMLElement>("article > table")].flatMap((table) => {
      const text = table.parentElement!.getBoundingClientRect();
      const { width } = table.getBoundingClientRect();
      if (width <= text.width + 1) return [];
      return [{ table, text, width, page: table.closest("section")!.getBoundingClientRect() }];
    });
  for (const { table } of measure()) table.classList.add(WIDE_TABLE_CLASS);
  for (const { table, text, width, page } of measure()) {
    const { style } = table;
    const index = new RegExp(`${FLOATING_TABLE_CLASS_PREFIX}(\\d+)`).exec(table.className)?.[1];
    const centered = style.marginLeft === "auto" && style.marginRight === "auto";
    const position = index ? positions[Number(index)] : centered ? { align: "center" } : undefined;
    if (!position) continue;
    const { anchor, align, offset }: DocxTablePosition = position;
    const box = anchor === "page" ? page : text;
    let left = box.left + (parseFloat(offset ?? "") || 0) * PX_PER_PT;
    if (align === "center") left = box.left + (box.width - width) / 2;
    else if (align === "right" || align === "outside") left = box.right - width;
    else if (align === "left" || align === "inside") left = box.left;
    // The page clips what lies outside it, so keep the table on it; one wider
    // than the page keeps its first column.
    left = Math.max(Math.min(left, page.right - width), page.left);
    style.marginLeft = `${left - text.left}px`;
    style.marginRight = "0px";
  }
}

const NUMBER_FONT_PROPERTIES = ["font-family", "font-size", "font-weight", "font-style", "color"];

/**
 * An automatic number is the paragraph's `::before`, which docx-preview styles
 * only with the numbering level's own formatting. In Word the number starts
 * from the paragraph style's font, so repeat that for it. `:where()` keeps
 * these rules weaker than the numbering level's.
 */
function numberFontCss(document: ParsedDocx): string {
  const rules: { rank: number; css: string }[] = [];
  for (const style of document.stylesPart?.styles ?? []) {
    // The document defaults come first, as an entry with neither id nor target.
    const isDefaults = !style.id && !style.target;
    if (!isDefaults && (style.target !== "p" || !style.cssName)) continue;
    const values = Object.assign(
      {},
      ...(style.styles ?? []).filter((s) => s.target === "span").map((s) => s.values),
    ) as Record<string, string>;
    const font = NUMBER_FONT_PROPERTIES.filter((name) => values[name]);
    if (!font.length) continue;
    // The default style also covers paragraphs that name no style.
    const rank = isDefaults ? 0 : style.isDefault ? 1 : 2;
    const selector = rank < 2 ? "p" : `p.${style.cssName}`;
    const css = `:where(${selector})::before { ${font.map((name) => `${name}: ${values[name]};`).join(" ")} }`;
    rules.push({ rank, css });
  }
  return rules
    .sort((a, b) => a.rank - b.rank)
    .map((rule) => rule.css)
    .join("\n");
}

const METAFILE_MIMES = new Set([
  "image/x-emf",
  "image/emf",
  "image/x-wmf",
  "image/wmf",
  "image/x-emz",
  "image/x-wmz",
]);
const METAFILE_TIMEOUT_MS = 5000;
const SVG_NAMESPACE = "http://www.w3.org/2000/svg";

function isMetafileBytes(bytes: Uint8Array): boolean {
  if (
    bytes.length >= 44 &&
    bytes[0] === 1 &&
    bytes[1] === 0 &&
    bytes[2] === 0 &&
    bytes[3] === 0 &&
    bytes[40] === 0x20 &&
    bytes[41] === 0x45 &&
    bytes[42] === 0x4d &&
    bytes[43] === 0x46
  ) {
    return true;
  }
  if (
    bytes.length >= 4 &&
    bytes[0] === 0xd7 &&
    bytes[1] === 0xcd &&
    bytes[2] === 0xc6 &&
    bytes[3] === 0x9a
  ) {
    return true;
  }
  if (
    bytes.length >= 18 &&
    (bytes[0] === 1 || bytes[0] === 2) &&
    bytes[1] === 0 &&
    bytes[4] === 0 &&
    bytes[5] === 3
  ) {
    return true;
  }
  return bytes.length >= 2 && bytes[0] === 0x1f && bytes[1] === 0x8b;
}

function decodeImageDataUrl(src: string): { mime: string; bytes: Uint8Array } | null {
  const match = /^data:([^;,]*)(;base64)?,(.*)$/s.exec(src);
  if (!match || !match[2]) return null;
  try {
    const binary = atob(match[3] ?? "");
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i++) bytes[i] = binary.charCodeAt(i);
    return { mime: (match[1] ?? "").toLowerCase(), bytes };
  } catch {
    return null;
  }
}

/**
 * Word and WPS store diagrams, equations and legacy pictures as Windows
 * metafiles (EMF/WMF), which browsers cannot decode. Replace those data URLs
 * with an SVG rendering of the same drawing; other images stay untouched.
 */
async function convertMetafileImages(body: HTMLElement, signal: AbortSignal): Promise<void> {
  const targets: { element: Element; attribute: string; bytes: Uint8Array }[] = [];
  for (const element of body.querySelectorAll("img, image")) {
    const attribute = element.namespaceURI === SVG_NAMESPACE ? "href" : "src";
    const src =
      element.getAttribute(attribute) ??
      (attribute === "href" ? element.getAttribute("xlink:href") : null);
    if (!src?.startsWith("data:")) continue;
    const decoded = decodeImageDataUrl(src);
    if (!decoded || !isMetafileBytes(decoded.bytes)) continue;
    if (
      !METAFILE_MIMES.has(decoded.mime) &&
      decoded.mime !== "" &&
      decoded.mime !== "application/octet-stream"
    ) {
      continue;
    }
    targets.push({ element, attribute, bytes: decoded.bytes });
  }
  if (targets.length === 0) return;

  let convert: typeof import("emf-converter").convertMetafileToSvgDataUrl;
  try {
    ({ convertMetafileToSvgDataUrl: convert } = await import("emf-converter"));
  } catch {
    return;
  }
  for (const { element, attribute, bytes } of targets) {
    if (signal.aborted) return;
    try {
      const converted = await convert(bytes, {
        signal,
        timeoutMs: METAFILE_TIMEOUT_MS,
      });
      if (converted && !signal.aborted) element.setAttribute(attribute, converted);
    } catch {
      // Keep the original image when a metafile is malformed or exceeds its budget.
    }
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
  const tabStops = markTabs(parsed);
  const tablePositions = markFloatingTables(parsed);
  const nodes = await renderDocument(parsed, options);
  if (signal.aborted) return;
  styles.replaceChildren(...nodes.filter((node) => node.nodeName === "STYLE"));
  body.replaceChildren(...nodes.filter((node) => node.nodeName !== "STYLE"));
  const numberFonts = doc.createElement("style");
  numberFonts.textContent = numberFontCss(parsed);
  styles.append(numberFonts);
  await convertMetafileImages(body, signal);
  if (signal.aborted) return;
  // Both measure text, so let the document's embedded fonts load first; asking
  // for the layout is what starts them.
  body.getBoundingClientRect();
  await doc.fonts?.ready;
  if (signal.aborted) return;
  fitWideTables(body, tablePositions);
  layoutTabs(body, tabStops);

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
    // Page sizes are fractional; scrollWidth/scrollHeight round them, which can
    // leave the frame a pixel short of its last page.
    const measure = () => {
      const { width, height } = wrapper.getBoundingClientRect();
      setSize({ width: Math.ceil(width), height: Math.ceil(height) });
    };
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
