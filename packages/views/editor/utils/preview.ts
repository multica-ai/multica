/**
 * Preview dispatch table for the AttachmentPreviewModal.
 *
 * Add new previewable kinds here. To add a type:
 *   1. Add a new branch returning a new PreviewKind literal.
 *   2. Add the corresponding renderer in attachment-preview-modal.tsx's dispatch.
 *   3. If the renderer needs the file body as text, update
 *      server/internal/handler/attachment_text_preview.json and regenerate the
 *      TypeScript whitelist so the proxy endpoint accepts it too.
 *   4. If the renderer fetches a binary, either use download_url (media) or
 *      register it in server/internal/handler/attachment_binary_preview.go for
 *      the authenticated `/api/attachments/{id}/preview-binary` proxy.
 */

import { isImageAttachment } from "@multica/core/attachments/image-sequence";
import {
  TEXT_PREVIEW_BASENAME_PREFIXES,
  TEXT_PREVIEW_BASENAMES,
  TEXT_PREVIEW_CONTENT_TYPE_PREFIXES,
  TEXT_PREVIEW_CONTENT_TYPES,
  TEXT_PREVIEW_EXTENSIONS,
} from "./text-preview-whitelist.generated";

export type PreviewKind =
  | "image"
  | "pdf"
  | "video"
  | "audio"
  | "markdown"
  | "html"
  // CSV / TSV — a sortable table.
  | "table"
  // XLSX — multi-sheet workbook rendered with the same virtualized table.
  | "spreadsheet"
  // DOCX — Word document rendered as sanitized HTML on the reading sheet.
  | "docx"
  // ZIP / TAR / TAR.GZ / TGZ — file tree with on-demand inner file preview.
  | "archive"
  // Unified diff / git patch — line-level diff viewer with Raw toggle.
  | "diff"
  // Standalone .mmd / .mermaid diagram — rendered diagram with Source toggle.
  | "mermaid"
  // Jupyter Notebook (.ipynb) — cell-level Markdown, code, and outputs.
  | "notebook"
  // JSON / JSON Lines / YAML — a collapsible tree, with the source one toggle
  // away.
  | "structured"
  | "text";

/** How a `structured` file's body parses. */
export type StructuredFormat = "json" | "jsonl" | "yaml";

/** Container format for an `archive` attachment. */
export type ArchiveFormat = "zip" | "tar" | "targz";

const EXT_LANGUAGE_MAP: Record<string, string> = {
  // Markdown & prose
  md: "markdown",
  markdown: "markdown",
  mdx: "markdown",
  rst: "plaintext",
  adoc: "plaintext",
  tex: "latex",
  // Plain text — lowlight renders plaintext unhighlighted.
  txt: "plaintext",
  log: "plaintext",
  // Web
  html: "xml",
  htm: "xml",
  xml: "xml",
  xsl: "xml",
  xsd: "xml",
  wsdl: "xml",
  plist: "xml",
  svg: "xml",
  vue: "xml",
  svelte: "xml",
  astro: "xml",
  css: "css",
  scss: "scss",
  sass: "scss",
  less: "less",
  // Diff / patch
  diff: "diff",
  patch: "diff",
  // Diagrams
  mmd: "plaintext",
  mermaid: "plaintext",
  // Config / data
  json: "json",
  jsonc: "json",
  json5: "json",
  jsonl: "json",
  ndjson: "json",
  ipynb: "json",
  yml: "yaml",
  yaml: "yaml",
  toml: "ini",
  ini: "ini",
  conf: "ini",
  cfg: "ini",
  properties: "ini",
  env: "plaintext",
  dockerfile: "dockerfile",
  makefile: "makefile",
  mk: "makefile",
  cmake: "plaintext",
  gitignore: "plaintext",
  lock: "plaintext",
  sum: "plaintext",
  // Shell
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  fish: "bash",
  ps1: "plaintext",
  bat: "plaintext",
  cmd: "plaintext",
  // Languages
  py: "python",
  rb: "ruby",
  go: "go",
  rs: "rust",
  ts: "typescript",
  tsx: "typescript",
  js: "javascript",
  jsx: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  java: "java",
  kt: "kotlin",
  scala: "plaintext",
  groovy: "plaintext",
  gradle: "plaintext",
  swift: "swift",
  dart: "plaintext",
  zig: "plaintext",
  c: "c",
  cc: "cpp",
  cpp: "cpp",
  h: "c",
  hpp: "cpp",
  cs: "csharp",
  php: "php",
  lua: "lua",
  vim: "vim",
  ex: "plaintext",
  exs: "plaintext",
  erl: "plaintext",
  clj: "plaintext",
  r: "r",
  sql: "sql",
  graphql: "graphql",
  gql: "graphql",
  proto: "plaintext",
  prisma: "plaintext",
  tf: "plaintext",
  tfvars: "plaintext",
  hcl: "plaintext",
  nix: "plaintext",
  sol: "plaintext",
  csv: "plaintext",
  tsv: "plaintext",
};

