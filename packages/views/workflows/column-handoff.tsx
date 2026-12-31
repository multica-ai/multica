"use client";

import { useState } from "react";
import { Plus, Workflow } from "@multica/ui/icons";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses";
import { statusAcceptsHandoff, workflowStep } from "@multica/core/issue-workflows";
import { useActorName } from "@multica/core/workspace/hooks";
import type { IssueWorkflow, Project } from "@multica/core/types";
import { TruncatedTooltip } from "@multica/ui/components/common/truncated-tooltip";
import { Popover, PopoverContent, PopoverTrigger } from "@multica/ui/components/ui/popover";
import { ActorAvatar } from "../common/actor-avatar";
import { useStatusLabel } from "../issues/utils/status-label";
import { useT } from "../i18n";
import { useWorkflowSharing, WorkflowHandoffForm } from "./handoff-form";
import { useWorkflowPermissions } from "./permissions";
import { stepHandlerActor, useStepHandlerLabel } from "./step-handler";

/**
 * A project board column's handoff (MUL-7420): the handler badge, or a
 * "Hand to…" affordance for admins. Either opens the column's handoff form;
 * it edits the workflow, so it says how many projects the change reaches.
 */
export function ColumnHandoff({
  status,
  workflow,
  project,
}: {
  status: string;
  workflow: IssueWorkflow;
  project: Project;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const handlerLabel = useStepHandlerLabel(project);
  const { getActorName } = useActorName();
  const { canEditWorkflow: canEdit, canManageProject } = useWorkflowPermissions(project, workflow);
  const [open, setOpen] = useState(false);
  const sharing = useWorkflowSharing(workflow, project.id);
  const step = workflowStep(workflow, status);
  if (!step || !statusAcceptsHandoff(status, catalog)) return null;
  const label = handlerLabel(step);
  if (!label && !canEdit) return null;
  const actor = stepHandlerActor(step, project);
  const action = label
    ? t(($) => $.workflows.hands_off_to, { name: label })
    : t(($) => $.workflows.handoff.add);
  const text = actor ? getActorName(actor.type, actor.id) : label ?? action;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      {/* Start at one third of the header, capped at the natural label width.
          Longer names can grow into space left by a short status. The add
          button keeps its hit area in the vertical padding around the row. */}
      <TruncatedTooltip content={action}>
        <PopoverTrigger
          render={
            <button
              type="button"
              className={`ml-auto inline-flex min-w-0 max-w-max basis-1/3 grow shrink-0 items-center rounded-md py-0.5 text-caption hover:bg-accent ${
                label
                  ? "gap-1 border border-surface-border bg-background/70 pl-0.5 pr-2 transition-colors"
                  : "relative min-h-7 gap-0.5 px-1.5 after:absolute after:inset-x-0 after:-inset-y-1 text-muted-foreground opacity-0 transition-opacity hover:text-foreground focus-visible:opacity-100 group-hover/column:opacity-100 data-popup-open:opacity-100"
              }`}
              aria-label={action}
              title={step.handler.type === "project_lead" ? action : undefined}
            >
              {label ? (
                actor && <ActorAvatar actorType={actor.type} actorId={actor.id} size="xs" profileLink={false} />
              ) : (
                <Plus aria-hidden className="size-3 shrink-0" />
              )}
              <span className="truncate">{text}</span>
            </button>
          }
        />
      </TruncatedTooltip>
      <PopoverContent align="end" className="w-[26rem] max-w-[calc(100vw-2rem)] p-4">
        <div className="mb-3 space-y-0.5">
          <p className="text-body font-medium">{t(($) => $.workflows.handoff.title, { status: labelOf(status) })}</p>
          <p className="flex items-start gap-1.5 text-caption text-muted-foreground">
            <Workflow aria-hidden className="mt-0.5 size-3 shrink-0" />
            <span>
              {sharing.others.length > 0
                ? t(($) => $.workflows.handoff.scope_line_shared, { workflow: workflow.name, projects: sharing.label })
                : t(($) => $.workflows.handoff.scope_line, { workflow: workflow.name })}
            </span>
          </p>
        </div>
        <WorkflowHandoffForm
          workflow={workflow}
          statusKey={status}
          canEdit={canEdit}
          canCopyForProject={canManageProject}
          project={project}
          onSaved={() => setOpen(false)}
        />
      </PopoverContent>
    </Popover>
  );
}
