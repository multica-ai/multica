"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useState, useRef, useEffect, useLayoutEffect, useMemo } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AppLink, resolveClickIntent, useNavigation } from "../navigation";
import {
  ArrowDown,
  ArrowUp,
  CalendarClock,
  CalendarDays,
  Check,
  ChevronRight,
  FolderKanban,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  Settings2,
  Shapes,
  Tag,
  Type,
  RefreshCw,
  X as XIcon,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
import { useScrollFade } from "@multica/ui/hooks/use-scroll-fade";
import { Spinner } from "@multica/ui/components/ui/spinner";
import { toast } from "sonner";
import type {
  Issue,
  IssueStatus,
  IssuePriority,
  IssueAssigneeType,
  IssuePropertyValue,
  SourceContextPreview,
} from "@multica/core/types";
import { contentReferencesAttachment } from "@multica/core/types";
import {
  Dialog as DialogRoot,
  DialogContent,
  DialogTitle,
} from "@multica/ui/components/ui/dialog";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@multica/ui/components/ui/dropdown-menu";
import { Popover, PopoverContent } from "@multica/ui/components/ui/popover";
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import {
  ContentEditor,
  type ContentEditorRef,
  TitleEditor,
  type TitleEditorRef,
  useFileDropZone,
  FileDropOverlay,
  useUploadGate,
  useComposerSubmit,
} from "../editor";
import { useIssueCreateUploads } from "./use-issue-create-uploads";
import { useShortcut } from "@multica/core/shortcuts";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { DeferredTooltip } from "../common/deferred-tooltip";
import {
  StatusIcon,
  StatusPicker,
  PriorityIcon,
  PriorityPicker,
  StagePicker,
  StartDatePicker,
  DueDatePicker,
  LabelPicker,
} from "../issues/components";
import { useRecordAssigneePick } from "../issues/components/pickers/assignee-picker";
import { ModelPicker } from "../agents/components/inspector/model-picker";
import { maxSiblingStage } from "../issues/components/pickers/stage-picker";
import { ProjectPicker } from "../projects/components/project-picker";
import { WorkflowPicker } from "../issues/components/pickers/workflow-picker";
import { CreateRunHint } from "../issues/components/create-run-hint";
import { useStatusLabel } from "../issues/utils/status-label";
import { useCurrentWorkspace, useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useWorkspaceId } from "@multica/core/hooks";
import { useConfigStore } from "@multica/core/config";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  stepHandsOff,
  useProjectWithWorkflow,
  useProjectWorkflow,
  workflowAllowsStatus,
  workflowStep,
  projectWorkflowBindingsOptions,
  projectBoundWorkflows,
  useIssueWorkflows,
} from "@multica/core/issue-workflows";
import { useModalStore } from "@multica/core/modals";
import { projectListOptions } from "@multica/core/projects/queries";
import { isProjectArchived } from "@multica/core/projects";
import { stepHandlerActor, useStepHandlerLabel } from "../workflows/step-handler";
import { useIssueDraftStore, type IssueCreateDraft } from "@multica/core/issues/stores/draft-store";
import { useQuickCreateStore } from "@multica/core/issues/stores/quick-create-store";
import {
  useIssueCreateSettingsStore,
  type IssueCreateField,
} from "@multica/core/issues/stores/issue-create-settings-store";
import { issueDetailOptions, childIssuesOptions } from "@multica/core/issues/queries";
import {
  useCreateCommentSubIssue,
  useCreateIssue,
  useUpdateIssue,
} from "@multica/core/issues/mutations";
import { useAttachLabelToIssue } from "@multica/core/labels";
import { propertyListOptions } from "@multica/core/properties";
import { agentListOptions } from "@multica/core/workspace/queries";
import {
  ApiError,
  DuplicateIssueErrorBodySchema,
  type DuplicateIssueErrorBody,
  parseWithFallback,
} from "@multica/core/api";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import { ClearablePillButton, PillButton } from "../common/pill-button";
import { useComposerVoice, VoiceDialogFooter, VoiceMicButton } from "../voice";
import { ActorAvatar } from "../common/actor-avatar";
import { PropertyIcon } from "../common/property-icon";
import {
  CustomPropertyValueDisplay,
  CustomPropertyValueInput,
} from "../issues/components/pickers/custom-property-picker";
import { IssuePickerCommand } from "./issue-picker-modal";
import { QuickAssigneeBar } from "./quick-assignee-bar";
import { useT } from "../i18n";
import {
  StorageLimitNotice,
  storageLimitRefusal,
  type StorageLimitRefusal,
} from "../billing/storage-limit-notice";
import { SourceContextPreviewCard, useSourceContextFailureMessage } from "./source-context-preview";
import { CopyParentFields } from "./copy-parent-fields";
import { PanelDisclosure } from "../layout/panel-nav";
import { useDialogReturnFocus } from "../common/use-dialog-return-focus";

/**
 * Names who a new issue will be handed to when its project's workflow starts
 * it on a step with a handler and no assignee was picked. (MUL-7420)
 */
function WorkflowHandoffHint({ projectId, status }: { projectId?: string; status: IssueStatus }) {
  const { t } = useT("issues");
  const wsId = useWorkspaceId();
  const workflow = useProjectWorkflow(wsId, projectId);
  const { data: projects } = useQuery({ ...projectListOptions(wsId), enabled: !!workflow });
  const project = projects?.find((p) => p.id === projectId);
  const handlerLabel = useStepHandlerLabel(project);
  const step = workflowStep(workflow, status);
  const label = handlerLabel(step);
  const actor = stepHandlerActor(step, project);
  const ready = Boolean(label);
  const [shown, setShown] = useState<{ label: string; actor: ReturnType<typeof stepHandlerActor> } | null>(
    label ? { label, actor } : null,
  );
  if (
    label &&
    (shown?.label !== label ||
      shown.actor?.id !== actor?.id ||
      shown.actor?.type !== actor?.type)
  ) {
    setShown({ label, actor });
  }
  if (!shown) return null;
  return (
    <div
      className={cn(
        "grid shrink-0 transition-[grid-template-rows,opacity] duration-200 ease-ui-out motion-reduce:transition-none",
        ready ? "grid-rows-[1fr] opacity-100" : "grid-rows-[0fr] opacity-0",
      )}
      aria-hidden={!ready}
    >
      <div className="overflow-hidden">
        <div aria-live="polite" className="flex items-center gap-1.5 px-4 pb-1 pt-0.5 text-micro text-muted-foreground">
          {shown.actor && <ActorAvatar actorType={shown.actor.type} actorId={shown.actor.id} size="sm" profileLink={false} />}
          <span className="truncate">{t(($) => $.workflows.create_handoff_hint, { name: shown.label })}</span>
        </div>
      </div>
    </div>
  );
}

/**
 * Unified Create Issue panel (MUL-11737). Combines quick brain-dump capture
 * (optional title auto-generated on the server, description focused by default,
 * top ⌥1–⌥3 quick-switch "Assign to" bar covering members, agents, squads, and
 * unassigned) with full structured issue creation in one single dialog.
 */
