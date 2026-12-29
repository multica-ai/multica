"use client";

import { useLayoutEffect, useRef, useState } from "react";
import { AlarmClock, ArrowRight, ChevronDown } from "@multica/ui/icons";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { cn } from "@multica/ui/lib/utils";
import { paths, useWorkspaceSlug } from "@multica/core/paths";
import { useProjectWithPendingUpdates } from "@multica/core/projects/mutations";
import type { ChatWakeup, Project } from "@multica/core/types";
import { openWakeups, type CheckinCard } from "../../chat/components/chat-wakeups";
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

/**
 * The project's check-in and the follow-ups still owed in this conversation.
 * The card is one popover: check-in dividers in the chat open it through the same handle.
 */
export function ProjectWakeupControl({ card, project: saved, wakeups }: WakeupProps & { card: CheckinCard }) {
  const project = useProjectWithPendingUpdates(saved);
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
  const zh = locale.startsWith("zh");

  return (
    <>
      <div className="@container/checkin min-w-6 flex-1">
        <PopoverTrigger
          handle={card}
          payload="start"
          aria-label={label}
          title={label}
          data-testid="project-wakeup-trigger"
          render={
            <Button
              variant="ghost"
              size="sm"
              className="max-w-full gap-1 rounded-md px-1 text-caption font-normal text-muted-foreground data-[popup-open]:bg-surface-selected data-[popup-open]:text-foreground"
            />
          }
        >
          <AlarmClock aria-hidden className={cn("size-3.5", (count > 0 || project.checkin_enabled) && "text-brand")} />
          <span className={cn(
            "hidden items-center gap-1",
            zh ? "@min-[68px]/checkin:flex" : locale === "pt-BR" ? "@min-[120px]/checkin:flex" : "@min-[99px]/checkin:flex",
          )}>
            {checkin}
            <ChevronDown aria-hidden className="size-3 text-faint-foreground" />
          </span>
        </PopoverTrigger>
      </div>
      <Popover handle={card}>
        {({ payload: align }) => (
          <PopoverContent
            align={align}
            collisionPadding={16}
            sideOffset={6}
            data-testid="project-wakeup-panel"
            // Hidden while the divider it hangs from is scrolled out of view.
            className="max-h-[min(36rem,var(--available-height))] w-[min(370px,calc(100vw-32px))] in-data-anchor-hidden:invisible gap-0 overflow-x-hidden overflow-y-auto p-0"
          >
            <WakeupPanel project={project} wakeups={open} draft={draft} onDraftChange={setDraft} />
          </PopoverContent>
        )}
      </Popover>
    </>
  );
}

// Keep only the open page in the popover. A live update may change progress or
// finish a follow-up while its detail is open, even on a different client.
function WakeupPanel({ project, wakeups, draft, onDraftChange }: WakeupProps & {
  draft: string | undefined;
  onDraftChange: (draft: string | undefined) => void;
}) {
  const { t } = useT("projects");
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
    const buttons = Array.from(panel.current?.querySelectorAll<HTMLButtonElement>("button:enabled") ?? []);
    const opener = (page: string | null) => buttons.find((b) => b.dataset.panelPage === page);
    // The first button of the first screen changes something, so never land there unasked.
    (opener(previous.current) ?? (current ? undefined : opener(SETTINGS_PAGE)) ?? buttons[0])?.focus();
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
              onBrief={(next) => {
                setBrief(next);
                open(BRIEF_PAGE);
              }}
            />
            <FollowupSection wakeups={wakeups} onSelect={open} />
            {(slug || !checkin.locked) && (
              <div className="flex h-9 items-center border-t border-surface-border px-1.5 text-caption text-muted-foreground">
                {!checkin.locked && (
                  <button
                    type="button"
                    data-panel-page={SETTINGS_PAGE}
                    className="h-6 truncate rounded-xs px-2 outline-none transition-colors hover:text-foreground focus-visible:outline-2 focus-visible:outline-solid focus-visible:outline-ring"
                    onClick={() => open(SETTINGS_PAGE)}
                  >
                    {t(($) => $.wakeup.more_settings)}
                  </button>
                )}
                {slug && (
                  <AppLink
                    href={paths.workspace(slug).autopilots()}
                    className="ml-auto inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap rounded-xs px-2 transition-colors hover:text-foreground"
                  >
                    {autopilots(($) => $.automation.popover.all_automation)}
                    <ArrowRight aria-hidden className="size-3" />
                  </AppLink>
                )}
              </div>
            )}
          </>
        )}
      </div>
    </AnimatedHeight>
  );
}
