"use client";

import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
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
import { isWorkspaceMulticaV1Enabled } from "@multica/core/navigation";
import { useCurrentWorkspace, useWorkspacePaths } from "@multica/core/paths";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Project } from "@multica/core/types";
import { useNavigation } from "../../navigation";
import { useLocale, useT } from "../../i18n";
import { ConnectOwnAgent, useCreateOwnAgent } from "../../onboarding/setup/connect-own-agent";
import type { TourAnchor } from "@multica/core/layout-tour";
import { ActorAvatar } from "../../common/actor-avatar";
import {
  LeadAgentLoadError,
  LeadAgentSelectorList,
  useProjectLeadAgents,
} from "./lead-agent-selector-list";

interface ProjectWorkbenchLeadPickerProps {
  project: Pick<Project, "id" | "visibility" | "lead_agent_id">;
  onSelect: (agentId: string) => void;
  compact?: boolean;
  disabled?: boolean;
}

/** Swaps the Lead Agent of this person's own project chat. */
export function ProjectWorkbenchLeadPicker({
  project,
  onSelect,
  compact = false,
  disabled = false,
}: ProjectWorkbenchLeadPickerProps) {
  const leadAgentId = project.lead_agent_id;
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const { t } = useT("projects");
  const zh = useLocale().startsWith("zh");
  const leadLabel = t(($) => $.lead.agent);
  const { options, onlyOutsideProject } = useProjectLeadAgents(wsId, project);
  // Named even when it can no longer be picked, e.g. its owner left the project.
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const current = agents.find((agent) => agent.id === leadAgentId) ?? null;

  const [open, setOpen] = useState(false);

  if (options.length === 0 && !onlyOutsideProject) return null;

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
        data-tour-anchor={"lead" satisfies TourAnchor}
        aria-label={current ? `${leadLabel} · ${current.name}` : leadLabel}
        title={current?.name}
        render={
          <button
            type="button"
            className={cn("inline-flex h-7 items-center gap-1.5 rounded-md px-1 text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none disabled:opacity-50 cursor-pointer", compact && "@min-[568px]:px-2")}
          />
        }
      >
        {current ? (
          <>
            <ActorAvatar
              actorType="agent"
              actorId={current.id}
              size="xs"
              showStatusDot
            />
            <span
              className={cn(
                "hidden truncate font-medium text-foreground",
                // Single-pane headers use the workbench width, as before.
                compact && "max-w-[96px] @min-[568px]:max-w-[120px]",
                compact && (zh ? "@min-[485px]:inline" : "@min-[545px]:inline"),
                // Leave the compact check-in label (68/99px) and the
                // avatar, gaps and chevron (48px) in the same budget.
                !compact && (zh
                  ? "@min-[160px]/tools:inline max-w-[min(120px,100cqw-116px)]"
                  : "@min-[191px]/tools:inline max-w-[min(120px,100cqw-147px)]"),
              )}
            >
              {current.name}
            </span>
          </>
        ) : (
          <span className="font-medium text-foreground">{leadLabel}</span>
        )}
        <ChevronDown className="size-3 text-faint-foreground @max-[66px]/tools:hidden" />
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
          emptyHint={t(($) => $.workbench.lead_chooser_none_in_project)}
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
  project,
  onSelect,
  disabled = false,
}: {
  project: Pick<Project, "id" | "visibility">;
  onSelect: (agentId: string) => void | Promise<void>;
  disabled?: boolean;
}) {
  const wsId = useWorkspaceId();
  const wsPaths = useWorkspacePaths();
  const router = useNavigation();
  const { t } = useT("projects");
  const { options, onlyOutsideProject, isLoading, isPending, retryLoad } = useProjectLeadAgents(wsId, project);
  const create = useCreateOwnAgent(wsId, onSelect);
  const v1 = isWorkspaceMulticaV1Enabled(useCurrentWorkspace());
  const createAgent = () => router.push(wsPaths.newAgent());

  if (retryLoad) {
    return (
      <div className="max-w-md">
        <LeadAgentLoadError onRetry={retryLoad} />
      </div>
    );
  }
  if (isPending || isLoading) return null;
  const none = options.length === 0;

  // Nothing to choose from: make one here rather than leave the project (MUL-11767).
  if (create.isPending || (v1 && none && !onlyOutsideProject)) {
    return (
      <div data-testid="project-lead-connect">
        <ConnectOwnAgent
          wsId={wsId}
          title={t(($) => $.workbench.lead_connect_title)}
          description={t(($) => $.workbench.lead_connect_description)}
          create={create}
        />
        <p className="mt-4 text-caption text-muted-foreground">{t(($) => $.workbench.lead_connect_optional)}</p>
      </div>
    );
  }

  return (
    <div data-testid="project-lead-chooser" data-tour-anchor={"lead-chooser" satisfies TourAnchor}>
      <h2 className="text-label font-medium text-foreground">
        {t(($) => $.workbench.lead_chooser_title)}
      </h2>
      <p className="mt-0.5 text-caption text-muted-foreground">
        {onlyOutsideProject
          ? t(($) => $.workbench.lead_chooser_none_in_project)
          : none
            ? t(($) => $.workbench.lead_chooser_no_agents)
            : t(($) => $.workbench.lead_chooser_hint)}
      </p>
      {none ? (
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
