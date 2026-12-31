"use client";

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { NodeViewWrapper, NodeViewContent } from "@tiptap/react";
import { useNodeViewEditable } from "../document-reading-mode";
import type { NodeViewProps } from "@tiptap/react";
import { NodeSelection } from "@tiptap/pm/state";
import { Check, ChevronDown, Search } from "@multica/ui/icons";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { copyText } from "@multica/ui/lib/clipboard";
import { cn } from "@multica/ui/lib/utils";
import { useDebouncedValue } from "../../common/use-debounced-value";
import { useT } from "../../i18n";
import type { DynamicBlockEditing, DynamicBlockView } from "../dynamic-block";
import { HtmlBlockPreview } from "../html-block-preview";
import { MermaidBlock } from "../mermaid-block";
import { codeLowlight } from "../syntax-highlight";
import { parseFenceTitle, withFenceTitle } from "../utils/fence-title";
import { OPEN_BLOCK_SOURCE_META, isDynamicBlockLanguage } from "./code-block";
import { isImeComposing } from "@multica/core/utils";

// Coalesces fast keystrokes before re-rendering live previews.
// `mermaid.initialize()` mutates a process-global config, so back-to-back
// renders during typing can race a concurrent ReadonlyContent render
// (e.g. a comment card) and clobber its theme variables. 200ms keeps the
// "live preview" feel while making concurrent inits unlikely in practice.
// The HTML preview takes the same debounce: every new document reloads its
// iframe.
const PREVIEW_DEBOUNCE_MS = 200;

interface LanguageOption {
  id: string;
  label: string;
  aliases?: readonly string[];
  badge?: "preview";
}

const POPULAR_LANGUAGES: readonly LanguageOption[] = [
  { id: "plaintext", label: "Plain text", aliases: ["text", "txt", "none"] },
  { id: "typescript", label: "TypeScript", aliases: ["ts", "tsx"] },
  { id: "javascript", label: "JavaScript", aliases: ["js", "jsx"] },
  { id: "python", label: "Python", aliases: ["py"] },
  { id: "go", label: "Go", aliases: ["golang"] },
  { id: "rust", label: "Rust", aliases: ["rs"] },
  { id: "sql", label: "SQL" },
  { id: "bash", label: "Bash", aliases: ["sh", "shell", "zsh"] },
  { id: "json", label: "JSON" },
  { id: "yaml", label: "YAML", aliases: ["yml"] },
  { id: "css", label: "CSS", aliases: ["scss"] },
  { id: "markdown", label: "Markdown", aliases: ["md"] },
  { id: "diff", label: "Diff", aliases: ["patch"] },
  { id: "java", label: "Java" },
  { id: "c", label: "C" },
  { id: "cpp", label: "C++", aliases: ["c++"] },
  { id: "xml", label: "XML / HTML", aliases: ["svg"] },
  { id: "mermaid", label: "Mermaid", badge: "preview" },
  { id: "html", label: "HTML", badge: "preview" },
];

const POPULAR_BY_ID = new Map(POPULAR_LANGUAGES.map((opt) => [opt.id, opt]));

const ALIAS_TO_CANONICAL: Record<string, string> = {
  ts: "typescript",
  tsx: "typescript",
  js: "javascript",
  jsx: "javascript",
  py: "python",
  golang: "go",
  rs: "rust",
  sh: "bash",
  shell: "bash",
  zsh: "bash",
  yml: "yaml",
  md: "markdown",
  txt: "plaintext",
  text: "plaintext",
};

function buildLanguageList(): LanguageOption[] {
  const registered = codeLowlight.listLanguages();
  const extras: LanguageOption[] = [];
  for (const lang of registered) {
    if (POPULAR_BY_ID.has(lang)) continue;
    extras.push({ id: lang, label: lang });
  }
  extras.sort((a, b) => a.label.localeCompare(b.label));
  return [...POPULAR_LANGUAGES, ...extras];
}

const ALL_LANGUAGES = buildLanguageList();

function displayLanguageName(language: string): string {
  const normalized = language.trim().toLowerCase();
  if (!normalized || normalized === "plaintext") return "";
  const canonical = ALIAS_TO_CANONICAL[normalized] ?? normalized;
  return POPULAR_BY_ID.get(canonical)?.label ?? normalized;
}

function CodeBlockView(props: NodeViewProps) {
  return isDynamicBlockLanguage(props.node.attrs.language) ? (
    <DynamicCodeBlockView {...props} />
  ) : (
    <PlainCodeBlockView {...props} />
  );
}

/**
 * ```html and ```mermaid in the editor: the same dynamic block the read-only
 * renderers draw (MUL-9760) — title bar, content height, disclosure —
 * with ProseMirror's editable `<pre>` as its source view and a title that
 * renames in place.
 */
