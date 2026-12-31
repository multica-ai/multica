"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type DragEndEvent,
} from "@dnd-kit/core";
import {
  SortableContext,
  arrayMove,
  sortableKeyboardCoordinates,
  useSortable,
  verticalListSortingStrategy,
} from "@dnd-kit/sortable";
import { CSS } from "@dnd-kit/utilities";
import {
  ChevronDown,
  ChevronRight,
  Copy,
  CornerDownRight,
  FolderKanban,
  GripVertical,
  MoreHorizontal,
  Plus,
  Trash2,
  UserRound,
} from "@multica/ui/icons";
import { toast } from "sonner";
import { ApiError, clientErrorMessage } from "@multica/core/api";
import { useWorkspaceId } from "@multica/core/hooks";
import { useCurrentWorkspace } from "@multica/core/paths";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import { statusColumnKeys } from "@multica/core/issues";
import {
  isFixedWorkflowStatus,
  issueWorkflowKeys,
  routesByInstructions,
  statusAcceptsHandoff,
  useCreateIssueWorkflow,
  useDeleteIssueWorkflow,
  useIssueWorkflowPresence,
  useIssueWorkflows,
  useUpdateIssueWorkflow,
  workflowMiddleKeys,
  workflowNextStatus,
} from "@multica/core/issue-workflows";
import { useActorName } from "@multica/core/workspace/hooks";
import { projectListOptions } from "@multica/core/projects/queries";
import { isImeComposing } from "@multica/core/utils";
import type {
  IssueStatusEntry,
  IssueWorkflow,
  IssueWorkflowMappingPlan,
  IssueWorkflowStep,
  IssueWorkflowStepInput,
} from "@multica/core/types";
import { Button } from "@multica/ui/components/ui/button";
import { IconButton } from "@multica/ui/components/common/icon-button";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Input } from "@multica/ui/components/ui/input";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { Switch } from "@multica/ui/components/ui/switch";
import { cn } from "@multica/ui/lib/utils";
import { StatusIcon } from "../issues/components/status-icon";
import { useStatusLabel } from "../issues/utils/status-label";
import { ActorAvatar } from "../common/actor-avatar";
import { useT } from "../i18n";
import { BriefPreviewDialog, HandoffFields, savedHandoff } from "./handoff-form";
import { stepRefKeys } from "./step-instructions-editor";
import { stepHandlerActor, useStepHandlerLabel } from "./step-handler";
import { WORKFLOW_TEMPLATES, type WorkflowTemplateId } from "./templates";
import { WorkflowMappingDialog } from "./workflow-mapping-dialog";

/**
 * The name and description edit in place. A hover or focus background tells
 * them apart from the read-only note under them.
 */
const INLINE_FIELD =
  "-mx-1.5 block w-[calc(100%+0.75rem)] rounded-md bg-transparent px-1.5 outline-none transition-colors placeholder:text-muted-foreground read-only:cursor-default hover:[&:not(:read-only)]:bg-accent/60 focus-visible:[&:not(:read-only)]:bg-accent/60 focus-visible:[&:not(:read-only)]:ring-1 focus-visible:[&:not(:read-only)]:ring-ring";

/** A new workflow starts from the common delivery loop instead of nothing. */
const NEW_WORKFLOW_MIDDLE = ["in_progress", "in_review"];

/** A middle column of the draft: a library status, or one to create on save. */
type DraftColumn = { id: string; status_key: string } | { id: string; new_name: string; category?: "unstarted" | "started" };

/** What entering a column does, keyed in the draft by column id. */
type Handoff = Pick<
  IssueWorkflowStep,
  "handler" | "instructions" | "next_status_key" | "back_status_key" | "route_by_instructions"
>;

const NO_HANDOFF: Handoff = { handler: { type: "none" }, instructions: "" };

interface Draft {
  name: string;
  description: string;
  backlog: boolean;
  blocked: boolean;
  middle: DraftColumn[];
  handoffs: Record<string, Handoff>;
}

/**
 * The key a column goes by in the editor: its status, or — for a status the
 * save creates — its draft id, so its handoff can be edited before the save.
 */
function columnKey(column: DraftColumn): string {
  return "status_key" in column ? column.status_key : column.id;
}

function hasHandoff(h: Handoff | undefined): h is Handoff {
  return !!h && (h.handler.type !== "none" || !!h.next_status_key || !!h.back_status_key);
}

function draftFrom(workflow: Pick<IssueWorkflow, "name" | "description" | "steps">): Draft {
  const keys = workflow.steps.map((s) => s.status_key);
  const handoffs: Record<string, Handoff> = {};
  for (const s of workflow.steps) {
    const h = {
      handler: s.handler,
      instructions: s.instructions,
      next_status_key: s.next_status_key,
      back_status_key: s.back_status_key,
      ...(s.route_by_instructions ? { route_by_instructions: true } : {}),
    };
    if (hasHandoff(h)) handoffs[s.status_key] = h;
  }
  return {
    name: workflow.name,
    description: workflow.description,
    backlog: keys.includes("backlog"),
    blocked: keys.includes("blocked"),
    middle: workflowMiddleKeys(workflow).map((key) => ({ id: key, status_key: key })),
    handoffs,
  };
}

