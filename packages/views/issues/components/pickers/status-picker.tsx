"use client";

import { useMemo, useState } from "react";
import { CircleEqual, CornerDownRight } from "@multica/ui/icons";
import type { IssueStatus, UpdateIssueRequest } from "@multica/core/types";
import { STATUS_CONFIG } from "@multica/core/issues/config";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { useWorkspaceId } from "@multica/core/hooks";
import { stepHandsOff, workflowStep } from "@multica/core/issue-workflows";
import type { IssueWorkflowStep, Project } from "@multica/core/types";
import { StatusIcon } from "../status-icon";
import { PropertyPicker, PickerItem } from "./property-picker";
import { useT } from "../../../i18n";
import { useStatusLabel } from "../../utils/status-label";
import { useIssueStatusOptions } from "../../utils/status-options";
import { stepHandlerActor, useStepHandlerLabel } from "../../../workflows/step-handler";
import { WorkflowHandoffConfirmDialog } from "../../../workflows/handoff-confirm-dialog";
import { ActorAvatar } from "../../../common/actor-avatar";

/** Above this many options the flat list stops being scannable. */
const SEARCH_THRESHOLD = 9;

export function StatusPicker({
  status,
  onUpdate,
  trigger: customTrigger,
  triggerRender,
  tooltip,
  open: controlledOpen,
  onOpenChange: controlledOnOpenChange,
  align,
  side,
  onMarkDuplicate,
  isDuplicate,
  projectId,
  allowedStatuses,
  issue,
}: {
  /**
   * The currently-selected status, used to check the matching row. `null`
   * means "no single current value" (e.g. a batch selection spanning several
   * statuses) — no row is checked. Single-issue callers always pass a concrete
   * status.
   */
  status: IssueStatus | null;
  onUpdate: (
    updates: Partial<UpdateIssueRequest>,
    options?: { skipRunConfirm?: boolean },
  ) => void;
  trigger?: React.ReactNode;
  triggerRender?: React.ReactElement;
  /** Hover tooltip naming the property; hidden while the picker is open. */
  tooltip?: React.ReactNode;
  open?: boolean;
  onOpenChange?: (v: boolean) => void;
  align?: "start" | "center" | "end";
  side?: React.ComponentProps<typeof PropertyPicker>["side"];
  /**
   * Adds the "Mark as duplicate" action. It is an action, not a status: it
   * opens a picker for the original and only writes once one is chosen. Pass
   * it only for an existing single issue — never on create or batch surfaces.
   */
  onMarkDuplicate?: () => void;
  /** The issue already carries a mark, so the action re-points it. */
  isDuplicate?: boolean;
  /**
   * The issue's project. When it uses a workflow, only that workflow's steps
   * are offered, in workflow order, each naming who entering it hands the
   * issue to. (MUL-7420) `null` is an issue outside any project: it offers
   * only the Default workflow's statuses, search included. (MUL-8121,
   * MUL-8250) Omit (`undefined`) when the surface spans projects.
   */
  projectId?: string | null;
  /**
   * Narrows the options to these keys — for a selection spanning projects,
   * the statuses every selected issue's workflow allows. Null offers all.
   */
  allowedStatuses?: ReadonlySet<string> | null;
  /**
   * The single issue being edited. With a workflow, choosing a step that
   * hands the issue off first shows the handoff confirmation for it; the
   * write carries the choice to stop the previous agent's run. (MUL-7420)
   */
  issue?: { id: string; identifier: string };
}) {
  const [internalOpen, setInternalOpen] = useState(false);
  const open = controlledOpen ?? internalOpen;
  const setOpen = controlledOnOpenChange ?? setInternalOpen;
  const [query, setQuery] = useState("");
  const { t } = useT("issues");
  // Every StatusPicker call site lives inside the workspace shell (issue
  // detail, table, board batch toolbar, create-issue modal), so the provider
  // is guaranteed here.
  const wsId = useWorkspaceId();
  const { categoryOf, colorOf, iconOf, isParked } = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);

  // The project workflow's steps, or the catalog in canonical category order
  // without archived statuses (MUL-6243).
  const {
    options: projectOptions,
    workflow,
    project,
    defaultScope,
  } = useIssueStatusOptions(wsId, projectId, status);
  const allOptions = useMemo(
    () => (allowedStatuses ? projectOptions.filter((o) => allowedStatuses.has(o.key)) : projectOptions),
    [projectOptions, allowedStatuses],
  );

  const options = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return allOptions;
    return allOptions.filter((o) => o.label.toLowerCase().includes(q));
  }, [allOptions, query]);

  const searchable = !!workflow || !!defaultScope || allOptions.length > SEARCH_THRESHOLD;
  const [pendingStatus, setPendingStatus] = useState<IssueStatus | null>(null);

  const markDuplicate = onMarkDuplicate ? (
    // Rendered outside the arrow-key listbox so keyboard nav and search
    // never treat the action as another status option.
    <button
      type="button"
      onClick={() => {
        setOpen(false);
        setQuery("");
        onMarkDuplicate();
      }}
      className="flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-body hover:bg-accent transition-colors"
    >
      <CircleEqual className="h-3.5 w-3.5 shrink-0 text-muted-foreground" />
      <span>
        {t(($) =>
          isDuplicate ? $.pickers.status.change_original : $.pickers.status.mark_duplicate,
        )}
      </span>
    </button>
  ) : null;

  return (
    <>
    <PropertyPicker
      open={open}
      onOpenChange={(v) => {
        if (!v) setQuery("");
        setOpen(v);
      }}
      width={workflow ? "w-60" : "w-52"}
      align={align}
      side={side}
      triggerRender={triggerRender}
      tooltip={tooltip}
      searchable={searchable}
      searchPlaceholder={t(($) => $.filters.search_status)}
      onSearchChange={setQuery}
      footer={markDuplicate ?? undefined}
      trigger={
        customTrigger ??
        (status != null ? (
          <>
            <StatusIcon
              status={status}
              category={categoryOf(status)}
              color={colorOf(status)}
              icon={iconOf(status)}
              className="h-3.5 w-3.5 shrink-0"
              animateChange
            />
            <span className="truncate">{labelOf(status)}</span>
          </>
        ) : null)
      }
    >
      {options.map((option) => {
        const step = workflow ? workflowStep(workflow, option.key) : undefined;
        const showsHandoff = Boolean(workflow && option.key !== status && stepHandsOff(step));
        const parkedOption = isParked(option.key);
        return (
          <PickerItem
            key={option.key}
            selected={option.key === status}
            hoverClassName={STATUS_CONFIG[option.category].hoverBg}
            onClick={() => {
              setOpen(false);
              setQuery("");
              if (workflow && issue && option.key !== status && stepHandsOff(step)) {
                setPendingStatus(option.key);
                return;
              }
              onUpdate({ status: option.key });
            }}
          >
            <StatusIcon
              status={option.key}
              category={option.category}
              color={option.color}
              icon={option.icon}
              className="h-3.5 w-3.5"
            />
            <span className="min-w-12 truncate">{option.label}</span>
            {workflow && option.key !== status && (
              <StepHandoffHint step={step} project={project} />
            )}
            {!showsHandoff && parkedOption && (
              <span className="ml-auto shrink-0 pl-2 text-micro text-muted-foreground">
                {t(($) => $.parked_status.picker_hint)}
              </span>
            )}
          </PickerItem>
        );
      })}
    </PropertyPicker>
    {workflow && issue && (
      <WorkflowHandoffConfirmDialog
        issue={pendingStatus ? issue : null}
        toStatus={pendingStatus ?? ""}
        allowSuppressRun
        onCancel={() => setPendingStatus(null)}
        onNoHandoff={() => {
          const next = pendingStatus;
          setPendingStatus(null);
          if (next) onUpdate({ status: next });
        }}
        onConfirm={({ stopPreviousRuns, suppressRun }) => {
          const next = pendingStatus;
          setPendingStatus(null);
          if (next) {
            onUpdate(
              {
                status: next,
                ...(stopPreviousRuns ? { stop_previous_assignee_runs: true } : {}),
                ...(suppressRun ? { suppress_run: true } : {}),
              },
              { skipRunConfirm: true },
            );
          }
        }}
      />
    )}
    </>
  );
}

/**
 * The avatar of whoever entering a workflow column hands the issue to; the
 * name is in the tooltip. Nothing for a column that keeps the assignee.
 * (MUL-7420)
 */
function StepHandoffHint({ step, project }: { step: IssueWorkflowStep | undefined; project: Project | null }) {
  const { t } = useT("issues");
  const handlerLabel = useStepHandlerLabel(project);
  const handler = handlerLabel(step);
  if (!handler) return null;
  const actor = stepHandlerActor(step, project);
  const text = t(($) => $.workflows.hands_off_to, { name: handler });
  return (
    <span className="ml-auto flex shrink-0 items-center gap-1 pl-2 text-caption text-muted-foreground" title={text}>
      <span className="sr-only">{text}</span>
      <CornerDownRight aria-hidden className="size-3 shrink-0" />
      {actor ? (
        <ActorAvatar actorType={actor.type} actorId={actor.id} size="xs" profileLink={false} />
      ) : (
        <span aria-hidden className="max-w-20 truncate">{handler}</span>
      )}
    </span>
  );
}
