"use client";

import { useCallback, useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { useQuery } from "@tanstack/react-query";
import { useAuthStore } from "@multica/core/auth";
import {
  confirmLayoutTourDue,
  isLayoutTourDue,
  markLayoutTourSeen,
  useLayoutTourStore,
  type TourAnchor,
} from "@multica/core/layout-tour";
import { createLogger } from "@multica/core/logger";
import { useModalStore } from "@multica/core/modals";
import { resolveV1SidebarProjects, useV1SidebarPrefs } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { useCurrentMember } from "@multica/core/permissions";
import { projectListOptions } from "@multica/core/projects/queries";
import { useSessionPromptStore } from "@multica/core/session-prompt";
import type { Project } from "@multica/core/types";
import { agentListOptions } from "@multica/core/workspace/queries";
import { Columns3, Folder, Inbox, MessageSquare, X, type IconComponent } from "@multica/ui/icons";
import { Button } from "@multica/ui/components/ui/button";
import { CORNER_NOTICE_WIDTH_CLASS, useCornerCardClearance } from "@multica/ui/components/ui/corner-notice";
import { Popover, PopoverContent, PopoverDescription, PopoverTitle } from "@multica/ui/components/ui/popover";
import { useSidebar } from "@multica/ui/components/ui/sidebar";
import { cn } from "@multica/ui/lib/utils";
import { createQuietTypingTracker } from "../common/quiet-moment";
import { useT } from "../i18n";
import { useAppShell } from "../layout/app-shell-context";
import { useNavigation } from "../navigation";

const logger = createLogger("layout-tour");

/** Long enough for the page to settle and for the source survey (700ms) to open first; shorter than the What's new deck. */
export const LAYOUT_TOUR_DELAY_MS = 1200;
export const LAYOUT_TOUR_RETRY_MS = 2000;
const ANCHOR_POLL_MS = 100;
/** How long a page may take to show the anchor before the tip goes to the corner instead. */
export const LAYOUT_TOUR_ANCHOR_WAIT_MS = 4000;

const EMPTY_PROJECTS: Project[] = [];

type Step = "chat" | "inbox" | "create" | "lead" | "board";

/** Where each step points, best place first. */
const STEP_ANCHORS: Record<Step, readonly TourAnchor[]> = {
  chat: ["chat"],
  inbox: ["inbox"],
  create: ["create-project"],
  // The board covers the chat, so point at the way back to it.
  lead: ["lead-chooser", "lead", "conversation"],
  board: ["board"],
};

interface Run {
  step: Step;
  /** The page this step belongs to; leaving it ends the tour. */
  path: string;
  /** The page left behind while `path` is still opening. */
  from?: string;
}

interface Target {
  step: Step;
  /** Null when the page has nothing to point at. */
  anchor: { name: TourAnchor; element: HTMLElement } | null;
}

function findAnchor(names: readonly TourAnchor[]): Target["anchor"] {
  for (const name of names) {
    for (const element of document.querySelectorAll<HTMLElement>(`[data-tour-anchor="${name}"]`)) {
      const rect = element.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0 || rect.right <= 0) continue;
      if (element.closest("[inert]") || getComputedStyle(element).visibility === "hidden") continue;
      return { name, element };
    }
  }
  return null;
}

const VIEWPORT_CORNER = {
  getBoundingClientRect: () => DOMRect.fromRect({ x: window.innerWidth - 16, y: window.innerHeight - 16 }),
};

/**
 * Shows people who knew the old layout where things went, one tip at a time.
 * Starts by itself once per person, on any device; the What's new panel
 * replays it. It never blocks the page, picks an agent, or switches a view.
 */
export function LayoutTour() {
  const v1Enabled = useAppShell()?.v1Enabled ?? false;
  const wsId = useCurrentWorkspace()?.id;
  const { role } = useCurrentMember(wsId ?? "");
  // Guests have no chat. An unknown role waits for the member list.
  if (!v1Enabled || !wsId || !role || role === "guest") return null;
  return <Tour key={wsId} wsId={wsId} />;
}

