"use client";

import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { AlarmClock, ArrowRight, ChevronDown } from "@multica/ui/icons";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import type { ChatWakeup, Project } from "@multica/core/types";
import { openWakeups } from "../../chat/components/chat-wakeups";
import { useLocale, useT } from "../../i18n";
import { AppLink } from "../../navigation";
import {
  BRIEF_PAGE,
  CheckinBriefPage,
  CheckinSettingsPage,
  CheckinSummary,
  SETTINGS_PAGE,
  useCheckinLabel,
  useProjectCheckin,
} from "./project-checkin-control";
import { CheckinInstructionsPage, INSTRUCTIONS_PAGE } from "./project-checkin-instructions";
import { ALL_PAGE, FollowupDetail, FollowupListPage, FollowupSection } from "./project-wakeup-followup";

interface WakeupProps {
  project: Project;
  wakeups: ChatWakeup[];
}

/** The project's check-in and the follow-ups still owed in this conversation. */
export function ProjectWakeupControl({ anchor, project, wakeups }: WakeupProps & { anchor: RefObject<HTMLElement | null> }) {
  const { t } = useT("projects");
  const locale = useLocale();
  // Closing the popover to check something in the chat must not lose the text.
  const [draft, setDraft] = useState<string>();
  const open = openWakeups(wakeups);
  const count = open.length;
  const followups = count ? t(($) => $.wakeup.followups, { count }) : "";
  const cadence = useCheckinLabel(project);
  const checkin = t(($) => $.wakeup.short_checkin);
  const label = [cadence, followups].filter(Boolean).join(" · ") || checkin;
  const compact = followups && project.checkin_enabled ? `${checkin} · ${followups}` : label;
  const zh = locale.startsWith("zh");

  return (
    <Popover>
      <div className="@container/checkin min-w-6 flex-1 @max-[410px]/project-header:mr-auto @max-[410px]/project-header:max-w-6">
        <PopoverTrigger
          aria-label={label}
          title={label}
          data-testid="project-wakeup-trigger"
          render={
            <Button
              variant="ghost"
              size="sm"
              className="max-w-full gap-1 rounded-md px-1 text-caption font-normal text-muted-foreground data-[popup-open]:bg-surface-selected data-[popup-open]:text-foreground @min-[120px]/checkin:gap-1.5 @min-[120px]/checkin:px-2"
            />
          }
        >
          <AlarmClock aria-hidden className={cn("size-3.5", (count > 0 || project.checkin_enabled) && "text-brand")} />
          <span className={cn("hidden max-w-[320px] truncate tabular-nums", zh ? "@min-[140px]/checkin:block" : "@min-[200px]/checkin:block")}>
            {label}
          </span>
          <span className={cn(
            "hidden truncate tabular-nums",
            zh ? "@min-[68px]/checkin:block @min-[140px]/checkin:hidden" : "@min-[99px]/checkin:block @min-[200px]/checkin:hidden",
          )}>
            {compact}
          </span>
          <ChevronDown aria-hidden className={cn("hidden size-3 text-faint-foreground", zh ? "@min-[68px]/checkin:inline" : "@min-[99px]/checkin:inline")} />
        </PopoverTrigger>
      </div>
      <PopoverContent
        anchor={anchor}
        align="start"
        alignOffset={16}
        sideOffset={6}
        data-testid="project-wakeup-panel"
        className="max-h-[min(36rem,var(--available-height))] w-[min(370px,calc(var(--anchor-width,402px)-32px))] gap-0 overflow-x-hidden overflow-y-auto p-0"
      >
        <WakeupPanel project={project} wakeups={open} draft={draft} onDraftChange={setDraft} />
      </PopoverContent>
    </Popover>
  );
}

// Keep only the open page in the popover. A live update may change progress or
// finish a follow-up while its detail is open, even on a different client.
function WakeupPanel({ project, wakeups, draft, onDraftChange }: WakeupProps & {
  draft: string | undefined;
  onDraftChange: (draft: string | undefined) => void;
}) {
  const { t: autopilots } = useT("autopilots");
  const slug = useWorkspaceSlug();
  const checkin = useProjectCheckin(project);
  // A check-in that starts while its last brief is being read must not take it away.
  const [brief, setBrief] = useState({ title: "", content: "" });
  const [path, setPath] = useState<string[]>([]);
  const trail = path.filter((page) => {
    if (page === ALL_PAGE) return wakeups.length > 0;
    if (page === SETTINGS_PAGE || page === INSTRUCTIONS_PAGE || page === BRIEF_PAGE) return !checkin.locked;
    return wakeups.some((w) => w.id === page && w.status === "active");
  });
  // Forget a page that went away, so an undone cancel does not reopen it.
  if (trail.length < path.length) setPath(trail);
  const current = trail.at(-1) ?? null;
  const selected = wakeups.find((w) => w.id === current);
  const open = (page: string) => setPath([...trail, page]);
  const back = () => setPath(trail.slice(0, -1));

  const panel = useRef<HTMLDivElement>(null);
  const previous = useRef<string | null>(null);
  useLayoutEffect(() => {
    if (previous.current === current) return;
    const buttons = panel.current?.querySelectorAll<HTMLButtonElement>("button:enabled");
    const returning = Array.from(buttons ?? []).find((b) => b.dataset.panelPage === previous.current);
    (returning ?? buttons?.[0])?.focus();
    previous.current = current;
  }, [current]);

  return (
    <AnimatedHeight reserveHeight className="shrink-0 overflow-clip">
      <div ref={panel} key={current} className="animate-in fade-in-0 duration-150 ease-ui-out motion-reduce:animate-none">
        {current === SETTINGS_PAGE ? (
          <CheckinSettingsPage
            project={project}
            checkin={checkin}
            instructionsDraft={draft}
            onEditInstructions={() => open(INSTRUCTIONS_PAGE)}
            onBack={back}
          />
        ) : current === INSTRUCTIONS_PAGE ? (
          <CheckinInstructionsPage
            projectId={project.id}
            sessionId={checkin.sessionId}
            draft={draft}
            onDraftChange={onDraftChange}
            onBack={back}
          />
        ) : current === BRIEF_PAGE ? (
          <CheckinBriefPage {...brief} onBack={back} />
        ) : current === ALL_PAGE ? (
          <FollowupListPage wakeups={wakeups} onSelect={open} onBack={back} />
        ) : selected ? (
          <FollowupDetail wakeup={selected} onBack={back} />
        ) : (
          <>
            <CheckinSummary
              project={project}
              checkin={checkin}
              onSettings={() => open(SETTINGS_PAGE)}
              onBrief={(next) => {
                setBrief(next);
                open(BRIEF_PAGE);
              }}
            />
            <FollowupSection wakeups={wakeups} onSelect={open} />
            {slug && (
              <div className="flex h-9 items-center justify-end border-t border-surface-border px-3">
                <AppLink
                  href={paths.workspace(slug).autopilots()}
                  className="inline-flex items-center gap-1 whitespace-nowrap rounded-xs text-caption text-muted-foreground transition-colors hover:text-foreground"
                >
                  {autopilots(($) => $.automation.popover.all_automation)}
                  <ArrowRight aria-hidden className="size-3" />
                </AppLink>
              </div>
            )}
          </>
        )}
      </div>
    </AnimatedHeight>
  );
}
