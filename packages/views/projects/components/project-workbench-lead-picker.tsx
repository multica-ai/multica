"use client";

import { useMemo, useState } from "react";
import { isImeComposing } from "@multica/core/utils";
import {
  ChevronDown,
  Plus,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from "@multica/ui/components/ui/popover";
import { useWorkspaceId } from "@multica/core/hooks";
import { useWorkspaceAgentAvailability } from "@multica/core/agents";
import { useWorkspacePaths } from "@multica/core/paths";
import { useNavigation } from "../../navigation";
import { useLocale, useT } from "../../i18n";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  LeadAgentSelectorList,
  useWorkbenchLeadAgents,
} from "./lead-agent-selector-list";

interface ProjectWorkbenchLeadPickerProps {
  leadAgentId: string | null | undefined;
  onSelect: (agentId: string) => void;
  disabled?: boolean;
}

/** Swaps the Lead Agent of this person's own project chat. */
export function ProjectWorkbenchLeadPicker({
  leadAgentId,
  onSelect,
  disabled = false,
}: ProjectWorkbenchLeadPickerProps) {
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const { t } = useT("projects");
  const zh = useLocale().startsWith("zh");
  const leadLabel = t(($) => $.lead.agent);
  const options = useWorkbenchLeadAgents(wsId);

  const [open, setOpen] = useState(false);

  const currentOption = useMemo(
    () => options.find((item) => item.agent.id === leadAgentId) ?? null,
    [options, leadAgentId],
  );

  if (options.length === 0) return null;

  const handleCreateAgent = () => {
    setOpen(false);
    router.push(wsPaths.newAgent());
  };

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

/**
 * What a person sees where their project chat will be, until they pick the
 * Lead Agent for it. Nothing is preselected.
 */
export function ProjectLeadChooser({
  onSelect,
  disabled = false,
}: {
  onSelect: (agentId: string) => void;
  disabled?: boolean;
}) {
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const { t } = useT("projects");
  const options = useWorkbenchLeadAgents(wsId);
  const availability = useWorkspaceAgentAvailability();
  const createAgent = () => router.push(wsPaths.newAgent());

  if (availability === "loading") return null;

  return (
    <div data-testid="project-lead-chooser">
      <h2 className="text-label font-medium text-foreground">
        {t(($) => $.workbench.lead_picker_choose_title)}
      </h2>
      <p className="mt-0.5 text-caption text-muted-foreground">
        {availability === "none"
          ? t(($) => $.workbench.lead_chooser_no_agents)
          : t(($) => $.workbench.lead_chooser_hint)}
      </p>
      {availability === "none" ? (
        <Button type="button" variant="outline" size="sm" className="mt-3" onClick={createAgent}>
          <Plus className="size-3.5" />
          {t(($) => $.workbench.lead_picker_create_agent)}
        </Button>
      ) : (
        <div
          aria-busy={disabled}
          inert={disabled || undefined}
          className={cn(
            "mt-3 max-w-md overflow-hidden rounded-lg border border-border bg-surface",
            disabled && "opacity-60",
          )}
        >
          <LeadAgentSelectorList
            wsId={wsId}
            options={options}
            selectedId={null}
            onSelect={onSelect}
            onCreateAgent={createAgent}
          />
        </div>
      )}
    </div>
  );
}