/** Every column of the draft in board order. */
function draftColumns(draft: Draft): DraftColumn[] {
  const fixed = (key: string): DraftColumn => ({ id: key, status_key: key });
  return [
    ...(draft.backlog ? [fixed("backlog")] : []),
    fixed("todo"),
    ...draft.middle,
    ...(draft.blocked ? [fixed("blocked")] : []),
    fixed("done"),
    fixed("cancelled"),
  ];
}

function sameDraft(a: Draft, b: Draft): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/** Points columns that would create a status at the one the catalog already has by that name. */
function withExistingStatuses(draft: Draft, statuses: readonly IssueStatusEntry[]): Draft {
  const used = new Set(draft.middle.flatMap((c) => ("status_key" in c ? [c.status_key] : [])));
  let changed = false;
  const middle = draft.middle.map((column): DraftColumn => {
    if ("status_key" in column) return column;
    const name = column.new_name.toLowerCase();
    const existing = statuses.find((e) => e.name.toLowerCase() === name);
    if (!existing || isFixedWorkflowStatus(existing.key) || used.has(existing.key)) return column;
    used.add(existing.key);
    changed = true;
    return { id: column.id, status_key: existing.key };
  });
  return changed ? { ...draft, middle } : draft;
}

function mappingPlanFrom(err: unknown): IssueWorkflowMappingPlan | null {
  if (!(err instanceof ApiError) || err.status !== 409 || !err.body || typeof err.body !== "object") return null;
  const body = err.body as { code?: unknown; plan?: IssueWorkflowMappingPlan };
  if (body.code !== "workflow_status_mapping_required" || !body.plan) return null;
  return { ...body.plan, unchanged: body.plan.unchanged ?? [] };
}

/**
 * The workflow editor (MUL-7420): a workflow is a whole pipeline — its
 * columns and who each one hands an issue to. Todo, done and cancelled are
 * always there; backlog and blocked can be switched off; the editor arranges
 * what sits between. Selecting a column edits its handoff.
 *
 * `workflowId` is null for a new workflow; `seed` pre-fills one (duplicate).
 */
