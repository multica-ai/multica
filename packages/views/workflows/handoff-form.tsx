"use client";

import { useEffect, useId, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion, useIsPresent } from "motion/react";
import { toast } from "sonner";
import { api, clientErrorMessage } from "@multica/core/api";
import { useReducedMotion } from "@multica/core/appearance";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { routesByInstructions, useSetWorkflowHandoff, workflowNextStatus } from "@multica/core/issue-workflows";
import { projectListOptions } from "@multica/core/projects/queries";
import { agentListOptions, memberListOptions, squadListOptions } from "@multica/core/workspace/queries";
import type { IssueWorkflow, IssueWorkflowStep, Project } from "@multica/core/types";
import { AnimatedHeight } from "@multica/ui/components/ui/animated-height";
import { Button } from "@multica/ui/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
} from "@multica/ui/components/ui/select";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { UI_EASE_IN, UI_EASE_OUT, UI_MOTION_DURATION } from "@multica/ui/lib/motion";
import { cn } from "@multica/ui/lib/utils";
import { ChevronDown, Eye, UserRound } from "@multica/ui/icons";
import { ActorAvatar } from "../common/actor-avatar";
import { PickerEmpty, PickerItem, PickerSection, PropertyPicker } from "../issues/components/pickers/property-picker";
import { StatusIcon } from "../issues/components/status-icon";
import { useStatusLabel } from "../issues/utils/status-label";
import { useT } from "../i18n";
import { StepInstructionsEditor, type StepRefOption } from "./step-instructions-editor";
import { useStepHandlerLabel } from "./step-handler";

const NOT_SET = "__not_set__";

type SavedHandoffFields = "handler" | "instructions" | "next_status_key" | "back_status_key" | "route_by_instructions";

/**
 * The parts of a handoff that are saved. Instructions and how the step routes
 * reach an agent's or squad leader's brief; routing by the instructions sets
 * no next or back status.
 */
export function savedHandoff<T extends Pick<IssueWorkflowStep, SavedHandoffFields>>(step: T): T {
  if (!runsAgent(step.handler)) {
    return { ...step, instructions: "", next_status_key: undefined, back_status_key: undefined, route_by_instructions: undefined };
  }
  // An agent step always states how it routes: a write that leaves the field
  // out keeps the stored value, for clients that predate it.
  if (step.route_by_instructions) return { ...step, next_status_key: undefined, back_status_key: undefined };
  return { ...step, route_by_instructions: false };
}

function sameStep(a: IssueWorkflowStep, b: IssueWorkflowStep): boolean {
  return (
    a.handler.type === b.handler.type &&
    (a.handler.id ?? "") === (b.handler.id ?? "") &&
    a.instructions === b.instructions &&
    (a.next_status_key ?? "") === (b.next_status_key ?? "") &&
    (a.back_status_key ?? "") === (b.back_status_key ?? "") &&
    !!a.route_by_instructions === !!b.route_by_instructions
  );
}

/**
 * The other projects using `workflow` besides `projectId`, and a short label
 * naming them ("A、B" or "A、B、C and 2 more").
 */
export function useWorkflowSharing(workflow: IssueWorkflow, projectId: string | undefined) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const { data: projects = [] } = useQuery(projectListOptions(wsId));
  return useMemo(() => {
    const others = workflow.project_ids
      .filter((id) => id !== projectId)
      .map((id) => projects.find((p) => p.id === id))
      .filter((p): p is Project => !!p);
    const separator = t(($) => $.workflows.list_separator);
    const names = others.slice(0, 3).map((p) => p.title).join(separator);
    const label =
      others.length > 3 ? t(($) => $.workflows.handoff.scope_more, { names, count: others.length }) : names;
    return { others, label };
  }, [workflow.project_ids, projectId, projects, t]);
}

type SaveScope = "all" | "project";