// Build and config files that are commonly extension-less.
const BASENAME_LANGUAGE_MAP: Record<string, string> = {
  dockerfile: "dockerfile",
  makefile: "makefile",
  gemfile: "ruby",
  rakefile: "ruby",
  podfile: "ruby",
  vagrantfile: "ruby",
  brewfile: "ruby",
  procfile: "plaintext",
  justfile: "makefile",
  license: "plaintext",
  readme: "plaintext",
  changelog: "plaintext",
  ".env": "plaintext",
  ".gitignore": "plaintext",
  ".dockerignore": "plaintext",
  ".editorconfig": "ini",
  ".npmrc": "ini",
  ".nvmrc": "plaintext",
  ".prettierrc": "json",
  ".eslintrc": "json",
  ".browserslistrc": "plaintext",
};

const TABLE_CONTENT_TYPES = new Set<string>([
  "text/csv",
  "text/tab-separated-values",
]);

const DIFF_CONTENT_TYPES = new Set<string>([
  "text/x-diff",
  "text/x-patch",
]);

const STRUCTURED_EXT_FORMATS: Record<string, StructuredFormat> = {
  json: "json",
  jsonl: "jsonl",
  ndjson: "jsonl",
  yml: "yaml",
  yaml: "yaml",
};

const STRUCTURED_CONTENT_TYPE_FORMATS: Record<string, StructuredFormat> = {
  "application/json": "json",
  "application/x-ndjson": "jsonl",
  "application/yaml": "yaml",
  "application/x-yaml": "yaml",
  "text/yaml": "yaml",
  "text/x-yaml": "yaml",
};

const XLSX_CONTENT_TYPE =
  "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
const XLS_CONTENT_TYPE = "application/vnd.ms-excel";
const DOCX_CONTENT_TYPE =
  "application/vnd.openxmlformats-officedocument.wordprocessingml.document";
const ZIP_CONTENT_TYPES = new Set<string>([
  "application/zip",
  "application/x-zip-compressed",
]);
const TAR_CONTENT_TYPES = new Set<string>([
  "application/x-tar",
  "application/tar",
]);

// Extension fallbacks for media kinds — used when contentType is empty
// (URL-only preview source, no server-side metadata available).
const VIDEO_EXTS = new Set<string>([
  "mp4", "m4v", "mov", "webm", "mkv", "avi", "ogv",
]);
const AUDIO_EXTS = new Set<string>([
  "mp3", "wav", "m4a", "ogg", "oga", "flac", "aac", "opus",
]);
// Image detection lives in @multica/core/attachments/image-sequence — the
// gallery sequence builder needs the same answer and is shared with mobile,
// which cannot import from packages/views.