function Tour({ wsId }: { wsId: string }) {
  const { isCompact } = useSidebar();
  const { pathname, push } = useNavigation();
  const paths = useWorkspacePaths();
  const user = useAuthStore((s) => s.user);
  const userId = user?.id;
  const due = isLayoutTourDue(user);
  const replayRequested = useLayoutTourStore((s) => s.replayRequested);
  const createProjectOpen = useModalStore((s) => s.modal === "create-project");
  const [run, setRun] = useState<Run | null>(null);
  const running = run !== null;

  const { data: projects = EMPTY_PROJECTS, isSuccess: projectsLoaded } = useQuery(projectListOptions(wsId));
  const prefs = useV1SidebarPrefs(wsId, { projects: true });
  const project = useMemo(() => {
    const live = projects.filter((p) => !p.archived_at);
    return (
      live.find((p) => paths.projectDetail(p.id) === pathname) ??
      resolveV1SidebarProjects({ projects: live, activeProjectId: null, userId, prefs }).visible[0]?.project ??
      live[0]
    );
  }, [projects, prefs, paths, pathname, userId]);
  const steps: Step[] = project ? ["chat", "inbox", "lead", "board"] : ["chat", "inbox", "create"];

  const begin = useCallback(() => {
    const session = useSessionPromptStore.getState();
    session.claimCorner("tour");
    // One introduction per visit: release highlights wait for the next one.
    session.markDeckDealt();
    setRun({ step: "chat", path: pathname });
    markLayoutTourSeen().catch((err) => logger.warn("failed to persist the tour marker", err));
  }, [pathname]);
  const beginRef = useRef(begin);
  beginRef.current = begin;

  useEffect(() => {
    useLayoutTourStore.setState({ available: true });
    return () => useLayoutTourStore.setState({ available: false, replayRequested: false });
  }, []);
  useEffect(() => {
    if (!replayRequested) return;
    useLayoutTourStore.getState().takeReplay();
    beginRef.current();
  }, [replayRequested]);

  const ready = due && !running && projectsLoaded && !prefs.projectsLoading;
  useEffect(() => {
    if (!ready) return;
    const typing = createQuietTypingTracker();
    let cancelled = false;
    let timer = window.setTimeout(consider, LAYOUT_TOUR_DELAY_MS);
    function clear() {
      const session = useSessionPromptStore.getState();
      if (session.surveyPending || session.activeDialogs.length > 0 || !typing.isQuiet()) return false;
      // The card needs the corner to itself. Tips only wait for the deck: the
      // other corner cards can stay for days and do not cover the sidebar.
      return isCompact
        ? session.canClaimCorner("tour")
        : session.corner !== "whats-new" && findAnchor(STEP_ANCHORS.chat) !== null;
    }
    async function consider() {
      if (clear()) {
        const stillDue = await confirmLayoutTourDue().catch(() => null);
        if (cancelled || stillDue === false) return;
        if (stillDue && clear()) {
          beginRef.current();
          return;
        }
      }
      timer = window.setTimeout(consider, LAYOUT_TOUR_RETRY_MS);
    }
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
      typing.dispose();
    };
  }, [ready, isCompact]);

  const finish = useCallback(() => setRun(null), []);

  useEffect(() => {
    if (!run) return;
    if (pathname === run.path) {
      if (run.from !== undefined) setRun({ step: run.step, path: run.path });
    } else if (pathname !== run.from) {
      finish();
    }
  }, [run, pathname, finish]);

  // Doing what the tip suggests is the end of it.
  const created = run?.step === "create" && (createProjectOpen || project !== undefined);
  useEffect(() => {
    if (created) finish();
  }, [created, finish]);

  useEffect(() => {
    if (!running) return;
    return () => useSessionPromptStore.getState().releaseCorner("tour");
  }, [running]);

  const next = () => {
    if (!run) return;
    const step = steps[steps.indexOf(run.step) + 1];
    if (!step) return finish();
    if (step !== "lead" || !project) return setRun({ ...run, step });
    const path = paths.projectDetail(project.id);
    setRun({ step, path, from: path === pathname ? undefined : pathname });
    if (path !== pathname) push(path);
  };

  const onProjectPage = project !== undefined && paths.projectDetail(project.id) === pathname;
  return (
    <>
      <TourTip
        step={isCompact ? null : (run?.step ?? null)}
        steps={steps}
        wsId={wsId}
        project={project}
        leavesPage={run?.step === "inbox" && project !== undefined && !onProjectPage}
        onNext={next}
        onSkip={finish}
      />
      {running && isCompact && <TourCard onClose={finish} />}
    </>
  );
}

