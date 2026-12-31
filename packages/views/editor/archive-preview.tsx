"use client";

/**
 * ArchivePreview — interactive `.zip` / `.tar` / `.tar.gz` / `.tgz` browser.
 *
 * Desktop (`md:` and up): side-by-side directory tree and entry preview.
 * Narrow viewports (`< md`, e.g. 320–390px): stepped navigation between full-
 * width directory list and full-width entry preview with a back button.
 */

import { useEffect, useMemo, useState } from "react";
import { toast } from "sonner";
import {
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Download,
  FileArchive,
  Folder,
  FolderOpen,
  Loader2,
  Search,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { formatBytes } from "../common/format-bytes";
import { CodeBlockStatic } from "./code-block-static";
import { DiffPreview } from "./diff-preview";
import { NotebookPreview } from "./notebook-preview";
import { ReadonlyContent } from "./readonly-content";
import { StructuredTree } from "./structured-tree";
import { TablePreview } from "./table-preview";
import { fileIcon } from "./utils/file-icon";
import {
  buildArchiveTree,
  MAX_ENTRY_EXTRACT_BYTES,
  MAX_IMAGE_ENTRY_PREVIEW_BYTES,
  MAX_TEXT_ENTRY_PREVIEW_BYTES,
  parseArchive,
  type ArchiveEntry,
  type ArchiveTreeNode,
  type ParsedArchive,
} from "./utils/parse-archive";
import { parseNotebook } from "./utils/parse-notebook";
import { parseStructured } from "./utils/parse-structured";
import {
  extensionToLanguage,
  getPreviewKind,
  isSvgAttachment,
  structuredFormat,
  tableDelimiter,
  wrapsByDefault,
  type ArchiveFormat,
} from "./utils/preview";
import { PreviewBudgetExceededError } from "./utils/zip-budget";

const RASTER_IMAGE_MIMES: Record<string, string> = {
  png: "image/png",
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  gif: "image/gif",
  webp: "image/webp",
  avif: "image/avif",
  bmp: "image/bmp",
  ico: "image/x-icon",
};

function extOf(name: string): string {
  const dot = name.lastIndexOf(".");
  return dot <= 0 ? "" : name.slice(dot + 1).toLowerCase();
}

// Windows PowerShell 5.1 and Excel save text as UTF-16 with a byte order mark.
function decodeText(bytes: Uint8Array): string {
  const encoding =
    bytes[0] === 0xff && bytes[1] === 0xfe
      ? "utf-16le"
      : bytes[0] === 0xfe && bytes[1] === 0xff
        ? "utf-16be"
        : "utf-8";
  return new TextDecoder(encoding).decode(bytes);
}

function isEntryPreviewable(entry: ArchiveEntry): boolean {
  const kind = getPreviewKind("", entry.name);
  if (!kind) return false;
  if (kind === "image") {
    // SVG is rendered as highlighted XML source inside archives (no active script).
    if (isSvgAttachment("", entry.name)) return entry.size <= MAX_TEXT_ENTRY_PREVIEW_BYTES;
    return !!RASTER_IMAGE_MIMES[extOf(entry.name)] && entry.size <= MAX_IMAGE_ENTRY_PREVIEW_BYTES;
  }
  if (
    kind === "markdown" ||
    kind === "table" ||
    kind === "diff" ||
    kind === "notebook" ||
    kind === "structured" ||
    kind === "text" ||
    kind === "html" ||
    kind === "mermaid"
  ) {
    return entry.size <= MAX_TEXT_ENTRY_PREVIEW_BYTES;
  }
  return false;
}

function pickInitialEntry(entries: readonly ArchiveEntry[]): ArchiveEntry | null {
  if (entries.length === 0) return null;
  const readme = entries.find((e) => /^readme(\.(md|markdown|txt))?$/i.test(e.name));
  if (readme && isEntryPreviewable(readme)) return readme;
  const firstPreviewable = entries.find(isEntryPreviewable);
  return firstPreviewable ?? entries[0]!;
}

function triggerBlobDownload(bytes: Uint8Array, filename: string) {
  const copy = new Uint8Array(bytes.byteLength);
  copy.set(bytes);
  const blob = new Blob([copy], { type: "application/octet-stream" });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function ArchivePreview({
  data,
  format,
  onErrorFallback,
  onTooLargeFallback,
  onDownloadArchive,
}: {
  data: ArrayBuffer;
  format: ArchiveFormat;
  onErrorFallback: () => React.ReactNode;
  onTooLargeFallback?: () => React.ReactNode;
  onDownloadArchive?: () => void;
}) {
  const { t } = useT("editor");
  const [state, setState] = useState<
    | { status: "loading" }
    | { status: "ready"; archive: ParsedArchive }
    | { status: "too_large" }
    | { status: "error" }
  >({ status: "loading" });
  const [selectedPath, setSelectedPath] = useState<string | null>(null);
  const [mobilePane, setMobilePane] = useState<"tree" | "preview">("tree");
  const [filter, setFilter] = useState("");
  const [expandedDirs, setExpandedDirs] = useState<Record<string, boolean>>({});

  useEffect(() => {
    let cancelled = false;
    setState({ status: "loading" });
    setSelectedPath(null);
    setMobilePane("tree");
    setFilter("");
    parseArchive(data, format).then(
      (archive) => {
        if (cancelled) return;
        setState({ status: "ready", archive });
        const initial = pickInitialEntry(archive.entries);
        setSelectedPath(initial?.path ?? null);
        // Auto-expand ancestor folders of the initial selection.
        const open: Record<string, boolean> = {};
        if (initial) {
          const parts = initial.path.split("/");
          for (let i = 1; i < parts.length; i++) {
            open[parts.slice(0, i).join("/")] = true;
          }
        }
        setExpandedDirs(open);
      },
      (error: unknown) => {
        if (cancelled) return;
        if (error instanceof PreviewBudgetExceededError) {
          setState({ status: "too_large" });
        } else {
          setState({ status: "error" });
        }
      },
    );
    return () => {
      cancelled = true;
    };
  }, [data, format]);

  const archive = state.status === "ready" ? state.archive : null;

  const filteredEntries = useMemo(() => {
    if (!archive) return [];
    const q = filter.trim().toLowerCase();
    if (!q) return archive.entries;
    return archive.entries.filter((entry) => entry.path.toLowerCase().includes(q));
  }, [archive, filter]);

  const tree = useMemo(() => buildArchiveTree(filteredEntries), [filteredEntries]);

  const selectedEntry = useMemo(
    () => archive?.entries.find((e) => e.path === selectedPath) ?? null,
    [archive, selectedPath],
  );

  if (state.status === "loading") {
    return (
      <div className="dark flex h-full items-center justify-center gap-2 text-body text-muted-foreground">
        <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
        {t(($) => $.attachment.preview_loading)}
      </div>
    );
  }

  if (state.status === "too_large") {
    return <>{onTooLargeFallback ? onTooLargeFallback() : onErrorFallback()}</>;
  }

  if (state.status === "error" || !archive) {
    return <>{onErrorFallback()}</>;
  }

  if (archive.entries.length === 0) {
    return (
      <div className="dark flex h-full flex-col items-center justify-center gap-2 text-body text-muted-foreground">
        <FileArchive className="size-8" />
        <p>{t(($) => $.attachment.archive_empty)}</p>
      </div>
    );
  }

  const toggleDir = (path: string) =>
    setExpandedDirs((prev) => ({ ...prev, [path]: !prev[path] }));

  const handleSelectFile = (path: string) => {
    setSelectedPath(path);
    setMobilePane("preview");
  };

  return (
    <div className="flex h-full flex-col pb-4">
      <div
        className="mx-auto flex min-h-0 w-full max-w-6xl flex-1 overflow-hidden rounded-lg border border-border bg-background text-foreground"
        data-testid="archive-preview"
      >
        <aside
          className={cn(
            "w-full shrink-0 flex-col border-border bg-muted/20 md:flex md:w-64 md:border-r",
            mobilePane === "preview" ? "hidden" : "flex",
          )}
        >
          {archive.entries.length > 15 && (
            <div className="border-b border-border p-2">
              <div className="relative flex items-center">
                <Search className="pointer-events-none absolute left-2 size-3.5 text-muted-foreground" />
                <input
                  type="search"
                  value={filter}
                  onChange={(e) => setFilter(e.target.value)}
                  placeholder={t(($) => $.attachment.archive_filter)}
                  aria-label={t(($) => $.attachment.archive_filter)}
                  className="h-7 w-full rounded-md border border-input bg-background pr-2 pl-7 text-caption text-foreground outline-none placeholder:text-muted-foreground focus-visible:ring-1 focus-visible:ring-ring"
                />
              </div>
            </div>
          )}
          <div className="min-h-0 flex-1 overflow-y-auto py-1.5">
            {tree.length === 0 ? (
              <p className="px-3 py-4 text-center text-caption text-muted-foreground">
                {t(($) => $.attachment.archive_no_matches)}
              </p>
            ) : (
              <ArchiveTreeList
                nodes={tree}
                depth={0}
                selectedPath={selectedPath}
                expandedDirs={expandedDirs}
                forceExpand={filter.trim().length > 0}
                onToggleDir={toggleDir}
                onSelectFile={handleSelectFile}
              />
            )}
          </div>
          <div className="shrink-0 border-t border-border px-3 py-1.5 text-caption tabular-nums text-muted-foreground">
            {t(($) => $.attachment.archive_files, { count: archive.entries.length })}
            {archive.totalBytes > 0 && ` · ${formatBytes(archive.totalBytes)}`}
            {archive.truncated && ` · ${t(($) => $.attachment.archive_truncated)}`}
          </div>
        </aside>
        <div
          className={cn(
            "min-h-0 min-w-0 flex-1 flex-col md:flex",
            mobilePane === "tree" ? "hidden" : "flex",
          )}
        >
          {selectedEntry ? (
            <ArchiveEntryPane
              key={selectedEntry.path}
              entry={selectedEntry}
              onBack={() => setMobilePane("tree")}
              onDownloadArchive={onDownloadArchive}
            />
          ) : (
            <div className="flex h-full items-center justify-center text-body text-muted-foreground">
              {t(($) => $.attachment.archive_select_file)}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}

function ArchiveTreeList({
  nodes,
  depth,
  selectedPath,
  expandedDirs,
  forceExpand,
  onToggleDir,
  onSelectFile,
}: {
  nodes: readonly ArchiveTreeNode[];
  depth: number;
  selectedPath: string | null;
  expandedDirs: Record<string, boolean>;
  forceExpand: boolean;
  onToggleDir: (path: string) => void;
  onSelectFile: (path: string) => void;
}) {
  return (
    <ul role={depth === 0 ? "tree" : "group"}>
      {nodes.map((node) => {
        if (node.kind === "dir") {
          const isOpen = forceExpand || !!expandedDirs[node.path];
          return (
            <li key={node.path} role="treeitem" aria-expanded={isOpen}>
              <button
                type="button"
                onClick={() => onToggleDir(node.path)}
                style={{ paddingLeft: `${depth * 14 + 8}px` }}
                className="flex w-full items-center gap-1.5 py-1 pr-2 text-left text-caption text-foreground transition-colors hover:bg-muted"
              >
                {isOpen ? (
                  <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" />
                ) : (
                  <ChevronRight className="size-3.5 shrink-0 text-muted-foreground" />
                )}
                {isOpen ? (
                  <FolderOpen className="size-3.5 shrink-0 text-muted-foreground" />
                ) : (
                  <Folder className="size-3.5 shrink-0 text-muted-foreground" />
                )}
                <span className="min-w-0 flex-1 truncate font-medium">{node.name}</span>
              </button>
              {isOpen && (
                <ArchiveTreeList
                  nodes={node.children}
                  depth={depth + 1}
                  selectedPath={selectedPath}
                  expandedDirs={expandedDirs}
                  forceExpand={forceExpand}
                  onToggleDir={onToggleDir}
                  onSelectFile={onSelectFile}
                />
              )}
            </li>
          );
        }

        const Icon = fileIcon("", node.name);
        const selected = node.path === selectedPath;
        return (
          <li key={node.path} role="treeitem" aria-selected={selected}>
            <button
              type="button"
              onClick={() => onSelectFile(node.path)}
              style={{ paddingLeft: `${depth * 14 + 24}px` }}
              className={cn(
                "flex w-full items-center gap-1.5 py-1 pr-2 text-left text-caption transition-colors",
                selected
                  ? "bg-secondary font-medium text-foreground"
                  : "text-foreground hover:bg-muted",
              )}
            >
              <Icon className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="min-w-0 flex-1 truncate">{node.name}</span>
              {node.entry && node.entry.size > 0 && (
                <span className="shrink-0 text-micro tabular-nums text-muted-foreground">
                  {formatBytes(node.entry.size)}
                </span>
              )}
            </button>
          </li>
        );
      })}
    </ul>
  );
}

function ArchiveEntryPane({
  entry,
  onBack,
  onDownloadArchive,
}: {
  entry: ArchiveEntry;
  onBack: () => void;
  onDownloadArchive?: () => void;
}) {
  const { t } = useT("editor");
  const [loadState, setLoadState] = useState<
    | { status: "loading" }
    | { status: "unsupported" }
    | { status: "too_large" }
    | { status: "error" }
    | { status: "image"; url: string; bytes: Uint8Array }
    | { status: "text"; text: string; bytes: Uint8Array }
  >({ status: "loading" });
  const [downloading, setDownloading] = useState(false);

  const kind = getPreviewKind("", entry.name);
  const ext = extOf(entry.name);
  const rasterMime = RASTER_IMAGE_MIMES[ext];
  const isSvg = isSvgAttachment("", entry.name);
  const exceedsExtractLimit = entry.size > MAX_ENTRY_EXTRACT_BYTES;

  useEffect(() => {
    let cancelled = false;
    let objectUrl: string | null = null;

    if (exceedsExtractLimit) {
      setLoadState({ status: "too_large" });
      return;
    }

    if (!kind) {
      setLoadState({ status: "unsupported" });
      return;
    }

    const isRaster = kind === "image" && !isSvg && !!rasterMime;
    const isTextKind =
      isSvg ||
      kind === "markdown" ||
      kind === "table" ||
      kind === "diff" ||
      kind === "notebook" ||
      kind === "structured" ||
      kind === "text" ||
      kind === "html" ||
      kind === "mermaid";

    if (!isRaster && !isTextKind) {
      setLoadState({ status: "unsupported" });
      return;
    }

    const limit = isRaster ? MAX_IMAGE_ENTRY_PREVIEW_BYTES : MAX_TEXT_ENTRY_PREVIEW_BYTES;
    if (entry.size > limit) {
      setLoadState({ status: "too_large" });
      return;
    }

    setLoadState({ status: "loading" });
    entry.readBytes().then(
      (bytes) => {
        if (cancelled) return;
        if (bytes.byteLength > limit) {
          setLoadState({ status: "too_large" });
          return;
        }
        if (isRaster) {
          const copy = new Uint8Array(bytes.byteLength);
          copy.set(bytes);
          objectUrl = URL.createObjectURL(new Blob([copy], { type: rasterMime }));
          setLoadState({ status: "image", url: objectUrl, bytes });
        } else {
          const text = decodeText(bytes);
          setLoadState({ status: "text", text, bytes });
        }
      },
      (error: unknown) => {
        if (cancelled) return;
        if (error instanceof PreviewBudgetExceededError) {
          setLoadState({ status: "too_large" });
        } else {
          setLoadState({ status: "error" });
        }
      },
    );

    return () => {
      cancelled = true;
      if (objectUrl) URL.revokeObjectURL(objectUrl);
    };
  }, [entry, kind, isSvg, rasterMime, exceedsExtractLimit]);

  const handleDownloadEntry = async () => {
    if (exceedsExtractLimit) {
      onDownloadArchive?.();
      return;
    }
    setDownloading(true);
    try {
      const bytes =
        loadState.status === "image" || loadState.status === "text"
          ? loadState.bytes
          : await entry.readBytes();
      triggerBlobDownload(bytes, entry.name);
    } catch {
      toast.error(t(($) => $.attachment.download_failed));
    } finally {
      setDownloading(false);
    }
  };

  return (
    <>
      <div className="flex shrink-0 items-center justify-between gap-2 border-b border-border bg-muted/30 px-3 py-2 md:px-4">
        <div className="flex min-w-0 flex-1 items-center gap-2">
          <button
            type="button"
            onClick={onBack}
            aria-label={t(($) => $.attachment.back)}
            className="flex size-7 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground md:hidden"
          >
            <ArrowLeft className="size-4" />
          </button>
          <p className="truncate font-mono text-caption font-medium text-foreground">
            {entry.path}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {entry.size > 0 && (
            <span className="text-caption tabular-nums text-muted-foreground">
              {formatBytes(entry.size)}
            </span>
          )}
          {!exceedsExtractLimit && (
            <button
              type="button"
              onClick={() => void handleDownloadEntry()}
              disabled={downloading}
              className="inline-flex items-center gap-1.5 rounded-md border border-input bg-background px-2.5 py-1 text-caption text-foreground transition-colors hover:bg-muted disabled:opacity-50"
            >
              {downloading ? (
                <Loader2 className="size-3.5 animate-spin motion-reduce:animate-none" />
              ) : (
                <Download className="size-3.5" />
              )}
              {t(($) => $.image.download)}
            </button>
          )}
        </div>
      </div>
      <div className="min-h-0 flex-1 overflow-y-auto">
        {loadState.status === "loading" && (
          <div className="flex h-full items-center justify-center gap-2 text-body text-muted-foreground">
            <Loader2 className="size-4 animate-spin motion-reduce:animate-none" />
            {t(($) => $.attachment.preview_loading)}
          </div>
        )}
        {loadState.status === "too_large" && (
          <div className="flex h-full flex-col items-center justify-center gap-3 px-6 text-center text-body text-muted-foreground">
            <p>{t(($) => $.attachment.preview_too_large)}</p>
            {exceedsExtractLimit && onDownloadArchive && (
              <button
                type="button"
                onClick={onDownloadArchive}
                className="inline-flex items-center gap-1.5 rounded-md border border-input bg-secondary px-3 py-1.5 text-caption text-foreground transition-colors hover:bg-muted"
              >
                <Download className="size-3.5" />
                {t(($) => $.image.download)}
              </button>
            )}
          </div>
        )}
        {loadState.status === "unsupported" && (
          <div className="flex h-full flex-col items-center justify-center gap-2 px-6 text-center text-body text-muted-foreground">
            <p>{t(($) => $.attachment.preview_unsupported)}</p>
          </div>
        )}
        {loadState.status === "error" && (
          <div className="flex h-full flex-col items-center justify-center gap-2 px-6 text-center text-body text-muted-foreground">
            <p>{t(($) => $.attachment.preview_failed)}</p>
          </div>
        )}
        {loadState.status === "image" && (
          <div className="flex h-full items-center justify-center p-6">
            <img
              src={loadState.url}
              alt={entry.name}
              className="max-h-full max-w-full rounded-md object-contain"
            />
          </div>
        )}
        {loadState.status === "text" && (
          <ArchiveTextBody entryName={entry.name} text={loadState.text} />
        )}
      </div>
    </>
  );
}

function ArchiveTextBody({ entryName, text }: { entryName: string; text: string }) {
  const kind = getPreviewKind("", entryName);
  const wrap = wrapsByDefault(entryName);

  if (kind === "markdown") {
    return <ReadonlyContent content={text} className="px-6 py-5" />;
  }
  if (kind === "table") {
    return (
      <div className="h-full p-2">
        <TablePreview text={text} delimiter={tableDelimiter("", entryName)} />
      </div>
    );
  }
  if (kind === "diff") {
    return <DiffPreview text={text} wrap={wrap} />;
  }
  if (kind === "notebook") {
    const parsed = parseNotebook(text);
    if (parsed.ok) return <NotebookPreview notebook={parsed.notebook} />;
  }
  if (kind === "structured") {
    const fmt = structuredFormat("", entryName);
    if (fmt) {
      const parsed = parseStructured(text, fmt);
      if (parsed.ok) {
        return (
          <div className="p-4">
            <StructuredTree value={parsed.value} />
          </div>
        );
      }
    }
  }
  return (
    <CodeBlockStatic
      language={extensionToLanguage(entryName)}
      body={text}
      lineNumbers
      wrap={wrap}
      className="min-h-full !rounded-none"
    />
  );
}
