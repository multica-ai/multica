"use client";

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ComponentProps,
  type CSSProperties,
} from "react";
import { prefersReducedMotion } from "@multica/core/appearance";
import { useModalStore } from "@multica/core/modals";
import { paths, useCurrentWorkspace } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import {
  isStandaloneNewProjectWorkspace,
  useProjectsFeatureIntroSeen,
} from "@multica/core/projects/feature-intro-store";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { MemberRole } from "@multica/core/types";
import { MulticaIcon } from "@multica/ui/components/common/multica-icon";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  ArrowRight,
  ArrowUp,
  Circle,
  CircleCheck,
  CircleDot,
  ListChecks,
  Lock,
  MessageSquare,
  Plus,
  XIcon,
  type IconComponent,
} from "@multica/ui/icons";
import { createQuietTypingTracker } from "../../common/quiet-moment";
import { useDialogReturnFocus } from "../../common/use-dialog-return-focus";
import { useT } from "../../i18n";
import { useOptionalNavigation } from "../../navigation/context";

export const PROJECTS_FEATURE_INTRO_DIALOG_ID = "projects-feature-intro";
/** Short settle after initial paint so sibling gates (e.g. SourceBackfillModal) register first. */
export const PROJECTS_FEATURE_INTRO_DELAY_MS = 150;
export const PROJECTS_FEATURE_INTRO_RETRY_MS = 500;
/**
 * Safety fallback if Base UI's `onOpenChangeComplete(false)` never fires after
 * the 100ms exit transition (e.g., degraded animation environments).
 */
export const PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS = 220;

export type ProjectsFeatureIntroPrimaryAction = "explore" | "create" | null;