/** Follows the step's anchor as the page loads, re-renders, or the sidebar collapses. */
function useTarget(step: Step | null): Target | null {
  const [target, setTarget] = useState<Target | null>(null);
  useEffect(() => {
    if (!step) {
      setTarget(null);
      return;
    }
    let missingSince = Date.now();
    const look = () => {
      const anchor = findAnchor(STEP_ANCHORS[step]);
      if (anchor) missingSince = Date.now();
      else if (Date.now() - missingSince < LAYOUT_TOUR_ANCHOR_WAIT_MS) return setTarget(null);
      setTarget((prev) =>
        prev?.step === step && prev.anchor?.element === anchor?.element ? prev : { step, anchor },
      );
    };
    look();
    const timer = window.setInterval(look, ANCHOR_POLL_MS);
    return () => window.clearInterval(timer);
  }, [step]);
  return target;
}

function TourTip({
  step,
  steps,
  wsId,
  project,
  leavesPage,
  onNext,
  onSkip,
}: {
  step: Step | null;
  steps: readonly Step[];
  wsId: string;
  project: Project | undefined;
  leavesPage: boolean;
  onNext: () => void;
  onSkip: () => void;
}) {
  const { t } = useT("layout");
  const target = useTarget(step);
  const open = target !== null && target.step === step;
  const primaryRef = useRef<HTMLButtonElement>(null);

  // The tip fades out with what it said, not with the next step's text.
  const lastRef = useRef<{ target: Target; steps: readonly Step[]; leavesPage: boolean } | null>(null);
  if (open) lastRef.current = { target, steps, leavesPage };
  const shown = lastRef.current;

  const anchor = open ? target.anchor : null;
  useEffect(() => {
    if (!anchor) return;
    anchor.element.scrollIntoView?.({ block: "nearest", inline: "nearest" });
    const root = document.documentElement;
    root.dataset.layoutTour = anchor.name === "chat" ? "chat agents" : anchor.name;
    return () => {
      delete root.dataset.layoutTour;
    };
  }, [anchor]);

  if (!shown) return null;
  const { step: shownStep, anchor: shownAnchor } = shown.target;
  const index = shown.steps.indexOf(shownStep);
  const last = index === shown.steps.length - 1;
  const inSidebar = shownStep !== "lead" && shownStep !== "board";
  const beside = inSidebar || shownAnchor?.name === "lead-chooser";

  return (
    // Controlled without `onOpenChange`: a click elsewhere uses the page and leaves the tip up.
    <Popover open={open}>
      <PopoverContent
        data-slot="layout-tour-tip"
        anchor={shownAnchor?.element ?? VIEWPORT_CORNER}
        side={!shownAnchor ? "top" : beside ? "right" : "bottom"}
        align={shownAnchor ? "start" : "end"}
        sideOffset={shownAnchor?.name === "lead-chooser" ? 22 : 10}
        collisionPadding={12}
        // Never takes focus from the page. After a page change that the tip's
        // own button caused, focus would otherwise be lost with the old page.
        initialFocus={() => (index > 0 && document.activeElement === document.body ? primaryRef.current : false)}
        finalFocus={false}
        onKeyDown={(event) => {
          if (event.key === "Escape") onSkip();
        }}
        className="w-80 gap-0 rounded-xl p-4 [-webkit-app-region:no-drag]"
      >
        <PopoverTitle className="text-body font-semibold">{t(($) => $.layout_tour[shownStep].title)}</PopoverTitle>
        <PopoverDescription className="mt-1 text-label text-pretty">
          <StepBody target={shown.target} wsId={wsId} project={project} />
        </PopoverDescription>
        {last && (
          <p className="mt-3 border-t border-border pt-3 text-caption text-pretty text-muted-foreground">
            {t(($) => $.layout_tour.classic_note)}
          </p>
        )}
        <div className="mt-4 flex items-center gap-1">
          <div
            role="img"
            aria-label={t(($) => $.layout_tour.progress, { current: index + 1, total: shown.steps.length })}
            className="mr-auto flex items-center gap-1"
          >
            {shown.steps.map((s, i) => (
              <span
                key={s}
                className={cn("h-1.5 rounded-full", i === index ? "w-4 bg-foreground" : "w-1.5 bg-muted-foreground/30")}
              />
            ))}
          </div>
          {!last && (
            <Button variant="ghost" size="sm" className="text-muted-foreground" onClick={onSkip}>
              {t(($) => $.layout_tour.skip)}
            </Button>
          )}
          <Button ref={primaryRef} size="sm" onClick={onNext}>
            {last
              ? t(($) => $.layout_tour.done)
              : shown.leavesPage
                ? t(($) => $.layout_tour.go_to_project)
                : t(($) => $.layout_tour.next)}
          </Button>
        </div>
      </PopoverContent>
    </Popover>
  );
}

