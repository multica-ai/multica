"use client";

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";
import { Check, ChevronDown, Sparkles } from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { Button } from "@multica/ui/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { useWorkspaceId } from "@multica/core/hooks";
import { agentListOptions } from "@multica/core/workspace/queries";
import { useLocale, useT } from "../../i18n";
import { ActorAvatar } from "../../common/actor-avatar";

interface ProjectWorkbenchLeadPickerProps {
  leadAgentId: string | null | undefined;
  onSelect: (agentId: string) => void;
  disabled?: boolean;
  /** "swap" renders the compact header switcher; "activate" renders a quiet button on legacy Projects. */
  variant?: "swap" | "activate";
}

/**
 * Picks or hot-swaps a Project workbench's Lead Agent. Swapping keeps chat
 * history and Overview intact while isolating per-agent runtime sessions.
 */
export function ProjectWorkbenchLeadPicker({
  leadAgentId,
  onSelect,
  disabled = false,
  variant = "swap",
}: ProjectWorkbenchLeadPickerProps) {
  const wsId = useWorkspaceId();
  const { t } = useT("projects");
  const zh = useLocale().startsWith("zh");
  const leadLabel = t(($) => $.lead.agent);
  const { data: agents = [] } = useQuery(agentListOptions(wsId));

  const activeAgents = useMemo(
    () => agents.filter((a) => !a.archived_at),
    [agents],
  );
  const currentAgent = useMemo(
    () => activeAgents.find((a) => a.id === leadAgentId) ?? agents.find((a) => a.id === leadAgentId) ?? null,
    [activeAgents, agents, leadAgentId],
  );

  if (activeAgents.length === 0) return null;

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        disabled={disabled}
        data-testid={variant === "activate" ? "activate-project-workbench-btn" : "project-lead-agent-trigger"}
        render={
          variant === "activate" ? (
            <Button variant="outline" size="sm" className="h-7 gap-1.5 text-caption">
              <Sparkles className="size-3.5 text-muted-foreground" />
              <span>{leadLabel}</span>
              <ChevronDown className="size-3 text-faint-foreground" />
            </Button>
          ) : (
            <button
              type="button"
              aria-label={currentAgent ? `${leadLabel} · ${currentAgent.name}` : leadLabel}
              title={currentAgent?.name}
              className="inline-flex h-7 items-center gap-1.5 rounded-md px-1 @min-[568px]:px-2 text-caption text-muted-foreground transition-colors hover:bg-surface-hover hover:text-foreground focus-visible:outline-none disabled:opacity-50"
            >
              {currentAgent ? (
                <>
                  <ActorAvatar actorType="agent" actorId={currentAgent.id} size="xs" showStatusDot />
                  <span className={cn(
                    "hidden max-w-[96px] truncate font-medium text-foreground @min-[568px]:max-w-[120px]",
                    zh ? "@min-[485px]:inline" : "@min-[545px]:inline",
                  )}>
                    {currentAgent.name}
                  </span>
                </>
              ) : (
                <span className="font-medium text-foreground">{leadLabel}</span>
              )}
              <ChevronDown className="size-3 text-faint-foreground" />
            </button>
          )
        }
      />
      <DropdownMenuContent align="end" className="w-60">
        <div className="px-2 py-1.5 text-micro font-medium text-muted-foreground">
          {variant === "activate"
            ? "Select a Lead Agent to open the dual-pane workbench"
            : "Switch Lead Agent (history & Overview stay intact)"}
        </div>
        <DropdownMenuSeparator />
        {activeAgents.map((agent) => {
          const selected = agent.id === leadAgentId;
          return (
            <DropdownMenuItem
              key={agent.id}
              data-testid={`project-lead-option-${agent.id}`}
              onClick={() => {
                if (!selected) onSelect(agent.id);
              }}
              className={cn("flex items-center justify-between gap-2", selected && "bg-surface-selected")}
            >
              <span className="flex min-w-0 items-center gap-2">
                <ActorAvatar actorType="agent" actorId={agent.id} size="xs" showStatusDot />
                <span className="min-w-0 truncate text-label text-foreground">{agent.name}</span>
              </span>
              {selected && <Check className="size-3.5 shrink-0 text-foreground" />}
            </DropdownMenuItem>
          );
        })}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