export function WorkflowEditorPage({
  workflowId,
  seed,
  template,
  canEdit,
  canDuplicate = canEdit,
  canCreateStatus = canEdit,
  onBack,
  onGone,
  onOpen,
}: {
  workflowId: string | null;
  seed: IssueWorkflow | null;
  /** Pre-fills a new workflow from a template. */
  template?: WorkflowTemplateId | null;
  canEdit: boolean;
  /** Duplicating creates a workflow, which any member may do. */
  canDuplicate?: boolean;
  /**
   * Whether saving may add statuses to the workspace catalog: statuses are
   * shared by every board, so only admins create them (MUL-8120).
   */
  canCreateStatus?: boolean;
  onBack: () => void;
  /** Leaves a workflow that no longer exists, without keeping its address in history. */
  onGone: () => void;
  /** Navigates to another workflow's editor (after create, or to a duplicate). */
  onOpen: (target: { id: string } | { duplicateOf: string }) => void;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const { workflows } = useIssueWorkflows(wsId);
  const queryClient = useQueryClient();
  const presence = useIssueWorkflowPresence(wsId, workflowId);
  const { data: projects = [] } = useQuery(projectListOptions(wsId));
  const createWorkflow = useCreateIssueWorkflow();
  const updateWorkflow = useUpdateIssueWorkflow();
  const deleteWorkflow = useDeleteIssueWorkflow();

  const saved = workflowId ? workflows.find((w) => w.id === workflowId) ?? null : null;
  const isDefault = !!saved?.is_default;
  const baseline = useMemo<Draft>(() => {
    if (saved) return draftFrom(saved);
    if (seed) return { ...draftFrom(seed), name: t(($) => $.workflows.editor.copy_name, { name: seed.name }) };
    const tpl = template ? WORKFLOW_TEMPLATES.find((x) => x.id === template) : undefined;
    if (tpl) {
      const statusName = (name: string) =>
        t(($) => ($.workflows.templates[tpl.id].statuses as Record<string, string>)[name] ?? name);
      return {
        name: t(($) => $.workflows.templates[tpl.id].name),
        description: t(($) => $.workflows.templates[tpl.id].summary),
        backlog: true,
        blocked: true,
        handoffs: {},
        middle: tpl.columns.map((column): DraftColumn => {
          if ("status" in column) return { id: column.status, status_key: column.status };
          const name = statusName(column.name);
          const existing = catalog.activeStatuses.find((e) => e.name.toLowerCase() === name.toLowerCase());
          return existing
            ? { id: existing.key, status_key: existing.key }
            : { id: `new:${name}`, new_name: name, category: column.category };
        }),
      };
    }
    return {
      name: "",
      description: "",
      backlog: true,
      blocked: true,
      middle: NEW_WORKFLOW_MIDDLE.map((key) => ({ id: key, status_key: key })),
      handoffs: {},
    };
    // Re-seed only when the target changes or the saved row is refreshed.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [saved?.updated_at, workflowId, seed?.id, template]);

  const [draft, setDraft] = useState<Draft>(baseline);
  const [mappingPlan, setMappingPlan] = useState<IssueWorkflowMappingPlan | null>(null);
  const [newName, setNewName] = useState<string | null>(null);
  const [selected, setSelected] = useState<string | null>(null);
  const [previewOpen, setPreviewOpen] = useState(false);
  useEffect(() => setDraft(baseline), [baseline]);
  // The catalog can load or change under an open draft; that must not re-seed it.
  useEffect(
    () => setDraft((d) => withExistingStatuses(d, catalog.activeStatuses)),
    [baseline, catalog.activeStatuses],
  );

  const dirty = !workflowId || !sameDraft(draft, baseline);
  const pending = createWorkflow.isPending || updateWorkflow.isPending;
  // Statuses this save would create; a member must drop them or ask an admin.
  const missingStatuses = canCreateStatus
    ? []
    : draft.middle.flatMap((c) => ("new_name" in c ? [c.new_name] : []));
  // Steps whose instructions reference a status the draft no longer lists:
  // the server refuses them, so the author fixes the marked references first.
  const listedKeys = new Set(draftColumns(draft).flatMap((c) => ("status_key" in c ? [c.status_key] : [])));
  const brokenRefSteps = draftColumns(draft).flatMap((c) => {
    const h = draft.handoffs[c.id];
    const refs = h ? stepRefKeys(savedHandoff(h).instructions) : [];
    return refs.some((key) => !listedKeys.has(key)) ? [c] : [];
  });
  const canSave =
    canEdit &&
    dirty &&
    draft.name.trim().length > 0 &&
    !pending &&
    missingStatuses.length === 0 &&
    brokenRefSteps.length === 0;
  const usedBy = saved
    ? projects.filter((p) => (saved.is_default ? !p.workflow_id : saved.project_ids.includes(p.id)))
    : [];
  const columns = draftColumns(draft);
  const middleKeys = draft.middle.flatMap((c) => ("status_key" in c ? [c.status_key] : []));
  const addable = statusColumnKeys(catalog).filter((key) => !isFixedWorkflowStatus(key) && !middleKeys.includes(key));
  const ids = draft.middle.map((c) => c.id);
  const targetKeys = columns.flatMap((c) => ("status_key" in c ? [c.status_key] : []));
  // Next, back and step references can only name statuses that exist before
  // the save; references show what entering each step does in the draft.
  // Handoffs are keyed by column id, which for a column the catalog later
  // matched by name is still its draft id, not its status key.
  const flow = {
    steps: columns.flatMap((c) => ("status_key" in c ? [{ status_key: c.status_key, ...(draft.handoffs[c.id] ?? NO_HANDOFF) }] : [])),
  };
  // The default next follows the whole draft, unsaved columns included —
  // the order the server resolves it in once the draft is saved.
  const draftFlow = { steps: columns.map((c) => ({ status_key: columnKey(c), ...NO_HANDOFF })) };
  const stepLabel = (column: DraftColumn) => ("status_key" in column ? labelOf(column.status_key) : column.new_name);
  const columnLabel = (key: string) => {
    if (!key) return "";
    const column = draft.middle.find((c) => c.id === key && "new_name" in c);
    return column && "new_name" in column ? column.new_name : labelOf(key);
  };
  const selectedId = selected ?? "todo";
  const selectedColumn = columns.find((c) => c.id === selectedId && "status_key" in c && statusAcceptsHandoff(c.status_key, catalog));
  const selectedStep: IssueWorkflowStep | null =
    selectedColumn && "status_key" in selectedColumn
      ? { status_key: selectedColumn.status_key, ...(draft.handoffs[selectedColumn.id] ?? NO_HANDOFF) }
      : null;
  // What the save writes for a step's handoff, which the brief preview shows
  // too: the parts its handler uses, with next and back dropped when they
  // name a status the draft no longer lists.
  const listedTargets = new Set(targetKeys);
  const savedPart = (raw: Handoff | undefined): Handoff | undefined => {
    if (!raw) return undefined;
    const h = savedHandoff(raw);
    return {
      ...h,
      next_status_key: h.next_status_key && listedTargets.has(h.next_status_key) ? h.next_status_key : undefined,
      back_status_key: h.back_status_key && listedTargets.has(h.back_status_key) ? h.back_status_key : undefined,
    };
  };
  // The server can render only statuses that exist, so a draft that creates
  // one previews after the save, when the preview matches what runs.
  const createsStatuses = draft.middle.some((c) => "new_name" in c);
  const previewSteps = columns.flatMap((c) =>
    "status_key" in c ? [{ status_key: c.status_key, ...(savedPart(draft.handoffs[c.id]) ?? NO_HANDOFF) }] : [],
  );
  const patchHandoff = (id: string, patch: Partial<Handoff>) =>
    setDraft((d) => ({ ...d, handoffs: { ...d.handoffs, [id]: { ...(d.handoffs[id] ?? NO_HANDOFF), ...patch } } }));

  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 4 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const onDragEnd = ({ active, over }: DragEndEvent) => {
    if (!over || active.id === over.id) return;
    setDraft((d) => ({ ...d, middle: arrayMove(d.middle, ids.indexOf(String(active.id)), ids.indexOf(String(over.id))) }));
  };

  const addNew = () => {
    const name = newName?.trim();
    if (!name) return;
    const id = `new:${name}:${Date.now()}`;
    setDraft((d) => ({ ...d, middle: [...d.middle, { id, new_name: name }] }));
    setSelected(id);
    setNewName(null);
  };

  const save = async (mapping?: Record<string, string>) => {
    const steps: IssueWorkflowStepInput[] = columns.map((c) => {
      const h = savedPart(draft.handoffs[c.id]);
      const handoff = hasHandoff(h)
        ? {
            ...(h.handler.type !== "none" ? { handler: h.handler, instructions: h.instructions } : {}),
            ...(h.route_by_instructions !== undefined ? { route_by_instructions: h.route_by_instructions } : {}),
            ...(h.next_status_key ? { next_status_key: h.next_status_key } : {}),
            ...(h.back_status_key ? { back_status_key: h.back_status_key } : {}),
          }
        : {};
      return "status_key" in c
        ? { status_key: c.status_key, ...handoff }
        : { new_status: { name: c.new_name, ...(c.category ? { category: c.category } : {}) }, ...handoff };
    });
    const body = {
      ...(isDefault ? {} : { name: draft.name.trim() }),
      description: draft.description.trim(),
      steps,
      ...(mapping ? { status_mapping: mapping } : {}),
    };
    try {
      if (workflowId) {
        await updateWorkflow.mutateAsync({ id: workflowId, ...body });
        toast.success(t(($) => $.workflows.editor.saved));
      } else {
        const created = await createWorkflow.mutateAsync({ ...body, name: draft.name.trim() });
        toast.success(t(($) => $.workflows.editor.created));
        onOpen({ id: created.id });
      }
      setMappingPlan(null);
    } catch (err) {
      const plan = mappingPlanFrom(err);
      if (plan) {
        setMappingPlan(plan);
        return;
      }
      toast.error(clientErrorMessage(err) ?? t(($) => $.workflows.editor.error));
    }
  };

  const notFound = t(($) => $.workflows.editor.not_found);
  const onGoneRef = useRef(onGone);
  const mountedRef = useRef(true);
  const [deleting, setDeleting] = useState(false);
  useEffect(() => {
    onGoneRef.current = onGone;
  });
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
    };
  }, []);
  // Deleted elsewhere, or a saved tab reopened a workflow deleted since. While
  // this page deletes it, `remove` leaves; if that fails, this decides again.
  useEffect(() => {
    if (presence !== "gone" || deleting) return;
    toast.info(notFound, { id: `workflow-gone:${workflowId}` });
    onGoneRef.current();
  }, [presence, deleting, workflowId, notFound]);

  const remove = async () => {
    if (!workflowId) return;
    setDeleting(true);
    try {
      await deleteWorkflow.mutateAsync(workflowId);
      toast.success(t(($) => $.workflows.settings.deleted));
      // On desktop the user may have switched tabs meanwhile, and leaving
      // would navigate the tab they are on now.
      if (mountedRef.current) onGoneRef.current();
    } catch (err) {
      setDeleting(false);
      toast.error(clientErrorMessage(err) ?? t(($) => $.workflows.settings.delete_error));
    }
  };

  if (presence === "checking" || presence === "gone") {
    return (
      <div className="space-y-4">
        <Breadcrumb onBack={onGone} current="" />
        <Spinner className="size-4" />
      </div>
    );
  }
  if (presence === "unverified") {
    // The list page stays mounted under the editor, so a list that failed to
    // load is not fetched again just by going back to it.
    const leave = () => {
      void queryClient.invalidateQueries({ queryKey: issueWorkflowKeys.list(wsId) });
      onGone();
    };
    return (
      <div className="space-y-4">
        <Breadcrumb onBack={leave} current="" />
        <p className="text-body text-muted-foreground">{t(($) => $.workflows.editor.load_failed)}</p>
        <Button variant="outline" size="sm" onClick={leave}>
          {t(($) => $.workflows.editor.back_to_list)}
        </Button>
      </div>
    );
  }

  const title = draft.name.trim() || t(($) => $.workflows.editor.create_title);
  const middleIds = new Set(ids);
  const isOff = (column: DraftColumn) =>
    "status_key" in column &&
    ((column.status_key === "backlog" && !draft.backlog) || (column.status_key === "blocked" && !draft.blocked));
  const listed: DraftColumn[] = [
    { id: "backlog", status_key: "backlog" },
    { id: "todo", status_key: "todo" },
    ...draft.middle,
    { id: "blocked", status_key: "blocked" },
    { id: "done", status_key: "done" },
    { id: "cancelled", status_key: "cancelled" },
  ];
  const current = listed.find((c) => c.id === selectedId) ?? listed[1]!;
  const nextOf = (column: DraftColumn, h: Handoff | undefined) =>
    h?.next_status_key ?? workflowNextStatus(draftFlow, columnKey(column), catalog.categoryOf);
  const routeOf = (column: DraftColumn, h: Handoff | undefined) =>
    h && routesByInstructions(h)
      ? t(($) => $.workflows.editor.card_by_instructions)
      : columnLabel(nextOf(column, h))
        ? t(($) => $.workflows.editor.card_then, { status: columnLabel(nextOf(column, h)) })
        : undefined;
  const card = (column: DraftColumn) => {
    const key = "status_key" in column ? column.status_key : null;
    const optional = key === "backlog" || key === "blocked";
    const off = isOff(column);
    const props = {
      column,
      off,
      start: key === "todo",
      handoff: off ? undefined : draft.handoffs[column.id],
      route: off ? undefined : routeOf(column, draft.handoffs[column.id]),
      selected: current.id === column.id,
      onSelect: () => setSelected(column.id),
      toggle: optional
        ? { checked: !off, disabled: !canEdit, onChange: (on: boolean) => setDraft((d) => ({ ...d, [key]: on })) }
        : undefined,
    };
    return (
      <li key={column.id}>
        {middleIds.has(column.id) ? <SortableStepCard {...props} draggable={canEdit} /> : <StepCard {...props} />}
      </li>
    );
  };
  const replaceStatus = (column: DraftColumn, key: string) => {
    setDraft((d) => {
      const { [column.id]: moved, ...rest } = d.handoffs;
      return {
        ...d,
        middle: d.middle.map((c) => (c.id === column.id ? { id: key, status_key: key } : c)),
        handoffs: moved ? { ...rest, [key]: moved } : rest,
      };
    });
    setSelected(key);
  };
  const removeColumn = (column: DraftColumn) => {
    setDraft((d) => ({ ...d, middle: d.middle.filter((c) => c.id !== column.id) }));
    setSelected("todo");
    // The steps whose instructions still route to it get a marked reference.
    const key = columnKey(column);
    const referencing = columns.filter((c) => {
      const h = draft.handoffs[c.id];
      return c.id !== column.id && !!h && stepRefKeys(savedHandoff(h).instructions).includes(key);
    });
    if (referencing.length > 0) {
      toast.warning(
        t(($) => $.workflows.editor.removed_referenced, {
          status: stepLabel(column),
          steps: referencing.map(stepLabel).join(t(($) => $.workflows.list_separator)),
        }),
      );
    }
  };

  return (
    <div className="space-y-6">
      <div className="space-y-3">
        <Breadcrumb onBack={onBack} current={title} />
        <div className="flex items-start gap-3">
          <div className="min-w-0 flex-1">
            <input
              aria-label={t(($) => $.workflows.editor.name)}
              value={draft.name}
              maxLength={64}
              readOnly={!canEdit || isDefault}
              placeholder={t(($) => $.workflows.editor.name_placeholder)}
              onChange={(e) => setDraft((d) => ({ ...d, name: e.target.value }))}
              className={cn(INLINE_FIELD, "h-9 text-title-lg font-semibold tracking-tight")}
            />
            <input
              aria-label={t(($) => $.workflows.editor.description)}
              value={draft.description}
              maxLength={256}
              readOnly={!canEdit}
              placeholder={canEdit ? t(($) => $.workflows.editor.description_placeholder) : ""}
              onChange={(e) => setDraft((d) => ({ ...d, description: e.target.value }))}
              className={cn(INLINE_FIELD, "mt-0.5 h-7 text-body")}
            />
            <p className="mt-2 flex items-start gap-1.5 text-caption leading-5 text-muted-foreground">
              <FolderKanban aria-hidden className="mt-0.5 size-3.5 shrink-0" />
              <span>
                {isDefault
                  ? t(($) => $.workflows.editor.default_note)
                  : usedBy.length > 0
                    ? t(($) => $.workflows.editor.used_by_note, {
                        count: usedBy.length,
                        names: usedBy.map((p) => p.title).join(t(($) => $.workflows.list_separator)),
                      })
                    : t(($) => $.workflows.editor.unused_note)}
              </span>
            </p>
          </div>
          {(canEdit || canDuplicate) && (
            <div className="flex shrink-0 items-center gap-2">
              {canEdit && dirty && workflowId && (
                <span className="text-caption text-muted-foreground">{t(($) => $.workflows.editor.unsaved)}</span>
              )}
              {canDuplicate && workflowId && (
                <Button variant="outline" className="gap-1.5" onClick={() => onOpen({ duplicateOf: workflowId })}>
                  <Copy className="size-3.5" />
                  {t(($) => $.workflows.editor.duplicate)}
                </Button>
              )}
              {canEdit && (
                <Button onClick={() => void save()} disabled={!canSave} aria-busy={pending}>
                  {pending && <Spinner className="size-3.5" />}
                  {workflowId ? t(($) => $.workflows.editor.save) : t(($) => $.workflows.editor.create)}
                </Button>
              )}
              {canEdit && workflowId && !isDefault && (
                <DropdownMenu>
                  <DropdownMenuTrigger
                    render={
                      <IconButton variant="ghost" size="icon" label={t(($) => $.workflows.editor.more)} tooltipSide="bottom">
                        <MoreHorizontal className="size-4" />
                      </IconButton>
                    }
                  />
                  <DropdownMenuContent align="end" className="w-56">
                    <DropdownMenuItem
                      variant="destructive"
                      disabled={usedBy.length > 0 || deleteWorkflow.isPending}
                      onClick={() => void remove()}
                    >
                      <Trash2 className="size-3.5" />
                      {t(($) => $.workflows.settings.delete)}
                    </DropdownMenuItem>
                    {usedBy.length > 0 && (
                      <p className="px-2 pb-1.5 text-caption text-muted-foreground">
                        {t(($) => $.workflows.settings.delete_in_use)}
                      </p>
                    )}
                  </DropdownMenuContent>
                </DropdownMenu>
              )}
            </div>
          )}
        </div>
      </div>

      <div className="grid items-start gap-5 lg:grid-cols-[minmax(0,20rem)_minmax(0,1fr)]">
        <div className="min-w-0">
          <ol className="space-y-2">
            {card(listed[0]!)}
            {card(listed[1]!)}
            <DndContext sensors={sensors} collisionDetection={closestCenter} onDragEnd={onDragEnd}>
              <SortableContext items={ids} strategy={verticalListSortingStrategy}>
                {draft.middle.map(card)}
              </SortableContext>
            </DndContext>
            {listed.slice(-3).map(card)}
          </ol>
          {canEdit && (
            <div className="mt-3 flex flex-wrap items-center gap-2">
              <DropdownMenu>
                <DropdownMenuTrigger
                  render={
                    <Button variant="outline" size="sm" className="gap-1.5">
                      <Plus className="size-3.5" />
                      {t(($) => $.workflows.editor.add_step)}
                    </Button>
                  }
                />
                <DropdownMenuContent align="start" className="max-h-80 w-56 overflow-y-auto">
                  {addable.map((key) => (
                    <DropdownMenuItem
                      key={key}
                      onClick={() => {
                        setDraft((d) => ({ ...d, middle: [...d.middle, { id: key, status_key: key }] }));
                        setSelected(key);
                      }}
                    >
                      <StatusIcon
                        status={key}
                        category={catalog.categoryOf(key)}
                        color={catalog.colorOf(key)}
                        icon={catalog.iconOf(key)}
                        className="h-3.5 w-3.5"
                      />
                      <span className="truncate">{labelOf(key)}</span>
                    </DropdownMenuItem>
                  ))}
                  {canCreateStatus && (
                    <>
                      {addable.length > 0 && <DropdownMenuSeparator />}
                      <DropdownMenuItem onClick={() => setNewName("")}>
                        <Plus className="size-3.5" />
                        {t(($) => $.workflows.columns.new_status)}
                      </DropdownMenuItem>
                    </>
                  )}
                </DropdownMenuContent>
              </DropdownMenu>
              {newName !== null && (
                <div className="flex items-center gap-1.5">
                  <Input
                    autoFocus
                    maxLength={64}
                    value={newName}
                    className="h-8 w-44"
                    placeholder={t(($) => $.workflows.columns.name_placeholder)}
                    onChange={(e) => setNewName(e.target.value)}
                    onKeyDown={(e) => {
                      if (isImeComposing(e)) return;
                      if (e.key === "Enter") addNew();
                      if (e.key === "Escape") setNewName(null);
                    }}
                  />
                  <Button size="sm" variant="ghost" onClick={addNew} disabled={!newName.trim()}>
                    {t(($) => $.workflows.columns.add)}
                  </Button>
                </div>
              )}
            </div>
          )}
          {canEdit && missingStatuses.length > 0 && (
            <p role="alert" className="mt-3 text-caption leading-5 text-destructive">
              {t(($) => $.workflows.editor.status_needs_admin, {
                names: missingStatuses.join(t(($) => $.workflows.list_separator)),
              })}
            </p>
          )}
          {canEdit && brokenRefSteps.length > 0 && (
            <p role="alert" className="mt-3 text-caption leading-5 text-destructive">
              {t(($) => $.workflows.editor.broken_refs, {
                steps: brokenRefSteps.map(stepLabel).join(t(($) => $.workflows.list_separator)),
              })}
            </p>
          )}
          <p className="mt-3 text-caption leading-5 text-muted-foreground">{t(($) => $.workflows.editor.steps_hint)}</p>
        </div>

        <StepDetail
          key={current.id}
          column={current}
          off={isOff(current)}
          handoff={draft.handoffs[current.id]}
          flow={flow}
          defaultNextLabel={columnLabel(workflowNextStatus(draftFlow, columnKey(current), catalog.categoryOf))}
          canEdit={canEdit}
          statusOptions={middleIds.has(current.id) ? addable : null}
          onReplaceStatus={(key) => replaceStatus(current, key)}
          onRemove={canEdit && middleIds.has(current.id) ? () => removeColumn(current) : undefined}
          onPatch={(patch) => patchHandoff(current.id, patch)}
          onPreview={saved && "status_key" in current && !createsStatuses ? () => setPreviewOpen(true) : undefined}
          previewNote={saved && createsStatuses ? t(($) => $.workflows.editor.preview_needs_save) : undefined}
        />
        {saved && selectedStep && (
          <BriefPreviewDialog
            open={previewOpen}
            onOpenChange={setPreviewOpen}
            workflowId={saved.id}
            step={{ status_key: selectedStep.status_key, ...(savedPart(selectedStep) ?? NO_HANDOFF) }}
            draftSteps={previewSteps}
          />
        )}
      </div>

      <WorkflowMappingDialog
        open={mappingPlan !== null}
        onOpenChange={(open) => !open && setMappingPlan(null)}
        variant={{ kind: "edit", workflowName: draft.name.trim() }}
        plan={mappingPlan}
        targetKeys={targetKeys}
        pending={pending}
        onConfirm={(mapping) => void save(mapping)}
      />
    </div>
  );
}

