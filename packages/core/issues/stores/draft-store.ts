import { create } from "zustand";
import { createJSONStorage, persist } from "zustand/middleware";
import type {
  IssueStatus,
  IssuePriority,
  IssueAssigneeType,
  IssuePropertyValues,
} from "../../types";
import { createWorkspaceAwareStorage, registerForWorkspaceRehydration } from "../../platform/workspace-storage";
import { defaultStorage } from "../../platform/storage";
import { registerDraftCleanup } from "../../drafts/cleanup-registry";
import { normalizeStoredUploads, type DraftUpload } from "../../drafts/draft-upload";

// Unified Issue-Create draft (MUL-11737). Replaces the prior dual-slot
// (`manual` / `agent` / `shared` / `activeMode`) shape now that issue creation
// is one unified dialog. Persisted pre-upgrade drafts of either shape (flat
// pre-MUL-5181 or nested MUL-5181) migrate cleanly on rehydrate without losing
// typed text, assignee selections, or uploaded attachments.

export interface IssueCreateDraft {
  parentIssueId?: string;
  stage?: number | null;
  childIssues?: { id: string; identifier: string }[];
  title: string;
  description: string;
  status: IssueStatus;
  priority: IssuePriority;
  startDate: string | null;
  dueDate: string | null;
  assigneeType?: IssueAssigneeType;
  assigneeId?: string;
  /** The assignee last picked by hand in this draft, not yet counted toward
   *  the picker's local ranking. A create submitting this same assignee counts
   *  it once; a prefilled or remembered assignee never matches it. */
  assigneePick?: { type: IssueAssigneeType; id: string };
  projectId?: string;
  /** True when the user explicitly cleared the project, so a default-project
   *  preference must not refill it when the draft is reopened. */
  projectCleared?: boolean;
  labelIds: string[];
  propertyValues: IssuePropertyValues;
  /** Coordinator-owned uploads for the description editor (MUL-5181 L2): a
   *  placeholder written at pick time survives dialog close, and one still
   *  `uploading` at load time is dropped on rehydrate. */
  attachments: DraftUpload[];
}

const emptyDraft = (): IssueCreateDraft => ({
  title: "",
  description: "",
  status: "todo",
  priority: "none",
  startDate: null,
  dueDate: null,
  assigneeType: undefined,
  assigneeId: undefined,
  assigneePick: undefined,
  projectId: undefined,
  projectCleared: undefined,
  labelIds: [],
  propertyValues: {},
  attachments: [],
});

interface IssueDraftStore {
  /** In-memory only. A tab can unmount and remount while a create is pending. */
  tabSubmitting?: boolean;
  tabBatch?: number;
  draft: IssueCreateDraft;
  /** In-memory only. While present, writes target an isolated create session
   *  (comment sub-issue or failed quick-create recovery) and persistence
   *  continues to serialize this ordinary backup, so a reload cannot leak the
   *  isolated draft into normal create. */
  isolatedDraftBackup?: IssueCreateDraft;
  /** In-memory only. Snapshot of the draft a successful "Create another"
   *  create reset into the next issue of the batch. Compared by value so an
   *  untouched continuation (which only inherits the submitted status, project and
   *  assignee) is not treated as recoverable user edits, while any field the
   *  user actually changed is. */
  batchContinuationBaseline?: IssueCreateDraft;
  /** Last assignee submitted in a create session. Persisted across drafts so
   *  the dialog prefills the user's most recent choice. */
  lastAssigneeType?: IssueAssigneeType;
  lastAssigneeId?: string;
  setDraft: (patch: Partial<IssueCreateDraft>) => void;
  beginBatchContinuation: () => void;
  endBatchContinuation: () => void;
  clearDraft: () => void;
  beginIsolatedDraft: () => void;
  endIsolatedDraft: () => void;
  setLastAssignee: (type?: IssueAssigneeType, id?: string) => void;
  hasDraft: () => boolean;
}