function normalizeRoutePath(value: string): string {
  const withoutQueryOrHash = value.split(/[?#]/, 1)[0] ?? "";
  let decoded = withoutQueryOrHash;
  try {
    decoded = decodeURIComponent(withoutQueryOrHash);
  } catch {
    // Keep raw path when malformed percent-encoding appears.
  }
  const trimmed = decoded.replace(/\/+$/, "");
  return trimmed || "/";
}

/**
 * Matches only the workspace's Projects list route (ignoring query parameters,
 * hash fragments, and trailing slashes) — never project detail pages or
 * another workspace's Projects list.
 */
export function isProjectsListPath(
  pathname: string | null | undefined,
  projectsPath: string,
): boolean {
  if (!pathname || !projectsPath) return false;
  return normalizeRoutePath(pathname) === normalizeRoutePath(projectsPath);
}

/** Mirrors existing project creation access: owners, admins, and members. */
export function canCreateProjectRole(role: MemberRole | null): boolean {
  return role === "owner" || role === "admin" || role === "member";
}

const PREVIEW_AGENT_NAME = "Nova";
const PREVIEW_DONE_COUNT = 1;
const PREVIEW_TOTAL_COUNT = 3;

/**
 * Approved 01 Flat pure-blue preview backdrop (#5482FF), distinct from the
 * `variant="brand"` confirmation button below in both light and dark modes.
 */
const PREVIEW_CANVAS_STYLE: CSSProperties = {
  backgroundColor: "#5482FF",
};

/**
 * Light-surface status & progress tokens scoped strictly to the static white
 * preview cards inside the pure-blue banner so status glyphs stay legible and
 * faithful to the flat mockup in both light and dark modes.
 */
const PREVIEW_CARD_TOKENS = {
  "--info": "oklch(0.52 0.2 256)",
  "--warning": "oklch(0.7 0.18 70)",
  "--brand": "oklch(0.56 0.195 256.4)",
} as CSSProperties;

interface ProjectsFeatureIntroModalProps {
  /** Suppresses opening while a full-window overlay (e.g. Desktop onboarding) covers the workspace. */
  suppressed?: boolean;
}

/**
 * One-time introduction to the Projects workbench in the classic layout.
 *
 * Shows once per member (per browser/Desktop profile) when entering a
 * workspace with `new_project=true` and `multica_v1=false`. Never opens for
 * guests, against a server without the workbench, or when `multica_v1` is on
 * (which keeps the existing 1.0 layout tour). Coordinates with `useSessionPromptStore` and
 * `useModalStore` so two dialogs never stack.
 */
export function ProjectsFeatureIntroModal({
  suppressed = false,
}: ProjectsFeatureIntroModalProps = {}) {
  const workspace = useCurrentWorkspace();
  const wsId = workspace?.id ?? "";
  const wsSlug = workspace?.slug ?? "";
  const standaloneNewProject = isStandaloneNewProjectWorkspace(workspace);
  const { role, isLoading: memberLoading } = useCurrentMember(wsId);
  const { userId, seen, markSeen } = useProjectsFeatureIntroSeen();
  const navigation = useOptionalNavigation();

  const surveyPending = useSessionPromptStore((s) => s.surveyPending);
  const otherSessionDialogOpen = useSessionPromptStore((s) =>
    s.activeDialogs.some((id) => id !== PROJECTS_FEATURE_INTRO_DIALOG_ID),
  );
  const modalOpen = useModalStore((s) => s.modal !== null);

  const eligible =
    !suppressed &&
    standaloneNewProject &&
    Boolean(wsId) &&
    Boolean(userId) &&
    !memberLoading &&
    role !== null &&
    role !== "guest" &&
    !seen;

  const blocked = surveyPending || otherSessionDialogOpen || modalOpen;

  const projectsPath = wsSlug ? paths.workspace(wsSlug).projects() : "";
  const onProjectsListPage = isProjectsListPath(
    navigation?.pathname,
    projectsPath,
  );
  const canCreateProject = canCreateProjectRole(role);
  const livePrimaryAction: ProjectsFeatureIntroPrimaryAction = onProjectsListPage
    ? canCreateProject
      ? "create"
      : null
    : projectsPath && navigation
      ? "explore"
      : null;

  // Bind open state to the exact workspace + user it opened for so switching
  // accounts or workspaces immediately closes and re-evaluates cleanly.
  const sessionKey = wsId && userId ? `${wsId}:${userId}` : null;
  const [openForSessionKey, setOpenForSessionKey] = useState<string | null>(
    null,
  );
  const open =
    eligible && sessionKey !== null && openForSessionKey === sessionKey;

  // Freeze the displayed action while the dialog runs its 100ms exit transition
  // so navigating to `/projects` never swaps the CTA label mid-fade.
  const lastOpenPrimaryActionRef =
    useRef<ProjectsFeatureIntroPrimaryAction>(livePrimaryAction);
  if (open) {
    lastOpenPrimaryActionRef.current = livePrimaryAction;
  }
  const displayedPrimaryAction = open
    ? livePrimaryAction
    : lastOpenPrimaryActionRef.current;

  const suppressReturnFocusRef = useRef(false);
  const prevOpenRef = useRef(false);
  if (open && !prevOpenRef.current) {
    suppressReturnFocusRef.current = false;
  }
  prevOpenRef.current = open;

  const pendingCreateWorkspaceIdRef = useRef<string | null>(null);
  const handoffFallbackTimerRef = useRef<number | undefined>(undefined);
  const [handoffPending, setHandoffPending] = useState(false);

  const latestRef = useRef({ wsId, canCreateProject });
  latestRef.current = { wsId, canCreateProject };

  const clearPendingCreateHandoff = useCallback(() => {
    if (handoffFallbackTimerRef.current !== undefined) {
      window.clearTimeout(handoffFallbackTimerRef.current);
      handoffFallbackTimerRef.current = undefined;
    }
    pendingCreateWorkspaceIdRef.current = null;
    setHandoffPending(false);
  }, []);

  const flushPendingCreateHandoff = useCallback(() => {
    const targetWsId = pendingCreateWorkspaceIdRef.current;
    if (!targetWsId) return;
    clearPendingCreateHandoff();
    const latest = latestRef.current;
    if (
      latest.wsId !== targetWsId ||
      !latest.canCreateProject ||
      useModalStore.getState().modal !== null
    ) {
      return;
    }
    useModalStore.getState().open("create-project");
  }, [clearPendingCreateHandoff]);

  useEffect(() => {
    if (
      pendingCreateWorkspaceIdRef.current !== null &&
      pendingCreateWorkspaceIdRef.current !== wsId
    ) {
      clearPendingCreateHandoff();
    }
  }, [wsId, clearPendingCreateHandoff]);

  useEffect(() => clearPendingCreateHandoff, [clearPendingCreateHandoff]);

  const finalFocus = useDialogReturnFocus(open, {
    suppress: () =>
      suppressReturnFocusRef.current ||
      pendingCreateWorkspaceIdRef.current !== null ||
      useModalStore.getState().modal !== null,
  });

  useEffect(() => {
    if (!eligible || !sessionKey) {
      setOpenForSessionKey(null);
      return;
    }
    if (open) return;
    if (blocked) return;

    let cancelled = false;
    let timer: number | undefined;
    const typing = createQuietTypingTracker();

    const consider = () => {
      if (cancelled) return;
      const session = useSessionPromptStore.getState();
      const hasOtherSessionDialog = session.activeDialogs.some(
        (id) => id !== PROJECTS_FEATURE_INTRO_DIALOG_ID,
      );
      const stillBlocked =
        session.surveyPending ||
        hasOtherSessionDialog ||
        useModalStore.getState().modal !== null ||
        !typing.isQuiet();
      if (stillBlocked) {
        const waitMs = Math.max(
          typing.msUntilQuiet(),
          PROJECTS_FEATURE_INTRO_RETRY_MS,
        );
        timer = window.setTimeout(consider, waitMs);
        return;
      }
      setOpenForSessionKey(sessionKey);
    };

    const delay = prefersReducedMotion() ? 0 : PROJECTS_FEATURE_INTRO_DELAY_MS;
    timer = window.setTimeout(consider, delay);

    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      typing.dispose();
    };
  }, [eligible, blocked, open, sessionKey]);

  useEffect(() => {
    useSessionPromptStore
      .getState()
      .setDialogOpen(PROJECTS_FEATURE_INTRO_DIALOG_ID, open || handoffPending);
  }, [open, handoffPending]);

  useEffect(
    () => () => {
      useSessionPromptStore
        .getState()
        .setDialogOpen(PROJECTS_FEATURE_INTRO_DIALOG_ID, false);
    },
    [],
  );

  const handleDismiss = useCallback(() => {
    clearPendingCreateHandoff();
    markSeen();
    setOpenForSessionKey(null);
  }, [clearPendingCreateHandoff, markSeen]);

  const handlePrimaryAction = useCallback(() => {
    if (!open) return;
    if (livePrimaryAction === "create") {
      if (
        pendingCreateWorkspaceIdRef.current !== null ||
        !wsId ||
        !canCreateProject
      ) {
        return;
      }
      suppressReturnFocusRef.current = true;
      markSeen();
      pendingCreateWorkspaceIdRef.current = wsId;
      setHandoffPending(true);
      setOpenForSessionKey(null);
      handoffFallbackTimerRef.current = window.setTimeout(
        flushPendingCreateHandoff,
        PROJECTS_FEATURE_INTRO_HANDOFF_FALLBACK_MS,
      );
      return;
    }
    if (livePrimaryAction === "explore") {
      suppressReturnFocusRef.current = true;
      markSeen();
      setOpenForSessionKey(null);
      if (projectsPath && navigation) {
        navigation.push(projectsPath);
      }
      return;
    }
    handleDismiss();
  }, [
    canCreateProject,
    flushPendingCreateHandoff,
    handleDismiss,
    livePrimaryAction,
    markSeen,
    navigation,
    open,
    projectsPath,
    wsId,
  ]);

  const handleOpenChangeComplete = useCallback(
    (nextOpen: boolean) => {
      if (!nextOpen) {
        flushPendingCreateHandoff();
      }
    },
    [flushPendingCreateHandoff],
  );

  // Keep Dialog mounted across open/close transitions so Base UI runs its
  // enter and exit animations instead of cutting in/out in a single frame.
  return (
    <ProjectsFeatureIntroDialog
      open={open}
      primaryAction={displayedPrimaryAction}
      onPrimaryAction={handlePrimaryAction}
      onDismiss={handleDismiss}
      onOpenChangeComplete={handleOpenChangeComplete}
      finalFocus={finalFocus}
      holdBackdrop={handoffPending}
    />
  );
}

interface HighlightItem {
  id: string;
  icon: IconComponent;
  title: string;
  body: string;
}

export function ProjectsFeatureIntroDialog({
  open,
  primaryAction = "explore",
  onPrimaryAction,
  onDismiss,
  onOpenChangeComplete,
  finalFocus,
  holdBackdrop = false,
}: {
  open: boolean;
  primaryAction?: ProjectsFeatureIntroPrimaryAction;
  onPrimaryAction?: () => void;
  onDismiss: () => void;
  onOpenChangeComplete?: (open: boolean) => void;
  finalFocus?: ComponentProps<typeof DialogContent>["finalFocus"];
  /**
   * Keep the backdrop opaque while the card exits. The next dialog mounts with
   * its backdrop already opaque, so fading this one would flash the page.
   */
  holdBackdrop?: boolean;
}) {
  const { t } = useT("projects");
  const dialogRef = useRef<HTMLDivElement>(null);

  const highlights: HighlightItem[] = [
    {
      id: "start",
      icon: MessageSquare,
      title: t(($) => $.feature_intro.highlights.start_title),
      body: t(($) => $.feature_intro.highlights.start_body),
    },
    {
      id: "delegate",
      icon: ListChecks,
      title: t(($) => $.feature_intro.highlights.delegate_title),
      body: t(($) => $.feature_intro.highlights.delegate_body),
    },
    {
      id: "private",
      icon: Lock,
      title: t(($) => $.feature_intro.highlights.private_title),
      body: t(($) => $.feature_intro.highlights.private_body),
    },
  ];

  const previewIssues = [
    {
      id: "done",
      icon: CircleCheck,
      iconClassName: "text-info",
      title: t(($) => $.feature_intro.preview.issue_1),
      avatar: "🐼",
    },
    {
      id: "in-progress",
      icon: CircleDot,
      iconClassName: "text-warning",
      title: t(($) => $.feature_intro.preview.issue_2),
      avatar: "🐳",
    },
    {
      id: "todo",
      icon: Circle,
      iconClassName: "text-multica-ink/35",
      title: t(($) => $.feature_intro.preview.issue_3),
      avatar: "🐧",
    },
  ];

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) onDismiss();
      }}
      onOpenChangeComplete={onOpenChangeComplete}
    >
      <DialogContent
        ref={dialogRef}
        initialFocus={dialogRef}
        finalFocus={finalFocus}
        data-slot={PROJECTS_FEATURE_INTRO_DIALOG_ID}
        showCloseButton={false}
        overlayClassName={
          holdBackdrop ? "data-ending-style:opacity-100" : undefined
        }
        className="flex max-h-[calc(100%-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-[540px]"
      >
        {/* Pinned header: brand icon + title + update tag + close button */}
        <div className="flex shrink-0 items-center justify-between gap-3 px-5 py-4">
          <div className="flex min-w-0 items-center gap-2">
            <MulticaIcon size={24} className="shrink-0" />
            <DialogTitle className="flex min-w-0 flex-wrap items-baseline gap-x-2 gap-y-0.5 text-title-sm font-semibold leading-tight text-foreground">
              <span className="text-balance">
                {t(($) => $.feature_intro.title)}
              </span>
              <span className="text-label font-normal text-muted-foreground">
                {t(($) => $.feature_intro.badge)}
              </span>
            </DialogTitle>
          </div>
          <DialogClose
            render={
              <Button
                variant="ghost"
                size="icon-sm"
                aria-label={t(($) => $.feature_intro.close)}
                className="-mr-1 shrink-0 text-muted-foreground hover:text-foreground"
              />
            }
          >
            <XIcon className="size-4" />
          </DialogClose>
        </div>

        <DialogDescription className="sr-only">
          {t(($) => $.feature_intro.sr_description)}
        </DialogDescription>

        {/* Scrollable body so header and footer CTAs stay reachable on short viewports */}
        <div className="min-h-0 flex-1 overflow-y-auto px-5">
          {/* Pure-blue flat preview canvas (01 Flat) */}
          <div
            aria-hidden="true"
            data-slot="projects-feature-intro-preview"
            className="@container rounded-xl p-5 sm:p-6"
            style={PREVIEW_CANVAS_STYLE}
          >
            <div
              className="grid grid-cols-1 gap-3 @[380px]:grid-cols-[minmax(0,11fr)_minmax(0,9fr)]"
              style={PREVIEW_CARD_TOKENS}
            >
              {/* Left preview card: Private chat with Lead Agent */}
              <div className="flex flex-col rounded-lg bg-multica-paper text-multica-ink shadow-surface">
                <div className="flex items-center justify-between gap-2 border-b border-multica-ink/8 px-3 py-2">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <MessageSquare className="size-3.5 shrink-0 text-multica-ink/80" />
                    <span className="truncate text-caption font-semibold text-multica-ink">
                      {t(($) => $.feature_intro.preview.chat_title)}
                    </span>
                  </span>
                  <Lock className="size-3 shrink-0 text-multica-ink/45" />
                </div>
                <div className="flex flex-1 flex-col gap-3 px-3 pt-3 pb-2">
                  <div className="max-w-[90%] self-end rounded-lg bg-multica-ink/6 px-2.5 py-1.5 text-caption leading-snug text-multica-ink text-pretty">
                    {t(($) => $.feature_intro.preview.user_message)}
                  </div>
                  <div className="space-y-1">
                    <div className="flex items-center gap-1.5">
                      <span className="text-body leading-none">🦊</span>
                      <span className="text-caption font-semibold text-multica-ink">
                        {PREVIEW_AGENT_NAME}
                      </span>
                    </div>
                    <p className="text-caption leading-relaxed text-multica-ink/80 text-pretty">
                      {t(($) => $.feature_intro.preview.agent_reply)}
                    </p>
                  </div>
                </div>
                <div className="flex items-center justify-between px-3 pt-1 pb-3">
                  <Plus className="size-3.5 text-multica-ink/45" />
                  <span className="inline-flex size-5 items-center justify-center rounded-full bg-multica-ink/20 text-multica-paper">
                    <ArrowUp className="size-3" />
                  </span>
                </div>
              </div>

              {/* Right preview card: Shared project issues & progress */}
              <div className="flex flex-col rounded-lg bg-multica-paper text-multica-ink shadow-surface">
                <div className="flex items-center justify-between gap-2 border-b border-multica-ink/8 px-3 py-2">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <CircleCheck className="size-3.5 shrink-0 text-multica-ink/80" />
                    <span className="truncate text-caption font-semibold text-multica-ink">
                      {t(($) => $.feature_intro.preview.issues_title)}
                    </span>
                    <span className="text-caption text-multica-ink/45 tabular-nums">
                      {PREVIEW_TOTAL_COUNT}
                    </span>
                  </span>
                  <Plus className="size-3.5 shrink-0 text-multica-ink/55" />
                </div>
                <ul className="flex flex-1 flex-col justify-between gap-3 px-3 py-4">
                  {previewIssues.map((issue) => {
                    const StatusGlyph = issue.icon;
                    return (
                      <li
                        key={issue.id}
                        className="flex min-w-0 items-center gap-2"
                      >
                        <StatusGlyph
                          className={`size-4 shrink-0 ${issue.iconClassName}`}
                        />
                        <span className="min-w-0 flex-1 truncate text-caption text-multica-ink">
                          {issue.title}
                        </span>
                        <span className="shrink-0 text-body leading-none">
                          {issue.avatar}
                        </span>
                      </li>
                    );
                  })}
                </ul>
                <div className="flex items-center gap-2 px-3 pt-1 pb-3">
                  <div className="h-1 min-w-0 flex-1 overflow-hidden rounded-full bg-multica-ink/8">
                    <div className="h-full w-1/3 rounded-full bg-brand" />
                  </div>
                  <span className="shrink-0 text-micro text-multica-ink/50 tabular-nums">
                    {`${PREVIEW_DONE_COUNT} / ${PREVIEW_TOTAL_COUNT}`}
                  </span>
                </div>
              </div>
            </div>
          </div>

          {/* Three feature highlights */}
          <ul className="mt-5 space-y-4 pb-1">
            {highlights.map(({ id, icon: Icon, title, body }) => (
              <li key={id} className="flex items-start gap-3">
                <Icon
                  aria-hidden="true"
                  className="mt-0.5 size-4 shrink-0 text-foreground"
                />
                <div className="min-w-0">
                  <p className="text-body font-semibold text-foreground text-balance">
                    {title}
                  </p>
                  <p className="mt-0.5 text-label text-muted-foreground text-pretty">
                    {body}
                  </p>
                </div>
              </li>
            ))}
          </ul>
        </div>

        {/* Pinned footer: primary action + centered secondary dismiss */}
        {primaryAction ? (
          <div className="flex shrink-0 flex-col items-center gap-1.5 px-5 pt-4 pb-4">
            <Button
              variant="brand"
              size="lg"
              className="h-10 w-full text-body font-medium"
              onClick={onPrimaryAction}
            >
              <span className="truncate">
                {primaryAction === "create"
                  ? t(($) => $.feature_intro.create_cta)
                  : t(($) => $.feature_intro.explore_cta)}
              </span>
              <ArrowRight
                aria-hidden="true"
                data-icon="inline-end"
                className="size-4 shrink-0"
              />
            </Button>
            <Button
              variant="ghost"
              size="sm"
              className="h-8 px-3 text-label font-normal text-muted-foreground hover:bg-transparent hover:text-foreground active:bg-transparent dark:hover:bg-transparent dark:active:bg-transparent"
              onClick={onDismiss}
            >
              {t(($) => $.feature_intro.later)}
            </Button>
          </div>
        ) : (
          <div className="shrink-0 px-5 pt-4 pb-5">
            <Button
              variant="brand"
              size="lg"
              className="h-10 w-full text-body font-medium"
              onClick={onDismiss}
            >
              {t(($) => $.feature_intro.confirm)}
            </Button>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}