function Breadcrumb({ onBack, current }: { onBack: () => void; current: string }) {
  const { t } = useT("issues");
  const workspace = useCurrentWorkspace();
  return (
    <nav className="flex items-center gap-1.5 text-caption text-muted-foreground">
      {workspace?.name && (
        <>
          <span className="truncate">{workspace.name}</span>
          <ChevronRight aria-hidden className="size-3" />
        </>
      )}
      <button type="button" onClick={onBack} className="hover:text-foreground transition-colors">
        {t(($) => $.workflows.settings.title)}
      </button>
      {current && (
        <>
          <ChevronRight aria-hidden className="size-3" />
          <span className="truncate text-foreground">{current}</span>
        </>
      )}
    </nav>
  );
}

interface StepCardProps {
  column: DraftColumn;
  /** Backlog or blocked switched off: the workflow leaves the status out. */
  off: boolean;
  /** The step new issues start on. */
  start: boolean;
  handoff: Handoff | undefined;
  /** Where the handler moves the issue next: a status, or by instructions. */
  route: string | undefined;
  selected: boolean;
  onSelect: () => void;
  toggle?: { checked: boolean; disabled: boolean; onChange: (on: boolean) => void };
}

function SortableStepCard({ draggable, ...props }: StepCardProps & { draggable: boolean }) {
  const { attributes, listeners, setNodeRef, transform, transition, isDragging } = useSortable({
    id: props.column.id,
    disabled: !draggable,
  });
  return (
    <StepCard
      {...props}
      sortable={{
        ref: setNodeRef,
        style: { transform: CSS.Transform.toString(transform), transition },
        dragging: isDragging,
        handle: draggable ? { ...attributes, ...listeners } : undefined,
      }}
    />
  );
}

