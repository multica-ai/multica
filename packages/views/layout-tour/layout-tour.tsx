"use client";

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from "react";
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
import {
  BarChart3,
  Columns3,
  Gauge,
  Inbox,
  MessageSquare,
  Monitor,
  PanelLeft,
  Settings,
  SquarePen,
  Users,
  X,
  type IconComponent,
} from "@multica/ui/icons";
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
const useIsomorphicLayoutEffect = typeof window !== "undefined" ? useLayoutEffect : useEffect;

/** Long enough for the page to settle and for the source survey (700ms) to open first; shorter than the What's new deck. */
export const LAYOUT_TOUR_DELAY_MS = 1200;
export const LAYOUT_TOUR_RETRY_MS = 2000;
const ANCHOR_POLL_MS = 100;
/** How long a page may take to show the anchor before the tip goes to the corner instead. */
export const LAYOUT_TOUR_ANCHOR_WAIT_MS = 4000;

const EMPTY_PROJECTS: Project[] = [];

type Step = "top" | "dock" | "create" | "lead" | "board";

/** Where each step points, best place first. */
const STEP_ANCHORS: Record<Step, readonly TourAnchor[]> = {
  top: ["inbox", "chat"],
  dock: ["agents"],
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
  /** True when the optional runtime quota icon is rendered inside the bottom dock. */
  hasQuota: boolean;
}

interface LegendRow {
  id: string;
  icon: IconComponent;
  name: string;
  desc: string;
}

function findAnchor(names: readonly TourAnchor[]): Target["anchor"] {
  for (const name of names) {
    for (const element of document.querySelectorAll<HTMLElement>(`[data-tour-anchor="${name}"]`)) {
      if (element.closest("[inert]") || getComputedStyle(element).visibility === "hidden") continue;
      const rect = element.getBoundingClientRect();
      if (rect.width === 0 || rect.height === 0) continue;
      // Expanded sidebar content slides horizontally from -100% while already
      // non-inert; keep it matchable on frame 0 so the tip never drops out.
      if (rect.right <= 0 && !element.closest('[data-slot="v1-sidebar"]')) continue;
      return { name, element };
    }
  }
  return null;
}

function hasVisibleQuota(anchor: Target["anchor"]): boolean {
  if (!anchor) return false;
  return anchor.element.querySelector('[data-slot="runtime-quota-trigger"]') !== null;
}

function resolvePopoverAnchor(element: HTMLElement) {
  const sidebar = element.closest<HTMLElement>('[data-slot="v1-sidebar"]');
  if (!sidebar) return element;
  return {
    getBoundingClientRect() {
      const s = sidebar.getBoundingClientRect();
      const e = element.getBoundingClientRect();
      // The outer sidebar snaps to its target width immediately while its inner
      // column slides horizontally. Pin X to the sidebar edge and Y to the item
      // so the tip lands in its final spot on frame 0 without sliding or flashing.
      const right = Math.max(s.left, s.right - 8);
      return DOMRect.fromRect({
        x: s.left,
        y: e.top,
        width: Math.max(0, right - s.left),
        height: e.height,
      });
    },
  };
}