function isNestedDualSlotDraft(d: Record<string, unknown>): boolean {
  return "manual" in d || "shared" in d || "agent" in d;
}

function migrateDraft(raw: unknown): IssueCreateDraft {
  const d = (raw && typeof raw === "object" ? raw : {}) as Record<string, unknown>;

  if (isNestedDualSlotDraft(d)) {
    const shared = (d.shared && typeof d.shared === "object" ? d.shared : {}) as Record<string, unknown>;
    const manual = (d.manual && typeof d.manual === "object" ? d.manual : {}) as Record<string, unknown>;
    const agent = (d.agent && typeof d.agent === "object" ? d.agent : {}) as Record<string, unknown>;
    const manualTitle = typeof manual.title === "string" ? manual.title : "";
    const manualDesc = typeof manual.description === "string" ? manual.description : "";
    const agentPrompt = typeof agent.prompt === "string" ? agent.prompt : "";

    const hasManualTitle = manualTitle.trim() !== "";
    const hasManualDesc = manualDesc.trim() !== "";
    const hasAgentPrompt = agentPrompt.trim() !== "";

    const activeMode =
      d.activeMode === "agent"
        ? "agent"
        : d.activeMode === "manual"
          ? "manual"
          : !hasManualTitle && !hasManualDesc && hasAgentPrompt
            ? "agent"
            : "manual";

    let title: string;
    let description: string;
    if (!hasAgentPrompt) {
      title = manualTitle;
      description = manualDesc;
    } else if (!hasManualTitle && !hasManualDesc) {
      title = "";
      description = agentPrompt;
    } else if (activeMode === "agent") {
      // User last edited agent mode: prioritize agent.prompt, and keep any
      // unique manual title/description (including attachment links) not
      // already carried into agent.prompt so nothing is silently dropped.
      title = hasManualTitle && !agentPrompt.includes(manualTitle.trim()) ? manualTitle : "";
      const uniqueManualDesc =
        hasManualDesc && !agentPrompt.includes(manualDesc.trim()) ? manualDesc : "";
      description = uniqueManualDesc ? `${agentPrompt}\n\n---\n\n${uniqueManualDesc}` : agentPrompt;
    } else {
      // User last edited manual mode: prioritize manual fields, and append any
      // unique agent.prompt not already represented in manual (skipping the
      // auto-concatenation created when switching Manual -> Agent).
      title = manualTitle;
      const combinedManual = [manualTitle.trim(), manualDesc.trim()].filter(Boolean).join("\n\n");
      const trimmedAgent = agentPrompt.trim();
      const agentAlreadyCovered =
        trimmedAgent === combinedManual ||
        (hasManualDesc && manualDesc.includes(trimmedAgent)) ||
        (hasManualTitle && manualTitle.includes(trimmedAgent));
      description = agentAlreadyCovered
        ? manualDesc
        : hasManualDesc
          ? `${manualDesc}\n\n---\n\n${agentPrompt}`
          : agentPrompt;
    }

    const manualAssigneeType = manual.assigneeType as IssueAssigneeType | undefined;
    const manualAssigneeId = manual.assigneeId as string | undefined;
    const agentActorType = agent.actorType as IssueAssigneeType | undefined;
    const agentActorId = agent.actorId as string | undefined;

    const hasValidManualAssignee =
      (manualAssigneeType === "member" ||
        manualAssigneeType === "agent" ||
        manualAssigneeType === "squad") &&
      typeof manualAssigneeId === "string" &&
      manualAssigneeId !== "";
    const hasValidAgentActor =
      (agentActorType === "agent" || agentActorType === "squad") &&
      typeof agentActorId === "string" &&
      agentActorId !== "";

    // Strictly respect the last active mode's assignee: clearing the assignee
    // in manual mode must stay unassigned instead of backfilling a stale actor
    // from the agent slot (which could unexpectedly start an agent/squad run).
    const assigneeType =
      activeMode === "agent"
        ? hasValidAgentActor
          ? agentActorType
          : undefined
        : hasValidManualAssignee
          ? manualAssigneeType
          : undefined;
    const assigneeId =
      activeMode === "agent"
        ? hasValidAgentActor
          ? agentActorId
          : undefined
        : hasValidManualAssignee
          ? manualAssigneeId
          : undefined;

    const rawPick = manual.assigneePick as IssueCreateDraft["assigneePick"];
    const assigneePick =
      rawPick && rawPick.type === assigneeType && rawPick.id === assigneeId
        ? rawPick
        : undefined;

    return {
      ...emptyDraft(),
      title,
      description,
      status: (manual.status as IssueStatus) ?? "todo",
      priority: (shared.priority as IssuePriority) ?? "none",
      startDate: (manual.startDate as string | null) ?? null,
      dueDate: (shared.dueDate as string | null) ?? null,
      assigneeType,
      assigneeId,
      assigneePick,
      projectId: shared.projectId as string | undefined,
      projectCleared: false,
      labelIds: Array.isArray(manual.labelIds) ? (manual.labelIds as string[]) : [],
      propertyValues:
        manual.propertyValues && typeof manual.propertyValues === "object"
          ? (manual.propertyValues as IssuePropertyValues)
          : {},
      attachments: normalizeStoredUploads(shared.attachments),
    };
  }

  return {
    ...emptyDraft(),
    parentIssueId: typeof d.parentIssueId === "string" ? d.parentIssueId : undefined,
    stage: typeof d.stage === "number" ? d.stage : undefined,
    childIssues: Array.isArray(d.childIssues)
      ? d.childIssues.filter((c) => typeof c?.id === "string" && typeof c?.identifier === "string")
      : undefined,
    title: typeof d.title === "string" ? d.title : "",
    description: typeof d.description === "string" ? d.description : "",
    status: (d.status as IssueStatus) ?? "todo",
    priority: (d.priority as IssuePriority) ?? "none",
    startDate: (d.startDate as string | null) ?? null,
    dueDate: (d.dueDate as string | null) ?? null,
    assigneeType: d.assigneeType as IssueAssigneeType | undefined,
    assigneeId: d.assigneeId as string | undefined,
    assigneePick: d.assigneePick as IssueCreateDraft["assigneePick"],
    projectId: d.projectId as string | undefined,
    projectCleared: d.projectCleared === true,
    labelIds: Array.isArray(d.labelIds) ? (d.labelIds as string[]) : [],
    propertyValues:
      d.propertyValues && typeof d.propertyValues === "object"
        ? (d.propertyValues as IssuePropertyValues)
        : {},
    attachments: normalizeStoredUploads(d.attachments),
  };
}

