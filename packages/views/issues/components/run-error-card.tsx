"use client";

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { ChevronDown, ChevronRight, Terminal } from "@multica/ui/icons";
import { toast } from "sonner";
import type { AgentTask } from "@multica/core/types";
import { CopyCheckIcon } from "@multica/ui/components/common/copy-check-icon";
import { cn } from "@multica/ui/lib/utils";
import { copyText } from "@multica/ui/lib/clipboard";
import {
  FAILURE_REASON_I18N_KEYS,
  failureNeedsAction,
} from "../../agents/components/tabs/task-failure";
import { useT } from "../../i18n";

const COPY_FEEDBACK_DURATION_MS = 2000;
const LONG_SUMMARY_CHAR_THRESHOLD = 180;
const PREVIEW_LINE_LIMIT = 3;

// Failure reasons whose localized header label alone is too generic to explain
// what went wrong, so the error summary should stay visible by default.
const GENERIC_FAILURE_REASONS: ReadonlySet<string> = new Set([
  "agent_error",
  "agent_error.unknown",
  "agent_error.process_failure",
  "agent_error.empty_or_unparseable_output",
  "environment_prepare_failed",
  "local_directory_error",
  "api_invalid_request",
]);

export interface RunErrorSections {
  summary: string;
  stderr: string | null;
  stderrSource: string | null;
}

const STDERR_SPLIT_RE = /(?:;\s*|\r?\n)(?:([A-Za-z0-9._-]+)\s+)?stderr:\s*/i;

/**
 * Splits a concatenated daemon/runner error string such as
 * `"<reason>; codex stderr: <logs>"` into a primary summary and a secondary
 * process `stderr` section. Avoids splitting inside parenthesized clauses like
 * `"openclaw ... (stderr: ...)"`.
 */
export function splitRunErrorSections(rawError: string): RunErrorSections {
  const trimmed = rawError.trim();
  if (!trimmed) {
    return { summary: "", stderr: null, stderrSource: null };
  }
  const match = STDERR_SPLIT_RE.exec(trimmed);
  if (!match || match.index === undefined) {
    return { summary: trimmed, stderr: null, stderrSource: null };
  }
  const before = trimmed.slice(0, match.index).trim();
  const after = trimmed.slice(match.index + match[0].length).trim();
  if (!before || !after) {
    return { summary: trimmed, stderr: null, stderrSource: null };
  }
  // Do not split if the delimiter sits inside an unclosed `(` in `before`.
  if (before.lastIndexOf("(") > before.lastIndexOf(")")) {
    return { summary: trimmed, stderr: null, stderrSource: null };
  }
  return {
    summary: before,
    stderr: after,
    stderrSource: match[1] ? match[1] : null,
  };
}

/**
 * Whether the failed-run error card should open by default to show a 3-line
 * summary preview (`true`), or start collapsed as a single-line trigger row
 * with one-click copy (`false`) because the header already states a clear
 * localized reason (e.g. `codex_semantic_inactivity`, `timeout`, provider
 * rate-limit / network errors).
 */
export function shouldDefaultExpandRunError(
  task: Pick<AgentTask, "status" | "cancelled_by"> & {
    failure_reason?: string | null;
  },
): boolean {
  if (failureNeedsAction(task)) return true;
  const reason = task.failure_reason?.trim();
  if (!reason) return true;
  if (!Object.prototype.hasOwnProperty.call(FAILURE_REASON_I18N_KEYS, reason)) {
    return true;
  }
  return GENERIC_FAILURE_REASONS.has(reason);
}

function isLikelyMultiLineOrLong(summary: string): boolean {
  if (summary.length > LONG_SUMMARY_CHAR_THRESHOLD) return true;
  return summary.split(/\r?\n/).length > PREVIEW_LINE_LIMIT;
}

export interface RunErrorCardProps {
  task: Pick<AgentTask, "id" | "status" | "failure_reason" | "cancelled_by">;
  /** Already-redacted error text to display and copy. */
  rawError: string;
  className?: string;
}

