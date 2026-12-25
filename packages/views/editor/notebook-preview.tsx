"use client";

/**
 * NotebookPreview — Jupyter Notebook (`.ipynb`) cell-level renderer.
 *
 * Markdown cells render with ReadonlyContent, code cells highlight with
 * CodeBlockStatic in the notebook's kernel language, and outputs render
 * streams, tracebacks, base64 images, and DOMPurify-sanitized HTML tables.
 */

import { useEffect, useState } from "react";
import { cn } from "@multica/ui/lib/utils";
import { useT } from "../i18n";
import { CodeBlockStatic } from "./code-block-static";
import { ReadonlyContent } from "./readonly-content";
import type { NotebookOutput, ParsedNotebook } from "./utils/parse-notebook";

const NB_HTML_ALLOWED_TAGS = [
  "div", "span", "p", "br", "hr",
  "h1", "h2", "h3", "h4", "h5", "h6",
  "strong", "b", "em", "i", "code", "pre", "blockquote",
  "ul", "ol", "li",
  "table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "colgroup", "col",
  "a", "img",
];
const NB_HTML_ALLOWED_ATTR = ["href", "src", "alt", "title", "colspan", "rowspan", "target", "rel"];
const NB_HTML_ALLOWED_URI = /^(?:https?:|mailto:|data:image\/(?:png|jpeg|jpg|gif|webp);base64,)/i;

function SanitizedNotebookHtml({ html }: { html: string }) {
  const [safeHtml, setSafeHtml] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    import("dompurify").then(({ default: DOMPurify }) => {
      if (cancelled) return;
      const clean = DOMPurify.sanitize(html, {
        ALLOWED_TAGS: NB_HTML_ALLOWED_TAGS,
        ALLOWED_ATTR: NB_HTML_ALLOWED_ATTR,
        ALLOW_DATA_ATTR: false,
        ALLOWED_URI_REGEXP: NB_HTML_ALLOWED_URI,
      });
      setSafeHtml(clean);
    });
    return () => {
      cancelled = true;
    };
  }, [html]);

  if (safeHtml === null) return null;
  return (
    <div
      className="overflow-x-auto text-caption [&_table]:w-full [&_table]:border-collapse [&_td]:border [&_td]:border-border [&_td]:px-2 [&_td]:py-1 [&_th]:border [&_th]:border-border [&_th]:bg-muted/50 [&_th]:px-2 [&_th]:py-1 [&_th]:text-left [&_th]:font-medium"
      dangerouslySetInnerHTML={{ __html: safeHtml }}
    />
  );
}

function NotebookOutputView({ output }: { output: NotebookOutput }) {
  switch (output.kind) {
    case "stream":
      return (
        <pre
          className={cn(
            "overflow-x-auto rounded-md px-3 py-2 font-mono text-caption leading-5 whitespace-pre-wrap",
            output.name === "stderr"
              ? "bg-destructive/10 text-destructive"
              : "bg-muted/40 text-foreground",
          )}
        >
          {output.text}
        </pre>
      );
    case "error":
      return (
        <pre className="overflow-x-auto rounded-md border border-destructive/30 bg-destructive/10 px-3 py-2 font-mono text-caption leading-5 whitespace-pre-wrap text-destructive">
          {output.traceback || `${output.ename}: ${output.evalue}`}
        </pre>
      );
    case "image":
      return (
        <div className="overflow-x-auto py-1">
          <img
            src={`data:${output.mime};base64,${output.base64}`}
            alt=""
            className="max-w-full rounded-md"
          />
        </div>
      );
    case "html":
      return <SanitizedNotebookHtml html={output.html} />;
    case "markdown":
      return <ReadonlyContent content={output.markdown} />;
    case "text":
      return (
        <pre className="overflow-x-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-caption leading-5 whitespace-pre-wrap text-foreground">
          {output.text}
        </pre>
      );
  }
}

export function NotebookPreview({ notebook }: { notebook: ParsedNotebook }) {
  const { t } = useT("editor");

  return (
    <div className="space-y-4 px-6 py-6" data-testid="notebook-preview">
      <div className="flex items-center gap-2 border-b border-border pb-3 text-caption text-muted-foreground">
        <span className="rounded-sm bg-muted px-1.5 py-0.5 font-mono text-foreground">
          {notebook.language}
        </span>
        <span>{t(($) => $.attachment.notebook_cells, { count: notebook.cells.length })}</span>
      </div>
      {notebook.cells.map((cell, index) => {
        if (cell.cellType === "markdown") {
          return (
            <div key={index} className="px-2 py-1">
              <ReadonlyContent content={cell.source} />
            </div>
          );
        }
        if (cell.cellType === "raw") {
          return (
            <pre
              key={index}
              className="overflow-x-auto rounded-md border border-border bg-muted/30 px-4 py-3 font-mono text-caption leading-5 whitespace-pre-wrap text-muted-foreground"
            >
              {cell.source}
            </pre>
          );
        }
        return (
          <div key={index} className="space-y-2">
            <div className="overflow-hidden rounded-lg border border-border">
              <div className="flex items-center justify-between border-b border-border bg-muted/40 px-3 py-1 text-caption font-mono text-muted-foreground">
                <span>
                  {`[${cell.executionCount !== null ? cell.executionCount : " "}]`}
                </span>
                <span>{notebook.language}</span>
              </div>
              <CodeBlockStatic
                language={notebook.language}
                body={cell.source}
                lineNumbers
                className="!m-0 !rounded-none"
              />
            </div>
            {cell.outputs.length > 0 && (
              <div className="space-y-1.5 pl-3 border-l-2 border-border">
                {cell.outputs.map((output, outIdx) => (
                  <NotebookOutputView key={outIdx} output={output} />
                ))}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}