function DynamicCodeBlockView({ node, editor, getPos, selected, updateAttributes }: NodeViewProps) {
  const editable = useNodeViewEditable(editor);
  const text = node.textContent;
  // A new, empty block has nothing to preview; it opens where it is written.
  const [view, setView] = useState<DynamicBlockView>(() => (text.trim() ? "preview" : "source"));
  const debounced = useDebouncedValue(text, PREVIEW_DEBOUNCE_MS);
  const meta: string | null = node.attrs.meta ?? null;
  const title = parseFenceTitle(meta);

  // Read by editor listeners, which run outside React's render.
  const viewRef = useRef(view);
  const showView = useCallback((next: DynamicBlockView) => {
    viewRef.current = next;
    setView(next);
  }, []);

  // The source the preview hides must never hold the caret: typing there
  // would change the block unseen. A selection that lands inside it — arrow
  // keys, undo, switching back to the preview — selects the whole block
  // instead, and Enter opens the source (CodeBlockExtension).
  const containSelection = useCallback(() => {
    if (viewRef.current !== "preview" || editor.isDestroyed) return;
    const pos = getPos();
    if (typeof pos !== "number") return;
    const block = editor.state.doc.nodeAt(pos);
    const { selection } = editor.state;
    if (!block || selection instanceof NodeSelection) return;
    if (selection.from > pos && selection.to < pos + block.nodeSize) {
      editor.commands.setNodeSelection(pos);
    }
  }, [editor, getPos]);

  useEffect(() => {
    const onTransaction = ({ transaction }: { transaction: { getMeta: (key: string) => unknown } }) => {
      const pos = getPos();
      if (typeof pos === "number" && transaction.getMeta(OPEN_BLOCK_SOURCE_META) === pos) {
        showView("source");
      }
    };
    // After the dispatch that moved the selection has finished.
    const onSelectionUpdate = () => queueMicrotask(containSelection);
    editor.on("transaction", onTransaction);
    editor.on("selectionUpdate", onSelectionUpdate);
    return () => {
      editor.off("transaction", onTransaction);
      editor.off("selectionUpdate", onSelectionUpdate);
    };
  }, [editor, getPos, showView, containSelection]);

  useEffect(() => {
    if (view === "preview") containSelection();
  }, [view, containSelection]);

  const editing: DynamicBlockEditing = {
    source: (
      <pre spellCheck={false} className="!m-0 !rounded-none">
        {/* @ts-expect-error -- NodeViewContent supports as="code" at runtime */}
        <NodeViewContent as="code" />
      </pre>
    ),
    view,
    onViewChange: showView,
    onTitleChange: editable
      ? (next) => updateAttributes({ meta: withFenceTitle(meta, next) })
      : undefined,
    selected,
  };

  return (
    // Block, against the editor's inline default for NodeView wrappers; the
    // margin matches the read-only block's shell, so the doc does not shift
    // when the live editor replaces the read-only render.
    <NodeViewWrapper className="my-5 !block" data-dynamic-code-block="">
      {node.attrs.language === "mermaid" ? (
        <MermaidBlock chart={debounced} title={title} editing={editing} />
      ) : (
        <HtmlBlockPreview html={debounced} title={title} editing={editing} />
      )}
    </NodeViewWrapper>
  );
}