function hasDraftContent(draft: IssueCreateDraft): boolean {
  return !!(
    draft.title ||
    draft.description ||
    Object.keys(draft.propertyValues).length > 0 ||
    // Recoverable uploads only; failed/interrupted remnants do not pin a draft.
    draft.attachments.some((u) => u.status === "uploaded" || u.status === "uploading")
  );
}

function draftValuesEqual(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  if (Array.isArray(a) || Array.isArray(b)) {
    return (
      Array.isArray(a) &&
      Array.isArray(b) &&
      a.length === b.length &&
      a.every((item, i) => draftValuesEqual(item, b[i]))
    );
  }
  const left = a as Record<string, unknown>;
  const right = b as Record<string, unknown>;
  for (const key of new Set([...Object.keys(left), ...Object.keys(right)])) {
    if (!draftValuesEqual(left[key], right[key])) return false;
  }
  return true;
}

function outsideBatch(draft: IssueCreateDraft, baseline?: IssueCreateDraft): IssueCreateDraft {
  return baseline && draftValuesEqual(draft, baseline)
    ? { ...draft, status: "todo", projectId: undefined, projectCleared: undefined }
    : draft;
}

function hasRecoverableIntent(
  draft: IssueCreateDraft,
  batchContinuationBaseline?: IssueCreateDraft,
): boolean {
  return (
    hasDraftContent(draft) ||
    (batchContinuationBaseline !== undefined &&
      !draftValuesEqual(draft, batchContinuationBaseline))
  );
}

