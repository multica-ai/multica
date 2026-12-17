"use client";

/**
 * DocxPreview — Word `.docx` viewer powered by `mammoth` + strict `DOMPurify`
 * sanitization, rendered on the same reading sheet as Markdown previews.
 */

import { useEffect, useState, type MouseEvent } from "react";
import { Loader2 } from "@multica/ui/icons";
import { useT } from "../i18n";
import { assertZipUnpackBudget, PreviewBudgetExceededError } from "./utils/zip-budget";

const DOCX_ALLOWED_TAGS = [
  "p", "br", "hr",
  "h1", "h2", "h3", "h4", "h5", "h6",
  "strong", "b", "em", "i", "u", "s", "del", "sub", "sup",
  "blockquote", "pre", "code",
  "ul", "ol", "li",
  "table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption", "colgroup", "col",
  "a", "img", "span", "div", "figure", "figcaption",
];

const DOCX_ALLOWED_ATTR = ["href", "src", "alt", "title", "colspan", "rowspan", "target", "rel"];

const DOCX_ALLOWED_URI_REGEXP =
  /^(?:https?:|mailto:|data:image\/(?:png|jpeg|jpg|gif|webp);base64,)/i;

async function convertDocxToSafeHtml(data: ArrayBuffer): Promise<string> {
  await assertZipUnpackBudget(data);
  const [{ default: mammoth }, { default: DOMPurify }] = await Promise.all([
    import("mammoth"),
    import("dompurify"),
  ]);

  // Mammoth's browser bundle reads `arrayBuffer`, while its Node entrypoint
  // (used in Vitest/jsdom) reads `buffer`. Provide both when Buffer exists.
  const input =
    typeof Buffer !== "undefined"
      ? { arrayBuffer: data, buffer: Buffer.from(data) }
      : { arrayBuffer: data };

  const result = await mammoth.convertToHtml(input);
  const clean = DOMPurify.sanitize(result.value, {
    ALLOWED_TAGS: DOCX_ALLOWED_TAGS,
    ALLOWED_ATTR: DOCX_ALLOWED_ATTR,
    ALLOW_DATA_ATTR: false,
    ALLOWED_URI_REGEXP: DOCX_ALLOWED_URI_REGEXP,
  });

  // Ensure external links open safely in a new tab without window.opener.
  if (typeof DOMParser === "undefined") return clean;
  const doc = new DOMParser().parseFromString(clean, "text/html");
  for (const anchor of doc.querySelectorAll("a[href]")) {
    const href = anchor.getAttribute("href") ?? "";
    if (/^https?:/i.test(href)) {
      anchor.setAttribute("target", "_blank");
      anchor.setAttribute("rel", "noopener noreferrer");
    }
  }
  return doc.body.innerHTML;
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
  const [state, setState] = useState<
    | { status: "loading" }
    | { status: "ready"; html: string }
    | { status: "too_large" }
    | { status: "error" }
  >({ status: "loading" });

  useEffect(() => {
    let cancelled = false;
    setState({ status: "loading" });
    convertDocxToSafeHtml(data).then(
      (html) => {
        if (!cancelled) setState({ status: "ready", html });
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
  }, [data]);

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

  if (state.status === "error") {
    return <>{onErrorFallback()}</>;
  }

  return (
    <div className="h-full overflow-y-auto" onClick={onBackdropClick}>
      <div
        className="mx-auto min-h-full w-full max-w-3xl rounded-t-lg bg-background px-10 py-8 text-foreground"
        data-testid="docx-preview"
      >
        {state.html.trim() ? (
          <div
            className="rich-text-editor space-y-3 text-body leading-relaxed [&_a]:text-brand [&_a]:underline [&_blockquote]:border-l-2 [&_blockquote]:border-border [&_blockquote]:pl-4 [&_blockquote]:text-muted-foreground [&_h1]:mt-6 [&_h1]:text-title-lg [&_h1]:font-semibold [&_h2]:mt-5 [&_h2]:text-title [&_h2]:font-semibold [&_h3]:mt-4 [&_h3]:text-title-sm [&_h3]:font-semibold [&_img]:my-3 [&_img]:max-w-full [&_img]:rounded-md [&_ol]:list-decimal [&_ol]:pl-6 [&_table]:my-4 [&_table]:w-full [&_table]:border-collapse [&_td]:border [&_td]:border-border [&_td]:px-2.5 [&_td]:py-1.5 [&_th]:border [&_th]:border-border [&_th]:bg-muted/50 [&_th]:px-2.5 [&_th]:py-1.5 [&_th]:text-left [&_th]:font-medium [&_ul]:list-disc [&_ul]:pl-6"
            dangerouslySetInnerHTML={{ __html: state.html }}
          />
        ) : (
          <p className="text-body text-muted-foreground">
            {t(($) => $.attachment.docx_empty)}
          </p>
        )}
      </div>
    </div>
  );
}
