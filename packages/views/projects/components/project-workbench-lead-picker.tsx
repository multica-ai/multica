"use client";

import { useMemo, useState } from "react";
import { isImeComposing } from "@multica/core/utils";
import {
  ChevronDown,
  Lock,
  MessageSquarePlus,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspacePaths } from "@multica/core/paths";
import { createPathWithParams } from "../../agents/create/squad-param";
import { currentPath, useNavigation } from "../../navigation";
import { useLocale, useT } from "../../i18n";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  LeadAgentSelectorList,
  readRecentLeadAgentIds,
  recordRecentLeadAgentId,
  useWorkbenchLeadAgents,
} from "./lead-agent-selector-list";

interface ProjectWorkbenchLeadPickerProps {
  leadAgentId: string | null | undefined;
  onSelect: (agentId: string) => void;
  beforeCreateAgent?: () => void;
  disabled?: boolean;
  /** "swap" renders the compact header switcher; "activate" renders the in-place adoption popover on legacy Projects. */
  variant?: "swap" | "activate";
  /** Project title shown in the legacy adoption confirmation header. */
  projectTitle?: string;
  /** Issue count shown in the legacy adoption explanation copy. */
  issueCount?: number;
}

/**
 * Picks or hot-swaps a Project workbench's Lead Agent, and handles in-place
 * adoption ("Enable project chat") on legacy Projects with an explicit privacy
 * disclosure and inline dropdown searchable selector.
 */
