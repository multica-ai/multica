"use client";

/**
 * RichCodeBlock — the ONLY fenced-code dispatcher in the product (MUL-4922).
 *
 * Every product surface (Chat, Issue description, Comment) reaches fenced code
 * through this file. Adding a language branch anywhere else — a per-surface
 * `if (lang === "…")` in a message list or a comment card — is exactly the
 * drift this sweep deleted, so new languages get added HERE and nowhere else.
 *
 * Dispatch is on a whole language token, never a substring: `language-htmlbars`
 * and `language-mermaidx` are ordinary code, not an HTML preview / diagram.
 *
 * Upgrading to a rich block additionally requires the fence to be CLOSED (see
 * streaming-fence.ts). A half-streamed fence renders as plain source, so
 * Mermaid never parses a partial diagram and no iframe is created for HTML that
 * is still arriving.
 *
 * Upgraded fences render as dynamic blocks (MermaidBlock / HtmlBlockPreview):
 * one frame with an always-visible title bar, content height and in-place
 * loading and error states (MUL-7649). The frame and its leaves live in
 * `editor/` next to the Tiptap NodeViews that share the leaves. They are
 * imported by direct path — never through the `editor` barrel — so this module
 * does not pull the editor's Tiptap graph into Chat.
 */

import { memo, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import { useT } from "../i18n";
import { DeferredTooltip } from "../common/deferred-tooltip";
import {
  MermaidBlock,
  MERMAID_BLOCK_DEFAULT_RESERVED_PX,
  reservedMermaidBlockHeightPx,
} from "../editor/mermaid-block";
import {
  HtmlBlockPreview,
  HTML_BLOCK_DEFAULT_RESERVED_PX,
  reservedHtmlBlockHeightPx,
} from "../editor/html-block-preview";
import { highlightCodeHtml } from "../editor/syntax-highlight";
import { LazyRichBlock } from "./lazy-rich-block";
import { QuestionCard } from "./question-card";
import { QuestionScopeContext, QuestionSourceContext } from "./question-rounds";

export function QuestionFenceBlock({ body, fallback }: { body: string; fallback: ReactNode }) {
  const scope = useContext(QuestionScopeContext);
  const sourceId = useContext(QuestionSourceContext);
  const source = sourceId ? scope?.rounds.get(sourceId) : undefined;
  if (!scope || !source || source.body !== body) return fallback;

  const draft = scope.drafts.get(source.id);
  const key = `${source.id}:${source.round.id}`;
  const status = scope.accepted.has(key) ? "answered" : source.status;
  const send = scope.send;
  return (
    <QuestionCard
      key={`${source.id}:${body}`}
      round={source.round}
      sourceId={source.id}
      status={status}
      initialDraft={draft?.body === body ? draft.draft : undefined}
      saveDraft={(draft) => scope.drafts.set(source.id, { body, draft })}
      send={send && status === "open" ? async (content) => {
        if (scope.accepted.has(key)) return true;
        const result = await send(source.id, source.round.id, content);
        if (result) {
          scope.accepted.add(key);
          scope.drafts.delete(source.id);
        }
        return result;
      } : undefined}
    />
  );
}

/**
 * Languages that may become a rich block. Anything else — including unknown
 * and absent languages — renders as static highlighted code.
 */
export type RichFenceLanguage = "mermaid" | "html";

export function isRichFenceLanguage(
  language: string | undefined,
): language is RichFenceLanguage {
  return language === "mermaid" || language === "html";
}

/**
 * Whether a fenced block should render as a rich block rather than source.
 * Both conditions are required: a rich-capable language AND a closed fence.
 */
export function shouldUpgradeFence(
  language: string | undefined,
  isFenceClosed: boolean,
): boolean {
  return isRichFenceLanguage(language) && isFenceClosed;
}

// Memoized on source so appending text elsewhere in a streaming message does
// not re-run Mermaid's async render or reload an already-mounted iframe. React
// reconciliation keeps the instance mounted (same element type, same position);
// memo additionally keeps it from re-rendering.
const MemoMermaidBlock = memo(MermaidBlock);
const MemoHtmlBlockPreview = memo(HtmlBlockPreview);

/**
 * Static lowlight-highlighted `<code>`, matching the editable Tiptap code
 * block's engine and `.hljs-*` CSS so a fence looks identical in every surface.
 */
export function StaticCodeBody({
  language,
  body,
  className,
}: {
  language: string | undefined;
  body: string;
  className?: string;
}) {
  const html = useMemo(() => {
    const code = body.replace(/\n$/, "");
    try {
      return highlightCodeHtml(code, language);
    } catch {
      return null;
    }
  }, [body, language]);

  if (html == null) {
    // Highlighter failure must not blank the code — render it unhighlighted.
    return (
      <code className={cn("hljs", className)}>{body.replace(/\n$/, "")}</code>
    );
  }

  return (
    <code
      className={cn("hljs", language && `language-${language}`, className)}
      dangerouslySetInnerHTML={{ __html: html }}
    />
  );
}

/**
 * `<pre>` shell with hover copy chrome, matching the editable code block's
 * header (language label + copy) in code-block-view.tsx.
 */
export function CodeBlockShell({
  language,
  code,
  children,
}: {
  language?: string;
  code: string;
  children: ReactNode;
}) {
  const { t } = useT("editor");
  const [copied, setCopied] = useState(false);
  const copyLabel = t(($) => $.code_block.copy_code) || "Copy code";

  const handleCopy = async () => {
    if (!code) return;
    if (await copyText(code)) {
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  return (
    <div className="code-block-wrapper group/code relative my-3">
      <div className="absolute top-0 right-0 z-10 flex items-center gap-1.5 px-2 py-1.5 opacity-0 transition-opacity group-hover/code:opacity-100 focus-within:opacity-100">
        {language && (
          <span className="text-caption text-muted-foreground select-none">
            {language}
          </span>
        )}
        <DeferredTooltip
          content={copyLabel}
          trigger={
            <button
              type="button"
              onClick={handleCopy}
              className="flex h-6 w-6 items-center justify-center rounded-xs text-muted-foreground hover:bg-muted hover:text-foreground transition-colors"
              aria-label={copyLabel}
            >
              <CopyCheckIcon copied={copied} />
            </button>
          }
        />
      </div>
      {/* No extra right padding: `.rich-text-editor pre` outranks utility
          padding classes anyway, and the editable NodeView uses the same
          1rem — keeping them identical keeps line wrapping identical. */}
      <pre className="!m-0">{children}</pre>
    </div>
  );
}

/**
 * The rich leaf for an upgraded fence. Only reached when shouldUpgradeFence()
 * returned true, so the fence is known-closed here.
 *
 * Both leaves are expensive to instantiate (async Mermaid render / sandboxed
 * iframe), so each is wrapped in the near-viewport lazy shell. The reserved
 * height comes from the leaf itself, so the shell holds the same space the
 * mounted block will occupy.
 */
export function RichFenceBlock({
  language,
  body,
  title,
}: {
  language: RichFenceLanguage;
  body: string;
  /** From the fence info string: ```html title="…". */
  title?: string | null;
}) {
  const reservedHeightPx = useReservedHeightPx(language, body);
  return (
    <LazyRichBlock reservedHeightPx={reservedHeightPx} sourceKey={body}>
      {language === "mermaid" ? (
        <MemoMermaidBlock chart={body} title={title} />
      ) : (
        <MemoHtmlBlockPreview html={body} title={title} />
      )}
    </LazyRichBlock>
  );
}

const DEFAULT_RESERVED_PX: Record<RichFenceLanguage, number> = {
  mermaid: MERMAID_BLOCK_DEFAULT_RESERVED_PX,
  html: HTML_BLOCK_DEFAULT_RESERVED_PX,
};

const cachedReservedPx: Record<RichFenceLanguage, (body: string) => number> = {
  mermaid: reservedMermaidBlockHeightPx,
  html: reservedHtmlBlockHeightPx,
};

/**
 * Reserved height for a block: the default on the first frame, then the
 * session-cached real height once mounted.
 *
 * The cache lives in sessionStorage, which the server does not have. Reading it
 * during render therefore produces the default on the server and the cached
 * height in a browser with a warm cache — different `style="min-height:…"` on
 * the very frame React hydrates, which React reports as an attribute mismatch
 * and does NOT repair. Deferring the read to an effect keeps the first frame
 * identical everywhere and still gets the zero-shift benefit immediately after.
 */
function useReservedHeightPx(language: RichFenceLanguage, body: string): number {
  const [height, setHeight] = useState(DEFAULT_RESERVED_PX[language]);
  useEffect(() => {
    const cached = cachedReservedPx[language](body);
    setHeight((current) => (current === cached ? current : cached));
  }, [language, body]);
  return height;
}
