"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowUpRight, CheckCircle2, Loader2, Star, X } from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import { cn } from "@multica/ui/lib/utils";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import {
  formatStarCount,
  githubStarsOptions,
  MULTICA_GITHUB_REPO,
  MULTICA_GITHUB_URL,
} from "@multica/core/github/stars";
import { createLogger } from "@multica/core/logger";
import { needsSourceBackfill } from "@multica/core/onboarding";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useDevPromptStore, useSessionPromptStore } from "@multica/core/session-prompt";
import {
  agentDoneIssueCountOptions,
  claimStarPromptShowing,
  dismissStarPromptPermanently,
  markStarPromptStarred,
  STAR_PROMPT_MIN_CLEAN_TASKS,
  starPromptDue,
  useStarPromptStore,
  type StarPromptMoment,
} from "@multica/core/star-prompt";
import { agentListOptions } from "@multica/core/workspace/queries";
import { isFloatingChatRouteSuppressed } from "../chat/floating-chat-visibility";
import {
  createQuietTypingTracker,
  QUIET_TYPING_WINDOW_MS,
} from "../common/quiet-moment";
import { useT } from "../i18n";
import { useNavigation } from "../navigation";
import { GitHubIcon } from "../onboarding/components/brand-icons";
import { readSourceBackfillDismissCount } from "../onboarding/source-backfill-dismiss";
import {
  checkDirectGithubStar,
  hasDirectGithubStarBridge,
  starDirectGithubRepo,
} from "../platform/github-star";

const logger = createLogger("star-prompt");

/** Minimum settle + quiet typing pause before the card slides in. */
export const STAR_PROMPT_DELAY_MS = QUIET_TYPING_WINDOW_MS;
const BUSY_RETRY_MS = 2500;
const MAX_BUSY_RETRIES = 12;
const STARRED_AUTO_HIDE_MS = 3500;

type PromptMode = "gh" | "web";

interface Showing {
  agentName: string | null;
  count: number;
  mode: PromptMode;
  degraded: boolean;
  starring: boolean;
  confirmed: boolean;
}

interface PreparedPrompt {
  wsId: string;
  agentName: string | null;
  count: number;
  mode: PromptMode;
}

/**
 * "Star us on GitHub" card. Appears after a quiet typing pause once agents have
 * finished enough real tasks. When local `gh` is available (Desktop), probes
 * star state silently first (retiring already-starred users without showing),
 * re-verifies the quiet window, and lets users star in place with one click.
 */