/**
 * One column's handoff (MUL-7420): who entering the column hands the issue
 * to, what they are told, and where it goes next. It belongs to the workflow,
 * so saving applies to every project using it — unless, opened from one of
 * several projects sharing a named workflow, the admin chooses to keep the
 * change to that project: it then lands on a copy of the workflow only that
 * project uses. The board's column popover and the full-flow panel both
 * render this form.
 */
export function WorkflowHandoffForm({
  workflow,
  statusKey,
  canEdit,
  canCopyForProject = true,
  project,
  onSaved,
}: {
  workflow: IssueWorkflow;
  statusKey: string;
  canEdit: boolean;
  /**
   * Whether saving for this project only is offered: the copy switches the
   * project's workflow, which only admins and the project's lead may do.
   */
  canCopyForProject?: boolean;
  /** The project the form is opened from: the brief preview is for it. */
  project?: Pick<Project, "id" | "title">;
  onSaved?: () => void;
}) {
  const { t } = useT("issues");
  const sharing = useWorkflowSharing(workflow, project?.id);
  const [scope, setScope] = useState<SaveScope>("all");
  const saved = useMemo<IssueWorkflowStep>(
    () =>
      workflow.steps.find((s) => s.status_key === statusKey) ?? {
        status_key: statusKey,
        handler: { type: "none" },
        instructions: "",
      },
    [statusKey, workflow.steps],
  );
  const [draft, setDraft] = useState<IssueWorkflowStep>(saved);
  const [previewOpen, setPreviewOpen] = useState(false);
  const setHandoff = useSetWorkflowHandoff();
  useEffect(() => setDraft(saved), [saved]);

  const handler = draft.handler;
  const needsTarget = (handler.type === "agent" || handler.type === "squad" || handler.type === "member") && !handler.id;
  const dirty = !sameStep(savedHandoff(draft), savedHandoff(saved));
  const askScope = canEdit && canCopyForProject && dirty && !!project && !workflow.is_default && sharing.others.length > 0;
  useEffect(() => {
    if (!dirty) setScope("all");
  }, [dirty]);

  const save = async () => {
    const out = savedHandoff(draft);
    const copyFor = askScope && scope === "project" ? project : undefined;
    try {
      const result = await setHandoff.mutateAsync({
        workflowId: workflow.id,
        statusKey,
        handler: out.handler,
        instructions: out.instructions,
        next_status_key: out.next_status_key,
        back_status_key: out.back_status_key,
        route_by_instructions: out.route_by_instructions,
        copyForProjectId: copyFor?.id,
      });
      toast.success(
        copyFor
          ? t(($) => $.workflows.handoff.saved_copy, { workflow: result.name, project: copyFor.title })
          : t(($) => $.workflows.handoff.saved),
      );
      onSaved?.();
    } catch (err) {
      toast.error(clientErrorMessage(err) ?? t(($) => $.workflows.handoff.error));
    }
  };

  return (
    <div className="space-y-4">
      <HandoffFields
        step={draft}
        workflow={workflow}
        canEdit={canEdit}
        onPatch={(patch) => setDraft((d) => ({ ...d, ...patch }))}
        onPreview={() => setPreviewOpen(true)}
      />
      {askScope && project && (
        <div className="rounded-lg border border-surface-border bg-muted/40 p-2">
          <p className="px-1.5 pb-1.5 pt-0.5 text-caption font-medium text-muted-foreground">
            {t(($) => $.workflows.handoff.scope_question)}
          </p>
          <div role="radiogroup" aria-label={t(($) => $.workflows.handoff.scope_question)} className="space-y-1">
            <ScopeOption
              selected={scope === "all"}
              onSelect={() => setScope("all")}
              title={t(($) => $.workflows.handoff.scope_all, {
                workflow: workflow.name,
                count: sharing.others.length + 1,
              })}
              hint={t(($) => $.workflows.handoff.scope_all_hint, {
                projects: [project.title, sharing.label].join(t(($) => $.workflows.list_separator)),
              })}
            />
            <ScopeOption
              selected={scope === "project"}
              onSelect={() => setScope("project")}
              title={t(($) => $.workflows.handoff.scope_project, { project: project.title })}
              hint={t(($) => $.workflows.handoff.scope_project_hint, {
                copy: `${workflow.name} (${project.title})`,
                project: project.title,
              })}
            />
          </div>
        </div>
      )}
      {canEdit ? (
        <div className="flex items-center justify-end gap-2">
          {dirty && (
            <Button variant="ghost" size="sm" onClick={() => setDraft(saved)}>
              {t(($) => $.workflows.editor.cancel)}
            </Button>
          )}
          <Button size="sm" onClick={() => void save()} disabled={!dirty || needsTarget || setHandoff.isPending}>
            {setHandoff.isPending && <Spinner className="size-3.5" />}
            {t(($) => $.workflows.editor.save)}
          </Button>
        </div>
      ) : (
        <p className="text-caption text-muted-foreground">{t(($) => $.workflows.handoff.read_only)}</p>
      )}
      <BriefPreviewDialog
        open={previewOpen}
        onOpenChange={setPreviewOpen}
        workflowId={workflow.id}
        projectId={project?.id}
        step={draft}
      />
    </div>
  );
}

