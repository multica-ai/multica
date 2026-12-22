"use client";

import { useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { ArrowUpRight, ChevronRight, Zap } from "@multica/ui/icons";
import { useReducedMotion } from "@multica/core/appearance";
import { useWorkspacePaths } from "@multica/core/paths";
import type { IssueAutopilotOrigin } from "@multica/core/types";
import { cn } from "@multica/ui/lib/utils";
import { AppLink } from "../../navigation";
import { useLocale, useT } from "../../i18n";

const TITLE_SENTINEL = "\u0000";
const CJK_LOCALE_RE = /^(?:zh|ja|ko)\b/i;
const CJK_CHAR_RE = /[\p{Script=Han}\p{Script=Hiragana}\p{Script=Katakana}\p{Script=Hangul}]/gu;

/**
 * Round an approximate length to a clean multiple of 10 (< 100) or 50 (>= 100)
 * so the compact metadata chip stays calm during edits and always ends in 0
 * for clean plural agreement across locales.
 */
export function roundApproxLength(rawCount: number): number | null {
  if (rawCount <= 0) return null;
  if (rawCount < 100) {
    return Math.max(10, Math.round(rawCount / 10) * 10);
  }
  return Math.round(rawCount / 50) * 50;
}

/**
 * Estimate visible description length for the collapsed autopilot header:
 * characters for CJK locales, words (with individual CJK chars) for Latin/Cyrillic.
 */
export function estimateAutopilotDescriptionLength(
  markdown: string | null | undefined,
  locale: string,
): number | null {
  if (!markdown) return null;
  const cleaned = markdown
    .replace(/<\/?(?:details|summary)(?:\s[^>]*)?>/gi, " ")
    .replace(/```[\s\S]*?```/g, (block) => block.replace(/```[^\n]*/g, " "))
    .replace(/[#*_`~>\-[\]()]/g, " ")
    .trim();
  if (!cleaned) return null;

  if (CJK_LOCALE_RE.test(locale)) {
    const nonWhitespace = cleaned.replace(/\s+/g, "");
    return roundApproxLength(nonWhitespace.length);
  }

  const cjkMatches = cleaned.match(CJK_CHAR_RE);
  const cjkCount = cjkMatches ? cjkMatches.length : 0;
  const nonCjk = cleaned.replace(CJK_CHAR_RE, " ").trim();
  const wordCount = nonCjk ? nonCjk.split(/\s+/).length : 0;
  return roundApproxLength(cjkCount + wordCount);
}

/**
 * Format an autopilot trigger timestamp compactly for the single-line header.
 */
export function formatAutopilotTriggeredAt(
  iso: string | undefined,
  locale: string,
  now: Date = new Date(),
): string | null {
  if (!iso) return null;
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return null;

  const sameYear = date.getFullYear() === now.getFullYear();
  const sameDay =
    sameYear &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate();

  if (sameDay) {
    return new Intl.DateTimeFormat(locale, {
      hour: "numeric",
      minute: "2-digit",
    }).format(date);
  }
  if (sameYear) {
    return new Intl.DateTimeFormat(locale, {
      month: "short",
      day: "numeric",
      hour: "numeric",
      minute: "2-digit",
    }).format(date);
  }
  return new Intl.DateTimeFormat(locale, {
    year: "numeric",
    month: "short",
    day: "numeric",
  }).format(date);
}

export interface AutopilotDescriptionBlockProps {
  origin: IssueAutopilotOrigin;
  description: string | null;
  expanded: boolean;
  instantReveal?: boolean;
  onExpandedChange: (expanded: boolean) => void;
  /** Matches `[data-comment-body-collapsed]` for Cmd+F and annotation auto-reveal. */
  collapseRevealId: string;
  /** Hide the workspace autopilot detail link for guest/external viewers. */
  showAutopilotLink?: boolean;
  children: ReactNode;
}

export function AutopilotDescriptionBlock({
  origin,
  description,
  expanded,
  instantReveal = false,
  onExpandedChange,
  collapseRevealId,
  showAutopilotLink = true,
  children,
}: AutopilotDescriptionBlockProps) {
  const { t } = useT("issues");
  const locale = useLocale();
  const paths = useWorkspacePaths();
  const bodyId = useId();
  const reduceMotion = useReducedMotion();
  const skipTransition = instantReveal || reduceMotion;
  // Keep `overflow-hidden` while collapsed or mid-expand transition, then
  // switch to `overflow-visible` once open so ProseMirror block handles and
  // selection annotation popups are never clipped. When transitions are
  // disabled (instant reveal or reduced motion), `transitionend` never fires,
  // so flip immediately on expand.
  const [overflowVisible, setOverflowVisible] = useState(expanded);
  useEffect(() => {
    if (!expanded) {
      setOverflowVisible(false);
    } else if (skipTransition) {
      setOverflowVisible(true);
    }
  }, [expanded, skipTransition]);

  const sourceLabel = useMemo(() => {
    switch (origin.trigger_source) {
      case "schedule":
        return t(($) => $.autopilot_origin.source_schedule);
      case "webhook":
        return t(($) => $.autopilot_origin.source_webhook);
      case "manual":
        return t(($) => $.autopilot_origin.source_manual);
      case "api":
        return t(($) => $.autopilot_origin.source_api);
      default:
        return null;
    }
  }, [origin.trigger_source, t]);

  const formattedTime = useMemo(
    () => formatAutopilotTriggeredAt(origin.triggered_at, locale),
    [origin.triggered_at, locale],
  );

  const approxAmount = useMemo(
    () => estimateAutopilotDescriptionLength(description, locale),
    [description, locale],
  );

  const metaChipText = approxAmount !== null
    ? t(($) => $.autopilot_origin.approx_length, { amount: approxAmount })
    : null;
  const hasWebhookPayload =
    Boolean(description?.trim()) &&
    (origin.trigger_source === "webhook" || Boolean(origin.webhook_event));

  const originSummary = useMemo(() => {
    if (!origin.autopilot_title) {
      return (
        <span className="truncate">
          {t(($) => $.autopilot_origin.triggered_by_unknown)}
        </span>
      );
    }
    const template = t(($) => $.autopilot_origin.triggered_by, {
      name: TITLE_SENTINEL,
    });
    const [prefix, suffix] = template.split(TITLE_SENTINEL);
    return (
      <span className="flex min-w-0 items-center gap-1">
        {prefix ? <span className="shrink-0">{prefix.trimEnd()}</span> : null}
        <span
          className="truncate font-medium text-foreground"
          title={origin.autopilot_title}
        >
          {origin.autopilot_title}
        </span>
        {suffix ? <span className="shrink-0">{suffix.trimStart()}</span> : null}
      </span>
    );
  }, [origin.autopilot_title, t]);

  return (
    <div
      data-slot="autopilot-description-block"
      data-open={expanded ? "true" : "false"}
      className={cn(
        "@container mt-3.5 rounded-lg border motion-reduce:transition-none",
        skipTransition
          ? "transition-none"
          : "transition-[background-color,border-color,box-shadow] duration-150 ease-ui-out",
        expanded
          ? "border-border bg-card shadow-surface"
          : "border-border/70 bg-muted/30",
      )}
    >
      <div
        className={cn(
          "flex min-h-[38px] items-center gap-2 px-2.5 py-1.5 text-caption transition-colors",
          expanded
            ? "rounded-t-lg border-b border-border/60 bg-muted/35"
            : "rounded-lg hover:bg-accent/50",
        )}
      >
        <button
          type="button"
          data-slot="autopilot-description-toggle"
          aria-expanded={expanded}
          aria-controls={bodyId}
          onClick={() => onExpandedChange(!expanded)}
          className="flex min-w-0 flex-1 cursor-pointer items-center gap-1.5 rounded-sm text-left text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Zap className="size-3.5 shrink-0 text-muted-foreground" aria-hidden />
          <span className="flex min-w-0 flex-1 items-center gap-1.5">
            {originSummary}
            {sourceLabel && (
              <>
                <span className="shrink-0 text-faint-foreground" aria-hidden>
                  ·
                </span>
                <span className="shrink-0 text-muted-foreground">{sourceLabel}</span>
              </>
            )}
            {formattedTime && (
              <>
                <span
                  className="hidden shrink-0 text-faint-foreground @[440px]:inline"
                  aria-hidden
                >
                  ·
                </span>
                <span className="hidden shrink-0 tabular-nums text-muted-foreground @[440px]:inline">
                  {formattedTime}
                </span>
              </>
            )}
            {metaChipText && (
              <span className="hidden shrink-0 items-center gap-1 rounded-sm bg-muted/80 px-1.5 py-0.5 text-micro tabular-nums text-muted-foreground @[580px]:inline-flex">
                <span>{metaChipText}</span>
                {hasWebhookPayload && (
                  <span className="hidden @[740px]:inline">
                    · {t(($) => $.autopilot_origin.includes_webhook_payload)}
                  </span>
                )}
              </span>
            )}
          </span>
        </button>

        <div className="ml-auto flex shrink-0 items-center gap-1.5">
          {showAutopilotLink && origin.autopilot_id && (
            <>
              <AppLink
                href={paths.autopilotDetail(origin.autopilot_id)}
                className="inline-flex h-6 items-center gap-0.5 rounded-sm px-1.5 text-micro font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span>{t(($) => $.autopilot_origin.open_autopilot)}</span>
                <ArrowUpRight className="size-3" aria-hidden />
              </AppLink>
              <span className="h-3 w-px bg-border" aria-hidden />
            </>
          )}
          <button
            type="button"
            aria-expanded={expanded}
            aria-controls={bodyId}
            onClick={() => onExpandedChange(!expanded)}
            className="inline-flex h-6 cursor-pointer items-center gap-0.5 rounded-sm px-1.5 text-caption font-medium text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span>
              {expanded
                ? t(($) => $.autopilot_origin.collapse)
                : t(($) => $.autopilot_origin.expand)}
            </span>
            <ChevronRight
              className={cn(
                "size-3.5 text-faint-foreground motion-reduce:transition-none",
                skipTransition
                  ? "transition-none"
                  : "transition-transform duration-150 ease-ui-out",
                expanded && "rotate-90 text-muted-foreground",
              )}
              aria-hidden
            />
          </button>
        </div>
      </div>

      <div
        id={bodyId}
        data-slot="autopilot-description-body"
        data-comment-body-collapsed={!expanded ? collapseRevealId : undefined}
        aria-hidden={!expanded}
        inert={!expanded || undefined}
        onTransitionEnd={(event) => {
          if (event.target === event.currentTarget && expanded) {
            setOverflowVisible(true);
          }
        }}
        className={cn(
          "grid grid-cols-1 motion-reduce:transition-none",
          skipTransition
            ? "transition-none"
            : "transition-[grid-template-rows] duration-150 ease-ui-out",
          expanded ? "grid-rows-[1fr]" : "grid-rows-[0fr]",
        )}
      >
        <div
          data-slot="autopilot-description-body-inner"
          className={cn(
            "min-h-0 min-w-0",
            overflowVisible && expanded ? "overflow-visible" : "overflow-hidden",
          )}
        >
          <div className="px-4 pt-3.5 pb-3">{children}</div>
        </div>
      </div>
    </div>
  );
}