function highlightFor(step: Step, anchor: TourAnchor): string {
  return step === "top" ? "new-issue inbox chat" : anchor;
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
  const steps: Step[] = project ? ["top", "dock", "lead", "board"] : ["top", "dock", "create"];

  const begin = useCallback(() => {
    const session = useSessionPromptStore.getState();
    session.claimCorner("tour");
    // One introduction per visit: release highlights wait for the next one.
    session.markDeckDealt();
    setRun({ step: "top", path: pathname });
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
        : session.corner !== "whats-new" && findAnchor(STEP_ANCHORS.top) !== null;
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
        step={isCompact || run?.from !== undefined ? null : (run?.step ?? null)}
        steps={steps}
        wsId={wsId}
        project={project}
        leavesPage={run?.step === "dock" && project !== undefined && !onProjectPage}
        onNext={next}
        onSkip={finish}
      />
      {running && isCompact && <TourCard onClose={finish} />}
    </>
  );
}

/** Follows the step's anchor as the page loads, re-renders, or the sidebar collapses. */
function useTarget(step: Step | null, sidebarOpen: boolean): Target | null {
  const [target, setTarget] = useState<Target | null>(null);
  useIsomorphicLayoutEffect(() => {
    if (!step) {
      setTarget(null);
      return;
    }
    let missingSince = Date.now();
    const look = () => {
      const anchor = findAnchor(STEP_ANCHORS[step]);
      if (anchor) missingSince = Date.now();
      else if (Date.now() - missingSince < LAYOUT_TOUR_ANCHOR_WAIT_MS) return setTarget(null);
      const hasQuota = step === "dock" && hasVisibleQuota(anchor);
      setTarget((prev) =>
        prev?.step === step && prev.anchor?.element === anchor?.element && prev.hasQuota === hasQuota
          ? prev
          : { step, anchor, hasQuota },
      );
    };
    look();
    const timer = window.setInterval(look, ANCHOR_POLL_MS);
    return () => window.clearInterval(timer);
  }, [step, sidebarOpen]);
  return target;
}

function TourLegend({ rows, className }: { rows: readonly LegendRow[]; className?: string }) {
  return (
    <dl
      className={cn(
        "grid grid-cols-[16px_auto_minmax(0,1fr)] items-baseline gap-x-2.5 gap-y-2.5 text-label",
        className,
      )}
    >
      {rows.map(({ id, icon: Icon, name, desc }) => (
        <div key={id} className="contents">
          <Icon aria-hidden="true" className="size-4 self-start translate-y-px text-muted-foreground" />
          <dt className="font-medium whitespace-nowrap text-foreground">{name}</dt>
          <dd className="text-pretty text-muted-foreground">{desc}</dd>
        </div>
      ))}
    </dl>
  );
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
  const { t: tProjects } = useT("projects");
  const { t: tRuntimes } = useT("runtimes");
  const { open: sidebarOpen } = useSidebar();
  const target = useTarget(step, sidebarOpen);
  const open = target !== null && target.step === step;
  const primaryRef = useRef<HTMLButtonElement>(null);

  const { data: agents = [] } = useQuery({ ...agentListOptions(wsId), enabled: step === "lead" });

  // The tip fades out with what it said, not with the next step's text.
  const lastRef = useRef<{ target: Target; steps: readonly Step[]; leavesPage: boolean; sidebarOpen: boolean } | null>(
    null,
  );
  if (open) lastRef.current = { target, steps, leavesPage, sidebarOpen };
  const shown = lastRef.current;

  const anchor = open ? target.anchor : null;
  useIsomorphicLayoutEffect(() => {
    if (!anchor || !step) return;
    if (step === "create") anchor.element.scrollIntoView?.({ block: "nearest" });
    const root = document.documentElement;
    root.dataset.layoutTour = highlightFor(step, anchor.name);
    return () => {
      delete root.dataset.layoutTour;
    };
  }, [step, anchor]);

  const popoverAnchor = useMemo(
    () => (shown?.target.anchor ? resolvePopoverAnchor(shown.target.anchor.element) : VIEWPORT_CORNER),
    [shown?.target.anchor],
  );

  if (!shown) return null;
  const { step: shownStep, anchor: shownAnchor, hasQuota } = shown.target;
  const index = shown.steps.indexOf(shownStep);
  const last = index === shown.steps.length - 1;
  const inSidebar = shownStep !== "lead" && shownStep !== "board";
  const chooser = shownAnchor?.name === "lead-chooser";
  const beside = inSidebar || chooser;

  const chatLabel = tProjects(($) => $.workbench.conversation);
  const boardView = shownAnchor?.element.textContent?.trim() || tProjects(($) => $.workbench.layouts.board);
  const leadAgentName = agents.find((a) => a.id === project?.lead_agent_id)?.name;

  let title: string;
  let legendRows: LegendRow[] | null = null;
  let bodyText: string | null = null;

  if (shownStep === "top") {
    title = t(($) => $.layout_tour.top.title);
    const newIssueRow: LegendRow = {
      id: "new-issue",
      icon: SquarePen,
      name: t(($) => $.sidebar.new_issue),
      desc: shown.sidebarOpen
        ? t(($) => $.layout_tour.top.new_issue)
        : t(($) => $.layout_tour.top.new_issue_collapsed),
    };
    const inboxRow: LegendRow = {
      id: "inbox",
      icon: Inbox,
      name: t(($) => $.nav.inbox),
      desc: t(($) => $.layout_tour.top.inbox),
    };
    const chatRow: LegendRow = {
      id: "chat",
      icon: MessageSquare,
      name: t(($) => $.nav.chat),
      desc: t(($) => $.layout_tour.top.chat),
    };
    legendRows = shown.sidebarOpen ? [newIssueRow, inboxRow, chatRow] : [inboxRow, chatRow, newIssueRow];
  } else if (shownStep === "dock") {
    title = t(($) => $.layout_tour.dock.title);
    legendRows = [
      { id: "agents", icon: Users, name: t(($) => $.nav.agents_and_squads), desc: t(($) => $.layout_tour.dock.agents) },
      { id: "runtimes", icon: Monitor, name: t(($) => $.nav.runtimes), desc: t(($) => $.layout_tour.dock.runtimes) },
      { id: "usage", icon: BarChart3, name: t(($) => $.nav.usage), desc: t(($) => $.layout_tour.dock.usage) },
      ...(hasQuota
        ? [
            {
              id: "quota",
              icon: Gauge,
              name: tRuntimes(($) => $.rate_limits.rail_trigger),
              desc: t(($) => $.layout_tour.dock.quota),
            },
          ]
        : []),
      { id: "settings", icon: Settings, name: t(($) => $.nav.settings), desc: t(($) => $.layout_tour.dock.settings) },
    ];
  } else if (shownStep === "lead") {
    if (shownAnchor?.name === "conversation") {
      title = t(($) => $.layout_tour.lead.title_on_board);
      bodyText = t(($) => $.layout_tour.lead.body_on_board, { chat: chatLabel });
    } else if (shownAnchor?.name === "lead" && leadAgentName) {
      title = t(($) => $.layout_tour.lead.title_chosen, { agent: leadAgentName });
      bodyText = t(($) => $.layout_tour.lead.body_chosen);
    } else {
      title = t(($) => $.layout_tour.lead.title);
      bodyText = t(($) => $.layout_tour.lead.body);
    }
  } else if (shownStep === "board") {
    title = t(($) => $.layout_tour.board.title, { view: boardView });
    bodyText = t(($) => $.layout_tour.board.body, { chat: chatLabel });
  } else {
    title = t(($) => $.layout_tour.create.title);
    bodyText = t(($) => $.layout_tour.create.body);
  }

  return (
    // Controlled without `onOpenChange`: a click elsewhere uses the page and leaves the tip up.
    // Keyed by step and sidebar state so switching anchor never paints at the previous position.
    <Popover key={`${shownStep}:${shown.sidebarOpen ? "open" : "rail"}`} open={open}>
      <PopoverContent
        data-slot="layout-tour-tip"
        anchor={popoverAnchor}
        side={!shownAnchor ? "top" : beside ? "right" : "bottom"}
        align={!shownAnchor || shownStep === "dock" ? "end" : "start"}
        sideOffset={chooser ? 22 : 14}
        collisionPadding={12}
        // Never takes focus from the page. After a page change that the tip's
        // own button caused, focus would otherwise be lost with the old page.
        initialFocus={() => (index > 0 && document.activeElement === document.body ? primaryRef.current : false)}
        finalFocus={false}
        onKeyDown={(event) => {
          if (event.key === "Escape") onSkip();
        }}
        className="w-[min(340px,calc(100vw-24px))] gap-0 rounded-xl p-4 [-webkit-app-region:no-drag]"
      >
        <PopoverTitle className="text-body font-semibold">{title}</PopoverTitle>
        {legendRows ? (
          <TourLegend rows={legendRows} className="mt-3" />
        ) : (
          <PopoverDescription className="mt-1 text-label text-pretty">{bodyText}</PopoverDescription>
        )}
        {shownStep === "dock" && (
          <p className="mt-3.5 text-caption text-pretty text-muted-foreground">
            {t(($) => $.layout_tour.classic_note)}
          </p>
        )}
        <div className="mt-4 flex items-center gap-1">
          <span className="mr-auto text-caption tabular-nums text-muted-foreground">
            <span className="sr-only">
              {t(($) => $.layout_tour.progress, { current: index + 1, total: shown.steps.length })}
            </span>
            <span aria-hidden="true">
              {index + 1} / {shown.steps.length}
            </span>
          </span>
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

/** Narrow windows hide the sidebar in a drawer, so there is nothing to point at. */
function TourCard({ onClose }: { onClose: () => void }) {
  const { t } = useT("layout");
  const { t: tProjects } = useT("projects");
  const ref = useRef<HTMLElement>(null);
  useCornerCardClearance(ref as RefObject<HTMLElement | null>, true);
  const [openBefore = "", openAfter = ""] = t(($) => $.layout_tour.card.open_sidebar, { icon: "\u0000" }).split(
    "\u0000",
  );
  const rows: LegendRow[] = [
    { id: "new-issue", icon: SquarePen, name: t(($) => $.sidebar.new_issue), desc: t(($) => $.layout_tour.card.new_issue) },
    { id: "inbox", icon: Inbox, name: t(($) => $.nav.inbox), desc: t(($) => $.layout_tour.card.inbox) },
    { id: "agents", icon: Users, name: t(($) => $.nav.agents_and_squads), desc: t(($) => $.layout_tour.card.agents) },
    { id: "board", icon: Columns3, name: tProjects(($) => $.workbench.layouts.board), desc: t(($) => $.layout_tour.card.board) },
  ];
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
      <p className="mt-1 text-label text-muted-foreground">
        {openBefore}
        <PanelLeft aria-hidden="true" className="mx-0.5 inline size-4 -translate-y-px text-foreground" />
        {openAfter}
      </p>
      <TourLegend rows={rows} className="mt-4" />
      <p className="mt-4 text-caption text-pretty text-muted-foreground">{t(($) => $.layout_tour.classic_note)}</p>
      <div className="mt-3 flex justify-end">
        <Button size="sm" onClick={onClose}>
          {t(($) => $.layout_tour.done)}
        </Button>
      </div>
    </section>
  );
}