function RadioDot({ selected }: { selected: boolean }) {
  return (
    <span
      aria-hidden
      className={cn(
        "mt-0.5 flex size-4 shrink-0 items-center justify-center rounded-full border",
        selected ? "border-brand" : "border-input",
      )}
    >
      {selected && <span className="size-2 rounded-full bg-brand" />}
    </span>
  );
}

function ScopeOption({
  selected,
  onSelect,
  title,
  hint,
}: {
  selected: boolean;
  onSelect: () => void;
  title: string;
  hint: string;
}) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      onClick={onSelect}
      className={cn(
        "flex w-full items-start gap-2.5 rounded-md px-2 py-1.5 text-left transition-colors",
        selected ? "bg-background shadow-surface ring-1 ring-surface-border" : "hover:bg-accent/60",
      )}
    >
      <RadioDot selected={selected} />
      <span className="min-w-0">
        <span className="block text-body font-medium">{title}</span>
        <span className="block text-caption leading-5 text-muted-foreground">{hint}</span>
      </span>
    </button>
  );
}

/** Whether a handler runs, and so reads instructions and picks the next status. */
function runsAgent(handler: IssueWorkflowStep["handler"]): boolean {
  return handler.type === "agent" || handler.type === "squad";
}

/**
 * The handoff fields of one column (MUL-11131): who entering it hands the
 * issue to, in one picker; for an agent, what the step does — with the steps
 * it routes to referenced in place — and whether its instructions or a set
 * next / back status decide where the issue goes. The caller owns saving.
 */