function StepBody({ target, wsId, project }: { target: Target; wsId: string; project: Project | undefined }) {
  const { t } = useT("layout");
  const { t: tProjects } = useT("projects");
  const { data: agents = [] } = useQuery({ ...agentListOptions(wsId), enabled: target.step === "lead" });
  const { open } = useSidebar();
  const chat = tProjects(($) => $.workbench.conversation);
  if (target.step === "chat") {
    return open ? t(($) => $.layout_tour.chat.body) : t(($) => $.layout_tour.chat.body_collapsed);
  }
  if (target.step === "inbox") {
    return open ? t(($) => $.layout_tour.inbox.body) : t(($) => $.layout_tour.inbox.body_collapsed);
  }
  if (target.step === "board") {
    // The button is named after the layout this person last used.
    const view = target.anchor?.element.textContent?.trim() || tProjects(($) => $.workbench.layouts.board);
    return t(($) => $.layout_tour.board.body, { view, chat });
  }
  if (target.step === "lead") {
    if (target.anchor?.name === "conversation") return t(($) => $.layout_tour.lead.body_on_board, { chat });
    const agent = agents.find((a) => a.id === project?.lead_agent_id)?.name;
    if (target.anchor?.name === "lead" && agent) return t(($) => $.layout_tour.lead.body_chosen, { agent });
  }
  const step = target.step;
  return t(($) => $.layout_tour[step].body);
}

const CARD_ROWS = [
  { id: "chat", icon: MessageSquare },
  { id: "inbox", icon: Inbox },
  { id: "project", icon: Folder },
  { id: "board", icon: Columns3 },
] as const satisfies readonly { id: string; icon: IconComponent }[];

/** Narrow windows hide the sidebar in a drawer, so there is nothing to point at. */
function TourCard({ onClose }: { onClose: () => void }) {
  const { t } = useT("layout");
  const ref = useRef<HTMLElement>(null);
  useCornerCardClearance(ref as RefObject<HTMLElement | null>, true);
  return (
    <section
      ref={ref}
      data-slot="layout-tour-card"
      aria-label={t(($) => $.layout_tour.card.title)}
      onKeyDown={(event) => {
        if (event.key === "Escape") onClose();
      }}
      className={cn(
        "mc-notice-card absolute right-[var(--chat-launcher-inset)] bottom-[var(--chat-launcher-inset)] z-50 max-h-[calc(100%-2*var(--chat-launcher-inset))] overflow-y-auto p-5 pb-4",
        "animate-in fade-in-0 slide-in-from-bottom-3 duration-200 ease-ui-out motion-reduce:animate-none",
        CORNER_NOTICE_WIDTH_CLASS,
      )}
    >
      <Button
        variant="ghost"
        size="icon-xs"
        aria-label={t(($) => $.layout_tour.card.close)}
        onClick={onClose}
        className="absolute top-3.5 right-3.5 text-muted-foreground"
      >
        <X />
      </Button>
      <h2 className="pr-8 text-body-lg font-semibold">{t(($) => $.layout_tour.card.title)}</h2>
      <ul className="mt-3 flex flex-col gap-3">
        {CARD_ROWS.map(({ id, icon: Icon }) => (
          <li key={id} className="flex gap-3">
            <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-muted-foreground" />
            <div className="min-w-0 text-label">
              <h3 className="font-medium">{t(($) => $.layout_tour.card[id].title)}</h3>
              <p className="text-muted-foreground">{t(($) => $.layout_tour.card[id].body)}</p>
            </div>
          </li>
        ))}
      </ul>
      <p className="mt-3 border-t border-border pt-3 text-caption text-pretty text-muted-foreground">
        {t(($) => $.layout_tour.classic_note)}
      </p>
      <div className="mt-3 flex justify-end">
        <Button size="sm" onClick={onClose}>
          {t(($) => $.layout_tour.done)}
        </Button>
      </div>
    </section>
  );
}