export function RunErrorCard({
  task,
  rawError,
  className,
}: RunErrorCardProps) {
  const { t } = useT("issues");
  const defaultExpanded = shouldDefaultExpandRunError(task);
  const needsAction = failureNeedsAction(task);
  const sections = useMemo(() => splitRunErrorSections(rawError), [rawError]);

  // For default-collapsed errors: `expanded` toggles between the 1-line bar and
  // the full structured card.
  // For default-expanded errors: `expanded` toggles between the clean 3-line
  // preview card and the full scrollable card (including separated `stderr`).
  const [expanded, setExpanded] = useState(false);
  const [copied, setCopied] = useState(false);
  const [summaryClamped, setSummaryClamped] = useState(false);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const summaryRef = useRef<HTMLParagraphElement | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    };
  }, []);

  // Measure real line-clamp overflow in the browser so narrow containers also
  // offer the expand toggle even when text is shorter than the char heuristic.
  const isPreviewMode = defaultExpanded && !expanded;
  useLayoutEffect(() => {
    if (!isPreviewMode) {
      setSummaryClamped(false);
      return;
    }
    const el = summaryRef.current;
    if (!el) return;
    const measure = () => {
      setSummaryClamped(el.scrollHeight > el.clientHeight + 1);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [isPreviewMode, sections.summary]);

  const handleCopy = useCallback(() => {
    void copyText(rawError).then((ok) => {
      if (!ok) {
        toast.error(t(($) => $.run_error.copy_failed));
        return;
      }
      setCopied(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => {
        setCopied(false);
      }, COPY_FEEDBACK_DURATION_MS);
    });
  }, [rawError, t]);

  if (!sections.summary) return null;

  const canExpandPreview =
    Boolean(sections.stderr) ||
    summaryClamped ||
    isLikelyMultiLineOrLong(sections.summary);

  const copyLabel = copied
    ? t(($) => $.run_error.copied)
    : t(($) => $.run_error.copy);

  const stderrHeading = sections.stderrSource
    ? t(($) => $.run_error.stderr_heading, { source: sections.stderrSource })
    : t(($) => $.run_error.stderr_heading_generic);

  const stderrHint = sections.stderrSource
    ? t(($) => $.run_error.stderr_hint, { source: sections.stderrSource })
    : t(($) => $.run_error.stderr_hint_generic);

  // 1. Collapsed single-line bar (default for known, self-explanatory reasons).
  if (!defaultExpanded && !expanded) {
    return (
      <div
        data-run-raw-error
        data-run-error-state="collapsed"
        className={cn(
          "mt-1.5 flex min-w-0 items-center justify-between gap-2 rounded-md border border-border/70 bg-muted/30 px-2.5 py-1 text-caption text-muted-foreground",
          className,
        )}
      >
        <button
          type="button"
          aria-expanded={false}
          onClick={() => setExpanded(true)}
          className="inline-flex min-w-0 items-center gap-1 rounded-xs py-0.5 text-left text-caption text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <ChevronRight aria-hidden className="size-3.5 shrink-0" />
          <span className="truncate">{t(($) => $.run_error.view_details)}</span>
        </button>
        <button
          type="button"
          aria-label={t(($) => $.run_error.copy_aria)}
          onClick={handleCopy}
          className="inline-flex shrink-0 items-center gap-1 rounded-xs px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <CopyCheckIcon copied={copied} className="size-3" />
          <span>{copyLabel}</span>
        </button>
      </div>
    );
  }

  // 2. Structured card (preview mode or full expanded mode).
  const cardState = isPreviewMode ? "preview" : "expanded";
  const showToggle = expanded || !defaultExpanded || canExpandPreview;
  const headerTitle = needsAction
    ? t(($) => $.run_error.action_required_title)
    : t(($) => $.run_error.title);

  return (
    <div
      data-run-raw-error
      data-run-error-state={cardState}
      className={cn(
        "mt-1.5 min-w-0 overflow-hidden rounded-md border",
        needsAction
          ? "border-destructive/30 bg-destructive/5"
          : "border-border/80 bg-muted/30",
        className,
      )}
    >
      <div
        className={cn(
          "flex min-w-0 items-center justify-between gap-2 border-b px-2.5 py-1",
          needsAction
            ? "border-destructive/20 bg-destructive/5"
            : "border-border/60 bg-muted/40",
        )}
      >
        <span
          className={cn(
            "min-w-0 truncate text-micro font-medium",
            needsAction ? "text-destructive" : "text-muted-foreground",
          )}
        >
          {headerTitle}
        </span>
        <div className="flex shrink-0 items-center gap-1">
          <button
            type="button"
            aria-label={t(($) => $.run_error.copy_aria)}
            onClick={handleCopy}
            className="inline-flex items-center gap-1 rounded-xs px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <CopyCheckIcon copied={copied} className="size-3" />
            <span>{copyLabel}</span>
          </button>
          {showToggle && (
            <button
              type="button"
              aria-expanded={!isPreviewMode}
              onClick={() => setExpanded((prev) => !prev)}
              className="inline-flex items-center gap-0.5 rounded-xs px-1.5 py-0.5 text-micro text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
            >
              {isPreviewMode ? (
                <>
                  <span>{t(($) => $.run_error.expand)}</span>
                  <ChevronDown aria-hidden className="size-3 shrink-0" />
                </>
              ) : (
                <>
                  <span>{t(($) => $.run_error.collapse)}</span>
                  <ChevronRight aria-hidden className="size-3 shrink-0 -rotate-90" />
                </>
              )}
            </button>
          )}
        </div>
      </div>

      {/* Padding lives strictly on this wrapper so line-clamp-3 on the inner
          <p> never exposes a clipped partial 4th line in Chromium. */}
      <div className="px-2.5 py-2">
        {isPreviewMode ? (
          <>
            <p
              ref={summaryRef}
              data-run-error-summary
              className="line-clamp-3 overflow-hidden whitespace-pre-wrap break-words font-mono text-caption leading-5 text-foreground select-text"
            >
              {sections.summary}
            </p>
            {sections.stderr && (
              <button
                type="button"
                data-run-error-stderr-hint
                onClick={() => setExpanded(true)}
                className="mt-1.5 inline-flex max-w-full items-center gap-1 rounded-xs text-left text-micro text-muted-foreground transition-colors hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Terminal aria-hidden className="size-3 shrink-0" />
                <span className="truncate">{stderrHint}</span>
              </button>
            )}
          </>
        ) : (
          <div className="max-h-72 overflow-y-auto">
            <p
              data-run-error-summary
              className="whitespace-pre-wrap break-words font-mono text-caption leading-5 text-foreground select-text"
            >
              {sections.summary}
            </p>
            {sections.stderr && (
              <div
                data-run-error-stderr
                className="mt-2 border-t border-border/60 pt-2"
              >
                <div className="mb-1 flex items-center gap-1.5 text-micro font-medium text-muted-foreground">
                  <Terminal aria-hidden className="size-3 shrink-0" />
                  <span>{stderrHeading}</span>
                </div>
                <pre className="whitespace-pre-wrap break-words font-mono text-micro leading-relaxed text-muted-foreground select-text">
                  {sections.stderr}
                </pre>
              </div>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