export function HandoffFields({
  step,
  workflow,
  canEdit,
  onPatch,
  onPreview,
  previewNote,
  defaultNextLabel,
}: {
  step: IssueWorkflowStep;
  /** The statuses next, back and references may name, with their handoffs. */
  workflow: Pick<IssueWorkflow, "steps">;
  canEdit: boolean;
  onPatch: (patch: Partial<IssueWorkflowStep>) => void;
  onPreview?: () => void;
  /** Shown instead of the preview link when the brief cannot be previewed yet. */
  previewNote?: string;
  /**
   * The default next status's label ("" for none), when it is resolved
   * against more columns than `workflow` lists — the editor's unsaved ones.
   */
  defaultNextLabel?: string;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const catalog = useIssueStatuses(wsId);
  const handlerLabel = useStepHandlerLabel(null);
  // Not derived from the status key: a step for a status still to be created
  // goes by a draft id that need not be a valid element id.
  const instructionsId = useId();
  const nextDefault = workflowNextStatus(
    { steps: workflow.steps.map((s) => ({ ...s, next_status_key: undefined, route_by_instructions: false })) },
    step.status_key,
    catalog.categoryOf,
  );
  const nextDefaultLabel = defaultNextLabel ?? (nextDefault ? labelOf(nextDefault) : "");
  const agent = runsAgent(step.handler);
  const byInstructions = routesByInstructions(step);
  const listed = useMemo(() => new Set(workflow.steps.map((s) => s.status_key)), [workflow.steps]);
  const refOptions = useMemo<StepRefOption[]>(
    () =>
      workflow.steps
        .filter((s) => s.status_key !== step.status_key)
        .map((s) => {
          const who = handlerLabel(s);
          const effect = !who
            ? t(($) => $.workflows.handoff.ref_effect_none)
            : runsAgent(s.handler)
              ? t(($) => $.workflows.handoff.ref_effect_run, { name: who })
              : s.handler.type === "project_lead"
                ? t(($) => $.workflows.handoff.ref_effect_lead, { name: who })
                : t(($) => $.workflows.handoff.ref_effect_assign, { name: who });
          return { key: s.status_key, effect };
        }),
    [workflow.steps, step.status_key, handlerLabel, t],
  );
  const pickHandler = (handler: IssueWorkflowStep["handler"]) => {
    // A step newly handed to an agent routes by its instructions; one that
    // already ran an agent keeps how it routes.
    onPatch(runsAgent(handler) && !agent ? { handler, route_by_instructions: true } : { handler });
  };
  const setRouting = (value: string | null) => {
    // Next and back stay in the draft, so switching back restores them;
    // saving and previewing drop them while the step routes by instructions.
    if (value === "instructions") onPatch({ route_by_instructions: true });
    else if (value === "fixed") onPatch({ route_by_instructions: false });
  };
  const routingOptions = [
    { value: "instructions", label: t(($) => $.workflows.handoff.route_instructions) },
    { value: "fixed", label: t(($) => $.workflows.handoff.route_fixed) },
  ];

  return (
    <div className="space-y-5">
      <Field label={t(($) => $.workflows.editor.on_enter)}>
        <HandlerPicker value={step.handler} disabled={!canEdit} onChange={pickHandler} />
        {step.handler.type === "project_lead" && (
          <p className="text-caption leading-5 text-muted-foreground">{t(($) => $.workflows.handoff.project_lead_hint)}</p>
        )}
      </Field>

      {agent && (
        <>
          <Field label={t(($) => $.workflows.handoff.instructions)} htmlFor={instructionsId}>
            <StepInstructionsEditor
              id={instructionsId}
              value={step.instructions}
              onChange={(instructions) => onPatch({ instructions })}
              options={refOptions}
              listed={listed}
              readOnly={!canEdit}
              placeholder={t(($) => $.workflows.editor.instructions_placeholder)}
            />
          </Field>
          <div className="space-y-3 border-t border-surface-border pt-4">
            <div className="flex items-center justify-between gap-3">
              <span className="text-caption font-medium">{t(($) => $.workflows.handoff.next_step)}</span>
              <Select
                items={routingOptions}
                value={byInstructions ? "instructions" : "fixed"}
                disabled={!canEdit}
                onValueChange={setRouting}
              >
                <SelectTrigger aria-label={t(($) => $.workflows.handoff.next_step)} className="w-auto min-w-32">
                  <span className="truncate">
                    {byInstructions ? routingOptions[0]!.label : routingOptions[1]!.label}
                  </span>
                </SelectTrigger>
                <SelectContent>
                  {routingOptions.map((option) => (
                    <SelectItem key={option.value} value={option.value}>
                      {option.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <RoutingBody mode={byInstructions ? "instructions" : "fixed"}>
              {byInstructions ? (
                <p className="text-caption leading-5 text-muted-foreground">
                  {t(($) => $.workflows.handoff.route_instructions_hint)}
                </p>
              ) : (
                <NextBackFields
                  step={step}
                  workflow={workflow}
                  canEdit={canEdit}
                  nextDefaultLabel={nextDefaultLabel}
                  onPatch={onPatch}
                />
              )}
            </RoutingBody>
          </div>
        </>
      )}
      {agent && onPreview && (
        <button
          type="button"
          onClick={onPreview}
          className="flex items-center gap-1.5 text-caption font-medium text-brand hover:underline"
        >
          <Eye aria-hidden className="size-3.5" />
          {t(($) => $.workflows.editor.preview_brief)}
        </button>
      )}
      {agent && !onPreview && previewNote && (
        <p className="text-caption leading-5 text-muted-foreground">{previewNote}</p>
      )}
    </div>
  );
}

/**
 * What "Next step" shows for its mode, as a content switch: the old body fades
 * out, the new one fades in, and the height between them eases rather than
 * jumping the fields below.
 */
function RoutingBody({ mode, children }: { mode: string; children: React.ReactNode }) {
  const reduceMotion = useReducedMotion();
  if (reduceMotion) return <div data-routing>{children}</div>;
  return (
    <AnimatedHeight data-routing>
      <AnimatePresence mode="wait" initial={false}>
        <RoutingPane key={mode}>{children}</RoutingPane>
      </AnimatePresence>
    </AnimatedHeight>
  );
}

function RoutingPane({ children }: { children: React.ReactNode }) {
  const isPresent = useIsPresent();
  return (
    <motion.div
      inert={!isPresent}
      initial={{ opacity: 0 }}
      animate={{ opacity: 1, transition: { duration: UI_MOTION_DURATION.fast, ease: UI_EASE_OUT } }}
      exit={{ opacity: 0, transition: { duration: UI_MOTION_DURATION.micro, ease: UI_EASE_IN } }}
    >
      {children}
    </motion.div>
  );
}

/**
 * Who a column hands the issue to — nobody, an agent, a squad, a member or
 * the project lead — in one picker that says what entering the step does.
 */
function HandlerPicker({
  value,
  disabled,
  onChange,
}: {
  value: IssueWorkflowStep["handler"];
  disabled: boolean;
  onChange: (handler: IssueWorkflowStep["handler"]) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const { data: agents = [] } = useQuery(agentListOptions(wsId));
  const { data: squads = [] } = useQuery(squadListOptions(wsId));
  const { data: members = [] } = useQuery(memberListOptions(wsId));
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState("");
  const q = query.trim().toLowerCase();
  const matches = (name: string) => !q || name.toLowerCase().includes(q);
  const agentRows = agents.filter((a) => !a.archived_at && matches(a.name));
  const squadRows = squads.filter((s) => !s.archived_at && matches(s.name));
  const memberRows = members.filter((m) => matches(m.name));
  const leadLabel = t(($) => $.workflows.handler.project_lead);
  const noneLabel = t(($) => $.workflows.handler.none);
  const pick = (handler: IssueWorkflowStep["handler"]) => {
    onChange(handler);
    setOpen(false);
  };
  const is = (type: string, id?: string) => value.type === type && (id === undefined || value.id === id);
  const name =
    value.type === "project_lead"
      ? leadLabel
      : value.id
        ? (value.type === "agent"
            ? agents.find((a) => a.id === value.id)?.name
            : value.type === "squad"
              ? squads.find((s) => s.id === value.id)?.name
              : members.find((m) => m.user_id === value.id)?.name) ?? ""
        : value.type === "none"
          ? noneLabel
          : "";
  const effect = {
    none: t(($) => $.workflows.handoff.effect_none),
    agent: t(($) => $.workflows.handoff.effect_agent),
    squad: t(($) => $.workflows.handoff.effect_squad),
    member: t(($) => $.workflows.handoff.effect_member),
    project_lead: t(($) => $.workflows.handoff.effect_project_lead),
    creator: "",
  }[value.type];
  const placeholder = t(($) => $.workflows.handoff.pick_handler);

  return (
    <PropertyPicker
      open={open && !disabled}
      onOpenChange={setOpen}
      align="start"
      width="w-(--anchor-width) min-w-72"
      searchable
      searchPlaceholder={t(($) => $.workflows.handoff.search_handlers)}
      onSearchChange={setQuery}
      triggerRender={
        <button
          type="button"
          disabled={disabled}
          aria-label={placeholder}
          className="flex h-10 w-full items-center gap-2.5 rounded-md border border-input bg-background px-2.5 text-left text-body transition-colors hover:bg-accent/50 disabled:cursor-default disabled:hover:bg-background"
        />
      }
      trigger={
        <>
          {(value.type === "agent" || value.type === "squad" || value.type === "member") && value.id ? (
            <ActorAvatar actorType={value.type} actorId={value.id} size="sm" profileLink={false} />
          ) : (
            <UserRound aria-hidden className="size-4 shrink-0 text-muted-foreground" />
          )}
          <span className={cn("min-w-0 flex-1 truncate", !name && "text-muted-foreground")}>{name || placeholder}</span>
          {effect && <span className="shrink-0 truncate text-caption text-muted-foreground">{effect}</span>}
          <ChevronDown aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
        </>
      }
    >
      {!q && (
        <PickerItem selected={is("none")} emptyValue onClick={() => pick({ type: "none" })}>
          <UserRound aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
          <span className="truncate">{noneLabel}</span>
        </PickerItem>
      )}
      {agentRows.length > 0 && (
        <PickerSection label={t(($) => $.workflows.handoff.group_agents)}>
          {agentRows.map((agent) => (
            <PickerItem key={agent.id} selected={is("agent", agent.id)} onClick={() => pick({ type: "agent", id: agent.id })}>
              <ActorAvatar actorType="agent" actorId={agent.id} size="xs" profileLink={false} />
              <span className="truncate">{agent.name}</span>
            </PickerItem>
          ))}
        </PickerSection>
      )}
      {squadRows.length > 0 && (
        <PickerSection label={t(($) => $.workflows.handoff.group_squads)}>
          {squadRows.map((squad) => (
            <PickerItem key={squad.id} selected={is("squad", squad.id)} onClick={() => pick({ type: "squad", id: squad.id })}>
              <ActorAvatar actorType="squad" actorId={squad.id} size="xs" profileLink={false} />
              <span className="truncate">{squad.name}</span>
            </PickerItem>
          ))}
        </PickerSection>
      )}
      {(memberRows.length > 0 || !q) && (
        <PickerSection label={t(($) => $.workflows.handoff.group_members)}>
          {!q && (
            <PickerItem selected={is("project_lead")} onClick={() => pick({ type: "project_lead" })}>
              <UserRound aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
              <span className="truncate">{leadLabel}</span>
            </PickerItem>
          )}
          {memberRows.map((member) => (
            <PickerItem
              key={member.user_id}
              selected={is("member", member.user_id)}
              onClick={() => pick({ type: "member", id: member.user_id })}
            >
              <ActorAvatar actorType="member" actorId={member.user_id} size="xs" profileLink={false} />
              <span className="truncate">{member.name}</span>
            </PickerItem>
          ))}
        </PickerSection>
      )}
      {q && agentRows.length === 0 && squadRows.length === 0 && memberRows.length === 0 && <PickerEmpty />}
    </PropertyPicker>
  );
}

function NextBackFields({
  step,
  workflow,
  canEdit,
  nextDefaultLabel,
  onPatch,
}: {
  step: IssueWorkflowStep;
  workflow: Pick<IssueWorkflow, "steps">;
  canEdit: boolean;
  /** The default next status's label; empty when there is none. */
  nextDefaultLabel: string;
  onPatch: (patch: Partial<IssueWorkflowStep>) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const others = workflow.steps.filter((s) => s.status_key !== step.status_key).map((s) => s.status_key);
  const statusIcon = (key: string) => (
    <StatusIcon
      status={key}
      category={catalog.categoryOf(key)}
      color={catalog.colorOf(key)}
      icon={catalog.iconOf(key)}
      className="h-3.5 w-3.5 shrink-0"
    />
  );

  return (
    <div className="grid gap-3 sm:grid-cols-2">
      {(["next", "back"] as const).map((kind) => {
        const field = kind === "next" ? "next_status_key" : "back_status_key";
        const value = step[field];
        const unsetLabel =
          kind === "next" && nextDefaultLabel
            ? t(($) => $.workflows.handoff.next_default, { status: nextDefaultLabel })
            : t(($) => $.workflows.editor.none_option);
        const options = [{ value: NOT_SET, label: unsetLabel }, ...others.map((key) => ({ value: key, label: labelOf(key) }))];
        return (
          <div key={kind} className="min-w-0 space-y-1.5">
            <span className="block text-caption text-muted-foreground">{t(($) => $.workflows.editor[kind])}</span>
            <Select
              items={options}
              value={value ?? NOT_SET}
              disabled={!canEdit}
              onValueChange={(v) => onPatch({ [field]: !v || v === NOT_SET ? undefined : v })}
            >
              <SelectTrigger aria-label={t(($) => $.workflows.editor[kind])} className="w-full">
                {value ? (
                  <span className="flex min-w-0 items-center gap-2">
                    {statusIcon(value)}
                    <span className="truncate">{labelOf(value)}</span>
                  </span>
                ) : (
                  <span className="truncate text-muted-foreground">{unsetLabel}</span>
                )}
              </SelectTrigger>
              <SelectContent>
                {options.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    <span className="flex items-center gap-2">
                      {option.value !== NOT_SET && statusIcon(option.value)}
                      <span>{option.label}</span>
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </div>
        );
      })}
    </div>
  );
}

function Field({
  label,
  hint,
  htmlFor,
  children,
}: {
  label: string;
  hint?: string;
  htmlFor?: string;
  children: React.ReactNode;
}) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={htmlFor} className="block text-caption font-medium">
        {label}
      </label>
      {children}
      {hint && <p className="text-caption leading-5 text-muted-foreground">{hint}</p>}
    </div>
  );
}

/**
 * The brief a column's handler receives, rendered by the server from the
 * unsaved handoff on the saved workflow — or on the editor's unsaved steps
 * when `draftSteps` is given.
 */
export function BriefPreviewDialog({
  open,
  onOpenChange,
  workflowId,
  projectId,
  step: draftStep,
  draftSteps,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  workflowId: string;
  projectId?: string;
  step: IssueWorkflowStep;
  draftSteps?: IssueWorkflowStep[];
}) {
  const step = savedHandoff(draftStep);
  const steps = draftSteps?.map(savedHandoff);
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const labelOf = useStatusLabel(wsId);
  const { data: brief, isPending } = useQuery({
    queryKey: ["issue-workflows", wsId, "brief-preview", workflowId, projectId ?? "", JSON.stringify([step, steps])],
    queryFn: () =>
      api.previewWorkflowBrief(workflowId, {
        status_key: step.status_key,
        ...(projectId ? { project_id: projectId } : {}),
        handler: step.handler,
        instructions: step.instructions,
        next_status_key: step.next_status_key,
        back_status_key: step.back_status_key,
        route_by_instructions: step.route_by_instructions,
        ...(steps ? { steps } : {}),
      }),
    enabled: open,
  });
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t(($) => $.workflows.editor.preview_title, { status: labelOf(step.status_key) })}</DialogTitle>
          <DialogDescription>{t(($) => $.workflows.editor.preview_description)}</DialogDescription>
        </DialogHeader>
        <BriefBlock brief={brief} loading={isPending} />
      </DialogContent>
    </Dialog>
  );
}

/** A handoff brief, shown as the agent reads it. */
export function BriefBlock({ brief, loading }: { brief: string | undefined; loading?: boolean }) {
  return (
    <div className="max-h-[50dvh] overflow-auto rounded-lg border border-surface-border bg-muted/40 p-4">
      {loading ? (
        <Spinner className="size-4" />
      ) : (
        <pre className="whitespace-pre-wrap break-words font-mono text-caption leading-5 text-foreground">{brief}</pre>
      )}
    </div>
  );
}