// Desktop tabs own their storage key across workspace switches. The dialog
// alone follows the active workspace and its rehydration lifecycle.
export function createIssueDraftStore(key?: string, storage = defaultStorage) {
  return create<IssueDraftStore>()(
    persist(
      (set, get) => ({
        draft: emptyDraft(),
        lastAssigneeType: undefined,
        lastAssigneeId: undefined,
        setDraft: (patch) =>
          set((s) => ({ draft: { ...s.draft, ...patch } })),
        beginBatchContinuation: () =>
          set((s) => ({ batchContinuationBaseline: s.draft })),
        endBatchContinuation: () =>
          set((s) => {
            const baseline = s.batchContinuationBaseline;
            if (!baseline) return s;
            return {
              draft: outsideBatch(s.draft, baseline),
              batchContinuationBaseline: undefined,
            };
          }),
        clearDraft: () =>
          set((s) => ({
            draft: {
              ...emptyDraft(),
              assigneeType: s.lastAssigneeType,
              assigneeId: s.lastAssigneeId,
            },
            batchContinuationBaseline: undefined,
          })),
        beginIsolatedDraft: () =>
          set((s) => {
            if (s.isolatedDraftBackup) return s;
            return {
              isolatedDraftBackup: s.draft,
              batchContinuationBaseline: undefined,
              draft: {
                ...emptyDraft(),
                assigneeType: s.lastAssigneeType,
                assigneeId: s.lastAssigneeId,
              },
            };
          }),
        endIsolatedDraft: () =>
          set((s) =>
            s.isolatedDraftBackup
              ? {
                  draft: s.isolatedDraftBackup,
                  isolatedDraftBackup: undefined,
                  batchContinuationBaseline: undefined,
                }
              : s,
          ),
        setLastAssignee: (type, id) =>
          set({ lastAssigneeType: type, lastAssigneeId: id }),
        hasDraft: () => {
          const { draft, batchContinuationBaseline } = get();
          return hasRecoverableIntent(draft, batchContinuationBaseline);
        },
      }),
      {
        name: key ?? "multica_issue_draft",
        storage: createJSONStorage(() => key ? storage : createWorkspaceAwareStorage(defaultStorage)),
        partialize: (state) => ({
          draft: state.isolatedDraftBackup ?? outsideBatch(state.draft, state.batchContinuationBaseline),
          lastAssigneeType: state.lastAssigneeType,
          lastAssigneeId: state.lastAssigneeId,
        }),
        merge: (persistedState, currentState) => {
          const persisted = (persistedState ?? {}) as Partial<IssueDraftStore> & {
            draft?: unknown;
          };
          return {
            ...currentState,
            lastAssigneeType: persisted.lastAssigneeType,
            lastAssigneeId: persisted.lastAssigneeId,
            draft: migrateDraft(persisted.draft),
            batchContinuationBaseline: undefined,
          };
        },
      },
    ),
  );
}

export const useIssueDraftStore = createIssueDraftStore();

registerForWorkspaceRehydration(() => useIssueDraftStore.persist.rehydrate());

registerDraftCleanup({
  storageKey: "multica_issue_draft",
  workspaceScoped: true,
  resetInMemory: () =>
    useIssueDraftStore.setState({
      draft: emptyDraft(),
      lastAssigneeType: undefined,
      lastAssigneeId: undefined,
      isolatedDraftBackup: undefined,
      batchContinuationBaseline: undefined,
    }),
});