export function StarPrompt() {
  const { t } = useT("layout");
  const titleId = useId();
  // Shells mount this while the workspace slug is still resolving.
  const wsId = useCurrentWorkspace()?.id ?? null;
  const qc = useQueryClient();
  const moment = useStarPromptStore((s) => s.moment);
  const shownCount = useAuthStore((s) => s.user?.star_prompt_shown_count ?? 1);
  const chatOpen = useChatStore((s) => s.isOpen);
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname } = useNavigation();
  const chatPath = useWorkspacePaths().chat();
  const launcherVisible =
    floatingChatEnabled && !chatOpen && !isFloatingChatRouteSuppressed(pathname, chatPath);
  const [showing, setShowing] = useState<Showing | null>(null);
  const [starDelta, setStarDelta] = useState(0);
  const { data: stars } = useQuery({ ...githubStarsOptions(), enabled: showing !== null });

  const mountedRef = useRef(true);
  const showingRef = useRef<Showing | null>(null);
  showingRef.current = showing;

  const wsIdRef = useRef<string | null>(wsId);
  wsIdRef.current = wsId;

  const pendingMomentRef = useRef<StarPromptMoment | null>(null);
  const preparedRef = useRef<PreparedPrompt | null>(null);
  const evaluatingRef = useRef(false);
  const busyRetriesRef = useRef(0);
  const evalTimerRef = useRef<number | null>(null);
  const autoHideTimerRef = useRef<number | null>(null);
  const trackerRef = useRef<ReturnType<typeof createQuietTypingTracker> | null>(null);

  const clearEvalTimer = useCallback(() => {
    if (evalTimerRef.current !== null) {
      window.clearTimeout(evalTimerRef.current);
      evalTimerRef.current = null;
    }
  }, []);

  const clearAutoHideTimer = useCallback(() => {
    if (autoHideTimerRef.current !== null) {
      window.clearTimeout(autoHideTimerRef.current);
      autoHideTimerRef.current = null;
    }
  }, []);

  const clearPendingWork = useCallback(() => {
    pendingMomentRef.current = null;
    preparedRef.current = null;
    busyRetriesRef.current = 0;
    clearEvalTimer();
  }, [clearEvalTimer]);

  const scheduleEvaluationRef = useRef<(delayMs?: number) => void>(() => {});

  const evaluatePending = useCallback(async () => {
    if (!mountedRef.current || evaluatingRef.current || showingRef.current) return;
    const activeWsId = wsIdRef.current;
    const pending = pendingMomentRef.current;
    const prepared = preparedRef.current;
    if (!activeWsId || (!pending && !prepared)) return;
    if (pending && pending.wsId !== activeWsId) {
      clearPendingWork();
      return;
    }
    if (prepared && prepared.wsId !== activeWsId) {
      clearPendingWork();
      return;
    }

    const session = useSessionPromptStore.getState();
    if (session.prompted) {
      clearPendingWork();
      return;
    }
    const user = useAuthStore.getState().user;
    if (!starPromptDue(user, Date.now())) {
      clearPendingWork();
      return;
    }
    // The attribution survey owns this session's one interruption.
    if (needsSourceBackfill(user, readSourceBackfillDismissCount(user?.id))) {
      clearPendingWork();
      return;
    }

    const tracker = trackerRef.current;
    if (!tracker || !tracker.isQuiet(STAR_PROMPT_DELAY_MS) || session.corner !== null) {
      if (busyRetriesRef.current >= MAX_BUSY_RETRIES) {
        clearPendingWork();
        return;
      }
      busyRetriesRef.current += 1;
      const waitMs = Math.max(tracker?.msUntilQuiet(STAR_PROMPT_DELAY_MS) ?? 0, BUSY_RETRY_MS);
      scheduleEvaluationRef.current(waitMs);
      return;
    }

    evaluatingRef.current = true;
    try {
      let ready = preparedRef.current;
      if (!ready && pending) {
        let count = pending.completedCount;
        let agentName: string | null = null;

        if (pending.source === "issue_done" && pending.agentId) {
          const [doneCount, agents] = await Promise.all([
            qc.fetchQuery(agentDoneIssueCountOptions(activeWsId, pending.agentId)),
            qc.fetchQuery(agentListOptions(activeWsId)),
          ]);
          const agent = agents.find((a) => a.id === pending.agentId);
          if (agent && doneCount >= STAR_PROMPT_MIN_CLEAN_TASKS) {
            agentName = agent.name;
            count = doneCount;
          } else if (count < STAR_PROMPT_MIN_CLEAN_TASKS) {
            clearPendingWork();
            return;
          }
        } else if (count < STAR_PROMPT_MIN_CLEAN_TASKS) {
          clearPendingWork();
          return;
        }

        if (!mountedRef.current) return;

        // Probe local `gh` before claiming a showing so already-starred users
        // retire silently without spending a showing or interrupting their work.
        const ghStatus = await checkDirectGithubStar();
        if (!mountedRef.current) return;

        if (ghStatus === "starred") {
          clearPendingWork();
          markStarPromptStarred().catch((err) => logger.warn("failed to record existing star", err));
          return;
        }

        ready = {
          wsId: activeWsId,
          agentName,
          count,
          mode: ghStatus === "not_starred" ? "gh" : "web",
        };
        preparedRef.current = ready;
      }

      if (!ready || !mountedRef.current) return;

      // Second-stage quiet check: if the user resumed typing or opened a modal
      // while the async `gh` probe ran, keep the prepared prompt and wait.
      const freshSession = useSessionPromptStore.getState();
      if (freshSession.prompted) {
        clearPendingWork();
        return;
      }
      if (!tracker.isQuiet(STAR_PROMPT_DELAY_MS) || freshSession.corner !== null) {
        if (busyRetriesRef.current >= MAX_BUSY_RETRIES) {
          clearPendingWork();
          return;
        }
        busyRetriesRef.current += 1;
        const waitMs = Math.max(tracker.msUntilQuiet(STAR_PROMPT_DELAY_MS), STAR_PROMPT_DELAY_MS);
        scheduleEvaluationRef.current(waitMs);
        return;
      }

      if (!(await claimStarPromptShowing())) {
        clearPendingWork();
        return;
      }
      if (!mountedRef.current || !useSessionPromptStore.getState().claimCorner("star")) {
        clearPendingWork();
        return;
      }

      useSessionPromptStore.getState().markPrompted();
      clearPendingWork();
      setStarDelta(0);
      setShowing({
        agentName: ready.agentName,
        count: ready.count,
        mode: ready.mode,
        degraded: false,
        starring: false,
        confirmed: false,
      });
    } catch (err) {
      logger.warn("failed to evaluate star prompt", err);
      clearPendingWork();
    } finally {
      evaluatingRef.current = false;
    }
  }, [clearPendingWork, qc]);

  const scheduleEvaluation = useCallback(
    (delayMs?: number) => {
      if (!mountedRef.current || showingRef.current) return;
      if (!pendingMomentRef.current && !preparedRef.current) return;
      clearEvalTimer();
      const quietWait = trackerRef.current?.msUntilQuiet(STAR_PROMPT_DELAY_MS) ?? STAR_PROMPT_DELAY_MS;
      const effectiveDelay = Math.max(delayMs ?? STAR_PROMPT_DELAY_MS, quietWait);
      evalTimerRef.current = window.setTimeout(() => {
        evalTimerRef.current = null;
        void evaluatePending();
      }, effectiveDelay);
    },
    [clearEvalTimer, evaluatePending],
  );
  scheduleEvaluationRef.current = scheduleEvaluation;

  // Mount lifecycle + typing/visibility/focusout quiet-moment observer.
  useEffect(() => {
    mountedRef.current = true;
    const tracker = createQuietTypingTracker(() => {
      if (pendingMomentRef.current || preparedRef.current) {
        scheduleEvaluationRef.current(STAR_PROMPT_DELAY_MS);
      }
    });
    trackerRef.current = tracker;

    const resumeIfPending = () => {
      if (pendingMomentRef.current || preparedRef.current) {
        scheduleEvaluationRef.current(STAR_PROMPT_DELAY_MS);
      }
    };
    window.addEventListener("focusout", resumeIfPending, { passive: true });
    document.addEventListener("visibilitychange", resumeIfPending);

    return () => {
      mountedRef.current = false;
      tracker.dispose();
      trackerRef.current = null;
      window.removeEventListener("focusout", resumeIfPending);
      document.removeEventListener("visibilitychange", resumeIfPending);
      clearEvalTimer();
      clearAutoHideTimer();
      useSessionPromptStore.getState().releaseCorner("star");
    };
  }, [clearAutoHideTimer, clearEvalTimer]);

  // Accept incoming value moments without dropping them during brief typing.
  useEffect(() => {
    if (!moment || !wsId) return;
    useStarPromptStore.getState().clearMoment();
    if (moment.wsId !== wsId || showingRef.current) return;

    pendingMomentRef.current = moment;
    preparedRef.current = null;
    busyRetriesRef.current = 0;
    scheduleEvaluation(STAR_PROMPT_DELAY_MS);
  }, [moment, wsId, scheduleEvaluation]);

  // Dev toolbar preview trigger (bypasses server showing count).
  useEffect(() => {
    if (!wsId) return;
    const answer = () => {
      if (!useDevPromptStore.getState().take("star")) return;
      useSessionPromptStore.getState().claimCorner("star");
      setStarDelta(0);
      setShowing({
        agentName: "Dev agent",
        count: STAR_PROMPT_MIN_CLEAN_TASKS,
        mode: hasDirectGithubStarBridge() ? "gh" : "web",
        degraded: false,
        starring: false,
        confirmed: false,
      });
    };
    answer();
    return useDevPromptStore.subscribe(answer);
  }, [wsId]);

  const close = useCallback(() => {
    if (showingRef.current?.starring) return;
    clearAutoHideTimer();
    setShowing(null);
    useSessionPromptStore.getState().releaseCorner("star");
  }, [clearAutoHideTimer]);

  const dismissForever = useCallback(() => {
    if (showingRef.current?.starring) return;
    close();
    dismissStarPromptPermanently().catch((err) =>
      logger.warn("failed to permanently dismiss star prompt", err),
    );
  }, [close]);

  // Escape closes the card when no inner menu/dialog/IME consumed it.
  useEffect(() => {
    if (!showing || chatOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) return;
      close();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [showing, chatOpen, close]);

  const handleDirectStar = useCallback(async () => {
    if (!showingRef.current || showingRef.current.starring || showingRef.current.mode !== "gh") {
      return;
    }
    setShowing((prev) => (prev ? { ...prev, starring: true } : prev));
    const ok = await starDirectGithubRepo();
    if (!mountedRef.current) return;

    if (!ok) {
      // Graceful in-place fallback to explicit GitHub link when local gh write fails.
      setShowing((prev) =>
        prev ? { ...prev, mode: "web", degraded: true, starring: false } : prev,
      );
      return;
    }

    markStarPromptStarred().catch((err) => logger.warn("failed to record confirmed star", err));
    setStarDelta(1);
    setShowing((prev) => (prev ? { ...prev, starring: false, confirmed: true } : prev));
    clearAutoHideTimer();
    autoHideTimerRef.current = window.setTimeout(() => {
      autoHideTimerRef.current = null;
      if (!mountedRef.current) return;
      setShowing(null);
      useSessionPromptStore.getState().releaseCorner("star");
    }, STARRED_AUTO_HIDE_MS);
  }, [clearAutoHideTimer]);

  // The chat window covers this corner while it is open.
  if (!showing || chatOpen) return null;

  const displayedStars = typeof stars === "number" ? stars + starDelta : null;
  const showPermanentDismiss = shownCount >= 2;
  const heading = showing.agentName
    ? t(($) => $.star_prompt.title, { agent: showing.agentName, count: showing.count })
    : t(($) => $.star_prompt.title_agents, { count: showing.count });

  return (
    <section
      aria-labelledby={titleId}
      aria-live="polite"
      data-slot="star-prompt"
      className={cn(
        "absolute right-[var(--chat-launcher-inset)] z-50 w-[min(23.75rem,calc(100%-2*var(--chat-launcher-inset)))] rounded-xl bg-surface-raised p-4 pb-3 text-popover-foreground shadow-floating ring-1 ring-floating-border",
        "animate-in fade-in-0 slide-in-from-bottom-2 duration-200 motion-reduce:animate-none",
        launcherVisible ? "above-chat-launcher" : "bottom-[var(--chat-launcher-inset)]",
      )}
    >
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t(($) => $.star_prompt.close)}
        disabled={showing.starring}
        onClick={close}
        className="absolute top-2 right-2 text-muted-foreground"
      >
        <X />
      </Button>

      {showing.confirmed ? (
        <div className="flex items-start gap-2.5 pr-6">
          <CheckCircle2 aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-success" />
          <div className="min-w-0">
            <h2 id={titleId} className="text-body font-semibold [overflow-wrap:anywhere]">
              {t(($) => $.star_prompt.starred_title)}
            </h2>
            <p className="mt-1 text-label text-muted-foreground">
              {t(($) => $.star_prompt.starred_body)}
            </p>
            <div className="mt-2.5 inline-flex items-center gap-1.5 rounded-md bg-muted/70 px-2 py-0.5 text-caption font-medium text-foreground tabular-nums">
              <Star aria-hidden="true" className="size-3 fill-brand text-brand" />
              <span>{MULTICA_GITHUB_REPO}</span>
              {displayedStars !== null && (
                <>
                  <span aria-hidden="true" className="text-muted-foreground">
                    ·
                  </span>
                  <span>{formatStarCount(displayedStars)}</span>
                </>
              )}
            </div>
          </div>
        </div>
      ) : (
        <>
          <div className="flex items-start gap-2 pr-6">
            <Star aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-brand" />
            <div className="min-w-0">
              <h2 id={titleId} className="text-body font-semibold [overflow-wrap:anywhere]">
                {heading}
              </h2>
              <p className="mt-1 text-label text-muted-foreground">
                {showing.degraded
                  ? t(($) => $.star_prompt.body_fallback)
                  : showing.mode === "gh"
                    ? t(($) => $.star_prompt.body_direct)
                    : t(($) => $.star_prompt.body)}
              </p>
            </div>
          </div>
          <div className="mt-3 flex items-center justify-end gap-2">
            <Button
              variant="ghost"
              size="sm"
              disabled={showing.starring}
              onClick={showPermanentDismiss ? dismissForever : close}
            >
              {showPermanentDismiss
                ? t(($) => $.star_prompt.dont_ask_again)
                : t(($) => $.star_prompt.later)}
            </Button>

            {showing.mode === "gh" ? (
              <Button
                variant="default"
                size="sm"
                aria-label={t(($) => $.star_prompt.star_label)}
                disabled={showing.starring}
                onClick={() => void handleDirectStar()}
              >
                {showing.starring ? (
                  <>
                    <Loader2 aria-hidden="true" className="size-3.5 animate-spin" />
                    {t(($) => $.star_prompt.starring)}
                  </>
                ) : (
                  <>
                    <GitHubIcon className="size-3.5" />
                    {t(($) => $.star_prompt.star)}
                    {displayedStars !== null && (
                      <span
                        aria-hidden="true"
                        className="inline-flex items-center gap-1.5 tabular-nums"
                      >
                        <span className="h-3 w-px bg-current opacity-30" />
                        {formatStarCount(displayedStars)}
                      </span>
                    )}
                  </>
                )}
              </Button>
            ) : (
              <a
                href={MULTICA_GITHUB_URL}
                target="_blank"
                rel="noopener noreferrer"
                aria-label={t(($) => $.star_prompt.star_label)}
                // Browser handoff is not verified success; close into the 7-day
                // cooldown instead of falsely retiring as confirmed starred.
                onClick={close}
                className={buttonVariants({ size: "sm" })}
              >
                <GitHubIcon className="size-3.5" />
                {showing.degraded
                  ? t(($) => $.star_prompt.open_github)
                  : t(($) => $.star_prompt.star)}
                {displayedStars !== null && !showing.degraded ? (
                  <span
                    aria-hidden="true"
                    className="inline-flex items-center gap-1.5 tabular-nums"
                  >
                    <span className="h-3 w-px bg-current opacity-30" />
                    {formatStarCount(displayedStars)}
                  </span>
                ) : (
                  <ArrowUpRight aria-hidden="true" className="size-3.5 opacity-80" />
                )}
              </a>
            )}
          </div>
        </>
      )}
    </section>
  );
}