/**
 * One step of the editor's list: its status and what entering it does.
 * Middle steps drag; backlog and blocked switch on and off.
 */
function StepCard({
  column,
  off,
  start,
  handoff,
  route,
  selected,
  onSelect,
  toggle,
  sortable,
}: StepCardProps & {
  sortable?: {
    ref: (node: HTMLElement | null) => void;
    style: React.CSSProperties;
    dragging: boolean;
    handle?: React.HTMLAttributes<HTMLButtonElement>;
  };
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const handlerLabel = useStepHandlerLabel(null);
  const { getActorName } = useActorName();
  const label = "status_key" in column ? labelOf(column.status_key) : column.new_name;
  const step = handoff ? { status_key: columnKey(column), ...handoff } : undefined;
  const who = handlerLabel(step);
  const actor = stepHandlerActor(step, null);

  return (
    <div
      ref={sortable?.ref}
      style={sortable?.style}
      className={cn(
        "flex items-start gap-1 rounded-lg border px-2 py-2 transition-colors",
        selected ? "border-foreground/20 bg-accent" : "border-surface-border bg-card hover:bg-accent/50",
        off && !selected && "border-dashed bg-transparent",
        sortable?.dragging && "z-10 shadow-surface",
      )}
    >
      {sortable?.handle ? (
        <TooltipHint label={t(($) => $.workflows.editor.reorder, { name: label })}>
          <button
            type="button"
            aria-label={t(($) => $.workflows.editor.reorder, { name: label })}
            className="flex h-5 w-4 shrink-0 touch-none items-center justify-center rounded-xs cursor-grab text-muted-foreground active:cursor-grabbing"
            {...sortable.handle}
          >
            <GripVertical className="size-3.5" />
          </button>
        </TooltipHint>
      ) : (
        <span className="h-5 w-4 shrink-0" />
      )}
      <button
        type="button"
        onClick={onSelect}
        aria-pressed={selected}
        className={cn("min-w-0 flex-1 text-left", off && "opacity-60")}
      >
        <span className="flex h-5 items-center gap-2">
          {"status_key" in column ? (
            <StatusIcon
              status={column.status_key}
              category={catalog.categoryOf(column.status_key)}
              color={catalog.colorOf(column.status_key)}
              icon={catalog.iconOf(column.status_key)}
              className="h-3.5 w-3.5 shrink-0"
            />
          ) : (
            <Plus aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
          )}
          <span className="min-w-0 truncate text-body font-medium">{label}</span>
          {start && <Badge>{t(($) => $.workflows.editor.start)}</Badge>}
          {!("status_key" in column) && <Badge>{t(($) => $.workflows.editor.new_badge)}</Badge>}
        </span>
        <span className="mt-1 flex min-w-0 items-center gap-1 text-caption text-muted-foreground">
          {off ? (
            <span className="truncate">{t(($) => $.workflows.editor.step_off_short)}</span>
          ) : who ? (
            <>
              <CornerDownRight aria-hidden className="size-3 shrink-0" />
              <span className="shrink-0">{t(($) => $.workflows.editor.card_hand_to)}</span>
              {actor && <ActorAvatar actorType={actor.type} actorId={actor.id} size="xs" profileLink={false} />}
              <span className="min-w-0 truncate text-foreground">{actor ? getActorName(actor.type, actor.id) : who}</span>
              {(handoff?.handler.type === "agent" || handoff?.handler.type === "squad") && route && (
                <span className="shrink-0 truncate">· {route}</span>
              )}
            </>
          ) : (
            <>
              <UserRound aria-hidden className="size-3 shrink-0" />
              <span className="truncate">{t(($) => $.workflows.handler.none)}</span>
            </>
          )}
        </span>
      </button>
      {toggle && (
        <Switch
          size="sm"
          className="mt-0.5"
          checked={toggle.checked}
          disabled={toggle.disabled}
          onCheckedChange={toggle.onChange}
          aria-label={t(($) => $.workflows.editor.include_status, { status: label })}
        />
      )}
    </div>
  );
}

function Badge({ children }: { children: React.ReactNode }) {
  return (
    <span className="shrink-0 rounded-xs bg-muted px-1.5 py-0.5 text-micro text-muted-foreground">{children}</span>
  );
}

/** The selected step: its status and its handoff. */
function StepDetail({
  column,
  off,
  handoff,
  flow,
  canEdit,
  statusOptions,
  onReplaceStatus,
  onRemove,
  onPatch,
  onPreview,
  previewNote,
  defaultNextLabel,
}: {
  column: DraftColumn;
  off: boolean;
  handoff: Handoff | undefined;
  flow: Pick<IssueWorkflow, "steps">;
  canEdit: boolean;
  /** Statuses a middle step can switch to; null for fixed steps. */
  statusOptions: string[] | null;
  onReplaceStatus: (key: string) => void;
  onRemove?: () => void;
  onPatch: (patch: Partial<Handoff>) => void;
  onPreview?: () => void;
  /** Why the brief cannot be previewed yet, shown in its place. */
  previewNote?: string;
  /** The default next status's label, resolved over the whole draft. */
  defaultNextLabel: string;
}) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const catalog = useIssueStatuses(wsId);
  const labelOf = useStatusLabel(wsId);
  const key = "status_key" in column ? column.status_key : null;
  const label = key ? labelOf(key) : "new_name" in column ? column.new_name : "";
  const icon = (statusKey: string, className = "h-3.5 w-3.5 shrink-0") => (
    <StatusIcon
      status={statusKey}
      category={catalog.categoryOf(statusKey)}
      color={catalog.colorOf(statusKey)}
      icon={catalog.iconOf(statusKey)}
      className={className}
    />
  );
  const title = (
    <>
      {key ? icon(key, "h-4 w-4 shrink-0") : <Plus aria-hidden className="size-4 shrink-0 text-muted-foreground" />}
      <h3 className="min-w-0 truncate text-body font-semibold">{label}</h3>
    </>
  );

  return (
    <section className="min-w-0 rounded-xl border border-surface-border bg-card lg:sticky lg:top-4">
      <header className="flex items-center gap-2 border-b border-surface-border px-5 py-3">
        {statusOptions && canEdit ? (
          // A middle step can switch to another status of the library.
          <DropdownMenu>
            <DropdownMenuTrigger
              render={
                <button
                  type="button"
                  aria-label={t(($) => $.workflows.editor.change_status, { status: label })}
                  className="-mx-1.5 flex min-w-0 items-center gap-2 rounded-md px-1.5 py-0.5 transition-colors hover:bg-accent/60"
                />
              }
            >
              {title}
              <ChevronDown aria-hidden className="size-3.5 shrink-0 text-muted-foreground" />
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start" className="max-h-80 w-56 overflow-y-auto">
              {statusOptions.length === 0 ? (
                <p className="px-2 py-1.5 text-caption text-muted-foreground">{t(($) => $.workflows.editor.no_other_status)}</p>
              ) : (
                statusOptions.map((option) => (
                  <DropdownMenuItem key={option} onClick={() => onReplaceStatus(option)}>
                    {icon(option)}
                    <span className="truncate">{labelOf(option)}</span>
                  </DropdownMenuItem>
                ))
              )}
            </DropdownMenuContent>
          </DropdownMenu>
        ) : (
          title
        )}
        {key ? (
          <code className="truncate font-mono text-caption text-muted-foreground">{key}</code>
        ) : (
          <Badge>{t(($) => $.workflows.editor.new_badge)}</Badge>
        )}
        {onRemove && (
          <IconButton
            variant="ghost"
            size="icon-sm"
            className="ml-auto text-muted-foreground"
            label={t(($) => $.workflows.editor.remove)}
            onClick={onRemove}
          >
            <Trash2 className="size-3.5" />
          </IconButton>
        )}
      </header>
      <div className="p-5">
        {!key && <p className="mb-4 text-caption leading-5 text-muted-foreground">{t(($) => $.workflows.editor.status_new_hint)}</p>}
        {off ? (
          <p className="text-caption leading-5 text-muted-foreground">{t(($) => $.workflows.editor.step_off)}</p>
        ) : !key || statusAcceptsHandoff(key, catalog) ? (
          // A new status is a middle column, so it always takes a handoff;
          // the save creates the status and keeps the handoff on it.
          <HandoffFields
            step={{ status_key: columnKey(column), ...(handoff ?? NO_HANDOFF) }}
            workflow={flow}
            canEdit={canEdit}
            onPatch={onPatch}
            onPreview={onPreview}
            previewNote={previewNote}
            defaultNextLabel={defaultNextLabel}
          />
        ) : (
          <p className="text-caption leading-5 text-muted-foreground">{t(($) => $.workflows.editor.no_handoff_step)}</p>
        )}
      </div>
    </section>
  );
}
