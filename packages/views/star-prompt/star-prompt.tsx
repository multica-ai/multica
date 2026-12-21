"use client";

import { useCallback, useEffect, useId, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { ArrowUpRight, Loader2, Star } from "@multica/ui/icons";
import { Button, buttonVariants } from "@multica/ui/components/ui/button";
import {
  CORNER_NOTICE_WIDTH_CLASS,
  CornerNoticeCard,
  useCornerNoticeStackSlot,
} from "@multica/ui/components/ui/corner-notice";
import { cn } from "@multica/ui/lib/utils";
import { prefersReducedMotion } from "@multica/core/appearance";
import { useAuthStore } from "@multica/core/auth";
import { useChatStore } from "@multica/core/chat";
import {
  formatStarCount,
  githubStarsOptions,
  MULTICA_GITHUB_REPO,
  MULTICA_GITHUB_URL,
  useGithubStarsEnabled,
} from "@multica/core/github/stars";
import { createLogger } from "@multica/core/logger";
import { usePublicLinks } from "../common/public-links";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useDevPromptStore, useSessionPromptStore } from "@multica/core/session-prompt";
import {
  agentDoneIssueCountOptions,
  claimStarPromptShowing,
  dismissStarPromptPermanently,
  markStarPromptStarred,
  STAR_PROMPT_MIN_CLEAN_TASKS,
  starPromptDue,
  useGithubStarLocalStore,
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
import {
  checkDirectGithubStar,
  hasDirectGithubStarBridge,
  starDirectGithubRepo,
  type DirectGithubStarGrant,
} from "../platform/github-star";

const logger = createLogger("star-prompt");

/** Minimum settle + quiet typing pause before the card slides in. */
export const STAR_PROMPT_DELAY_MS = QUIET_TYPING_WINDOW_MS;
const BUSY_RETRY_MS = 2500;
const MAX_BUSY_RETRIES = 12;
const STARRED_AUTO_HIDE_MS = 3500;
/** Exit fade duration (matches `duration-150`, shorter than the 200ms entry). */
export const STAR_PROMPT_EXIT_MS = 150;

type PromptMode = "gh" | "web";

interface Showing {
  agentName: string | null;
  count: number;
  mode: PromptMode;
  probeGrant: DirectGithubStarGrant | null;
  degraded: boolean;
  starring: boolean;
  dismissing: boolean;
  confirmed: boolean;
  leaving: boolean;
}

interface PreparedPrompt {
  wsId: string;
  agentName: string | null;
  count: number;
  mode: PromptMode;
  probeGrant: DirectGithubStarGrant | null;
  /** True once the server granted a showing slot so delayed reveals reuse it. */
  claimed: boolean;
}

function isAlreadyStarred(): boolean {
  return (
    Boolean(useAuthStore.getState().user?.star_prompt_starred_at) ||
    useGithubStarLocalStore.getState().status === "starred"
  );
}

/**
 * "Star us on GitHub" card. Appears after a quiet typing pause once the user's
 * own agents have completed enough clean tasks. When local `gh` is available
 * (Desktop), probes star state silently first (retiring already-starred users
 * without spending a showing), re-verifies the quiet window before and after
 * claiming, and lets users star in place with one click.
 *
 * Renders nothing when the deployment disabled GitHub star prompts.
 */
export function StarPrompt() {
  const disabled = usePublicLinks().githubStarsDisabled;
  if (disabled) return null;
  return <StarPromptCard />;
}

function StarPromptCard() {
  const { t } = useT("layout");
  const titleId = useId();
  // Shells mount this while the workspace slug is still resolving.
  const wsId = useCurrentWorkspace()?.id ?? null;
  const qc = useQueryClient();
  const moment = useStarPromptStore((s) => s.moment);
  const shownCount = useAuthStore((s) => s.user?.star_prompt_shown_count ?? 1);
  const userStarredAt = useAuthStore((s) => s.user?.star_prompt_starred_at ?? null);
  const localStarStatus = useGithubStarLocalStore((s) => s.status);
  const chatOpen = useChatStore((s) => s.isOpen);
  const floatingChatEnabled = useChatStore((s) => s.floatingChatEnabled);
  const { pathname } = useNavigation();
  const chatPath = useWorkspacePaths().chat();
  const launcherVisible =
    floatingChatEnabled && !chatOpen && !isFloatingChatRouteSuppressed(pathname, chatPath);
  const [showing, setShowing] = useState<Showing | null>(null);
  const [starDelta, setStarDelta] = useState(0);
  const starsEnabled = useGithubStarsEnabled();
  const { data: stars } = useQuery({
    ...githubStarsOptions(),
    enabled: showing !== null && starsEnabled,
  });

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
  const exitTimerRef = useRef<number | null>(null);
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

  const clearExitTimer = useCallback(() => {
    if (exitTimerRef.current !== null) {
      window.clearTimeout(exitTimerRef.current);
      exitTimerRef.current = null;
    }
  }, []);

  const clearPendingWork = useCallback(() => {
    pendingMomentRef.current = null;
    preparedRef.current = null;
    busyRetriesRef.current = 0;
    clearEvalTimer();
  }, [clearEvalTimer]);

  const finishUnmount = useCallback(() => {
    clearAutoHideTimer();
    clearExitTimer();
    setShowing(null);
    useSessionPromptStore.getState().releaseCorner("star");
  }, [clearAutoHideTimer, clearExitTimer]);

  const beginClose = useCallback(() => {
    const current = showingRef.current;
    if (!current || current.leaving) return;
    clearAutoHideTimer();
    if (prefersReducedMotion()) {
      finishUnmount();
      return;
    }
    setShowing((prev) => (prev ? { ...prev, leaving: true } : prev));
    clearExitTimer();
    exitTimerRef.current = window.setTimeout(() => {
      exitTimerRef.current = null;
      if (!mountedRef.current) return;
      finishUnmount();
    }, STAR_PROMPT_EXIT_MS);
  }, [clearAutoHideTimer, clearExitTimer, finishUnmount]);

  const scheduleEvaluationRef = useRef<(delayMs?: number) => void>(() => {});

  const isSurfaceReady = useCallback(
    (tracker: ReturnType<typeof createQuietTypingTracker> | null) => {
      if (!tracker || !tracker.isQuiet(STAR_PROMPT_DELAY_MS)) return false;
      const session = useSessionPromptStore.getState();
      if (!session.canClaimCorner("star") || session.surveyPending) return false;
      if (useChatStore.getState().isOpen) return false;
      return true;
    },
    [],
  );

  const evaluatePending = useCallback(async () => {
    if (!mountedRef.current || evaluatingRef.current || showingRef.current) return;
    const activeWsId = wsIdRef.current;
    const pending = pendingMomentRef.current;
    const prepared = preparedRef.current;
    if (!activeWsId || (!pending && !prepared)) return;
    if ((pending && pending.wsId !== activeWsId) || (prepared && prepared.wsId !== activeWsId)) {
      clearPendingWork();
      return;
    }

    const session = useSessionPromptStore.getState();
    if (session.prompted) {
      clearPendingWork();
      return;
    }
    const user = useAuthStore.getState().user;
    if (isAlreadyStarred()) {
      clearPendingWork();
      return;
    }
    // If a showing was already claimed earlier in this session and deferred for
    // typing/chat, bypass `starPromptDue` (which would now see the fresh
    // `star_prompt_last_shown_at` from our own claim).
    if (!prepared?.claimed && !starPromptDue(user, Date.now())) {
      clearPendingWork();
      return;
    }

    const tracker = trackerRef.current;
    if (!isSurfaceReady(tracker)) {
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
        // Always require the user's own deduplicated clean completions >= 3.
        // Shared agent history may enrich the headline copy once qualified,
        // never bypass personal eligibility.
        if (pending.completedCount < STAR_PROMPT_MIN_CLEAN_TASKS) {
          clearPendingWork();
          return;
        }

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
          }
        }

        if (!mountedRef.current || wsIdRef.current !== activeWsId) return;

        // Probe local `gh` (Desktop IPC or Web personal online local daemon)
        // before claiming a showing so already-starred users retire silently
        // without spending a showing or interrupting their work.
        const probeUserId = user?.id ?? null;
        const probe = await checkDirectGithubStar({ force: true });
        if (
          !mountedRef.current ||
          wsIdRef.current !== activeWsId ||
          (useAuthStore.getState().user?.id ?? null) !== probeUserId
        ) {
          return;
        }

        if (probe.status === "starred") {
          clearPendingWork();
          markStarPromptStarred().catch((err) => logger.warn("failed to record existing star", err));
          return;
        }

        ready = {
          wsId: activeWsId,
          agentName,
          count,
          mode: probe.status === "not_starred" && probe.grant ? "gh" : "web",
          probeGrant: probe.status === "not_starred" ? probe.grant : null,
          claimed: false,
        };
        preparedRef.current = ready;
      }

      if (!ready || !mountedRef.current || wsIdRef.current !== activeWsId) return;

      // Second-stage quiet check before spending a server showing.
      if (useSessionPromptStore.getState().prompted) {
        clearPendingWork();
        return;
      }
      if (isAlreadyStarred()) {
        clearPendingWork();
        return;
      }
      if (!isSurfaceReady(tracker)) {
        if (busyRetriesRef.current >= MAX_BUSY_RETRIES) {
          clearPendingWork();
          return;
        }
        busyRetriesRef.current += 1;
        const waitMs = Math.max(
          tracker?.msUntilQuiet(STAR_PROMPT_DELAY_MS) ?? 0,
          STAR_PROMPT_DELAY_MS,
        );
        scheduleEvaluationRef.current(waitMs);
        return;
      }

      if (!ready.claimed) {
        if (!(await claimStarPromptShowing())) {
          clearPendingWork();
          return;
        }
        ready.claimed = true;
      }

      // Third-stage check AFTER the async `/claim` round-trip: if the user
      // switched workspaces, resumed typing, opened floating chat, or another
      // prompt claimed the corner while `/claim` was in flight, hold the
      // already-claimed prompt instead of interrupting or double-claiming.
      if (!mountedRef.current || wsIdRef.current !== activeWsId) {
        clearPendingWork();
        return;
      }
      if (useSessionPromptStore.getState().prompted) {
        clearPendingWork();
        return;
      }
      if (isAlreadyStarred()) {
        clearPendingWork();
        return;
      }
      if (!isSurfaceReady(tracker)) {
        if (busyRetriesRef.current >= MAX_BUSY_RETRIES) {
          clearPendingWork();
          return;
        }
        busyRetriesRef.current += 1;
        const waitMs = Math.max(
          tracker?.msUntilQuiet(STAR_PROMPT_DELAY_MS) ?? 0,
          STAR_PROMPT_DELAY_MS,
        );
        scheduleEvaluationRef.current(waitMs);
        return;
      }

      if (!useSessionPromptStore.getState().claimCorner("star")) {
        scheduleEvaluationRef.current(BUSY_RETRY_MS);
        return;
      }

      useSessionPromptStore.getState().markPrompted();
      clearPendingWork();
      setStarDelta(0);
      setShowing({
        agentName: ready.agentName,
        count: ready.count,
        mode: ready.mode,
        probeGrant: ready.probeGrant,
        degraded: false,
        starring: false,
        dismissing: false,
        confirmed: false,
        leaving: false,
      });
    } catch (err) {
      logger.warn("failed to evaluate star prompt", err);
      clearPendingWork();
    } finally {
      evaluatingRef.current = false;
    }
  }, [clearPendingWork, isSurfaceReady, qc]);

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

  // Mount lifecycle + typing/visibility/focusout/store quiet-moment observers.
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

    // Wake up pending/claimed prompts when the survey settles, the corner
    // frees up, or the floating chat window closes.
    const unsubSession = useSessionPromptStore.subscribe((state, prev) => {
      if (
        (prev.surveyPending && !state.surveyPending) ||
        (prev.updatePending && !state.updatePending) ||
        (prev.corner !== null && state.corner === null)
      ) {
        resumeIfPending();
      }
    });
    const unsubChat = useChatStore.subscribe((state, prev) => {
      if (prev.isOpen && !state.isOpen) {
        resumeIfPending();
      }
    });

    return () => {
      mountedRef.current = false;
      tracker.dispose();
      trackerRef.current = null;
      window.removeEventListener("focusout", resumeIfPending);
      document.removeEventListener("visibilitychange", resumeIfPending);
      unsubSession();
      unsubChat();
      clearEvalTimer();
      clearAutoHideTimer();
      clearExitTimer();
      useSessionPromptStore.getState().releaseCorner("star");
    };
  }, [clearAutoHideTimer, clearEvalTimer, clearExitTimer]);

  // Accept incoming value moments without dropping them during brief typing.
  useEffect(() => {
    if (!moment || !wsId) return;
    useStarPromptStore.getState().clearMoment();
    if (moment.wsId !== wsId || showingRef.current) return;
    if (isAlreadyStarred()) {
      clearPendingWork();
      return;
    }

    pendingMomentRef.current = moment;
    // Preserve an already-claimed prepared prompt if one is waiting to reveal.
    if (!preparedRef.current?.claimed) {
      preparedRef.current = null;
    }
    busyRetriesRef.current = 0;
    scheduleEvaluation(STAR_PROMPT_DELAY_MS);
  }, [moment, wsId, clearPendingWork, scheduleEvaluation]);

  // Keep StarPrompt synchronized when the user stars from the Help menu (or
  // another synced surface): cancel any deferred/claimed pending prompt AND
  // retire an open card immediately so it can never appear or be clicked twice.
  useEffect(() => {
    if (localStarStatus !== "starred" && !userStarredAt) return;
    clearPendingWork();
    const current = showingRef.current;
    if (current && !current.confirmed && !current.leaving && !current.starring) {
      beginClose();
    }
  }, [localStarStatus, userStarredAt, clearPendingWork, beginClose]);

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
        mode: "web",
        probeGrant: null,
        degraded: false,
        starring: false,
        dismissing: false,
        confirmed: false,
        leaving: false,
      });
      if (hasDirectGithubStarBridge()) {
        const previewUserId = useAuthStore.getState().user?.id ?? null;
        void checkDirectGithubStar({ force: true }).then((probe) => {
          if (
            !mountedRef.current ||
            (useAuthStore.getState().user?.id ?? null) !== previewUserId
          ) {
            return;
          }
          if (probe.status === "not_starred" && probe.grant) {
            setShowing((prev) =>
              prev && !prev.confirmed && !prev.leaving && !prev.degraded
                ? { ...prev, mode: "gh", probeGrant: probe.grant }
                : prev,
            );
          }
        });
      }
    };
    answer();
    return useDevPromptStore.subscribe(answer);
  }, [wsId]);

  const close = useCallback(() => {
    const current = showingRef.current;
    if (!current || current.starring || current.dismissing || current.leaving) return;
    beginClose();
  }, [beginClose]);

  const dismissForever = useCallback(async () => {
    const current = showingRef.current;
    if (!current || current.starring || current.dismissing || current.leaving) return;
    setShowing((prev) => (prev ? { ...prev, dismissing: true } : prev));
    try {
      await dismissStarPromptPermanently();
      if (!mountedRef.current) return;
      beginClose();
    } catch (err) {
      logger.warn("failed to permanently dismiss star prompt", err);
      if (!mountedRef.current) return;
      setShowing((prev) => (prev ? { ...prev, dismissing: false } : prev));
      toast.error(t(($) => $.star_prompt.dismiss_failed));
    }
  }, [beginClose, t]);

  const corner = useSessionPromptStore((s) => s.corner);
  const cardRef = useRef<HTMLElement>(null);
  const visible = Boolean(showing && !chatOpen);
  const stackSlot = useCornerNoticeStackSlot(
    "star",
    2,
    cardRef,
    visible && !showing?.leaving,
  );
  const isFront = stackSlot.isFront && corner === "star";

  // Escape closes the card only when it is the front-most notice and no inner
  // menu/dialog/IME consumed it.
  useEffect(() => {
    if (!showing || showing.leaving || chatOpen || !isFront) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing) return;
      event.preventDefault();
      close();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [showing, chatOpen, isFront, close]);

  const handleDirectStar = useCallback(async () => {
    const current = showingRef.current;
    if (!current || current.starring || current.dismissing || current.leaving || current.mode !== "gh") {
      return;
    }
    const activeUserId = useAuthStore.getState().user?.id ?? null;
    setShowing((prev) => (prev ? { ...prev, starring: true } : prev));
    const ok = await starDirectGithubRepo(current.probeGrant);
    if (!mountedRef.current || (useAuthStore.getState().user?.id ?? null) !== activeUserId) {
      return;
    }

    if (!ok) {
      // Graceful in-place fallback to explicit GitHub link when local gh write fails.
      setShowing((prev) =>
        prev ? { ...prev, mode: "web", probeGrant: null, degraded: true, starring: false } : prev,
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
      beginClose();
    }, STARRED_AUTO_HIDE_MS);
  }, [beginClose, clearAutoHideTimer]);

  // The chat window covers this corner while it is open.
  if (!showing || chatOpen) return null;

  const busy = showing.starring || showing.dismissing;
  const displayedStars = typeof stars === "number" ? stars + starDelta : null;
  const showPermanentDismiss = shownCount >= 2;
  const heading = showing.agentName
    ? t(($) => $.star_prompt.title, { agent: showing.agentName, count: showing.count })
    : t(($) => $.star_prompt.title_agents, { count: showing.count });

  return (
    <section
      ref={cardRef}
      aria-labelledby={titleId}
      aria-live={isFront ? "polite" : undefined}
      aria-hidden={!isFront || undefined}
      data-slot="star-prompt"
      data-depth={stackSlot.depth}
      data-state={showing.leaving ? "leaving" : showing.confirmed ? "confirmed" : "open"}
      inert={showing.leaving || !isFront ? true : undefined}
      style={stackSlot.style}
      className={cn(
        "mc-notice-stack-card absolute right-[var(--chat-launcher-inset)]",
        CORNER_NOTICE_WIDTH_CLASS,
        isFront
          ? "animate-in fade-in-0 slide-in-from-bottom-2 duration-200 ease-ui-out motion-reduce:animate-none"
          : "animate-in fade-in-0 duration-200 ease-ui-out motion-reduce:animate-none",
        "transition-[opacity,translate] duration-150 ease-ui-in motion-reduce:transition-none",
        showing.leaving && "pointer-events-none translate-y-1 opacity-0",
        launcherVisible ? "above-chat-launcher" : "bottom-[var(--chat-launcher-inset)]",
      )}
    >
      {showing.confirmed ? (
        <CornerNoticeCard
          badge="GitHub"
          badgeTone="success"
          pattern="rays"
          titleId={titleId}
          title={t(($) => $.star_prompt.starred_title)}
          body={t(($) => $.star_prompt.starred_body)}
          closeLabel={t(($) => $.star_prompt.close)}
          closeDisabled={busy}
          onClose={close}
        >
          <div className="mt-3 inline-flex items-center gap-1.5 rounded-md bg-muted/70 px-2 py-0.5 text-caption font-medium text-foreground tabular-nums">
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
        </CornerNoticeCard>
      ) : (
        <CornerNoticeCard
          badge="GitHub"
          badgeTone="brand"
          pattern="rays"
          titleId={titleId}
          title={heading}
          body={
            showing.degraded
              ? t(($) => $.star_prompt.body_fallback)
              : showing.mode === "gh"
                ? t(($) => $.star_prompt.body_direct)
                : t(($) => $.star_prompt.body)
          }
          closeLabel={t(($) => $.star_prompt.close)}
          closeDisabled={busy}
          onClose={close}
          footerActions={
            <>
              <Button
                variant="ghost"
                size="sm"
                disabled={busy}
                onClick={showPermanentDismiss ? () => void dismissForever() : close}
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
                  disabled={busy}
                  onClick={() => void handleDirectStar()}
                >
                  {showing.starring ? (
                    <>
                      <Loader2
                        aria-hidden="true"
                        className="size-3.5 animate-spin motion-reduce:animate-none"
                      />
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
            </>
          }
        />
      )}
    </section>
  );
}