export function ProjectWorkbenchLeadPicker({
  leadAgentId,
  onSelect,
  beforeCreateAgent,
  disabled = false,
  variant = "swap",
  projectTitle = "",
  issueCount = 0,
}: ProjectWorkbenchLeadPickerProps) {
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const { t } = useT("projects");
  const zh = useLocale().startsWith("zh");
  const leadLabel = t(($) => $.lead.agent);
  const options = useWorkbenchLeadAgents(wsId);

  const [open, setOpen] = useState(false);
  const [adoptDropdownOpen, setAdoptDropdownOpen] = useState(false);
  const [draftAgentId, setDraftAgentId] = useState<string | null>(null);

  const currentOption = useMemo(
    () => options.find((item) => item.agent.id === leadAgentId) ?? null,
    [options, leadAgentId],
  );

  // Only seed on open. A presence update can re-order options during a
  // search and must not dismiss the picker or replace a deliberate choice.
  function openAdoption(next: boolean) {
    setOpen(next);
    setAdoptDropdownOpen(false);
    if (!next) return;
    const recent = readRecentLeadAgentIds(wsId).find((id) =>
      options.some((item) => item.agent.id === id),
    );
    setDraftAgentId(currentOption?.agent.id ?? (options.length === 1 ? options[0]!.agent.id : recent ?? null));
  }

  const selectedAdoptOption = useMemo(
    () => options.find((item) => item.agent.id === draftAgentId) ?? null,
    [options, draftAgentId],
  );

  const handleCreateAgent = () => {
    setAdoptDropdownOpen(false);
    setOpen(false);
    beforeCreateAgent?.();
    router.push(createPathWithParams(wsPaths.newAgent(), {
      from: "project-channel",
      returnTo: currentPath(router),
    }));
  };

  if (options.length === 0) return (
    <Button variant="outline" size="xs" disabled={disabled} onClick={handleCreateAgent} aria-label={t(($) => $.workbench.lead_picker_create_agent)}>
      <MessageSquarePlus />
      <span className="hidden @min-[540px]:inline">{t(($) => $.workbench.lead_picker_create_agent)}</span>
    </Button>
  );

  if (variant === "activate") {
    return (
      <Popover open={open} onOpenChange={openAdoption}>
        <PopoverTrigger
          disabled={disabled}
          data-testid="activate-project-workbench-btn"
          aria-label={t(($) => $.workbench.adopt_trigger)}
          title={t(($) => $.workbench.adopt_trigger)}
          render={
            <Button variant="outline" size="sm" className="h-7 gap-1.5 px-2 text-caption sm:px-2.5">
              <MessageSquarePlus className="size-3.5 text-muted-foreground" />
              <span className="hidden @min-[460px]:inline">{t(($) => $.workbench.adopt_trigger)}</span>
            </Button>
          }
        />
        <PopoverContent
          align="end"
          sideOffset={6}
          collisionPadding={12}
          data-testid="adopt-project-workbench-popover"
          className="w-[min(360px,calc(100vw-24px))] gap-0 overflow-hidden p-0"
        >
          <div className="p-4 space-y-3.5">
            <div className="text-label font-semibold text-foreground">
              {projectTitle
                ? t(($) => $.workbench.adopt_title, { title: projectTitle })
                : t(($) => $.workbench.adopt_title_fallback)}
            </div>

            <Popover
              open={adoptDropdownOpen}
              onOpenChange={(next, details) => {
                if (
                  !next &&
                  details.reason === "escape-key" &&
                  details.event instanceof KeyboardEvent &&
                  isImeComposing(details.event)
                ) {
                  details.cancel();
                  return;
                }
                setAdoptDropdownOpen(next);
              }}
            >
              <PopoverTrigger
                render={
                  <button
                    type="button"
                    data-testid="adopt-select-agent-row"
                    aria-expanded={adoptDropdownOpen}
                    className={cn(
                      "flex w-full items-center justify-between gap-2 rounded-lg border border-border bg-surface/60 px-3 py-2 text-left transition-colors hover:border-foreground/25 hover:bg-surface-hover cursor-pointer",
                      adoptDropdownOpen && "border-foreground/25 bg-surface-hover",
                    )}
                  >
                    {selectedAdoptOption ? (
                      <div className="flex min-w-0 flex-1 items-center gap-2">
                        <ActorAvatar
                          actorType="agent"
                          actorId={selectedAdoptOption.agent.id}
                          size="sm"
                          showStatusDot={false}
                        />
                        <span className="truncate text-label font-medium text-foreground">
                          {selectedAdoptOption.agent.name}
                        </span>
                      </div>
                    ) : (
                      <span className="text-label text-muted-foreground">
                        {t(($) => $.workbench.lead_picker_placeholder)}
                      </span>
                    )}
                    <div className="flex shrink-0 items-center gap-1.5">
                      {selectedAdoptOption && (
                        <span className="inline-flex items-center gap-1 text-caption text-muted-foreground">
                          <span
                            className={cn(
                              "size-1.5 rounded-full",
                              selectedAdoptOption.isOnline
                                ? "bg-success"
                                : "bg-muted-foreground/40",
                            )}
                          />
                          <span>
                            {selectedAdoptOption.isOnline
                              ? t(($) => $.workbench.agent_online)
                              : t(($) => $.workbench.agent_offline)}
                          </span>
                        </span>
                      )}
                      <ChevronDown
                        className={cn(
                          "size-3.5 text-faint-foreground transition-transform duration-150 ease-ui-out motion-reduce:transition-none",
                          adoptDropdownOpen && "rotate-180",
                        )}
                      />
                    </div>
                  </button>
                }
              />
              <PopoverContent
                side="bottom"
                align="start"
                sideOffset={6}
                collisionPadding={12}
                collisionAvoidance={{ side: "none", align: "shift", fallbackAxisSide: "none" }}
                data-testid="adopt-lead-agent-dropdown"
                className="w-(--anchor-width) max-h-[min(340px,var(--available-height))] gap-0 overflow-hidden p-0"
              >
                <LeadAgentSelectorList
                  wsId={wsId}
                  options={options}
                  selectedId={draftAgentId}
                  autoFocusSearch
                  listMaxHeightClassName="max-h-[220px]"
                  onSelect={(id) => {
                    setDraftAgentId(id);
                    setAdoptDropdownOpen(false);
                  }}
                  onCreateAgent={handleCreateAgent}
                />
              </PopoverContent>
            </Popover>

            <p className="text-caption leading-relaxed text-muted-foreground">
              {selectedAdoptOption
                ? issueCount > 0
                  ? t(($) => $.workbench.adopt_summary_issues, {
                      name: selectedAdoptOption.agent.name,
                      count: issueCount,
                    })
                  : t(($) => $.workbench.adopt_summary_empty, {
                      name: selectedAdoptOption.agent.name,
                    })
                : t(($) => $.workbench.adopt_summary_generic)}
            </p>

            <div className="flex items-center gap-1.5 text-caption text-muted-foreground">
              <Lock className="size-3.5 shrink-0 text-faint-foreground" aria-hidden="true" />
              <span>{t(($) => $.channel.assign)}</span>
            </div>

            <div className="flex items-center justify-end gap-2 pt-1">
              <Button
                type="button"
                variant="ghost"
                size="sm"
                onClick={() => openAdoption(false)}
              >
                {t(($) => $.delete_dialog.cancel)}
              </Button>
              <Button
                type="button"
                size="sm"
                data-testid="adopt-confirm-btn"
                disabled={!selectedAdoptOption}
                onClick={() => {
                  if (!selectedAdoptOption) return;
                  recordRecentLeadAgentId(wsId, selectedAdoptOption.agent.id);
                  openAdoption(false);
                  onSelect(selectedAdoptOption.agent.id);
                }}
              >
                {t(($) => $.workbench.adopt_confirm)}
              </Button>
            </div>
          </div>
        </PopoverContent>
      </Popover>
    );
  }

  // "swap" variant in the workbench chat header
  return (
    <Popover
      open={open}
      onOpenChange={(next, details) => {
        if (
          !next &&
          details.reason === "escape-key" &&
          details.event instanceof KeyboardEvent &&
          isImeComposing(details.event)
        ) {
          details.cancel();
          return;
        }
        setOpen(next);
      }}
    >
      <PopoverTrigger
        disabled={disabled}
        data-testid="project-lead-agent-trigger"
        aria-label={currentOption ? `${leadLabel} · ${currentOption.agent.name}` : leadLabel}
        title={currentOption?.agent.name}
        render={
          <button
            type="button"
            className="inline-flex h-7 items-center gap-1.5 rounded-md px-1 @min-[568px]:px-2 text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none disabled:opacity-50 cursor-pointer"
          />
        }
      >
        {currentOption ? (
          <>
            <ActorAvatar
              actorType="agent"
              actorId={currentOption.agent.id}
              size="xs"
              showStatusDot
            />
            <span
              className={cn(
                "hidden max-w-[96px] truncate font-medium text-foreground @min-[568px]:max-w-[120px]",
                zh ? "@min-[485px]:inline" : "@min-[545px]:inline",
              )}
            >
              {currentOption.agent.name}
            </span>
          </>
        ) : (
          <span className="font-medium text-foreground">{leadLabel}</span>
        )}
        <ChevronDown className="size-3 text-faint-foreground" />
      </PopoverTrigger>
      <PopoverContent align="end" sideOffset={6} collisionPadding={12} className="w-[min(320px,calc(100vw-24px))] max-h-[min(360px,var(--available-height))] gap-0 overflow-hidden p-0">
        <div className="shrink-0 border-b border-border/70 px-4 py-2 text-micro font-medium text-muted-foreground">
          {t(($) => $.workbench.lead_swap_hint)}
        </div>
        <LeadAgentSelectorList
          wsId={wsId}
          options={options}
          selectedId={leadAgentId}
          autoFocusSearch
          listMaxHeightClassName="max-h-[240px]"
          onSelect={(id) => {
            setOpen(false);
            if (id !== leadAgentId) onSelect(id);
          }}
          onCreateAgent={handleCreateAgent}
        />
      </PopoverContent>
    </Popover>
  );
}