function extOf(filename: string): string {
  const base = filename.toLowerCase().split(/[\\/]/).pop() ?? "";
  const dot = base.lastIndexOf(".");
  if (dot <= 0) return "";
  return base.slice(dot + 1);
}

function baseOf(filename: string): string {
  return (filename.toLowerCase().split(/[\\/]/).pop() ?? "").trim();
}

function normalizeContentType(contentType: string): string {
  const ct = (contentType ?? "").toLowerCase().trim();
  const semi = ct.indexOf(";");
  return (semi >= 0 ? ct.slice(0, semi) : ct).trim();
}

export function isSvgAttachment(contentType: string, filename: string): boolean {
  return (
    normalizeContentType(contentType) === "image/svg+xml" ||
    extOf(filename) === "svg"
  );
}

export function archiveFormat(
  contentType: string,
  filename: string,
): ArchiveFormat | null {
  const base = baseOf(filename);
  if (base.endsWith(".tar.gz") && base.length > ".tar.gz".length) {
    return "targz";
  }
  const ext = extOf(filename);
  if (ext === "tgz") return "targz";
  if (ext === "tar") return "tar";
  if (ext === "zip") return "zip";

  // ZIP-based container formats (.pptx, .odt, .epub, .apk, etc.) are often
  // sniffed as `application/zip`; only fall back to container MIME matching
  // when the filename carries no extension.
  if (ext !== "") return null;

  const ct = normalizeContentType(contentType);
  if (ZIP_CONTENT_TYPES.has(ct)) return "zip";
  if (TAR_CONTENT_TYPES.has(ct)) return "tar";
  return null;
}

function isTextLike(contentType: string, filename: string): boolean {
  const ct = normalizeContentType(contentType);
  for (const prefix of TEXT_PREVIEW_CONTENT_TYPE_PREFIXES) {
    if (ct.startsWith(prefix)) return true;
  }
  if (TEXT_PREVIEW_CONTENT_TYPES.has(ct)) return true;
  const ext = extOf(filename);
  if (ext && TEXT_PREVIEW_EXTENSIONS.has(ext)) return true;
  const base = baseOf(filename);
  if (TEXT_PREVIEW_BASENAMES.has(base)) return true;
  for (const prefix of TEXT_PREVIEW_BASENAME_PREFIXES) {
    if (base.startsWith(prefix) && base.length > prefix.length) return true;
  }
  return false;
}

// Dispatch on PreviewKind. New cases go in attachment-preview-modal.tsx;
// remember that the modal frame (header, close, Download CTA, ESC handling)
// is shared — sub-renderers only own the content area.
export function getPreviewKind(
  contentType: string,
  filename: string,
): PreviewKind | null {
  const ct = normalizeContentType(contentType);

  const ext = extOf(filename);

  if (ct === "application/pdf" || ext === "pdf") return "pdf";
  if (ct.startsWith("video/") || (ext && VIDEO_EXTS.has(ext))) return "video";
  if (ct.startsWith("audio/") || (ext && AUDIO_EXTS.has(ext))) return "audio";

  // Image — must come BEFORE the html/text branches because svg is
  // text-like (XML), and image/* content-types include text/svg variants
  // that isTextLike would otherwise catch.
  if (isImageAttachment(contentType, filename)) return "image";

  // Client-parsed binary formats — fetched through `/preview-binary`.
  if (ct === XLSX_CONTENT_TYPE || ct === XLS_CONTENT_TYPE || ext === "xlsx" || ext === "xls") {
    return "spreadsheet";
  }
  if (ct === DOCX_CONTENT_TYPE || ext === "docx") return "docx";
  if (archiveFormat(contentType, filename) !== null) return "archive";

  // Every text-backed renderer fetches through the same allowlisted proxy.
  if (!isTextLike(contentType, filename)) return null;

  // Markdown — covers both the well-typed case and the common
  // server-side sniffer fallback (text/plain for .md).
  if (ct === "text/markdown" || ext === "md" || ext === "markdown" || ext === "mdx") {
    return "markdown";
  }
  if (ct === "text/html" || ext === "html" || ext === "htm") {
    return "html";
  }
  if (TABLE_CONTENT_TYPES.has(ct) || ext === "csv" || ext === "tsv") {
    return "table";
  }
  if (DIFF_CONTENT_TYPES.has(ct) || ext === "diff" || ext === "patch") {
    return "diff";
  }
  if (ext === "mmd" || ext === "mermaid") {
    return "mermaid";
  }
  if (ct === "application/x-ipynb+json" || ext === "ipynb") {
    return "notebook";
  }
  if (structuredFormat(contentType, filename)) return "structured";

  return "text";
}

