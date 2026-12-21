"use client";

import { issueStatusCategory } from "@multica/core/issues";
import { useState, useRef, useEffect, useLayoutEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { AppLink, resolveClickIntent, useNavigation } from "../navigation";
import {
  AlertTriangle,
  ArrowDown,
  ArrowLeftRight,
  ArrowUp,
  CalendarClock,
  CalendarDays,
  Check,
  ChevronRight,
  CirclePause,
  CircleUser,
  FolderKanban,
  Maximize2,
  Minimize2,
  MoreHorizontal,
  Settings2,
  Shapes,
  Tag,
  X as XIcon,
} from "@multica/ui/icons";
import { cn } from "@multica/ui/lib/utils";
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
import { Tooltip, TooltipTrigger, TooltipContent } from "@multica/ui/components/ui/tooltip";
import { TooltipHint } from "@multica/ui/components/common/tooltip-hint";
import { Button } from "@multica/ui/components/ui/button";
import { Switch } from "@multica/ui/components/ui/switch";
import { ContentEditor, type ContentEditorRef, TitleEditor, type TitleEditorRef, useFileDropZone, FileDropOverlay, useUploadGate, useComposerSubmit } from "../editor";
import { useIssueCreateUploads } from "./use-issue-create-uploads";
import { useShortcut } from "@multica/core/shortcuts";
import { ShortcutKeycaps } from "../common/shortcut-keycaps";
import { StatusIcon, StatusPicker, PriorityIcon, PriorityPicker, StagePicker, AssigneePicker, StartDatePicker, DueDatePicker, LabelPicker } from "../issues/components";
import { useRecordAssigneePick } from "../issues/components/pickers/assignee-picker";
import { maxSiblingStage } from "../issues/components/pickers/stage-picker";
import { ProjectPicker } from "../projects/components/project-picker";
import { CreateRunHint } from "../issues/components/create-run-hint";
import { useStatusLabel } from "../issues/utils/status-label";
import { useCurrentWorkspace, useWorkspacePaths, issueRouteRef } from "@multica/core/paths";
import { useWorkspaceId } from "@multica/core/hooks";
import { useIssueStatuses } from "@multica/core/issue-statuses/hooks";
import {
  stepHandsOff,
  useProjectWithWorkflow,
  useProjectWorkflow,
  workflowAllowsStatus,
  workflowStep,
} from "@multica/core/issue-workflows";
import { useModalStore } from "@multica/core/modals";
import { projectListOptions } from "@multica/core/projects/queries";
import { isProjectArchived } from "@multica/core/projects";
import { stepHandlerActor, useStepHandlerLabel } from "../workflows/step-handler";
import { useIssueDraftStore, type IssueCreateDraft } from "@multica/core/issues/stores/draft-store";
import { useCreateModeStore } from "@multica/core/issues/stores/create-mode-store";
import { useQuickCreateStore } from "@multica/core/issues/stores/quick-create-store";
import {
  useIssueCreateSettingsStore,
  type ManualCreateField,
} from "@multica/core/issues/stores/issue-create-settings-store";
import { issueDetailOptions, childIssuesOptions } from "@multica/core/issues/queries";
import {
  useCreateCommentSubIssue,
  useCreateIssue,
  useUpdateIssue,
} from "@multica/core/issues/mutations";
import { useAttachLabelToIssue } from "@multica/core/labels";
import { propertyListOptions } from "@multica/core/properties";
import {
  ApiError,
  DuplicateIssueErrorBodySchema,
  type DuplicateIssueErrorBody,
  parseWithFallback,
} from "@multica/core/api";
import { FileUploadButton } from "@multica/ui/components/common/file-upload-button";
import { BorderBeam } from "@multica/ui/components/common/border-beam";
import { ClearablePillButton, PillButton } from "../common/pill-button";
import { useComposerVoice, VoiceDialogFooter, VoiceMicButton } from "../voice";
import { ActorAvatar } from "../common/actor-avatar";
import { PropertyIcon } from "../common/property-icon";
import {
  CustomPropertyValueDisplay,
  CustomPropertyValueInput,
} from "../issues/components/pickers/custom-property-picker";
import { IssuePickerModal } from "./issue-picker-modal";
import { useT } from "../i18n";
import { StorageLimitNotice, storageLimitRefusal, type StorageLimitRefusal } from "../billing/storage-limit-notice";
import { SourceContextPreviewCard, useSourceContextFailureMessage } from "./source-context-preview";
import { CopyParentFields } from "./copy-parent-fields";

// ManualCreatePanel — manual-mode body of the create-issue dialog. Renders
// DialogContent + everything inside; the surrounding `<Dialog>` is owned by
// CreateIssueDialog so mode switching swaps only the inner panel without
// remounting the Dialog Root (no overlay flash). `onSwitchMode` flips the
// shell's local mode state.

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

export function ManualCreatePanel({
  onClose,
  onSwitchMode,
  data,
  isExpanded,
  setIsExpanded,
}: {
  onClose: () => void;
  /** Called with the carry payload to seed the agent panel after switch. */
  onSwitchMode?: (carry?: Record<string, unknown> | null) => void;
  data?: Record<string, unknown> | null;
  /** Lifted to the shell so DialogContent's mode-aware className can react
   *  without the body itself having to live inside DialogContent (which would
   *  re-mount the Portal on mode swap and replay the open animation). */
  isExpanded: boolean;
  setIsExpanded: (v: boolean) => void;
}) {
  const { t } = useT("modals");
  const { t: tIssues } = useT("issues");
  const { t: tEditor } = useT("editor");
  const { t: tProjects } = useT("projects");
  const router = useNavigation();
  const p = useWorkspacePaths();
  const workspaceName = useCurrentWorkspace()?.name;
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

  // Read once, not subscribed: the draft only seeds this form's local state
  // and the editors' initial text. A subscription re-rendered the whole form
  // on every title input event (IME composition updates included), which made
  // typing lag on slower machines (MUL-10485).
  const [draft] = useState(() => useIssueDraftStore.getState().draft);
  const setManual = useIssueDraftStore((s) => s.setManual);
  const setShared = useIssueDraftStore((s) => s.setShared);
  const setAgent = useIssueDraftStore((s) => s.setAgent);
  const setActiveMode = useIssueDraftStore((s) => s.setActiveMode);
  const beginBatchContinuation = useIssueDraftStore((s) => s.beginBatchContinuation);
  const clearDraft = useIssueDraftStore((s) => s.clearDraft);
  const setLastAssignee = useIssueDraftStore((s) => s.setLastAssignee);
  const setLastMode = useCreateModeStore((s) => s.setLastMode);
  const keepOpen = useQuickCreateStore((s) => s.keepOpen);
  const setKeepOpen = useQuickCreateStore((s) => s.setKeepOpen);
  const manualFields = useIssueCreateSettingsStore((s) => s.manualCreateFields);

  const sendShortcut = useShortcut("send");
  // The title editor owns its text. The form keeps the latest value in a ref
  // and re-renders only when the title flips between empty and non-empty.
  const titleRef = useRef(draft.manual.title);
  const [hasTitle, setHasTitle] = useState(() => draft.manual.title.trim() !== "");
  const [titleSeed, setTitleSeed] = useState(draft.manual.title);
  const [formResetKey, setFormResetKey] = useState(0);
  const titleEditorRef = useRef<TitleEditorRef>(null);
  const descEditorRef = useRef<ContentEditorRef>(null);
  // Dictation lands in the description. No send from the strip: creating
  // needs a title, which voice does not fill.
  const voice = useComposerVoice({
    insert: (text) => descEditorRef.current?.insertText(text) ?? false,
  });
  const { isDragOver: descDragOver, dropZoneProps: descDropZoneProps } = useFileDropZone({
    onDrop: (files) => files.forEach((f) => descEditorRef.current?.uploadFile(f)),
  });
  const wsId = useWorkspaceId();
  const queryClient = useQueryClient();
  const { categoryOf: draftStatusCategory, colorOf, iconOf, isParked } = useIssueStatuses(wsId);
  const statusLabelOf = useStatusLabel(wsId);
  const [status, setStatus] = useState<IssueStatus>((data?.status as IssueStatus) || draft.manual.status);
  const [priority, setPriority] = useState<IssuePriority>(
    (data?.priority as IssuePriority | undefined) ?? draft.shared.priority,
  );
  // Opening from a parked column (e.g. clicking `+` on Backlog) must not
  // silently prefill a remembered agent/squad assignee onto a fresh draft,
  // because that turns a quick parked note into a paused agent assignment.
  const skipRememberedAgentForParkedOpen = (() => {
    const openingStatus = data?.status as IssueStatus | undefined;
    if (!openingStatus || !isParked(openingStatus)) return false;
    if (data && ("assignee_type" in data || "assignee_id" in data)) return false;
    const hasDraftContent =
      draft.manual.title.trim() !== "" || draft.manual.description.trim() !== "";
    if (hasDraftContent || draft.manual.assigneePick) return false;
    return draft.manual.assigneeType === "agent" || draft.manual.assigneeType === "squad";
  })();
  const [assigneeType, setAssigneeType] = useState<IssueAssigneeType | undefined>(() => {
    if (data && "assignee_type" in data) {
      return (data.assignee_type as IssueAssigneeType | null) ?? undefined;
    }
    if (skipRememberedAgentForParkedOpen) return undefined;
    return draft.manual.assigneeType;
  });
  const [assigneeId, setAssigneeId] = useState<string | undefined>(() => {
    if (data && "assignee_id" in data) {
      return (data.assignee_id as string | null) ?? undefined;
    }
    if (skipRememberedAgentForParkedOpen) return undefined;
    return draft.manual.assigneeId;
  });
  const [assigneeCleared, setAssigneeCleared] = useState(data?.manual_assignee_cleared === true);
  const recordAssigneePick = useRecordAssigneePick();
  // The draft's pending hand pick that the request in flight submits.
  const submittedPickRef = useRef<IssueCreateDraft["manual"]["assigneePick"]>(undefined);
  const [startDate, setStartDate] = useState<string | null>(draft.manual.startDate);
  const [dueDate, setDueDate] = useState<string | null>(
    (data?.due_date as string | undefined) ?? draft.shared.dueDate,
  );
  const [labelIds, setLabelIds] = useState<string[]>(draft.manual.labelIds);
  const [propertyValues, setPropertyValues] = useState(draft.manual.propertyValues ?? {});
  const [customPropertyPickerId, setCustomPropertyPickerId] = useState<string | null>(null);
  const [propertyErrorId, setPropertyErrorId] = useState<string | null>(null);
  const [unavailablePropertyRemoved, setUnavailablePropertyRemoved] = useState(false);
  const [projectId, setProjectId] = useState<string | undefined>(() => {
    if (data && "project_id" in data) {
      return (data.project_id as string | null) ?? undefined;
    }
    return draft.shared.projectId;
  });
  const [parentIssueId, setParentIssueId] = useState<string | undefined>(
    (data?.parent_issue_id as string) || undefined,
  );
  const parentIssueLocked = anchorCommentId !== null
    && typeof data?.parent_issue_id === "string"
    && data.parent_issue_id.length > 0;
  // Stage belongs to this create session and only applies to a sub-issue.
  const [stage, setStage] = useState<number | null>(
    typeof data?.stage === "number" ? (data.stage as number) : null,
  );
  const [parentPickerOpen, setParentPickerOpen] = useState(false);
  // Toolbar fields hidden via Settings → Preferences → Issue creation reuse the overflow reveal
  // pattern: the ⋯ menu item flips this open, which mounts the inline pill
  // (the popover's anchor) AND opens the picker. Closing without a value
  // unmounts the pill again; a field holding a non-default value always
  // renders regardless of the setting so nothing applied is ever invisible.
  const [fieldPickerOpen, setFieldPickerOpen] = useState<Exclude<
    ManualCreateField,
    "due_date" | "start_date"
  > | null>(null);
  // Start date is a low-frequency field — by default it lives in the
  // overflow ⋯ menu. Clicking the menu item flips this open, which both
  // mounts the inline pill (the popover's anchor) AND opens the calendar.
  // When the popover closes without a value set, the pill unmounts again.
  const [startDatePickerOpen, setStartDatePickerOpen] = useState(false);
  // Due date follows the same overflow pattern as start date: collapsed into
  // the ⋯ menu by default, mounted inline (as the popover anchor) only when it
  // has a value or the user just opened it from the menu.
  const [dueDatePickerOpen, setDueDatePickerOpen] = useState(false);
  // Children live as full Issue objects — the picker always returns the whole
  // object, and we never need to hydrate from an ID the way we do for parent.
  const [childIssues, setChildIssues] = useState<Issue[]>([]);
  const [childPickerOpen, setChildPickerOpen] = useState(false);
  // Fetch parent issue details for the chip (status/identifier/title).
  // List cache usually has it already, so this resolves synchronously.
  const { data: workspaceProperties = [] } = useQuery(propertyListOptions(wsId));
  const { data: parentIssue } = useQuery({
    ...issueDetailOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
  });
  // Offer the highest sibling stage and the next one under the chosen parent.
  const { data: parentChildren = [] } = useQuery({
    ...childIssuesOptions(wsId, parentIssueId ?? ""),
    enabled: !!parentIssueId,
  });

  // Set the persisted draft's active mode so a later reopen (and any reader of
  // the unified draft) knows which form the user is editing in.
  useEffect(() => {
    setActiveMode("manual");
  }, [setActiveMode]);

  // Prune completed uploads whose markdown reference was deleted in an
  // earlier editing session. Runs once on mount: at that point the persisted
  // manual description / agent prompt ARE the draft bodies (no editor edits
  // have happened yet), so dropping `uploaded` records referenced by neither
  // is safe. Placeholders (uploading / failed / interrupted) are always kept —
  // they have no body reference yet and the status chips are their only UI.
  // Don't prune on description updates — an onUpdate flush can race a
  // just-finished upload whose markdown link hasn't been inserted yet, and
  // pruning there would drop a live attachment.
  useEffect(() => {
    const { draft: current } = useIssueDraftStore.getState();
    const uploads = current.shared.attachments ?? [];
    const kept = uploads.filter(
      (u) =>
        u.status !== "uploaded" ||
        contentReferencesAttachment(current.manual.description, u.attachment) ||
        contentReferencesAttachment(current.agent.prompt, u.attachment),
    );
    if (kept.length !== uploads.length) setShared({ attachments: kept });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Gate every action that fixes this draft: Create and the switch to agent
  // mode (which assist-inits the agent prompt from the description and would
  // carry a stripped body across).
  const uploadGate = useUploadGate(descEditorRef);
  // Coordinator-owned uploads in the shared pool (MUL-5181, L2): a file picked
  // here survives dialog close, aborts on logout, and is dropped after a
  // reload. `gate` widens the editor gate with the pool's placeholders.
  const {
    attachments: draftAttachments,
    handleUpload,
    gate,
    storageRefusal,
    dismissStorageRefusal,
  } = useIssueCreateUploads("manual", uploadGate, descEditorRef);
  const [storageCopyRefusal, setStorageCopyRefusal] = useState<StorageLimitRefusal | null>(null);

  // Sync field changes to the draft store — manual-only fields to the manual
  // slot, project / priority / due date to the shared slot.
  const updateTitle = (v: string) => {
    titleRef.current = v;
    setHasTitle(v.trim() !== "");
    setManual({ title: v });
  };
  const updateStatus = (v: IssueStatus) => { setStatus(v); setManual({ status: v }); };
  const updatePriority = (v: IssuePriority) => { setPriority(v); setShared({ priority: v }); };
  const updateAssignee = (type?: IssueAssigneeType, id?: string) => {
    // Re-picking the current assignee is not a new pick; clearing drops it.
    const changed = type !== assigneeType || id !== assigneeId;
    setAssigneeType(type); setAssigneeId(id);
    setAssigneeCleared(!id);
    setManual({
      assigneeType: type,
      assigneeId: id,
      ...(changed ? { assigneePick: type && id ? { type, id } : undefined } : {}),
    });
  };
  const updateProject = (id?: string) => { setProjectId(id); setShared({ projectId: id }); };
  // Stale-id sweep, same as the agent panel: once the project list has
  // loaded, a project that is gone or archived takes no new issues, and the
  // picker would show it as "No project" while the create still sends it.
  // Clear it, and the draft's copy too so the next open does not re-seed it.
  const { data: projects = [], isSuccess: projectsLoaded } = useQuery(projectListOptions(wsId));
  useEffect(() => {
    if (!projectsLoaded || projectId === undefined) return;
    if (projects.some((p) => p.id === projectId && !isProjectArchived(p))) return;
    setProjectId(undefined);
    if (useIssueDraftStore.getState().draft.shared.projectId === projectId) {
      setShared({ projectId: undefined });
    }
  }, [projectsLoaded, projects, projectId, setShared]);
  const updateParent = (id?: string) => {
    setParentIssueId(id);
    setStage(null);
  };
  // An issue only takes its workflow's columns — its project's, or Default's
  // outside a project: a status it does not list moves to todo, which every
  // workflow keeps. (MUL-7420, MUL-8250)
  const { workflow: projectWorkflow, defaultWorkflow: workspaceDefault } = useProjectWithWorkflow(wsId, projectId);
  const createWorkflow = projectId ? projectWorkflow : workspaceDefault;
  useEffect(() => {
    if (createWorkflow && !workflowAllowsStatus(createWorkflow, status)) {
      setStatus("todo");
    }
  }, [createWorkflow, status]);
  const updateStartDate = (v: string | null) => { setStartDate(v); setManual({ startDate: v }); };
  const updateDueDate = (v: string | null) => { setDueDate(v); setShared({ dueDate: v }); };
  const updateLabelIds = (ids: string[]) => { setLabelIds(ids); setManual({ labelIds: ids }); };
  const updatePropertyValue = (propertyId: string, value: IssuePropertyValue | undefined) => {
    const next = { ...propertyValues };
    if (value === undefined) delete next[propertyId];
    else next[propertyId] = value;
    setPropertyValues(next);
    setManual({ propertyValues: next });
    if (propertyErrorId === propertyId) setPropertyErrorId(null);
  };

  // Inline pill reveal per toolbar field: kept by Settings → Preferences → Issue creation, holding a
  // non-default value (a hidden field with a value must stay visible — the
  // draft or a mode-switch carry may have set it), or just opened from the ⋯
  // overflow (the picker popover needs the inline pill as its anchor).
  const showField = {
    status: manualFields.includes("status") || status !== "todo" || fieldPickerOpen === "status",
    priority: manualFields.includes("priority") || priority !== "none" || fieldPickerOpen === "priority",
    assignee: manualFields.includes("assignee") || assigneeId != null || fieldPickerOpen === "assignee",
    labels: manualFields.includes("labels") || labelIds.length > 0 || fieldPickerOpen === "labels",
    project: manualFields.includes("project") || projectId != null || fieldPickerOpen === "project",
    due_date: manualFields.includes("due_date") || dueDate !== null || dueDatePickerOpen,
    start_date: manualFields.includes("start_date") || startDate !== null || startDatePickerOpen,
  };

  const createIssueMutation = useCreateIssue();
  const createCommentSubIssueMutation = useCreateCommentSubIssue();
  const updateIssueMutation = useUpdateIssue();
  const attachLabelMutation = useAttachLabelToIssue();
  const resetForNextIssue = () => {
    titleRef.current = "";
    setHasTitle(false);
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
    setProjectId(undefined);
    setChildIssues([]);
    // Keep status and assignee in this batch. Parent and stage stay in local
    // state, while other manual and shared fields reset for the next issue.
    setManual({
      title: "",
      description: "",
      status,
      assigneeType,
      assigneeId,
      startDate: null,
      labelIds: [],
      propertyValues: {},
    });
    setShared({
      priority: "none",
      projectId: undefined,
      dueDate: null,
      attachments: [],
    });
    // The reset above is a batch continuation, not user input: record it so a
    // field the user actually changes afterwards (priority, a date, a label —
    // anything `hasDraft` alone would not consider content) keeps the draft
    // recoverable, while a continuation nobody touched is still discarded.
    beginBatchContinuation();
    descEditorRef.current?.clearContent();
    setFormResetKey((key) => key + 1);
    batchContinuationRef.current = true;
  };

  // Manual create runs through the shared await-then-render composer contract
  // (single-flight ref, submit-time upload re-check, lock+spin, await→boolean,
  // clear only on acceptance). Manual is gated on the TITLE rather than the
  // editor body — a title-only issue is valid — so `normalize` ignores the
  // description markdown and feeds the title through as the empty-guard/content;
  // the body is read separately inside onSubmit.
  // Stale-submit guard (MUL-5181 P0): the issue draft is a SINGLETON store
  // and the editors stay interactive during a request. Snapshot the draft's
  // object identity at submit; success clears ONLY an untouched draft —
  // whether the edit came mid-flight or from a reopened dialog.
  const mountedRef = useRef(true);
  const batchContinuationRef = useRef(false);
  useLayoutEffect(() => {
    mountedRef.current = true;
    // The draft session this form writes into. An isolated or source-context
    // wrapper swaps the session in before this form mounts and restores the
    // ordinary draft in its own layout cleanup, which runs BEFORE this one.
    const sessionBackup = useIssueDraftStore.getState().isolatedDraftBackup;
    return () => {
      mountedRef.current = false;
      // Keep the description the user last saw when the form closes inside the
      // editor's debounce window. Consume it here, synchronously and before
      // the batch check below, rather than letting the editor flush on its
      // own unmount: that later write would judge the continuation as
      // untouched first, and after an isolated session ended it would land in
      // the restored ordinary draft. A stale session's edit is dropped.
      // The live handle is read at close on purpose: the editor initializes
      // after first paint, so a handle captured at mount can still point at
      // an instance without a document. The child's handle stays attached
      // while this parent cleanup runs.
      // eslint-disable-next-line react-hooks/exhaustive-deps
      const pendingDesc = descEditorRef.current?.flushPendingUpdate?.();
      const store = useIssueDraftStore.getState();
      if (pendingDesc != null && store.isolatedDraftBackup === sessionBackup) {
        store.setManual({ description: pendingDesc });
      }
      // A keep-open form nobody edited is only a batch continuation. Ending it
      // as the form closes drops the inherited batch status, so the next fresh
      // dialog starts from todo, while a continuation the user did edit keeps
      // its fields. The store action decides, and no-ops when a source-context
      // wrapper already restored the ordinary draft.
      if (batchContinuationRef.current) {
        store.endBatchContinuation();
      }
    };
  }, []);
  const submittedDraftRef = useRef<IssueCreateDraft | null>(null);

  const isParkedWithAgent =
    isParked(status) &&
    (assigneeType === "agent" || assigneeType === "squad") &&
    !!assigneeId;

  const composer = useComposerSubmit({
    editorRef: descEditorRef,
    uploadGate: gate,
    normalize: () => titleRef.current.trim(),
    onSubmit: async (): Promise<boolean> => {
      setUnavailablePropertyRemoved(false);
      // Flush the description editor's pending debounce into the store BEFORE
      // snapshotting, so a late flush of pre-submit typing cannot masquerade
      // as an edit made during the request.
      const pendingDesc = descEditorRef.current?.flushPendingUpdate?.();
      if (pendingDesc != null) setManual({ description: pendingDesc });
      submittedDraftRef.current = useIssueDraftStore.getState().draft;
      // Only a hand pick of the submitted assignee feeds the picker's
      // ranking; a prefilled or remembered assignee never matches one.
      const pendingPick = submittedDraftRef.current.manual.assigneePick;
      submittedPickRef.current =
        pendingPick?.type === assigneeType && pendingPick?.id === assigneeId
          ? pendingPick
          : undefined;
      try {
      const description = descEditorRef.current?.getMarkdown()?.trim() || undefined;
      const activeAttachmentIds = draftAttachments
        .filter((a) => contentReferencesAttachment(description ?? "", a))
        .map((a) => a.id);
      let issue: Issue;
      if (anchorCommentId && sourcePreview) {
        issue = await createCommentSubIssueMutation.mutateAsync({
          anchorCommentId,
          data: {
            mode: "manual",
            capture_token: sourcePreview.capture_token,
            issue: {
              title: titleRef.current.trim(),
              description,
              status,
              priority,
              assignee_type: assigneeType,
              assignee_id: assigneeId,
              start_date: startDate || undefined,
              due_date: dueDate || undefined,
              attachment_ids: activeAttachmentIds.length > 0 ? activeAttachmentIds : undefined,
              label_ids: labelIds.length > 0 ? labelIds : undefined,
              ...(Object.keys(propertyValues).length > 0 ? { properties: propertyValues } : {}),
              stage: parentIssueId && stage != null ? stage : undefined,
              project_id: projectId,
              ...(isParkedWithAgent ? { suppress_run: true } : {}),
            },
          },
        });
      } else {
        issue = await createIssueMutation.mutateAsync({
          title: titleRef.current.trim(),
          description,
          status,
          priority,
          assignee_type: assigneeType,
          assignee_id: assigneeId,
          start_date: startDate || undefined,
          due_date: dueDate || undefined,
          attachment_ids: activeAttachmentIds.length > 0 ? activeAttachmentIds : undefined,
          // The server attaches these in the same transaction as the create and
          // echoes them back as `issue.labels`, so a stale selection fails the
          // create instead of leaving a committed-but-unlabeled issue. A legacy
          // backend that predates this ignores the field — handled by the
          // compatibility fallback below.
          label_ids: labelIds.length > 0 ? labelIds : undefined,
          ...(Object.keys(propertyValues).length > 0 ? { properties: propertyValues } : {}),
          parent_issue_id: parentIssueId,
          // Stage is only meaningful for a sub-issue (relative to its siblings).
          stage: parentIssueId && stage != null ? stage : undefined,
          project_id: projectId,
          // When the submit button advertised "Create & park", pass suppress_run
          // so a concurrent admin toggle turning auto-start on never triggers an
          // unexpected run behind a stale client status catalog.
          ...(isParkedWithAgent ? { suppress_run: true } : {}),
        });
      }

      // Link queued children to the new parent. Deferred to after create
      // because the new issue's ID doesn't exist yet. Partial failures don't
      // roll back the new issue — it's already committed.
      if (childIssues.length > 0) {
        const results = await Promise.allSettled(
          childIssues.map((child) =>
            updateIssueMutation.mutateAsync({
              id: child.id,
              parent_issue_id: issue.id,
            }),
          ),
        );
        // Aggregate fan-out: N independent requests can fail for N different
        // reasons. The user-facing toast stays count-based (any single
        // err.message would mislead), but log each rejection so developers
        // still have signal in dev-tools / Sentry.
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

      // Backend-compatibility fallback for the rolling deploy window: the web
      // app auto-deploys on merge but the backend deploys manually, so a newer
      // web build can briefly talk to a backend that predates atomic label
      // creation. That backend silently ignores `label_ids` and returns an
      // issue with no `labels` field. Only then do we fall back to the legacy
      // per-label attach so the user's labels aren't silently dropped. When
      // `labels` is present (current backend) the atomic path already ran, so
      // we skip this — no double-write, no per-label fan-out.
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

      // Notify callers that opened the dialog from an inline surface (e.g. a
      // Doc task item or text selection) so they can write the new issue chip
      // back to the source location.
      const onCreated = data?.on_created;
      if (typeof onCreated === "function") {
        (onCreated as (created: Issue) => void)(issue);
      }

      // Surface parked or suppressed creation explicitly. Prefer the server's
      // authoritative run_outcome over the local catalog cache so a concurrent
      // status toggle never misreports a started run as paused — and distinguish
      // status-parked ("deferred") from write-only suppression ("run_suppressed"),
      // because moving out of a non-parked status to `todo` would not start a run.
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
        const createdNotStarted = createdParkedWithAgent || createdSuppressed;
        const createdStatusLabel = statusLabelOf(issue.status);
        const todoMayHandOff =
          (!!issue.project_id && !createWorkflow) ||
          (!!createWorkflow && stepHandsOff(workflowStep(createWorkflow, "todo")));
        toast.custom((toastId) => (
          <div className="bg-popover text-popover-foreground border rounded-lg shadow-floating p-4 w-[360px]">
            <div className="flex items-center gap-2 mb-2">
              {createdNotStarted ? (
                <div className="flex items-center justify-center size-5 rounded-full bg-warning/15 text-warning">
                  <CirclePause className="size-3" />
                </div>
              ) : (
                <div className="flex items-center justify-center size-5 rounded-full bg-success/15 text-success">
                  <Check className="size-3" />
                </div>
              )}
              <span className="text-body font-medium">
                {createdParkedWithAgent
                  ? t(($) => $.create_issue.toast_created_parked, { status: createdStatusLabel })
                  : createdSuppressed
                    ? t(($) => $.create_issue.toast_created_suppressed)
                    : t(($) => $.create_issue.toast_created)}
              </span>
            </div>
            <div className="flex items-center gap-2 text-body text-muted-foreground ml-7">
              <StatusIcon
                status={issue.status}
                icon={iconOf(issue.status)}
                color={colorOf(issue.status)}
                category={issueStatusCategory(issue) ?? undefined}
                className="size-3.5 shrink-0"
              />
              <span className="truncate">{issue.identifier} – {issue.title}</span>
            </div>
            {/* Not an AppLink: sonner renders toast content under <Toaster />,
                which is mounted outside NavigationProvider, so useNavigation()
                would throw here. */}
            <div className="ml-7 mt-2 flex items-center gap-3">
              {createdParkedWithAgent && (
                <button
                  type="button"
                  className="text-body font-medium text-primary hover:underline cursor-pointer"
                  onClick={() => {
                    toast.dismiss(toastId);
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
                  }}
                >
                  {t(($) => $.create_issue.toast_move_todo_and_start)}
                </button>
              )}
              <button
                type="button"
                className={cn(
                  "text-body hover:underline cursor-pointer",
                  createdParkedWithAgent ? "text-muted-foreground" : "text-primary",
                )}
                onClick={() => {
                  router.push(p.issueDetail(issueRouteRef(issue)));
                  toast.dismiss(toastId);
                }}
              >
                {t(($) => $.create_issue.view_issue)}
              </button>
            </div>
          </div>
        ), { duration: createdNotStarted ? 7000 : 5000 });
      }
      return true;
    } catch (err) {
      // A sub-issue copies its source attachments; a full workspace refuses
      // that before creating anything (MUL-9489).
      const copyRefusal = anchorCommentId ? storageLimitRefusal(err, "") : null;
      if (copyRefusal) {
        if (mountedRef.current) setStorageCopyRefusal({ ...copyRefusal, kind: "copy" });
        return false;
      }
      const sourceCode = err instanceof ApiError && err.body && typeof err.body === "object"
        ? (err.body as { code?: unknown }).code
        : undefined;
      if (anchorCommentId && (
        sourceCode === "source_context_changed"
        || sourceCode === "anchor_comment_deleted"
        || sourceCode === "source_issue_deleted"
      )) {
        await refetchSourceContext?.();
        toast.error(sourceContextFailureMessage(err) ?? tIssues(($) => $.source_context.error_source_changed));
        return false;
      }
      if (anchorCommentId && sourceCode === "source_context_server_unsupported") {
        toast.error(tIssues(($) => $.source_context.error_server_unsupported));
        return false;
      }
      if (anchorCommentId && sourceCode === "source_context_too_large") {
        toast.error(sourceContextFailureMessage(err) ?? tIssues(($) => $.source_context.error_too_large));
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
          // Read the current catalog, not the submit-time snapshot. An
          // unloaded catalog is not evidence that a property is unavailable.
          const availableProperties = queryClient.getQueryData(
            propertyListOptions(wsId).queryKey,
          )?.properties;
          if (availableProperties?.some((property) => property.id === propertyId)) {
            setPropertyErrorId(propertyId);
            setCustomPropertyPickerId(propertyId);
          } else if (availableProperties) {
            const currentValues = useIssueDraftStore.getState().draft.manual.propertyValues ?? {};
            if (Object.prototype.hasOwnProperty.call(currentValues, propertyId)) {
              // Preserve edits made while the request was pending in both the
              // local selection and the workspace-persisted draft.
              setPropertyValues((current) => {
                const next = { ...current };
                delete next[propertyId];
                return next;
              });
              const next = { ...currentValues };
              delete next[propertyId];
              setManual({ propertyValues: next });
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
      // Duplicate-issue is the only structured 409 the create endpoint
      // returns. We schema-guard the body (ApiError.body is `unknown`) so a
      // future server-side rename / drop of `code` / `issue` degrades to the
      // normal error toast instead of throwing inside the toast renderer.
      if (err instanceof ApiError && err.status === 409) {
        const dup = parseWithFallback<DuplicateIssueErrorBody | null>(
          err.body,
          DuplicateIssueErrorBodySchema,
          null,
          { endpoint: "POST /api/workspaces/:wsId/issues (active_duplicate_issue)" },
        );
        if (dup) {
          toast.custom(
            (toastId) => (
              <div className="bg-popover text-popover-foreground border rounded-lg shadow-floating p-4 w-[360px]">
                <div className="flex items-center gap-2 mb-2">
                  <div className="flex items-center justify-center size-5 rounded-full bg-warning/15 text-warning">
                    <AlertTriangle className="size-3" />
                  </div>
                  <span className="text-body font-medium">
                    {t(($) => $.create_issue.toast_duplicate_title)}
                  </span>
                </div>
                <div className="flex items-center gap-2 text-body text-muted-foreground ml-7">
                  <span className="truncate">{dup.issue.identifier} – {dup.issue.title}</span>
                </div>
                {/* See the created-issue toast above: toast content lives
                    outside NavigationProvider, so this stays a button. */}
                <button
                  type="button"
                  className="ml-7 mt-2 text-body text-primary hover:underline cursor-pointer"
                  onClick={() => {
                    router.push(p.issueDetail(issueRouteRef(dup.issue)));
                    toast.dismiss(toastId);
                  }}
                >
                  {t(($) => $.create_issue.toast_duplicate_view)}
                </button>
              </div>
            ),
            { duration: 5000 },
          );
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
      // Only the assignee persists across independent create sessions.
      setLastAssignee(assigneeType, assigneeId);
      setLastMode("manual");
      // Success may only consume the draft it submitted (MUL-5181 P0): any
      // edit after the submit snapshot — typing while the request is in
      // flight, or a reopened dialog — survives, and the dialog then stays
      // open on the newer draft instead of closing/resetting over it. Flush
      // the editor's pending debounce first so mid-flight typing still inside
      // the debounce window is judged correctly.
      const lateDesc = descEditorRef.current?.flushPendingUpdate?.();
      if (lateDesc != null) setManual({ description: lateDesc });
      const untouched =
        useIssueDraftStore.getState().draft === submittedDraftRef.current;
      if (untouched) clearDraft();
      // A kept draft must not count the same pick again on its next create;
      // a newer pick made during the request stays.
      else if (pick && useIssueDraftStore.getState().draft.manual.assigneePick === pick) {
        setManual({ assigneePick: undefined });
      }
      if (!mountedRef.current || !untouched) return;
      if (keepOpen) {
        resetForNextIssue();
      } else {
        onClose();
      }
    },
  });

  // Button + shortcut entry point. The title-empty case can't rely on the
  // button tooltip (shortcuts bypass the button), so focus the title to point
  // at the fix; otherwise hand off to the composer (single-flight + gate live
  // there).
  const handleSubmit = () => {
    if (anchorCommentId && !sourcePreview) return;
    if (!titleRef.current.trim()) {
      titleEditorRef.current?.focus();
      return;
    }
    void composer.submit();
  };
  const submitting = composer.submitting;

  // Switch to agent mode WITHOUT destroying the manual draft. The manual slot
  // (title, description, …) is left untouched so a later agent→manual flip
  // restores it verbatim. Project / priority / due date already live in the
  // shared slot, so they carry across for free. Only two things are handed to
  // the agent panel:
  //   1. A one-time assist-init of the agent prompt / actor: when the agent
  //      draft is still empty, seed the prompt from title + description and the
  //      actor from the manual assignee (if agent-like). An existing agent
  //      draft is preserved — no repeated concatenate-then-clobber.
  //   2. The parent-issue context, which is not persisted in the draft (it is a
  //      per-invocation intent from "Add sub issue"), so it rides the carry.
  const switchToAgent = () => {
    // Serializing mid-upload packs a description that has already lost the
    // pending image into the agent prompt, so gate the switch too.
    if (gate.isBlocked()) return;
    // Commit the shared fields to the draft so the agent panel reads them from
    // there. Local state can hold a value seeded from `data` (e.g. an opener's
    // project) that was never written through a picker, so a plain flip would
    // otherwise drop it.
    setShared({ projectId, priority, dueDate });
    setManual({ assigneeType, assigneeId });
    const agentDraft = useIssueDraftStore.getState().draft.agent;
    const existingPrompt = agentDraft.prompt;
    if (!existingPrompt.trim()) {
      const desc = descEditorRef.current?.getMarkdown()?.trim() ?? "";
      const seeded = [titleRef.current.trim(), desc].filter(Boolean).join("\n\n");
      if (seeded) setAgent({ prompt: seeded });
    }
    if (
      !agentDraft.actorId &&
      assigneeId &&
      (assigneeType === "agent" || assigneeType === "squad")
    ) {
      setAgent({ actorType: assigneeType, actorId: assigneeId });
    }
    setLastMode("agent");
    setActiveMode("agent");
    // Prefer the hydrated identifier from `parentIssue`, but fall back to the
    // identifier the modal opener seeded on `data`. Without the fallback, a
    // flip that happens before the issue detail query resolves drops the
    // identifier and the agent chip renders as "Sub-issue of " with an empty
    // tail. The UUID alone still wires the sub-issue relationship correctly;
    // this only affects the display affordance.
    const carryParentIdentifier =
      parentIssue?.identifier ?? (data?.parent_issue_identifier as string | undefined);
    const carry: Record<string, unknown> = {};
    if (parentIssueId) carry.parent_issue_id = parentIssueId;
    if (carryParentIdentifier) carry.parent_issue_identifier = carryParentIdentifier;
    if (assigneeCleared) carry.manual_assignee_cleared = true;
    onSwitchMode?.(Object.keys(carry).length > 0 ? carry : null);
  };

  // One state for the button and the keyboard paths, so a rendered affordance
  // can never disagree with what `handleSubmit` will actually do.
  const submitState: "submitting" | "uploading" | "missing_title" | "source_unavailable" | "ready" =
    submitting
      ? "submitting"
      : gate.uploading
        ? "uploading"
        : anchorCommentId && !sourcePreview
          ? "source_unavailable"
          : !hasTitle
            ? "missing_title"
            : "ready";
  const submitBusy = submitState === "submitting" || submitState === "uploading";

  // Built once and reused by both footer branches: rendering a separate Button
  // per branch is how the keycaps drifted out of one of them before.
  const createButton = (
    <Button
      size="sm"
      onClick={handleSubmit}
      // Native `disabled` for the transient busy states, but `aria-disabled`
      // for a missing title — a native-disabled button is not focusable, so
      // keyboard and screen-reader users could never reach the tooltip that
      // explains why nothing happens. `handleSubmit` is the real gate either way.
      disabled={submitBusy}
      aria-disabled={submitState === "missing_title" || submitState === "source_unavailable" || undefined}
      aria-busy={submitBusy || undefined}
      // The Button base only dims/blocks on native `disabled`, so aria-disabled
      // would otherwise stay a fully lit, pressable-looking primary button.
      // Deliberately no `pointer-events-none`: this control still has to hover
      // its tooltip and take the click that focuses the title.
      className="justify-self-end aria-disabled:opacity-50 aria-disabled:cursor-not-allowed aria-disabled:active:translate-y-0"
    >
      {submitState === "submitting" ? (
        t(($) => $.create_issue.submitting)
      ) : submitState === "uploading" ? (
        tEditor(($) => $.upload.in_progress)
      ) : (
        <>
          {isParkedWithAgent
            ? t(($) => $.create_issue.submit_parked)
            : t(($) => $.create_issue.submit)}
          {/* Decorative: the accessible name must stay "Create Issue", not
              "Create Issue Command Enter". Absent when `send` is unbound.
              Hidden on phones — no ⌘ key there, and the footer row is at its
              tightest. */}
          {sendShortcut ? (
            <ShortcutKeycaps
              shortcut={sendShortcut}
              decorative
              className="ml-1 max-sm:hidden"
            />
          ) : null}
        </>
      )}
    </Button>
  );

  return (
    <>
            <DialogTitle className="sr-only">{t(($) => $.create_issue.sr_manual)}</DialogTitle>

            {/* Header */}
            <div className="flex flex-wrap items-center justify-between gap-y-1 px-5 pt-3 pb-2 shrink-0">
              <div className="flex items-center gap-1.5 text-caption">
                <span className="text-muted-foreground">{workspaceName}</span>
                <ChevronRight className="size-3 text-faint-foreground" />
                <span className="font-medium">{t(($) => $.create_issue.manual_breadcrumb)}</span>
              </div>
              <div className="ml-auto flex min-w-0 items-center gap-1">
                {parentIssue && (
                  <CopyParentFields
                    key={parentIssue.id}
                    parent={parentIssue}
                    properties={workspaceProperties}
                    disabled={submitBusy}
                    onCopy={(copy) => {
                      if (copy.priority !== undefined) updatePriority(copy.priority);
                      if (copy.label_ids !== undefined) updateLabelIds(copy.label_ids);
                      if (copy.start_date !== undefined) updateStartDate(copy.start_date);
                      if (copy.due_date !== undefined) updateDueDate(copy.due_date);
                      if (copy.properties) {
                        setPropertyValues((current) => ({ ...current, ...copy.properties }));
                        setManual({ propertyValues: { ...useIssueDraftStore.getState().draft.manual.propertyValues, ...copy.properties } });
                      }
                    }}
                  />
                )}
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <button
                        type="button"
                        onClick={() => setIsExpanded(!isExpanded)}
                        aria-label={isExpanded ? t(($) => $.common.collapse_tooltip) : t(($) => $.common.expand_tooltip)}
                        className="rounded-sm p-1.5 opacity-70 hover:opacity-100 hover:bg-accent/60 transition-all cursor-pointer"
                      >
                        {isExpanded ? <Minimize2 className="size-4" /> : <Maximize2 className="size-4" />}
                      </button>
                    }
                  />
                  <TooltipContent side="bottom">
                    {isExpanded
                      ? t(($) => $.common.collapse_tooltip)
                      : t(($) => $.common.expand_tooltip)}
                  </TooltipContent>
                </Tooltip>
                <Tooltip>
                  <TooltipTrigger
                    render={
                      <button
                        type="button"
                        onClick={onClose}
                        aria-label={t(($) => $.common.close)}
                        className="rounded-sm p-1.5 opacity-70 hover:opacity-100 hover:bg-accent/60 transition-all cursor-pointer"
                      >
                        <XIcon className="size-4" />
                      </button>
                    }
                  />
                  <TooltipContent side="bottom">{t(($) => $.common.close)}</TooltipContent>
                </Tooltip>
              </div>
            </div>

            {/* Title */}
            <div className="px-5 pb-2 shrink-0" onFocusCapture={voice.onFocusCapture}>
              <TitleEditor
                key={formResetKey}
                ref={titleEditorRef}
                autoFocus
                defaultValue={titleSeed}
                placeholder={t(($) => $.create_issue.title_placeholder)}
                className="text-title font-semibold"
                onChange={(v) => updateTitle(v)}
                // Chord only — plain Enter still just ends title editing (#5532).
                onSubmitShortcut={handleSubmit}
              />
            </div>

            {/* Description — takes remaining space */}
            <div
              {...descDropZoneProps}
              ref={voice.rootRef}
              onFocusCapture={voice.onFocusCapture}
              className="relative flex flex-1 min-h-0 overflow-y-auto px-5"
            >
              <ContentEditor
                ref={descEditorRef}
                defaultValue={draft.manual.description}
                placeholder={t(($) => $.create_issue.description_placeholder)}
                enableSlashCommands
                slashCommandMode="blocks"
                onUpdate={(md) => setManual({ description: md })}
                onSubmit={handleSubmit}
                onUploadFile={handleUpload}
                onUploadingChange={uploadGate.onUploadingChange}
                debounceMs={500}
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
                onRetry={refetchSourceContext ? () => { void refetchSourceContext(); } : undefined}
                constrainToParent
                expanded={sourceContextExpanded}
                onExpandedChange={onSourceContextExpandedChange}
              />
            )}

            {/* Pre-trigger preview — a passive caption above the toolbar; reveals
                when an agent assignee will pick the issue up. */}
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

            {/* Property toolbar — each field renders per the Settings → Preferences → Issue creation
                selection (see showField above). */}
            <div className="flex items-center gap-1.5 px-4 py-2 shrink-0 flex-wrap">
              {/* Status */}
              {showField.status && (
                <StatusPicker
                  status={status}
                  projectId={projectId ?? null}
                  onUpdate={(u) => { if (u.status) updateStatus(u.status); }}
                  triggerRender={<PillButton />}
                  tooltip={tIssues(($) => $.detail.prop_status)}
                  align="start"
                  open={fieldPickerOpen === "status" ? true : undefined}
                  onOpenChange={(open) => setFieldPickerOpen(open ? "status" : null)}
                />
              )}

              {/* Priority */}
              {showField.priority && (
                <PriorityPicker
                  priority={priority}
                  onUpdate={(u) => { if (u.priority) updatePriority(u.priority); }}
                  triggerRender={<PillButton />}
                  tooltip={tIssues(($) => $.detail.prop_priority)}
                  align="start"
                  open={fieldPickerOpen === "priority" ? true : undefined}
                  onOpenChange={(open) => setFieldPickerOpen(open ? "priority" : null)}
                />
              )}

              {/* Assignee */}
              {showField.assignee && (
                <AssigneePicker
                  assigneeType={assigneeType ?? null}
                  assigneeId={assigneeId ?? null}
                  onUpdate={(u) => updateAssignee(
                    u.assignee_type ?? undefined,
                    u.assignee_id ?? undefined,
                  )}
                  recordPicks={false}
                  triggerRender={<PillButton />}
                  tooltip={tIssues(($) => $.detail.prop_assignee)}
                  align="start"
                  open={fieldPickerOpen === "assignee" ? true : undefined}
                  onOpenChange={(open) => setFieldPickerOpen(open ? "assignee" : null)}
                />
              )}

              {/* Labels — occupies the slot that used to hold Due date so the
                  add-label entry is exposed directly on the dialog. Draft mode:
                  selection is local until the issue is created (handleSubmit
                  attaches the labels afterward). */}
              {showField.labels && (
                <LabelPicker
                  selectedIds={labelIds}
                  onSelectedIdsChange={updateLabelIds}
                  triggerRender={<PillButton />}
                  tooltip={tIssues(($) => $.detail.prop_labels)}
                  align="start"
                  open={fieldPickerOpen === "labels" ? true : undefined}
                  onOpenChange={(open) => setFieldPickerOpen(open ? "labels" : null)}
                />
              )}

              {/* Project */}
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

              {/* Stage — only relevant when creating a sub-issue under a parent */}
              {parentIssueId && (
                <StagePicker
                  stage={stage}
                  onUpdate={(u) => setStage(u.stage ?? null)}
                  maxStage={maxSiblingStage(parentChildren)}
                  triggerRender={<PillButton />}
                  tooltip={tIssues(($) => $.detail.prop_stage)}
                  align="start"
                />
              )}

              {/* Start date — collapsed into the ⋯ menu by default since it's
                  a low-frequency field (exposable via Settings → Preferences → Issue creation).
                  Renders inline when configured visible, when the field has a
                  value, OR when the user just opened it from the overflow
                  menu (the picker's calendar popover needs the inline pill
                  as its anchor). */}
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

              {/* Due date — collapsed into the ⋯ menu by default (moved off
                  the toolbar to make room for Labels). Same reveal rule as
                  start date. */}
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

              {/* Workspace-defined fields use the same typed editors as issue
                  detail, but write into the persisted draft until creation. */}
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
                        propertyErrorId === property.id &&
                          "rounded-md ring-2 ring-destructive",
                      )}
                    >
                      <CustomPropertyValueInput
                        property={property}
                        value={value}
                        onChange={(next) => updatePropertyValue(property.id, next)}
                        open={customPropertyPickerId === property.id}
                        onOpenChange={(open) =>
                          setCustomPropertyPickerId(open ? property.id : null)
                        }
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

              {/* Parent chip — appears when parent is set.
                  Placed before the ⋯ so it wraps to a new line with ⋯ if
                  space is tight, but ⋯ always stays last in DOM order. */}
              {parentIssueId && parentIssueLocked ? (
                <span
                  data-testid="manual-sub-issue-chip"
                  className="inline-flex items-center gap-1 rounded-md bg-muted px-2 py-0.5 text-caption text-muted-foreground"
                >
                  {t(($) => $.create_issue.subissue_of, {
                    identifier: parentIssue?.identifier
                      ?? (data?.parent_issue_identifier as string | undefined)
                      ?? "",
                  })}
                </span>
              ) : parentIssueId && parentIssue ? (
                <div className="inline-flex items-center rounded-md border text-caption transition-colors hover:bg-accent/60">
                  <button
                    type="button"
                    onClick={() => setParentPickerOpen(true)}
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

              {/* Child chips — one per queued sub-issue. Links are deferred
                  until create resolves (see handleSubmit). */}
              {childIssues.map((c) => (
                <div
                  key={c.id}
                  className="inline-flex items-center rounded-md border text-caption transition-colors hover:bg-accent/60"
                >
                  <div className="flex items-center gap-1.5 py-1 pl-2">
                    <ArrowDown className="size-3 text-muted-foreground" />
                    <span>{t(($) => $.create_issue.subissue_chip, { identifier: c.identifier })}</span>
                  </div>
                  <TooltipHint label={t(($) => $.create_issue.remove_subissue_aria, { identifier: c.identifier })}>
                    <button
                      type="button"
                      onClick={() =>
                        setChildIssues((prev) => prev.filter((x) => x.id !== c.id))
                      }
                      className="p-1 pr-2 text-muted-foreground hover:text-foreground cursor-pointer"
                      aria-label={t(($) => $.create_issue.remove_subissue_aria, { identifier: c.identifier })}
                    >
                      <XIcon className="size-3" />
                    </button>
                  </TooltipHint>
                </div>
              ))}

              {/* Overflow — always the last child so DOM order keeps it at the
                  end of the wrap flow, no matter how many chips are present. */}
              <DropdownMenu>
                <TooltipHint label={t(($) => $.create_issue.more_options_aria)}>
                  <DropdownMenuTrigger
                    render={
                      <PillButton aria-label={t(($) => $.create_issue.more_options_aria)}>
                        <MoreHorizontal className="size-3.5" />
                      </PillButton>
                    }
                  />
                </TooltipHint>
                <DropdownMenuContent align="start" className="w-auto">
                  {/* Re-entry points for toolbar fields hidden via
                      Settings → Preferences → Issue creation. Listed in toolbar order; each opens
                      the picker inline (mounting the pill as its anchor). */}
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
                  {!showField.assignee && (
                    <DropdownMenuItem onClick={() => setFieldPickerOpen("assignee")}>
                      <CircleUser className="h-3.5 w-3.5" />
                      {t(($) => $.create_issue.set_assignee)}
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
                  {!parentIssueLocked && (parentIssueId && parentIssue ? (
                    <DropdownMenuItem onClick={() => setParentPickerOpen(true)}>
                      <ArrowUp className="h-3.5 w-3.5" />
                      {t(($) => $.create_issue.parent_with_id, { identifier: parentIssue.identifier })}
                    </DropdownMenuItem>
                  ) : (
                    <DropdownMenuItem onClick={() => setParentPickerOpen(true)}>
                      <ArrowUp className="h-3.5 w-3.5" />
                      {t(($) => $.create_issue.set_parent)}
                    </DropdownMenuItem>
                  ))}
                  <DropdownMenuItem onClick={() => setChildPickerOpen(true)}>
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
                            {Object.prototype.hasOwnProperty.call(
                              propertyValues,
                              property.id,
                            ) && <Check className="ml-auto size-3.5" />}
                          </DropdownMenuItem>
                        ))}
                      </DropdownMenuSubContent>
                    </DropdownMenuSub>
                  )}
                  <DropdownMenuSeparator />
                  {/* Field visibility lives in Settings → Preferences → Issue creation; the modal
                      closes first so the dialog doesn't linger over the
                      settings page. The draft store already holds everything
                      typed, so nothing is lost across the round-trip. */}
                  <DropdownMenuItem
                    render={
                      <AppLink
                        href={`${p.settings()}?tab=preferences&section=issue`}
                        onClick={(e) => {
                          // A modifier click opens Settings in another tab —
                          // the modal (and the draft in it) stays put. Only
                          // an in-place navigation closes it.
                          if (resolveClickIntent(e) !== "push") return;
                          onClose();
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

            {unavailablePropertyRemoved && (
              <p role="alert" className="px-5 pb-3 text-caption text-destructive">
                {t(($) => $.create_issue.unavailable_property_removed)}
              </p>
            )}

            {/* Parent / child pickers — rendered inline so they stack over this
                modal instead of replacing it via useModalStore. */}
            <IssuePickerModal
              open={parentPickerOpen}
              onOpenChange={setParentPickerOpen}
              title={t(($) => $.create_issue.set_parent_picker.title)}
              description={t(($) => $.create_issue.set_parent_picker.description)}
              excludeIds={[
                ...childIssues.map((c) => c.id),
                ...(parentIssueId ? [parentIssueId] : []),
              ]}
              onSelect={(selected) => {
                updateParent(selected.id);
              }}
            />
            <IssuePickerModal
              open={childPickerOpen}
              onOpenChange={setChildPickerOpen}
              title={t(($) => $.create_issue.add_subissue_picker.title)}
              description={t(($) => $.create_issue.add_subissue_picker.description)}
              excludeIds={[
                ...childIssues.map((c) => c.id),
                ...(parentIssueId ? [parentIssueId] : []),
              ]}
              onSelect={(selected) => {
                setChildIssues((prev) =>
                  prev.some((x) => x.id === selected.id) ? prev : [...prev, selected],
                );
              }}
            />

            {/* Footer — same 2x2-grid-on-phones / single-row-from-`sm` shape
                as the agent panel; see the note on AgentCreatePanel's footer
                for why (MUL-6236). Tooltip renders no DOM and
                TooltipContent is portaled, so the Create button stays a direct
                grid child in both branches below. */}
            <VoiceDialogFooter voice={voice}>
              <div className="grid grid-cols-[auto_1fr] items-center gap-x-2 gap-y-2.5 border-t px-4 py-3 shrink-0 sm:flex sm:flex-wrap">
                <div className="flex min-h-7 items-center gap-2 sm:mr-auto">
                  <FileUploadButton
                    multiple
                    onSelect={(file) => descEditorRef.current?.uploadFile(file)}
                  />
                  <VoiceMicButton voice={voice} />
                </div>
                <TooltipHint label={t(($) => $.create_issue.switch_to_agent_tooltip)}>
                  <button
                    type="button"
                    onClick={switchToAgent}
                    disabled={gate.uploading}
                    aria-disabled={gate.uploading || undefined}
                    aria-busy={gate.uploading || undefined}
                    className="relative group flex shrink-0 items-center gap-1.5 justify-self-end text-caption px-2 py-1 rounded-sm text-muted-foreground bg-brand/5 hover:bg-brand/10 hover:text-foreground transition-colors cursor-pointer disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <ArrowLeftRight className="size-3.5 text-brand transition-transform duration-300 group-hover:rotate-180" />
                    {t(($) => $.create_issue.switch_to_agent)}
                    <BorderBeam />
                  </button>
                </TooltipHint>
                <label className="flex shrink-0 items-center gap-1.5 text-caption text-muted-foreground cursor-pointer select-none">
                  <Switch
                    size="sm"
                    checked={keepOpen}
                    onCheckedChange={setKeepOpen}
                  />
                  {t(($) => $.create_issue.create_another)}
                </label>
                {submitState === "missing_title" ? (
                  <Tooltip>
                    {/* No `<span>` wrapper needed now: aria-disabled leaves the
                        button focusable and hoverable, so it can anchor its own
                        tooltip. */}
                    <TooltipTrigger render={createButton} />
                    <TooltipContent side="top">{t(($) => $.create_issue.title_required)}</TooltipContent>
                  </Tooltip>
                ) : (
                  createButton
                )}
              </div>
            </VoiceDialogFooter>
    </>
  );
}

/** className for DialogContent in manual mode — depends on isExpanded.
 *  Exported so the shell (which now owns the DialogContent) can apply the same
 *  visual treatment without duplicating it. */
export function manualDialogContentClass(isExpanded: boolean) {
  return cn(
    "p-0 gap-0 flex flex-col overflow-hidden",
    "!top-1/2 !left-1/2 !-translate-x-1/2",
    "[interpolate-size:allow-keywords] [transition-property:width,max-width,height] [transition-duration:200ms] [transition-timing-function:cubic-bezier(0.23,1,0.32,1)] motion-reduce:[transition-duration:0ms]",
    // Phone gutter — see the matching note in create-issue-dialog.tsx: the
    // `!important` widths below also override DialogContent's
    // `max-w-[calc(100%-2rem)]`, leaving the card edge to edge on a phone
    // (MUL-6236). `!h-96` stays a hard height; it already fits the shortest
    // phone we support.
    "!w-full !max-w-[calc(100%-1.5rem)]",
    isExpanded
      ? "!h-5/6 !-translate-y-1/2 sm:!max-w-4xl"
      : "!h-96 !-translate-y-1/2 sm:!max-w-2xl",
  );
}

// Thin Dialog-wrapping export — registry mounts the panel directly under the
// shell's shared Dialog, but a few legacy callers (and the test suite) still
// import this module's modal version. Equivalent runtime behavior to the
// pre-refactor component when used standalone.
import { Dialog as DialogRoot } from "@multica/ui/components/ui/dialog";
import { useDialogReturnFocus } from "../common/use-dialog-return-focus";
export function CreateIssueModal(props: {
  onClose: () => void;
  data?: Record<string, unknown> | null;
}) {
  const [isExpanded, setIsExpanded] = useState(false);
  const finalFocus = useDialogReturnFocus(true);
  return (
    <DialogRoot open onOpenChange={(v) => { if (!v) props.onClose(); }}>
      <DialogContent
        finalFocus={finalFocus}
        showCloseButton={false}
        className={manualDialogContentClass(isExpanded)}
      >
        <ManualCreatePanel
          {...props}
          isExpanded={isExpanded}
          setIsExpanded={setIsExpanded}
        />
      </DialogContent>
    </DialogRoot>
  );
}