export function CreateIssuePanel({
  onClose,
  data,
  isExpanded,
  setIsExpanded,
  tab,
}: {
  data?: Record<string, unknown> | null;
} & ({
  tab: {
    useDraft: typeof useIssueDraftStore;
    registryKey: string;
    onCreated: (issue: Issue) => void;
  };
  onClose?: never;
  isExpanded?: never;
  setIsExpanded?: never;
} | {
  tab?: never;
  onClose: () => void;
  isExpanded: boolean;
  setIsExpanded: (v: boolean) => void;
})) {
  const { t } = useT("modals");
  const { t: tIssues } = useT("issues");
  const { t: tEditor } = useT("editor");
  const { t: tProjects } = useT("projects");
  const router = useNavigation();
  const p = useWorkspacePaths();
  const workspaceName = useCurrentWorkspace()?.name;
  const issueAutoTitleSupported = useConfigStore((s) => s.issueAutoTitleSupported);
  const issueAutoTitleLlmEnabled = useConfigStore((s) => s.issueAutoTitleLlmEnabled);

  const anchorCommentId = typeof data?.anchor_comment_id === "string" ? data.anchor_comment_id : null;
  const sourcePreview = data?.source_context_preview as SourceContextPreview | undefined;
  const sourceContextLoading = data?.source_context_loading === true;
  const sourceContextFailed = data?.source_context_failed === true;
  const sourceContextError = data?.source_context_error;
  const refetchSourceContext = data?.source_context_refetch as (() => Promise<unknown>) | undefined;
  const sourceContextExpanded = typeof data?.source_context_expanded === "boolean"
    ? data.source_context_expanded
    : undefined;
  const onSourceContextExpandedChange = data?.source_context_on_expanded_change as ((expanded: boolean) => void) | undefined;
  const sourceContextFailureMessage = useSourceContextFailureMessage();

  const useDraft = tab?.useDraft ?? useIssueDraftStore;
  const tabRoot = useRef<HTMLDivElement>(null);
  const tabSubmitting = useDraft((s) => s.tabSubmitting);
  const createdIssue = useRef<Issue | null>(null);
  const [titleAdded, setTitleAdded] = useState(false);

  // Read once, not subscribed: the draft only seeds this form's local state
  // and the editors' initial text. A subscription re-rendered the whole form
  // on every input event (IME composition updates included), causing typing lag
  // on slower machines (MUL-10485).
  const [draft] = useState(() => useDraft.getState().draft);
  const setDraft = useDraft((s) => s.setDraft);
  const beginBatchContinuation = useDraft((s) => s.beginBatchContinuation);
  const clearDraft = useDraft((s) => s.clearDraft);
  const setLastAssignee = useDraft((s) => s.setLastAssignee);
  const keepOpen = useQuickCreateStore((s) => s.keepOpen);
  const setKeepOpen = useQuickCreateStore((s) => s.setKeepOpen);
  const visibleFields = useIssueCreateSettingsStore((s) => s.issueCreateFields);

  const sendShortcut = useShortcut("send");

  // Isolated sessions (⌘K seed, comment sub-issue, doc selection, inbox
  // recovery) already seeded the isolated draft inside CreateIssueDialog before
  // mount. Direct standalone callers (e.g. CreateIssueModal in tests) may still
  // pass initial_title / initial_description / prompt without mutating the
  // ordinary draft store on mount.
  const seedTitle =
    data?.isolated_draft !== true && typeof data?.initial_title === "string" && data.initial_title.trim()
      ? data.initial_title
      : null;
  const rawSeedDesc =
    typeof data?.initial_description === "string"
      ? data.initial_description
      : typeof data?.prompt === "string"
        ? data.prompt
        : null;
  const seedDescription =
    data?.isolated_draft !== true && !anchorCommentId && rawSeedDesc && rawSeedDesc.trim()
      ? rawSeedDesc
      : null;

  const initialTitle = seedTitle ?? draft.title;
  const initialDescription = seedDescription ?? draft.description;

  const titleRef = useRef(initialTitle);
  const [hasTitle, setHasTitle] = useState(() => initialTitle.trim() !== "");
  const [hasDescription, setHasDescription] = useState(() => initialDescription.trim() !== "");
  const [titleSeed, setTitleSeed] = useState(initialTitle);
  const [formResetKey, setFormResetKey] = useState(0);
  const titleEditorRef = useRef<TitleEditorRef>(null);
  const descEditorRef = useRef<ContentEditorRef>(null);

  // Focus Description by default whenever auto-title is supported and no
  // explicit initial title was seeded, so brain-dump / paste / voice flows work
  // immediately without touching the Title field.
  const hasExplicitInitialTitle =
    typeof data?.initial_title === "string" && data.initial_title.trim().length > 0;
  const shouldFocusTitle = !issueAutoTitleSupported || hasExplicitInitialTitle || titleAdded;

  useEffect(() => {
    if (shouldFocusTitle) return;
    // Defer so focus lands after Base UI's dialog focus trap has settled,
    // without stealing focus if the user already clicked into an editor.
    const id = requestAnimationFrame(() => {
      const active = document.activeElement;
      if (
        active instanceof HTMLElement &&
        (active.tagName === "INPUT" ||
          active.tagName === "TEXTAREA" ||
          active.isContentEditable)
      ) {
        return;
      }
      descEditorRef.current?.focus("end");
    });
    return () => cancelAnimationFrame(id);
  }, [shouldFocusTitle]);

  const handleSubmitRef = useRef<() => void>(() => {});
  const voice = useComposerVoice({
    insert: (text) => descEditorRef.current?.insertText(text) ?? false,
    submit: issueAutoTitleSupported ? () => handleSubmitRef.current() : undefined,
  });
  const { isDragOver: descDragOver, dropZoneProps: descDropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((f) => descEditorRef.current?.uploadFile(f)),
  });

  const descriptionScroll = useRef<HTMLDivElement>(null);
  const descriptionFade = useScrollFade(descriptionScroll, 24);
  const fieldScroll = useRef<HTMLDivElement>(null);
  const fieldFade = useScrollFade(fieldScroll, 16, "horizontal");

  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const { categoryOf: draftStatusCategory, colorOf, iconOf, isParked } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const [status, setStatus] = useState<IssueStatus>((data?.status as IssueStatus) || draft.status);
  const [priority, setPriority] = useState<IssuePriority>(
    (data?.priority as IssuePriority | undefined) ?? draft.priority,
  );

  // Opening from a parked column (e.g. clicking `+` on Backlog) must not
  // silently prefill a remembered agent/squad assignee onto a fresh draft,
  // because that turns a quick parked note into a paused agent assignment.
  const skipRememberedAgentForParkedOpen = (() => {
    const openingStatus = data?.status as IssueStatus | undefined;
    if (!openingStatus || !isParked(openingStatus)) return false;
    if (data && ("assignee_type" in data || "assignee_id" in data || "agent_id" in data || "squad_id" in data)) {
      return false;
    }
    const hasDraftContent = draft.title.trim() !== "" || draft.description.trim() !== "";
    if (hasDraftContent || draft.assigneePick) return false;
    return draft.assigneeType === "agent" || draft.assigneeType === "squad";
  })();

  const [assigneeType, setAssigneeType] = useState<IssueAssigneeType | undefined>(() => {
    if (data && "assignee_type" in data) {
      return (data.assignee_type as IssueAssigneeType | null) ?? undefined;
    }
    if (typeof data?.squad_id === "string" && data.squad_id) return "squad";
    if (typeof data?.agent_id === "string" && data.agent_id) return "agent";
    if (skipRememberedAgentForParkedOpen) return undefined;
    return draft.assigneeType;
  });
  const [assigneeId, setAssigneeId] = useState<string | undefined>(() => {
    if (data && "assignee_id" in data) {
      return (data.assignee_id as string | null) ?? undefined;
    }
    if (typeof data?.squad_id === "string" && data.squad_id) return data.squad_id;
    if (typeof data?.agent_id === "string" && data.agent_id) return data.agent_id;
    if (skipRememberedAgentForParkedOpen) return undefined;
    return draft.assigneeId;
  });

  const recordAssigneePick = useRecordAssigneePick();
  // Session model override seeded onto the conversation bound to the created
  // issue's agent task. Empty means the agent's configured model. The choice
  // is validated server-side the same way the session picker's is (trimmed,
  // stored on chat_session.model, read by the claim path).
  const [sessionModel, setSessionModel] = useState("");
  const { data: assignableAgents = [] } = useQuery(agentListOptions(wsId));
  const selectedAgent = useMemo(
    () =>
      assigneeType === "agent" && assigneeId
        ? assignableAgents.find((a) => a.id === assigneeId)
        : undefined,
    [assignableAgents, assigneeId, assigneeType],
  );
  // A model choice is tied to the selected agent's runtime catalog; switching
  // the assignee resets it instead of silently mixing catalogs.
  useEffect(() => {
    setSessionModel("");
  }, [selectedAgent?.id]);
  // The draft's pending hand pick that the request in flight submits.
  const submittedPickRef = useRef<IssueCreateDraft["assigneePick"]>(undefined);
  const [startDate, setStartDate] = useState<string | null>(draft.startDate);
  const [dueDate, setDueDate] = useState<string | null>(
    (data?.due_date as string | undefined) ?? draft.dueDate,
  );
  const [labelIds, setLabelIds] = useState<string[]>(draft.labelIds);
  const [propertyValues, setPropertyValues] = useState(draft.propertyValues ?? {});
  const [customPropertyPickerId, setCustomPropertyPickerId] = useState<string | null>(null);
  const [propertyErrorId, setPropertyErrorId] = useState<string | null>(null);
  const [unavailablePropertyRemoved, setUnavailablePropertyRemoved] = useState(false);
  const [projectId, setProjectId] = useState<string | undefined>(() => {
    if (data && "project_id" in data) {
      return (data.project_id as string | null) ?? undefined;
    }
    return draft.projectId;
  });
  // The workflow a new issue belongs to (MUL-12100), seeded by the opening
  // surface's selected workflow. Re-validated against whichever project the
  // dialog ends up with: a workflow the project does not bind falls back to
  // that project's default (its first binding).
  const [workflowId, setWorkflowId] = useState<string | undefined>(
    typeof data?.workflow_id === "string" && data.workflow_id ? data.workflow_id : undefined,
  );
  const { workflows: workspaceWorkflows } = useIssueWorkflows(wsId);
  const { data: workflowBindingIds } = useQuery({
    ...projectWorkflowBindingsOptions(wsId, projectId ?? ""),
    enabled: !!projectId,
  });
  const projectWorkflowOptions = useMemo(
    () => projectBoundWorkflows(workspaceWorkflows, workflowBindingIds),
    [workspaceWorkflows, workflowBindingIds],
  );
  useEffect(() => {
    if (!projectId) {
      setWorkflowId(undefined);
      return;
    }
    // Until the bindings answer, keep the seed; a wrong seed against a
    // project that never binds it would fail the create.
    if (workflowBindingIds === undefined) return;
    setWorkflowId((current) => {
      if (current && workflowBindingIds.includes(current)) return current;
      return workflowBindingIds[0];
    });
  }, [projectId, workflowBindingIds]);
  const [parentChoice, setParentChoice] = useState<string | Issue | undefined>(
    (data?.parent_issue_id as string) || draft.parentIssueId,
  );
  const parentIssueId = typeof parentChoice === "string" ? parentChoice : parentChoice?.id;
  const parentIssueLocked =
    anchorCommentId !== null &&
    typeof data?.parent_issue_id === "string" &&
    data.parent_issue_id.length > 0;
  const [stage, setStage] = useState<number | null>(
    typeof data?.stage === "number" ? data.stage : draft.stage ?? null,
  );
  const moreRef = useRef<HTMLButtonElement>(null);
  const parentChipRef = useRef<HTMLButtonElement>(null);
  const [relation, setRelation] = useState<{
    open: boolean;
    source: "parent" | "child" | "chip";
    exitAnchor?: { getBoundingClientRect: () => DOMRect };
  }>({ open: false, source: "parent" });
  const relationAnchor = relation.source === "chip" ? parentChipRef : moreRef;
  const relationLabel = relation.source === "child"
    ? t(($) => $.create_issue.add_subissue_picker.title)
    : t(($) => $.create_issue.set_parent_picker.title);
  const closeRelation = () => {
    // The next render can wrap the toolbar. Pin only the exit, so the open
    // picker still tracks its button on scroll and resize.
    const rect = relationAnchor.current?.getBoundingClientRect();
    setRelation({
      open: false,
      source: relation.source,
      exitAnchor: rect && { getBoundingClientRect: () => rect },
    });
  };
  const [fieldPickerOpen, setFieldPickerOpen] = useState<Exclude<
    IssueCreateField,
    "due_date" | "start_date"
  > | null>(null);
  const [startDatePickerOpen, setStartDatePickerOpen] = useState(false);
  const [dueDatePickerOpen, setDueDatePickerOpen] = useState(false);
  const [childIssues, setChildIssues] = useState(draft.childIssues ?? []);
  const updateChildren = (next: typeof childIssues) => {
    setChildIssues(next);
    if (tab) setDraft({ childIssues: next });
  };

  const { data: workspaceProperties = [] } = useQuery(propertyListOptions(wsId));
  const { data: parentIssue, isPlaceholderData: loadingParentDetail } = useQuery({
    ...issueDetailOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
    // Keep the same focus target while the chosen parent's detail loads.
    placeholderData: typeof parentChoice === "object" ? parentChoice : undefined,
  });
  const { data: parentChildren = [] } = useQuery({
    ...childIssuesOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
  });

  // Prune completed uploads whose markdown reference was deleted in an earlier
  // editing session. Runs once on mount while persisted description is exact.
  useEffect(() => {
    const { draft: current } = useDraft.getState();
    const uploads = current.attachments ?? [];
    const kept = uploads.filter(
      (u) =>
        u.status !== "uploaded" ||
        contentReferencesAttachment(current.description, u.attachment),
    );
    if (kept.length !== uploads.length) setDraft({ attachments: kept });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const uploadGate = useUploadGate(descEditorRef);
  const {
    attachments: draftAttachments,
    handleUpload,
    gate,
    storageRefusal,
    dismissStorageRefusal,
  } = useIssueCreateUploads(uploadGate, descEditorRef, useDraft, tab?.registryKey);
  const [storageCopyRefusal, setStorageCopyRefusal] = useState<StorageLimitRefusal | null>(null);

  const updateTitle = (v: string) => {
    titleRef.current = v;
    setHasTitle(v.trim() !== "");
    setDraft({ title: v });
  };
  const updateStatus = (v: IssueStatus) => {
    setStatus(v);
    setDraft({ status: v });
  };
  const updatePriority = (v: IssuePriority) => {
    setPriority(v);
    setDraft({ priority: v });
  };
  const updateAssignee = (type?: IssueAssigneeType, id?: string) => {
    const changed = type !== assigneeType || id !== assigneeId;
    setAssigneeType(type);
    setAssigneeId(id);
    setDraft({
      assigneeType: type,
      assigneeId: id,
      ...(changed ? { assigneePick: type && id ? { type, id } : undefined } : {}),
    });
  };
  const updateProject = (id?: string) => {
    setProjectId(id);
    setDraft({ projectId: id });
  };

  // Stale-id sweep: once the project list resolves, clear a deleted or archived project.
  const { data: projects = [], isSuccess: projectsLoaded } = useQuery(projectListOptions(wsId));
  useEffect(() => {
    if (!projectsLoaded || projectId === undefined) return;
    if (projects.some((proj) => proj.id === projectId && !isProjectArchived(proj))) return;
    setProjectId(undefined);
    if (useDraft.getState().draft.projectId === projectId) {
      setDraft({ projectId: undefined });
    }
  }, [projectsLoaded, projects, projectId, setDraft, useDraft]);

  const updateParent = (parent?: Issue) => {
    if (tab) setDraft({ parentIssueId: parent?.id, stage: null });
    setParentChoice(parent);
    setStage(null);
  };

  const { workflow: projectWorkflow, defaultWorkflow: workspaceDefault } = useProjectWithWorkflow(wsId, projectId);
  const createWorkflow = projectId ? projectWorkflow : workspaceDefault;
  useEffect(() => {
    if (createWorkflow && !workflowAllowsStatus(createWorkflow, status)) {
      setStatus("todo");
    }
  }, [createWorkflow, status]);

  const updateStartDate = (v: string | null) => {
    setStartDate(v);
    setDraft({ startDate: v });
  };
  const updateDueDate = (v: string | null) => {
    setDueDate(v);
    setDraft({ dueDate: v });
  };
  const updateLabelIds = (ids: string[]) => {
    setLabelIds(ids);
    setDraft({ labelIds: ids });
  };
  const updatePropertyValue = (propertyId: string, value: IssuePropertyValue | undefined) => {
    const next = { ...propertyValues };
    if (value === undefined) delete next[propertyId];
    else next[propertyId] = value;
    setPropertyValues(next);
    setDraft({ propertyValues: next });
    if (propertyErrorId === propertyId) setPropertyErrorId(null);
  };

  // Inline pill reveal per toolbar field: visible via Settings → Preferences →
  // Issue creation, holding a non-default value, or opened from the ⋯ overflow.
  const showField = {
    status: visibleFields.includes("status") || status !== "todo" || fieldPickerOpen === "status",
    priority: visibleFields.includes("priority") || priority !== "none" || fieldPickerOpen === "priority",
    labels: visibleFields.includes("labels") || labelIds.length > 0 || fieldPickerOpen === "labels",
    project: visibleFields.includes("project") || projectId != null || fieldPickerOpen === "project",
    due_date: visibleFields.includes("due_date") || dueDate !== null || dueDatePickerOpen,
    start_date: visibleFields.includes("start_date") || startDate !== null || startDatePickerOpen,
  };

  const createIssueMutation = useCreateIssue();
  const createCommentSubIssueMutation = useCreateCommentSubIssue();
  const updateIssueMutation = useUpdateIssue();
  const attachLabelMutation = useAttachLabelToIssue();

  const resetForNextIssue = () => {
    titleRef.current = "";
    setHasTitle(false);
    setHasDescription(false);
    setTitleSeed("");
    setStatus(status);
    setPriority("none");
    setStartDate(null);
    setDueDate(null);
    setLabelIds([]);
    setPropertyValues({});
    setCustomPropertyPickerId(null);
    setPropertyErrorId(null);
    setUnavailablePropertyRemoved(false);
    setChildIssues([]);
    // Keep project, status and assignee in this batch; reset other fields for next issue.
    setDraft({
      title: "",
      description: "",
      status,
      priority: "none",
      assigneeType,
      assigneeId,
      startDate: null,
      dueDate: null,
      projectId,
      labelIds: [],
      propertyValues: {},
      attachments: [],
    });
    beginBatchContinuation();
    descEditorRef.current?.clearContent();
    setFormResetKey((key) => key + 1);
    batchContinuationRef.current = true;
    if (issueAutoTitleSupported) {
      descEditorRef.current?.focus();
    }
  };

  const mountedRef = useRef(true);
  const batchContinuationRef = useRef(false);
  useLayoutEffect(() => {
    mountedRef.current = true;
    const sessionBackup = useDraft.getState().isolatedDraftBackup;
    return () => {
      mountedRef.current = false;
      // eslint-disable-next-line react-hooks/exhaustive-deps
      const pendingDesc = descEditorRef.current?.flushPendingUpdate?.();
      const store = useDraft.getState();
      if (pendingDesc != null && store.isolatedDraftBackup === sessionBackup) {
        store.setDraft({ description: pendingDesc });
      }
      if (batchContinuationRef.current) {
        store.endBatchContinuation();
      }
    };
  }, [useDraft]);
  const submittedDraftRef = useRef<IssueCreateDraft | null>(null);

  const isParkedWithAgent =
    isParked(status) &&
    (assigneeType === "agent" || assigneeType === "squad") &&
    !!assigneeId;

  const composer = useComposerSubmit({
    editorRef: descEditorRef,
    uploadGate: gate,
    normalize: () =>
      titleRef.current.trim() ||
      (issueAutoTitleSupported ? (descEditorRef.current?.getMarkdown()?.trim() ?? "") : ""),
    onSubmit: async (): Promise<boolean> => {
      setUnavailablePropertyRemoved(false);
      const pendingDesc = descEditorRef.current?.flushPendingUpdate?.();
      if (pendingDesc != null) setDraft({ description: pendingDesc });
      submittedDraftRef.current = useDraft.getState().draft;
      const pendingPick = submittedDraftRef.current.assigneePick;
      submittedPickRef.current =
        pendingPick?.type === assigneeType && pendingPick?.id === assigneeId
          ? pendingPick
          : undefined;
      try {
        const trimmedTitle = titleRef.current.trim();
        const description = descEditorRef.current?.getMarkdown()?.trim() || undefined;
        const autoTitle = trimmedTitle === "" && issueAutoTitleSupported;
        const activeAttachmentIds = draftAttachments
          .filter((a) => contentReferencesAttachment(description ?? "", a))
          .map((a) => a.id);

        const issuePayload = {
          title: trimmedTitle,
          description,
          ...(autoTitle ? { auto_title: true } : {}),
          status,
          priority,
          assignee_type: assigneeType,
          assignee_id: assigneeId,
          ...(assigneeType === "agent" && sessionModel
            ? { chat_session_model: sessionModel }
            : {}),
          start_date: startDate || undefined,
          due_date: dueDate || undefined,
          attachment_ids: activeAttachmentIds.length > 0 ? activeAttachmentIds : undefined,
          label_ids: labelIds.length > 0 ? labelIds : undefined,
          ...(Object.keys(propertyValues).length > 0 ? { properties: propertyValues } : {}),
          stage: parentIssueId && stage != null ? stage : undefined,
          project_id: projectId,
          ...(projectId && workflowId ? { workflow_id: workflowId } : {}),
          ...(isParkedWithAgent ? { suppress_run: true } : {}),
        };

        let issue: Issue;
        if (anchorCommentId && sourcePreview) {
          issue = await createCommentSubIssueMutation.mutateAsync({
            anchorCommentId,
            data: {
              mode: "manual",
              capture_token: sourcePreview.capture_token,
              issue: issuePayload,
            },
          });
        } else {
          issue = await createIssueMutation.mutateAsync({
            ...issuePayload,
            parent_issue_id: parentIssueId,
          });
        }

        if (childIssues.length > 0) {
          const results = await Promise.allSettled(
            childIssues.map((child) =>
              updateIssueMutation.mutateAsync({
                id: child.id,
                parent_issue_id: issue.id,
              }),
            ),
          );
          for (const result of results) {
            if (result.status === "rejected") {
              console.error("[create-issue] sub-issue link failed", result.reason);
            }
          }
          const failed = results.filter((r) => r.status === "rejected").length;
          if (failed > 0) {
            toast.error(
              failed === childIssues.length
                ? t(($) => $.create_issue.toast_link_subissues_all_failed)
                : t(($) => $.create_issue.toast_link_subissues_partial, {
                    failed,
                    total: childIssues.length,
                  }),
            );
          }
        }

        if (labelIds.length > 0 && issue.labels === undefined) {
          const results = await Promise.allSettled(
            labelIds.map((labelId) =>
              attachLabelMutation.mutateAsync({ issueId: issue.id, labelId }),
            ),
          );
          let labelsFailed = 0;
          for (const result of results) {
            if (result.status === "rejected") {
              labelsFailed += 1;
              console.error("[create-issue] label attach fallback failed", result.reason);
            }
          }
          if (labelsFailed > 0) {
            toast.error(t(($) => $.create_issue.toast_link_labels_failed));
          }
        }

        createdIssue.current = issue;
        const onCreated = data?.on_created;
        if (typeof onCreated === "function") {
          (onCreated as (created: Issue) => void)(issue);
        }

        {
          const createdParkedWithAgent = issue.run_outcome
            ? issue.run_outcome.status === "deferred" &&
              issue.run_outcome.reason_code === "deferred"
            : isParked(issue.status) &&
              (issue.assignee_type === "agent" || issue.assignee_type === "squad") &&
              !!issue.assignee_id;
          const createdSuppressed =
            issue.run_outcome?.status === "deferred" &&
            issue.run_outcome.reason_code === "run_suppressed";
          const createdStatusLabel = statusLabelOf(issue.status);
          const todoMayHandOff =
            (!!issue.project_id && !createWorkflow) ||
            (!!createWorkflow && stepHandsOff(workflowStep(createWorkflow, "todo")));
          const createdTitle = createdParkedWithAgent
            ? t(($) => $.create_issue.toast_created_parked, { status: createdStatusLabel })
            : createdSuppressed
              ? t(($) => $.create_issue.toast_created_suppressed)
              : t(($) => $.create_issue.toast_created);
          const createdDescription = (
            <span className="flex items-center gap-1.5">
              <StatusIcon
                status={issue.status}
                icon={iconOf(issue.status)}
                color={colorOf(issue.status)}
                category={issueStatusCategory(issue) ?? undefined}
                className="size-3.5 shrink-0"
              />
              <span className="truncate">
                {issue.identifier} – {issue.title}
              </span>
            </span>
          );
          const viewAction = {
            label: t(($) => $.create_issue.view_issue),
            onClick: () => {
              router.push(p.issueDetail(issueRouteRef(issue)));
            },
          };

          if (createdParkedWithAgent) {
            toast.warning(createdTitle, {
              description: createdDescription,
              duration: 7000,
              action: {
                label: t(($) => $.create_issue.toast_move_todo_and_start),
                onClick: () => {
                  if (todoMayHandOff) {
                    useModalStore.getState().open("issue-workflow-handoff", {
                      issueId: issue.id,
                      identifier: issue.identifier,
                      status: "todo",
                    });
                    return;
                  }
                  updateIssueMutation.mutate(
                    { id: issue.id, status: "todo" },
                    {
                      onError: (err) => {
                        toast.error(
                          err instanceof Error && err.message
                            ? err.message
                            : tIssues(($) => $.detail.update_failed),
                        );
                      },
                    },
                  );
                },
              },
              cancel: viewAction,
            });
          } else if (createdSuppressed) {
            toast.warning(createdTitle, {
              description: createdDescription,
              duration: 7000,
              action: viewAction,
            });
          } else {
            toast.success(createdTitle, {
              description: createdDescription,
              duration: 5000,
              action: viewAction,
            });
          }
        }
        return true;
      } catch (err) {
        const copyRefusal = anchorCommentId ? storageLimitRefusal(err, "") : null;
        if (copyRefusal) {
          if (mountedRef.current) setStorageCopyRefusal({ ...copyRefusal, kind: "copy" });
          return false;
        }
        const sourceCode =
          err instanceof ApiError && err.body && typeof err.body === "object"
            ? (err.body as { code?: unknown }).code
            : undefined;
        if (
          anchorCommentId &&
          (sourceCode === "source_context_changed" ||
            sourceCode === "anchor_comment_deleted" ||
            sourceCode === "source_issue_deleted")
        ) {
          await refetchSourceContext?.();
          toast.error(
            sourceContextFailureMessage(err) ??
              tIssues(($) => $.source_context.error_source_changed),
          );
          return false;
        }
        if (anchorCommentId && sourceCode === "source_context_server_unsupported") {
          toast.error(tIssues(($) => $.source_context.error_server_unsupported));
          return false;
        }
        if (anchorCommentId && sourceCode === "source_context_too_large") {
          toast.error(
            sourceContextFailureMessage(err) ?? tIssues(($) => $.source_context.error_too_large),
          );
          return false;
        }
        if (sourceCode === "invalid_issue_property" && err instanceof ApiError) {
          const propertyId =
            err.body && typeof err.body === "object"
              ? (err.body as { property_id?: unknown }).property_id
              : undefined;
          if (
            mountedRef.current &&
            typeof propertyId === "string" &&
            Object.prototype.hasOwnProperty.call(propertyValues, propertyId)
          ) {
            const availableProperties = queryClient.getQueryData(
              propertyListOptions(wsId).queryKey,
            )?.properties;
            if (availableProperties?.some((property) => property.id === propertyId)) {
              setPropertyErrorId(propertyId);
              setCustomPropertyPickerId(propertyId);
            } else if (availableProperties) {
              const currentValues = useDraft.getState().draft.propertyValues ?? {};
              if (Object.prototype.hasOwnProperty.call(currentValues, propertyId)) {
                setPropertyValues((current) => {
                  const next = { ...current };
                  delete next[propertyId];
                  return next;
                });
                const next = { ...currentValues };
                delete next[propertyId];
                setDraft({ propertyValues: next });
                setPropertyErrorId(null);
                setCustomPropertyPickerId(null);
                setUnavailablePropertyRemoved(true);
                return false;
              }
            }
          }
          toast.error(err.message || t(($) => $.create_issue.toast_failed));
          return false;
        }
        if (err instanceof ApiError && err.status === 409) {
          const dup = parseWithFallback<DuplicateIssueErrorBody | null>(
            err.body,
            DuplicateIssueErrorBodySchema,
            null,
            { endpoint: "POST /api/workspaces/:wsId/issues (active_duplicate_issue)" },
          );
          if (dup) {
            toast.warning(t(($) => $.create_issue.toast_duplicate_title), {
              description: `${dup.issue.identifier} – ${dup.issue.title}`,
              duration: 5000,
              action: {
                label: t(($) => $.create_issue.toast_duplicate_view),
                onClick: () => {
                  router.push(p.issueDetail(issueRouteRef(dup.issue)));
                },
              },
            });
            return false;
          }
        }
        toast.error(
          err instanceof Error && err.message
            ? err.message
            : t(($) => $.create_issue.toast_failed),
        );
        return false;
      }
    },
    onAccepted: () => {
      const pick = submittedPickRef.current;
      if (pick) recordAssigneePick(pick.type, pick.id);
      submittedPickRef.current = undefined;
      setLastAssignee(assigneeType, assigneeId);
      const lateDesc = descEditorRef.current?.flushPendingUpdate?.();
      if (lateDesc != null) setDraft({ description: lateDesc });
      const untouched = useDraft.getState().draft === submittedDraftRef.current;
      if (untouched) clearDraft();
      else if (pick && useDraft.getState().draft.assigneePick === pick) {
        setDraft({ assigneePick: undefined });
      }
      if (!untouched) return;
      if (tab) {
        // Complete against the originating session even after switching tabs.
        // Remount a visible continuation so editor-local state resets too.
        if (keepOpen) {
          setDraft({ status, projectId, assigneeType, assigneeId });
          useDraft.setState((s) => ({ tabBatch: (s.tabBatch ?? 0) + 1 }));
        } else if (createdIssue.current) {
          tab.onCreated(createdIssue.current);
        }
        return;
      }
      if (!mountedRef.current) return;
      if (keepOpen) {
        resetForNextIssue();
      } else {
        onClose();
      }
    },
  });

  const handleSubmit = () => {
    if (anchorCommentId && !sourcePreview) return;
    const trimmedTitle = titleRef.current.trim();
    const trimmedDesc = descEditorRef.current?.getMarkdown()?.trim() ?? "";
    if (!trimmedTitle && (!issueAutoTitleSupported || !trimmedDesc)) {
      if (issueAutoTitleSupported) descEditorRef.current?.focus();
      else titleEditorRef.current?.focus();
      return;
    }
    if (tab) {
      if (useDraft.getState().tabSubmitting) return;
      useDraft.setState({ tabSubmitting: true });
      void composer.submit().finally(() => useDraft.setState({ tabSubmitting: false }));
    } else {
      void composer.submit();
    }
  };
  handleSubmitRef.current = handleSubmit;
  const submitting = composer.submitting || tabSubmitting;

  const hasSubmittableContent = hasTitle || (issueAutoTitleSupported && hasDescription);
  const submitState: "submitting" | "uploading" | "missing_content" | "source_unavailable" | "ready" =
    submitting
      ? "submitting"
      : gate.uploading
        ? "uploading"
        : anchorCommentId && !sourcePreview
          ? "source_unavailable"
          : !hasSubmittableContent
            ? "missing_content"
            : "ready";
  const submitBusy = submitState === "submitting" || submitState === "uploading";

  const titlePlaceholder = issueAutoTitleSupported
    ? issueAutoTitleLlmEnabled
      ? t(($) => $.create_issue.title_placeholder_auto)
      : t(($) => $.create_issue.title_placeholder_auto_fallback)
    : t(($) => $.create_issue.title_placeholder);

  const createButton = (
    <Button
      size="sm"
      onClick={handleSubmit}
      disabled={submitBusy}
      aria-disabled={
        submitState === "missing_content" || submitState === "source_unavailable" || undefined
      }
      aria-busy={submitBusy || undefined}
      aria-label={
        submitState === "submitting"
          ? t(($) => $.create_issue.submitting)
          : submitState === "uploading" ? tEditor(($) => $.upload.in_progress) : undefined
      }
      className="relative justify-self-end max-sm:h-9 aria-disabled:opacity-50 aria-disabled:cursor-not-allowed aria-disabled:active:translate-y-0"
    >
      <span className={cn("inline-flex items-center gap-[var(--button-gap-sm)]", submitBusy && "invisible")}>
        {isParkedWithAgent
          ? t(($) => $.create_issue.submit_parked)
          : t(($) => $.create_issue.submit)}
        {sendShortcut ? (
          <ShortcutKeycaps
            shortcut={sendShortcut}
            decorative
            className="ml-1 max-sm:hidden"
          />
        ) : null}
      </span>
      {submitBusy && <Spinner className="absolute" aria-hidden />}
    </Button>
  );

  const copyParent = parentIssue && (
    <CopyParentFields
      key={parentIssue.id}
      parent={parentIssue}
      properties={workspaceProperties}
      disabled={submitBusy || loadingParentDetail}
      onCopy={(copy) => {
        if (copy.priority !== undefined) updatePriority(copy.priority);
        if (copy.label_ids !== undefined) updateLabelIds(copy.label_ids);
        if (copy.start_date !== undefined) updateStartDate(copy.start_date);
        if (copy.due_date !== undefined) updateDueDate(copy.due_date);
        if (copy.properties) {
          setPropertyValues((current) => ({ ...current, ...copy.properties }));
          setDraft({
            propertyValues: {
              ...useDraft.getState().draft.propertyValues,
              ...copy.properties,
            },
          });
        }
      }}
    />
  );

  const header = !tab && (
    <>
      <DialogTitle className="sr-only">{t(($) => $.create_issue.sr_dialog)}</DialogTitle>

      {/* Header */}
      <div
        data-mc="issue-form-section"
        data-section="header"
        data-expanded={isExpanded || !!sourceContextExpanded}
        className="flex flex-wrap items-center justify-between gap-y-1 px-4 pt-3 pb-2 shrink-0"
      >
        <div className="flex items-center gap-1.5 text-caption">
          <span className="text-muted-foreground">{workspaceName}</span>
          <ChevronRight className="size-3 text-faint-foreground" />
          <span className="font-medium">{t(($) => $.create_issue.dialog_breadcrumb)}</span>
        </div>
        <div className="ml-auto flex min-w-0 items-center gap-1">
          {copyParent}
          <DeferredTooltip
            side="bottom"
            content={
              isExpanded
                ? t(($) => $.common.collapse_tooltip)
                : t(($) => $.common.expand_tooltip)
            }
            trigger={
              <button
                type="button"
                onClick={() => setIsExpanded(!isExpanded)}
                aria-label={
                  isExpanded
                    ? t(($) => $.common.collapse_tooltip)
                    : t(($) => $.common.expand_tooltip)
                }
                className="rounded-button p-1.5 opacity-70 hover:opacity-100 hover:bg-accent/60 transition-all cursor-pointer"
              >
                {isExpanded ? (
                  <Minimize2 className="size-4" />
                ) : (
                  <Maximize2 className="size-4" />
                )}
              </button>
            }
          />
          <DeferredTooltip
            side="bottom"
            content={t(($) => $.common.close)}
            trigger={
              <button
                type="button"
                onClick={onClose}
                aria-label={t(($) => $.common.close)}
                className="rounded-button p-1.5 opacity-70 hover:opacity-100 hover:bg-accent/60 transition-all cursor-pointer"
              >
                <XIcon className="size-4" />
              </button>
            }
          />
        </div>
      </div>
    </>
  );

  const assignees = (
    <div
      data-mc="issue-form-section"
      data-section="assignees"
      className={tab ? "min-w-0 flex-1" : "px-4 pt-1 pb-2 max-sm:pb-3 shrink-0"}
    >
      <QuickAssigneeBar
        assigneeType={assigneeType}
        assigneeId={assigneeId}
        onChange={updateAssignee}
      />
      {selectedAgent && (
        <div className="mt-1.5 flex items-center gap-2 px-1">
          <ModelPicker
            runtimeId={selectedAgent.runtime_id ?? null}
            runtimeOnline={Boolean(selectedAgent.runtime_id)}
            value={sessionModel}
            onChange={setSessionModel}
          />
        </div>
      )}
    </div>
  );

  const titleField = (
    <div
      data-mc="issue-form-section"
      data-section="title"
      className={tab ? "max-h-24 overflow-y-auto px-4 pt-4" : "px-4 pb-2 max-sm:pb-3 shrink-0 max-sm:max-h-24 max-sm:overflow-y-auto"}
      onFocusCapture={voice.onFocusCapture}
    >
      <TitleEditor
        key={formResetKey}
        ref={titleEditorRef}
        autoFocus={shouldFocusTitle}
        defaultValue={titleSeed}
        placeholder={titlePlaceholder}
        className={cn(
          "text-title font-semibold",
          issueAutoTitleSupported &&
            "[&_.is-editor-empty:first-child::before]:font-medium [&_.is-editor-empty:first-child::before]:opacity-55",
        )}
        onChange={(v) => updateTitle(v)}
        onSubmit={() => descEditorRef.current?.focus()}
        onSubmitShortcut={handleSubmit}
      />
    </div>
  );

  const description = (
    <>
      <div
        {...descDropZoneProps}
        data-mc="issue-form-section"
        data-section="description"
        ref={(node) => {
          descriptionScroll.current = node;
          voice.rootRef(node);
        }}
        style={descriptionFade}
        onFocusCapture={voice.onFocusCapture}
        className={tab
          ? "relative flex min-h-24 max-h-[38vh] overflow-y-auto px-4 py-4"
          : "relative flex flex-1 min-h-0 overflow-y-auto px-4 max-sm:mb-2 max-sm:pb-3 max-sm:min-h-16"}
      >
        <ContentEditor
          ref={descEditorRef}
          defaultValue={initialDescription}
          placeholder={
            anchorCommentId
              ? t(($) => $.create_issue.source_context_description_placeholder)
              : tab ? t(($) => $.create_issue.tab_placeholder) : t(($) => $.create_issue.description_placeholder)
          }
          enableSlashCommands
          slashCommandMode="blocks"
          onUpdate={(md) => {
            setHasDescription(md.trim().length > 0);
            setDraft({ description: md });
          }}
          onSubmit={handleSubmit}
          onUploadFile={handleUpload}
          onUploadingChange={uploadGate.onUploadingChange}
          flushPendingOnUnmount={!!tab}
          debounceMs={150}
          attachments={draftAttachments}
        />
        {descDragOver && <FileDropOverlay />}
      </div>

      {storageRefusal && (
        <StorageLimitNotice
          refusal={storageRefusal}
          onDismiss={dismissStorageRefusal}
          onRetry={(file) => descEditorRef.current?.uploadFile(file)}
          className="mx-5 mb-2"
        />
      )}
      {storageCopyRefusal && (
        <StorageLimitNotice
          refusal={storageCopyRefusal}
          onDismiss={() => setStorageCopyRefusal(null)}
          className="mx-5 mb-2"
        />
      )}

      {anchorCommentId && (
        <SourceContextPreviewCard
          preview={sourcePreview}
          loading={sourceContextLoading}
          failed={sourceContextFailed}
          error={sourceContextError}
          onRetry={
            refetchSourceContext
              ? () => {
                  void refetchSourceContext();
                }
              : undefined
          }
          constrainToParent
          expanded={sourceContextExpanded}
          onExpandedChange={onSourceContextExpandedChange}
        />
      )}
    </>
  );

  const hints = (
    <>
      {assigneeId ? (
        <CreateRunHint
          assigneeType={assigneeType}
          assigneeId={assigneeId}
          status={status}
          onSwitchToTodo={() => updateStatus("todo")}
        />
      ) : (
        <WorkflowHandoffHint projectId={projectId} status={status} />
      )}
    </>
  );

  const properties = (
      <div
        data-mc="issue-form-section"
        data-section="properties"
        className={tab
          ? "flex min-w-0 flex-wrap items-center gap-1.5"
          : "flex items-center gap-1.5 px-4 py-2 shrink-0 sm:flex-wrap max-sm:[--button-height-xs:2rem]"}
      >
        <div
          ref={fieldScroll}
          style={fieldFade}
          className="flex min-w-0 items-center gap-1.5 overflow-x-auto sm:contents max-sm:whitespace-nowrap max-sm:[&>*]:shrink-0"
        >
          {showField.status && (
            <StatusPicker
              status={status}
              projectId={projectId ?? null}
              onUpdate={(u) => {
                if (u.status) updateStatus(u.status);
              }}
              triggerRender={<PillButton />}
              tooltip={tIssues(($) => $.detail.prop_status)}
              align="start"
              open={fieldPickerOpen === "status" ? true : undefined}
              onOpenChange={(open) => setFieldPickerOpen(open ? "status" : null)}
            />
          )}

          {showField.project && (
            <ProjectPicker
              projectId={projectId ?? null}
              onUpdate={(u) => updateProject(u.project_id ?? undefined)}
              triggerRender={
                <ClearablePillButton
                  onClear={projectId ? () => updateProject(undefined) : undefined}
                  clearLabel={tProjects(($) => $.picker.clear_aria)}
                />
              }
              tooltip={tIssues(($) => $.detail.prop_project)}
              align="start"
              open={fieldPickerOpen === "project" ? true : undefined}
              onOpenChange={(open) => setFieldPickerOpen(open ? "project" : null)}
            />
          )}

          {projectId && projectWorkflowOptions.length >= 2 && (
            <WorkflowPicker
              workflowId={workflowId ?? null}
              options={projectWorkflowOptions}
              onUpdate={(id) => setWorkflowId(id ?? undefined)}
              triggerRender={<PillButton />}
              tooltip={tIssues(($) => $.detail.prop_workflow)}
            />
          )}

          {showField.priority && (
            <PriorityPicker
              priority={priority}
              onUpdate={(u) => {
                if (u.priority) updatePriority(u.priority);
              }}
              triggerRender={
                <PillButton className={cn(priority === "none" && "max-sm:[&>span]:sr-only")} />
              }
              tooltip={tIssues(($) => $.detail.prop_priority)}
              align="start"
              open={fieldPickerOpen === "priority" ? true : undefined}
              onOpenChange={(open) => setFieldPickerOpen(open ? "priority" : null)}
            />
          )}

          {showField.labels && (
            <LabelPicker
              selectedIds={labelIds}
              onSelectedIdsChange={updateLabelIds}
              triggerRender={
                <PillButton className={cn(labelIds.length === 0 && "max-sm:[&>span]:sr-only")} />
              }
              tooltip={tIssues(($) => $.detail.prop_labels)}
              align="start"
              open={fieldPickerOpen === "labels" ? true : undefined}
              onOpenChange={(open) => setFieldPickerOpen(open ? "labels" : null)}
            />
          )}

          {parentIssueId && (
            <StagePicker
              stage={stage}
              onUpdate={(u) => {
                setStage(u.stage ?? null);
                if (tab) setDraft({ stage: u.stage ?? null });
              }}
              maxStage={maxSiblingStage(parentChildren)}
              triggerRender={<PillButton />}
              tooltip={tIssues(($) => $.detail.prop_stage)}
              align="start"
            />
          )}

          {showField.start_date && (
            <StartDatePicker
              startDate={startDate}
              onUpdate={(u) => updateStartDate(u.start_date ?? null)}
              triggerRender={<PillButton />}
              tooltip={tIssues(($) => $.detail.prop_start_date)}
              align="start"
              open={startDatePickerOpen}
              onOpenChange={setStartDatePickerOpen}
            />
          )}

          {showField.due_date && (
            <DueDatePicker
              dueDate={dueDate}
              onUpdate={(u) => updateDueDate(u.due_date ?? null)}
              triggerRender={<PillButton />}
              tooltip={tIssues(($) => $.detail.prop_due_date)}
              align="start"
              open={dueDatePickerOpen}
              onOpenChange={setDueDatePickerOpen}
            />
          )}

          {workspaceProperties
            .filter(
              (property) =>
                Object.prototype.hasOwnProperty.call(propertyValues, property.id) ||
                customPropertyPickerId === property.id,
            )
            .map((property) => {
              const value = propertyValues[property.id];
              return (
                <div
                  key={property.id}
                  data-property-error={propertyErrorId === property.id || undefined}
                  className={cn(
                    propertyErrorId === property.id && "rounded-md ring-2 ring-destructive",
                  )}
                >
                  <CustomPropertyValueInput
                    property={property}
                    value={value}
                    onChange={(next) => updatePropertyValue(property.id, next)}
                    open={customPropertyPickerId === property.id}
                    onOpenChange={(open) => setCustomPropertyPickerId(open ? property.id : null)}
                    triggerRender={<PillButton />}
                    trigger={
                      <>
                        <PropertyIcon property={property} className="size-3.5 text-caption" />
                        <span className="max-w-32 truncate">{property.name}</span>
                        {value !== undefined && (
                          <span className="max-w-40 truncate text-muted-foreground">
                            <CustomPropertyValueDisplay property={property} value={value} />
                          </span>
                        )}
                      </>
                    }
                  />
                </div>
              );
            })}

          {parentIssueId && parentIssueLocked ? (
            <span
              data-testid="manual-sub-issue-chip"
              className="inline-flex items-center gap-1 rounded-md bg-muted px-2 py-0.5 text-caption text-muted-foreground"
            >
              {t(($) => $.create_issue.subissue_of, {
                identifier:
                  parentIssue?.identifier ??
                  (data?.parent_issue_identifier as string | undefined) ??
                  "",
              })}
            </span>
          ) : parentIssueId && parentIssue ? (
            <div className="inline-flex items-center rounded-md border text-caption transition-colors hover:bg-accent/60">
              <button
                type="button"
                ref={parentChipRef}
                aria-haspopup="dialog"
                aria-expanded={relation.open && relation.source === "chip"}
                onClick={() => setRelation({ open: true, source: "chip" })}
                className="flex items-center gap-1.5 py-1 pl-2 cursor-pointer"
              >
                <ArrowUp className="size-3 text-muted-foreground" />
                <span>
                  {t(($) => $.create_issue.subissue_of, { identifier: parentIssue.identifier })}
                </span>
              </button>
              <TooltipHint label={t(($) => $.create_issue.remove_parent_aria)}>
                <button
                  type="button"
                  onClick={() => updateParent(undefined)}
                  className="p-1 pr-2 text-muted-foreground hover:text-foreground cursor-pointer"
                  aria-label={t(($) => $.create_issue.remove_parent_aria)}
                >
                  <XIcon className="size-3" />
                </button>
              </TooltipHint>
            </div>
          ) : null}

          {childIssues.map((c) => (
            <div
              key={c.id}
              className="inline-flex items-center rounded-md border text-caption transition-colors hover:bg-accent/60"
            >
              <div className="flex items-center gap-1.5 py-1 pl-2">
                <ArrowDown className="size-3 text-muted-foreground" />
                <span>{t(($) => $.create_issue.subissue_chip, { identifier: c.identifier })}</span>
              </div>
              <TooltipHint
                label={t(($) => $.create_issue.remove_subissue_aria, { identifier: c.identifier })}
              >
                <button
                  type="button"
                  onClick={() => updateChildren(childIssues.filter((x) => x.id !== c.id))}
                  className="p-1 pr-2 text-muted-foreground hover:text-foreground cursor-pointer"
                  aria-label={t(($) => $.create_issue.remove_subissue_aria, {
                    identifier: c.identifier,
                  })}
                >
                  <XIcon className="size-3" />
                </button>
              </TooltipHint>
            </div>
          ))}
        </div>
        {/* Keep More reachable when the field strip scrolls. */}
        <DropdownMenu>
          <TooltipHint label={t(($) => $.create_issue.more_options_aria)}>
            <DropdownMenuTrigger
              render={
                <PillButton
                  ref={moreRef}
                  className="shrink-0"
                  aria-label={t(($) => $.create_issue.more_options_aria)}
                >
                  <MoreHorizontal className="size-3.5" />
                </PillButton>
              }
            />
          </TooltipHint>
          <DropdownMenuContent
            align="start"
            className="w-auto"
            finalFocus={relation.open ? false : undefined}
          >
            {!showField.status && (
              <DropdownMenuItem onClick={() => setFieldPickerOpen("status")}>
                <StatusIcon
                  status={status}
                  icon={iconOf(status)}
                  color={colorOf(status)}
                  category={draftStatusCategory(status)}
                  className="h-3.5 w-3.5"
                />
                {t(($) => $.create_issue.set_status)}
              </DropdownMenuItem>
            )}
            {!showField.priority && (
              <DropdownMenuItem onClick={() => setFieldPickerOpen("priority")}>
                <PriorityIcon priority="none" className="h-3.5 w-3.5" />
                {t(($) => $.create_issue.set_priority)}
              </DropdownMenuItem>
            )}
            {!showField.labels && (
              <DropdownMenuItem onClick={() => setFieldPickerOpen("labels")}>
                <Tag className="h-3.5 w-3.5" />
                {t(($) => $.create_issue.set_labels)}
              </DropdownMenuItem>
            )}
            {!showField.project && (
              <DropdownMenuItem onClick={() => setFieldPickerOpen("project")}>
                <FolderKanban className="h-3.5 w-3.5" />
                {t(($) => $.create_issue.set_project)}
              </DropdownMenuItem>
            )}
            {!showField.due_date && (
              <DropdownMenuItem onClick={() => setDueDatePickerOpen(true)}>
                <CalendarDays className="h-3.5 w-3.5" />
                {t(($) => $.create_issue.set_due_date)}
              </DropdownMenuItem>
            )}
            {!showField.start_date && (
              <DropdownMenuItem onClick={() => setStartDatePickerOpen(true)}>
                <CalendarClock className="h-3.5 w-3.5" />
                {t(($) => $.create_issue.set_start_date)}
              </DropdownMenuItem>
            )}
            {!parentIssueLocked && (
              <DropdownMenuItem onClick={() => setRelation({ open: true, source: "parent" })}>
                <ArrowUp className="h-3.5 w-3.5" />
                {parentIssueId && parentIssue
                  ? t(($) => $.create_issue.parent_with_id, { identifier: parentIssue.identifier })
                  : t(($) => $.create_issue.set_parent)}
              </DropdownMenuItem>
            )}
            <DropdownMenuItem onClick={() => setRelation({ open: true, source: "child" })}>
              <ArrowDown className="h-3.5 w-3.5" />
              {t(($) => $.create_issue.add_subissue)}
            </DropdownMenuItem>
            {workspaceProperties.length > 0 && (
              <DropdownMenuSub>
                <DropdownMenuSubTrigger>
                  <Shapes className="h-3.5 w-3.5" />
                  {t(($) => $.create_issue.custom_properties)}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="w-56">
                  {workspaceProperties.map((property) => (
                    <DropdownMenuItem
                      key={property.id}
                      disabled={Object.prototype.hasOwnProperty.call(
                        propertyValues,
                        property.id,
                      )}
                      onClick={() => setCustomPropertyPickerId(property.id)}
                    >
                      <PropertyIcon property={property} className="size-3.5 text-caption" />
                      <span className="truncate">{property.name}</span>
                      {Object.prototype.hasOwnProperty.call(propertyValues, property.id) && (
                        <Check className="ml-auto size-3.5" />
                      )}
                    </DropdownMenuItem>
                  ))}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
            )}
            <DropdownMenuSeparator />
            {tab && !keepOpen && (
              <DropdownMenuItem onClick={() => setKeepOpen(true)}>
                <RefreshCw className="size-3.5" />
                {t(($) => $.create_issue.create_another)}
              </DropdownMenuItem>
            )}
            <DropdownMenuItem
              render={
                <AppLink
                  href={`${p.settings()}?tab=preferences&section=issue`}
                  onClick={(e) => {
                    if (resolveClickIntent(e) !== "push") return;
                    onClose?.();
                  }}
                />
              }
            >
              <Settings2 className="h-3.5 w-3.5" />
              {t(($) => $.create_issue.customize_fields)}
            </DropdownMenuItem>
            {!parentIssueLocked && parentIssueId && parentIssue && (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  variant="destructive"
                  onClick={() => updateParent(undefined)}
                >
                  <XIcon className="h-3.5 w-3.5" />
                  {t(($) => $.create_issue.remove_parent)}
                </DropdownMenuItem>
              </>
            )}
          </DropdownMenuContent>
        </DropdownMenu>
      </div>
  );

  const pickers = (
    <>
      {unavailablePropertyRemoved && (
        <p role="alert" className="px-4 pb-3 text-caption text-destructive">
          {t(($) => $.create_issue.unavailable_property_removed)}
        </p>
      )}

      <Popover open={relation.open} onOpenChange={closeRelation}>
        <PopoverContent
          anchor={relation.exitAnchor ?? relationAnchor}
          finalFocus={relationAnchor}
          initialFocus
          aria-label={relationLabel}
          align="end"
          collisionPadding={8}
          // When opening upwards, keep the input still as results arrive.
          className="max-h-[min(14rem,var(--available-height))] w-96 max-w-[calc(100vw-1rem)] p-0 data-[side=top]:h-56"
        >
          <IssuePickerCommand
            open={relation.open}
            onOpenChange={closeRelation}
            inlineLabel={relationLabel}
            excludeIds={[
              ...childIssues.map((c) => c.id),
              ...(parentIssueId ? [parentIssueId] : []),
            ]}
            onSelect={(selected) => {
              if (relation.source !== "child") {
                updateParent(selected);
              } else if (!childIssues.some((x) => x.id === selected.id)) {
                updateChildren([...childIssues, { id: selected.id, identifier: selected.identifier }]);
              }
            }}
          />
        </PopoverContent>
      </Popover>
    </>
  );

  const footer = (
    <VoiceDialogFooter voice={voice}>
      <div
        data-mc="issue-form-section"
        data-section="footer"
        className={cn("flex flex-wrap items-center gap-2", !tab && "shrink-0 border-t px-4 py-3")}
      >
        <div className={cn("mr-auto flex min-h-7 items-center", tab ? "gap-0.5" : "gap-2")}>
          <FileUploadButton
            multiple
            onSelect={(file) => descEditorRef.current?.uploadFile(file)}
          />
          <VoiceMicButton voice={voice} />
        </div>
        <div className="flex items-center gap-2 ml-auto">
          {(!tab || keepOpen) && (
            <label className="flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground cursor-pointer select-none">
              <Switch size="sm" checked={keepOpen} onCheckedChange={setKeepOpen} />
              {t(($) => $.create_issue.create_another)}
            </label>
          )}
          {submitState === "missing_content" ? (
            <Tooltip>
              <TooltipTrigger render={createButton} />
              <TooltipContent side="top">
                {issueAutoTitleSupported
                  ? t(($) => $.create_issue.content_required)
                  : t(($) => $.create_issue.title_required)}
              </TooltipContent>
            </Tooltip>
          ) : (
            createButton
          )}
        </div>
      </div>
    </VoiceDialogFooter>
  );

  if (!tab) {
    return (
      <>
        {header}
        {assignees}
        {titleField}
        {description}
        {hints}
        {properties}
        {pickers}
        {footer}
      </>
    );
  }

  const showTitle = shouldFocusTitle || !!initialTitle;
  return (
    <div
      ref={tabRoot}
      inert={tabSubmitting && !composer.submitting}
      className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto px-[clamp(18px,3.2vw,52px)] pt-6 pb-[10vh]"
    >
      <div className="relative mx-auto my-auto flex w-full max-w-[46rem] flex-col gap-2">
        <div className="flex items-center gap-2 pr-1.5 pl-4">
          {assignees}
          {copyParent}
          {!showTitle && (
            <Button
              variant="ghost"
              size="xs"
              className="shrink-0 font-normal text-muted-foreground"
              onClick={() => setTitleAdded(true)}
            >
              <Type />
              {t(($) => $.create_issue.add_title)}
            </Button>
          )}
        </div>
        <div className="overflow-hidden rounded-xl border border-foreground/15 bg-surface shadow-surface">
          <PanelDisclosure open={showTitle}>{titleField}</PanelDisclosure>
          {description}
          <div className="flex flex-wrap items-center justify-between gap-2 px-3 pt-1.5 pb-3">
            {properties}
            <div className="ml-auto min-w-0">{footer}</div>
          </div>
          {pickers}
        </div>
        <div className="absolute top-full w-full pt-2">{hints}</div>
      </div>
    </div>
  );
}

/** className for DialogContent in the unified Create Issue dialog. */
export function createIssueDialogContentClass(isExpanded: boolean) {
  return cn(
    "p-0 gap-0 flex flex-col overflow-hidden",
    "!left-1/2 !-translate-x-1/2 !-translate-y-1/2 !w-full",
    "max-sm:h-full!",
    isExpanded
      ? "max-sm:max-w-full! max-sm:max-h-full sm:!h-5/6 sm:!max-w-4xl"
      : "!max-w-[calc(100%-1.5rem)] sm:!h-[26rem] sm:!max-w-2xl",
  );
}

/** Standalone Dialog wrapper for callers/tests that mount the form directly. */
export function CreateIssueModal(props: {
  onClose: () => void;
  data?: Record<string, unknown> | null;
}) {
  const [isExpanded, setIsExpanded] = useState(false);
  const finalFocus = useDialogReturnFocus(true);
  return (
    <DialogRoot
      open
      onOpenChange={(v) => {
        if (!v) props.onClose();
      }}
    >
      <DialogContent
        animateSize
        finalFocus={finalFocus}
        showCloseButton={false}
        className={createIssueDialogContentClass(isExpanded)}
      >
        <CreateIssuePanel
          {...props}
          isExpanded={isExpanded}
          setIsExpanded={setIsExpanded}
        />
      </DialogContent>
    </DialogRoot>
  );
}