/**
 * The parser a `structured` file needs, or null when it is not one. The
 * extension wins over the content type: a sniffer labels most of these
 * `text/plain`, and a `.jsonl` uploaded as `application/json` is still lines.
 */
export function structuredFormat(
  contentType: string,
  filename: string,
): StructuredFormat | null {
  const ext = extOf(filename);
  if (ext && STRUCTURED_EXT_FORMATS[ext]) return STRUCTURED_EXT_FORMATS[ext];
  return STRUCTURED_CONTENT_TYPE_FORMATS[normalizeContentType(contentType)] ?? null;
}

/** The cell separator of a `table` file: tab for TSV, comma otherwise. */
export function tableDelimiter(contentType: string, filename: string): "," | "\t" {
  return extOf(filename) === "tsv" ||
    normalizeContentType(contentType) === "text/tab-separated-values"
    ? "\t"
    : ",";
}

/** Short type label for metadata lines — the extension, upper-cased (`PNG`). */
export function fileTypeLabel(filename: string): string {
  const base = baseOf(filename);
  if (base.endsWith(".tar.gz") && base.length > ".tar.gz".length) {
    return "TAR.GZ";
  }
  return extOf(filename).toUpperCase();
}

export function isPreviewable(contentType: string, filename: string): boolean {
  return getPreviewKind(contentType, filename) !== null;
}

// Kinds that render straight from a URL. Text kinds go through `/content` and
// binary client-parsed kinds go through `/preview-binary`, so both require an
// attachment record id.
const URL_PREVIEWABLE_KINDS: ReadonlySet<PreviewKind> = new Set<PreviewKind>([
  "image",
  "pdf",
  "video",
  "audio",
]);

/** Whether the viewer can open `kind`, given whether the record is known. */
export function canOpenPreview(
  kind: PreviewKind | null,
  hasRecord: boolean,
): kind is PreviewKind {
  return kind !== null && (hasRecord || URL_PREVIEWABLE_KINDS.has(kind));
}

/**
 * Whether a file reads better with long lines wrapped. Prose and logs do —
 * their lines are paragraphs and messages; code keeps its lines intact so
 * indentation stays readable, and scrolls sideways instead.
 */
export function wrapsByDefault(filename: string): boolean {
  const language = extensionToLanguage(filename);
  return language === undefined || language === "plaintext";
}

// Pick the hljs language token for a file. Returns undefined when the file
// doesn't have a recognizable extension — callers can fall back to a plain
// `<pre>` render. Kept tiny and ext-driven on purpose: lowlight's `common`
// pack covers the ~50 languages people upload in practice, anything else
// rendered as plain text is preferable to importing the full pack.
export function extensionToLanguage(filename: string): string | undefined {
  const ext = extOf(filename);
  if (ext && EXT_LANGUAGE_MAP[ext]) return EXT_LANGUAGE_MAP[ext];
  const base = baseOf(filename);
  if (BASENAME_LANGUAGE_MAP[base]) return BASENAME_LANGUAGE_MAP[base];
  for (const prefix of TEXT_PREVIEW_BASENAME_PREFIXES) {
    if (base.startsWith(prefix) && base.length > prefix.length) return "plaintext";
  }
  return undefined;
}
