"use client";

import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { AlarmClock, ChevronDown, ChevronRight } from "@multica/ui/icons";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import type { ChatWakeup, Project } from "@multica/core/types";
import { activeWakeupsByDeadline, EndedWakeups } from "../../chat/components/chat-wakeups";
import { useLocale, useT } from "../../i18n";
import { ProjectCheckinSection, useCheckinLabel } from "./project-checkin-control";
import { CheckinInstructionsPage, INSTRUCTIONS_PAGE } from "./project-checkin-instructions";
import { FollowupDetail, FollowupRow } from "./project-wakeup-followup";

interface WakeupProps {
  project: Project;
  sessionId: string;
  wakeups: ChatWakeup[];
  onArrange?: () => void;
}

/** Count promises for this conversation only. The project's ongoing check-in is independent. */
export function ProjectWakeupControl({
  anchor, project, sessionId, wakeups, onArrange,
}: WakeupProps & { anchor: RefObject<HTMLElement | null> }) {
  const { t } = useT("projects");
  const locale = useLocale();
  const [open, setOpen] = useState(false);
  // Closing the popover to check something in the chat must not lose the text.
  const [draft, setDraft] = useState<string>();
  const arranging = useRef(false);
  const active = activeWakeupsByDeadline(wakeups);
  const title = t(($) => $.wakeup.title);
  const followups = active.length ? t(($) => $.wakeup.followups, { count: active.length }) : "";
  const cadence = useCheckinLabel(project);
  const summary = [followups, cadence].filter(Boolean).join(" · ");
  const label = summary ? `${title} · ${summary}` : title;
  const compact = followups && project.checkin_enabled
    ? `${followups} · ${t(($) => $.wakeup.short_checkin)}`
    : summary || title;
  const zh = locale.startsWith("zh");

  return (
    <Popover
      open={open}
      onOpenChange={(next) => {
        if (next) arranging.current = false;
        setOpen(next);
      }}
    >
      <PopoverTrigger
        aria-label={label}
        title={label}
        data-testid="project-wakeup-trigger"
        render={
          <Button
            variant="ghost"
            size="sm"
            className="gap-1 rounded-md px-1 text-caption font-normal text-muted-foreground data-[popup-open]:bg-surface-selected data-[popup-open]:text-foreground @min-[568px]:gap-1.5 @min-[568px]:px-2"
          />
        }
      >
        <AlarmClock aria-hidden className={cn("size-3.5", (active.length || project.checkin_enabled) && "text-brand")} />
        <span className={cn("hidden max-w-[min(54cqw,320px)] truncate tabular-nums", zh ? "@min-[525px]:block" : "@min-[620px]:block")}>
          {summary || title}
        </span>
        <span className={cn(
          "hidden max-w-[46cqw] truncate tabular-nums",
          zh ? "@min-[440px]:block @min-[525px]:hidden" : "@min-[460px]:block @min-[620px]:hidden",
        )}>
          {compact}
        </span>
        <ChevronDown aria-hidden className={cn("hidden size-3 text-faint-foreground", zh ? "@min-[440px]:inline" : "@min-[460px]:inline")} />
      </PopoverTrigger>
      <PopoverContent
        anchor={anchor}
        align="start"
        alignOffset={16}
        sideOffset={6}
        finalFocus={() => !arranging.current}
        data-testid="project-wakeup-panel"
        className="max-h-[min(36rem,var(--available-height))] w-[min(370px,calc(var(--anchor-width,402px)-32px))] gap-0 overflow-x-hidden overflow-y-auto p-0"
      >
        <WakeupPanel
          project={project}
          sessionId={sessionId}
          wakeups={wakeups}
          active={active}
          draft={draft}
          onDraftChange={setDraft}
          onArrange={onArrange && (() => {
            arranging.current = true;
            setOpen(false);
            onArrange();
          })}
        />
      </PopoverContent>
    </Popover>
  );
}

// Keep only the open page in the popover. A live update may change progress or
// finish a follow-up while its detail is open, even on a different client.
function WakeupPanel({
  project, sessionId, wakeups, active, draft, onDraftChange, onArrange,
}: WakeupProps & {
  active: ChatWakeup[];
  draft: string | undefined;
  onDraftChange: (draft: string | undefined) => void;
}) {
  const { t } = useT("projects");
  const [page, setPage] = useState<string | null>(null);
  const selected = active.find((w) => w.id === page);
  const panel = useRef<HTMLDivElement>(null);
  const previous = useRef<string | null>(null);
  const current = page === INSTRUCTIONS_PAGE ? page : selected?.id ?? null;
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
        {current === INSTRUCTIONS_PAGE ? (
          <CheckinInstructionsPage
            projectId={project.id}
            leadId={project.lead_agent_id}
            sessionId={project.channel_checkin ? project.id : sessionId}
            startFresh={project.channel_checkin === false}
            draft={draft}
            onDraftChange={onDraftChange}
            onBack={() => setPage(null)}
          />
        ) : selected ? (
          <FollowupDetail wakeup={selected} sessionId={sessionId} onBack={() => setPage(null)} />
        ) : (
          <>
            <PopoverTitle className="sr-only">{t(($) => $.wakeup.title)}</PopoverTitle>
            <section className="px-1.5 pt-3 pb-1.5">
              <h3 className="px-2 pb-1 text-label font-medium text-foreground">
                {t(($) => $.wakeup.conversation)}
              </h3>
              {active.length === 0 && (
                <div className="px-2 pb-2">
                  <p className="text-caption leading-relaxed text-muted-foreground">{t(($) => $.wakeup.empty)}</p>
                  {onArrange && (
                    <Button variant="outline" size="sm" className="mt-2 gap-1.5 px-2 text-caption font-normal" onClick={onArrange}>
                      {t(($) => $.wakeup.arrange)}
                      <ChevronRight aria-hidden className="size-3.5 text-muted-foreground" />
                    </Button>
                  )}
                </div>
              )}
              <div className="max-h-60 overflow-y-auto">
                {active.map((w) => (
                  <FollowupRow key={w.id} wakeup={w} onSelect={() => setPage(w.id)} />
                ))}
                <EndedWakeups wakeups={wakeups} sessionId={sessionId} />
              </div>
            </section>
            <ProjectCheckinSection
              project={project}
              instructionsDraft={draft}
              onEditInstructions={() => setPage(INSTRUCTIONS_PAGE)}
            />
          </>
        )}
      </div>
    </AnimatedHeight>
  );
}