function PlainCodeBlockView({ node, editor, updateAttributes }: NodeViewProps) {
  const editable = useNodeViewEditable(editor);
  const { t } = useT("editor");
  const [copied, setCopied] = useState(false);
  const [pickerOpen, setPickerOpen] = useState(false);
  const [search, setSearch] = useState("");
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    };
  }, []);

  const rawLanguage = (node.attrs.language as string | null) || "";
  const normalizedCurrent = ALIAS_TO_CANONICAL[rawLanguage.trim().toLowerCase()] ?? (rawLanguage.trim().toLowerCase() || "plaintext");
  const displayLabel = displayLanguageName(rawLanguage) || t(($) => $.code_block.plain_text);

  const filteredLanguages = useMemo(() => {
    const q = search.trim().toLowerCase();
    if (!q) return ALL_LANGUAGES;
    return ALL_LANGUAGES.filter(
      (opt) =>
        opt.id.toLowerCase().includes(q) ||
        opt.label.toLowerCase().includes(q) ||
        opt.aliases?.some((a) => a.toLowerCase().includes(q)),
    );
  }, [search]);

  useEffect(() => {
    setActiveIndex(0);
  }, [search, pickerOpen]);

  useEffect(() => {
    if (pickerOpen) {
      // Focus the search input on open without fighting ProseMirror's selection.
      requestAnimationFrame(() => inputRef.current?.focus());
    }
  }, [pickerOpen]);

  useEffect(() => {
    itemRefs.current[activeIndex]?.scrollIntoView({ block: "nearest" });
  }, [activeIndex]);

  const selectLanguage = (langId: string) => {
    updateAttributes({ language: langId === "plaintext" ? null : langId });
    setPickerOpen(false);
  };

  const handleCopy = async () => {
    const text = node.textContent;
    if (!text) return;
    if (await copyText(text)) {
      setCopied(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopied(false), 2000);
    }
  };

  return (
    <NodeViewWrapper className="code-block-wrapper group/code relative my-3 !block">
      <div
        contentEditable={false}
        className={cn(
          "code-block-header absolute top-0 right-0 z-10 flex items-center gap-1 px-2 py-1.5 opacity-0 transition-opacity duration-150 ease-ui-out motion-reduce:transition-none group-hover/code:opacity-100 focus-within:opacity-100",
          (pickerOpen || copied) && "opacity-100",
        )}
      >
        {editable ? (
          <Popover
            open={pickerOpen}
            onOpenChange={(nextOpen) => {
              if (nextOpen) setSearch("");
              setPickerOpen(nextOpen);
            }}
          >
            <PopoverTrigger
              render={
                <button
                  type="button"
                  aria-label={t(($) => $.code_block.select_language)}
                  className="inline-flex h-6 items-center gap-1 rounded-xs px-1.5 text-caption text-muted-foreground transition-colors hover:bg-surface hover:text-foreground"
                  onMouseDown={(event) => event.preventDefault()}
                />
              }
            >
              <span>{displayLabel}</span>
              <ChevronDown
                className={cn(
                  "size-3 shrink-0 opacity-70 transition-[rotate] duration-150 ease-ui-out motion-reduce:transition-none",
                  pickerOpen && "rotate-180",
                )}
              />
            </PopoverTrigger>
            <PopoverContent
              align="end"
              sideOffset={4}
              className="w-52 p-1"
              onKeyDown={(event) => event.stopPropagation()}
            >
              <div className="mb-1 flex items-center gap-1.5 border-b border-border px-2 py-1">
                <Search className="size-3.5 shrink-0 text-muted-foreground" />
                <input
                  ref={inputRef}
                  type="text"
                  value={search}
                  onChange={(event) => setSearch(event.target.value)}
                  onKeyDown={(event) => {
                    event.stopPropagation();
                    if (isImeComposing(event)) return;
                    if (event.key === "ArrowDown") {
                      event.preventDefault();
                      setActiveIndex((i) =>
                        filteredLanguages.length > 0 ? (i + 1) % filteredLanguages.length : 0,
                      );
                    } else if (event.key === "ArrowUp") {
                      event.preventDefault();
                      setActiveIndex((i) =>
                        filteredLanguages.length > 0
                          ? (i + filteredLanguages.length - 1) % filteredLanguages.length
                          : 0,
                      );
                    } else if (event.key === "Enter") {
                      event.preventDefault();
                      const chosen = filteredLanguages[activeIndex];
                      if (chosen) selectLanguage(chosen.id);
                    } else if (event.key === "Escape") {
                      event.preventDefault();
                      setPickerOpen(false);
                    }
                  }}
                  placeholder={t(($) => $.code_block.search_language)}
                  aria-label={t(($) => $.code_block.search_language)}
                  className="w-full bg-transparent text-caption text-foreground outline-none placeholder:text-muted-foreground"
                />
              </div>
              <div
                role="listbox"
                aria-label={t(($) => $.code_block.select_language)}
                className="max-h-56 overflow-y-auto"
              >
                {filteredLanguages.length === 0 ? (
                  <div className="px-2 py-3 text-center text-caption text-muted-foreground">
                    {t(($) => $.code_block.no_matching_language)}
                  </div>
                ) : (
                  filteredLanguages.map((opt, index) => {
                    const selected = opt.id === normalizedCurrent;
                    const highlighted = index === activeIndex;
                    return (
                      <button
                        key={opt.id}
                        ref={(el) => {
                          itemRefs.current[index] = el;
                        }}
                        type="button"
                        role="option"
                        aria-selected={selected}
                        className={cn(
                          "flex w-full items-center justify-between gap-2 rounded-sm px-2 py-1 text-left text-caption text-foreground transition-colors",
                          highlighted ? "bg-accent" : "hover:bg-accent/50",
                        )}
                        onMouseEnter={() => setActiveIndex(index)}
                        onMouseDown={(event) => event.preventDefault()}
                        onClick={() => selectLanguage(opt.id)}
                      >
                        <span className="truncate">{opt.label}</span>
                        <span className="flex shrink-0 items-center gap-1.5">
                          {opt.badge === "preview" && (
                            <span className="text-micro text-muted-foreground">
                              {t(($) => $.code_block.live_preview)}
                            </span>
                          )}
                          {selected && <Check className="size-3.5 text-brand" />}
                        </span>
                      </button>
                    );
                  })
                )}
              </div>
            </PopoverContent>
          </Popover>
        ) : (
          rawLanguage && (
            <span className="text-caption text-muted-foreground select-none">
              {rawLanguage}
            </span>
          )
        )}
        <TooltipHint label={t(($) => $.code_block.copy_code)}>
          <button
            type="button"
            onClick={handleCopy}
            className="flex h-6 w-6 items-center justify-center rounded-xs text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
            aria-label={t(($) => $.code_block.copy_code)}
          >
            <CopyCheckIcon copied={copied} />
          </button>
        </TooltipHint>
      </div>
      <pre
        spellCheck={false}
        className={cn(
          "transition-shadow duration-200 ease-ui-out motion-reduce:transition-none",
          copied && "ring-1 ring-success/40",
        )}
      >
        {/* @ts-expect-error -- NodeViewContent supports as="code" at runtime */}
        <NodeViewContent as="code" />
      </pre>
    </NodeViewWrapper>
  );
}

export { CodeBlockView };
