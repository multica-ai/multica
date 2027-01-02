import {
  cloneElement,
  forwardRef,
  useImperativeHandle,
  useRef,
  useState,
  type ReactElement,
  type ReactNode,
} from "react";
import { describe, it, expect, vi, beforeEach, onTestFinished } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { projectKeys, recentProjectIds } from "@multica/core/projects";
import { useModalStore } from "@multica/core/modals";
import { configStore } from "@multica/core/config";
import type { Issue } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enModals from "../locales/en/modals.json";
import enEditor from "../locales/en/editor.json";
import enIssues from "../locales/en/issues.json";
import enBilling from "../locales/en/billing.json";

const TEST_RESOURCES = {
  // `editor` carries the shared upload-gate copy ("Uploading...").
  en: { common: enCommon, modals: enModals, editor: enEditor, issues: enIssues, billing: enBilling },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

const mockParentIssue = vi.hoisted(() => ({ value: null as Issue | Promise<Issue> | null }));
const mockPush = vi.hoisted(() => vi.fn());
const mockCreateIssue = vi.hoisted(() => vi.fn());
const mockUpdateIssue = vi.hoisted(() => vi.fn());
const mockRecordAssigneePick = vi.hoisted(() => vi.fn());
type VoiceOptions = { insert: (text: string) => boolean; submit?: () => void };
const voiceOptions = vi.hoisted(() => ({ last: null as VoiceOptions | null }));
const contentEditorRenders = vi.hoisted(() => ({ count: 0 }));

// Voice input has its own tests; here only its wiring to the editor matters.
vi.mock("../voice", () => ({
  useComposerVoice: (options: VoiceOptions) => {
    voiceOptions.last = options;
    return { rootRef: () => {}, onFocusCapture: () => {} };
  },
  VoiceDialogFooter: ({ children }: { children: ReactNode }) => children,
  VoiceMicButton: () => null,
}));
const mockCreateCommentSubIssue = vi.hoisted(() => vi.fn());
const mockAttachLabel = vi.hoisted(() => vi.fn());
const mockListProperties = vi.hoisted(() => vi.fn());
const mockListProjects = vi.hoisted(() => vi.fn());
const mockSetIssueProperty = vi.hoisted(() => vi.fn());
const mockSetDraft = vi.hoisted(() => vi.fn());
const mockBeginBatchContinuation = vi.hoisted(() => vi.fn());
const mockClearDraft = vi.hoisted(() => vi.fn());
const mockEndBatchContinuation = vi.hoisted(() => vi.fn());
const mockSetLastAssignee = vi.hoisted(() => vi.fn());
const mockSetKeepOpen = vi.hoisted(() => vi.fn());
const mockToastDismiss = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockToastWarning = vi.hoisted(() => vi.fn());
// Uploads flow through the module-level coordinator, which calls
// `api.uploadFile(file, ctx, signal)` (MUL-5181 L2). Tests drive uploads by
// mocking that call; it resolves a plain server Attachment row.
const mockApiUploadFile = vi.hoisted(() => vi.fn());
const mockStartWorkspaceTrial = vi.hoisted(() => vi.fn());

const sourceContextPanelData = () => ({
  anchor_comment_id: "comment-source",
  source_context_preview: {
    source_issue: {
      id: "issue-source",
      identifier: "MUL-9",
      number: 9,
      title: "Source",
      description: "Historical body",
      created_at: "2026-08-20T00:00:00Z",
      updated_at: "2026-08-21T00:00:00Z",
      revision: 1,
      attachments: [],
    },
    comment_thread: [{
      id: "comment-source",
      parent_id: null,
      type: "comment",
      content: "Historical comment",
      author: { type: "member", id: "user-1", name: "Alice" },
      created_at: "2026-08-21T00:00:00Z",
      updated_at: "2026-08-21T00:00:00Z",
      revision: 1,
      attachments: [],
    }],
    anchor_comment_id: "comment-source",
    capture_token: "sha256:preview-token",
    limits: {
      comment_count: 1,
      text_bytes: 100,
      attachment_count: 0,
      attachment_bytes: 0,
    },
  },
});

type DraftAttachment = {
  id: string;
  workspace_id: string;
  issue_id: string | null;
  comment_id: string | null;
  chat_session_id: string | null;
  chat_message_id: string | null;
  uploader_type: string;
  uploader_id: string;
  filename: string;
  url: string;
  download_url: string;
  markdown_url: string;
  content_type: string;
  size_bytes: number;
  created_at: string;
};

// Coordinator-owned upload entry persisted in the shared pool (MUL-5181 L2).
type DraftUploadEntry = {
  clientUploadId: string;
  status: "uploading" | "uploaded" | "failed" | "interrupted";
  filename: string;
  size: number;
  contentType?: string;
  attachment?: DraftAttachment;
  error?: string;
};

const emptyIssueDraft = () => ({
  title: "",
  description: "",
  status: "todo" as string,
  priority: "none" as "none" | "low" | "medium" | "high" | "urgent",
  startDate: null as string | null,
  dueDate: null as string | null,
  assigneeType: undefined as "agent" | "squad" | "member" | undefined,
  assigneeId: undefined as string | undefined,
  assigneePick: undefined as { type: "agent" | "squad" | "member"; id: string } | undefined,
  projectId: undefined as string | undefined,
  projectCleared: undefined as boolean | undefined,
  labelIds: [] as string[],
  propertyValues: {} as Record<string, string | number | boolean | string[]>,
  attachments: [] as DraftUploadEntry[],
});

const mockDraftStore = {
  draft: emptyIssueDraft(),
  lastAssigneeType: undefined as "agent" | "squad" | "member" | undefined,
  lastAssigneeId: undefined as string | undefined,
  // The keep-open reset's snapshot. Mirrors the store: the batch reset records
  // the draft it produced, so a later change is a user edit while an untouched
  // continuation is still "no draft" (see draft-store.test.ts for the
  // predicate's own coverage).
  batchContinuationBaseline: undefined as ReturnType<typeof emptyIssueDraft> | undefined,
  setDraft: mockSetDraft,
  beginBatchContinuation: mockBeginBatchContinuation,
  endBatchContinuation: mockEndBatchContinuation,
  clearDraft: mockClearDraft,
  setLastAssignee: mockSetLastAssignee,
  hasDraft: () => !!(
    mockDraftStore.draft.title ||
    mockDraftStore.draft.description ||
    Object.keys(mockDraftStore.draft.propertyValues).length > 0 ||
    mockDraftStore.draft.attachments.some((upload) =>
      upload.status === "uploaded" || upload.status === "uploading") ||
    // Every setter below rebuilds `draft`, so a changed reference means the
    // continuation was edited.
    (mockDraftStore.batchContinuationBaseline !== undefined &&
      mockDraftStore.draft !== mockDraftStore.batchContinuationBaseline)
  ),
};

const mockQuickCreateStore = {
  keepOpen: false,
  setKeepOpen: mockSetKeepOpen,
};

type IssueCreateField =
  | "status"
  | "priority"
  | "labels"
  | "project"
  | "due_date"
  | "start_date";

const DEFAULT_ISSUE_CREATE_FIELDS: IssueCreateField[] = [
  "status",
  "priority",
  "labels",
  "project",
];

const mockCreateSettingsStore = {
  issueCreateFields: DEFAULT_ISSUE_CREATE_FIELDS as IssueCreateField[],
  defaultProjectByUser: {} as Record<string, string>,
};

// The real handle mints an id when it inserts the placeholder and hands it to
// the uploader, which adopts it as the draft `clientUploadId`. Mocks must do
// the same or the two records drift apart only in tests.
let mockUploadIdSeq = 0;

// Mocked at the context module rather than the barrel so <AppLink> stays the
// real component and its click contract is what the test exercises.
vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: mockPush }),
  useOptionalNavigation: () => ({ push: mockPush }),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
    useCurrentWorkspace: () => ({ id: "ws-test", slug: "ws-test", name: "Test Workspace" }),
    useWorkspaceSlug: () => "ws-test",
    useWorkspacePaths: () => ({
      issueDetail: (id: string) => `/ws-test/issues/${id}`,
      settings: () => "/ws-test/settings",
    }),
  };
});

vi.mock("@multica/core/auth", () => {
  const useAuthStore = (select: (state: { user: { id: string } }) => unknown) =>
    select({ user: { id: "user-1" } });
  useAuthStore.getState = () => ({ user: { id: "user-1" } });
  return { useAuthStore };
});

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-test",
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (wsId: string, id: string) => ({
    queryKey: ["issues", wsId, "detail", id],
    queryFn: () => Promise.resolve(mockParentIssue.value),
  }),
  childIssuesOptions: (wsId: string, id: string) => ({
    queryKey: ["issues", wsId, "children", id],
    queryFn: () => Promise.resolve([]),
  }),
}));

// CreateRunHint's pre-trigger preview + actor-name lookup are exercised in
// their own suites; here we only need the create form to render without query
// infra, so stub them to the inert "no run will start" state.
vi.mock("../issues/hooks/use-issue-trigger-preview", () => ({
  useIssueTriggerPreview: () => ({
    triggers: [],
    totalCount: 0,
    isLoading: false,
  }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Agent" }),
}));

// CreateRunHint now renders an ActorAvatar for agent/squad assignees. This
// suite is about the create form, not the avatar (whose own workspace/presence/
// navigation hook tree is exercised elsewhere), so stub it inert.
vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("@multica/core/issues/stores/draft-store", () => ({
  useIssueDraftStore: Object.assign(
    (selector?: (state: typeof mockDraftStore) => unknown) =>
      (selector ? selector(mockDraftStore) : mockDraftStore),
    { getState: () => mockDraftStore },
  ),
}));

vi.mock("@multica/core/issues/stores/quick-create-store", () => ({
  useQuickCreateStore: (selector?: (state: typeof mockQuickCreateStore) => unknown) =>
    (selector ? selector(mockQuickCreateStore) : mockQuickCreateStore),
}));

vi.mock("@multica/core/issues/stores/issue-create-settings-store", () => ({
  selectDefaultProjectId: (userId?: string | null) =>
    (state: typeof mockCreateSettingsStore) =>
      userId ? state.defaultProjectByUser[userId] : undefined,
  useIssueCreateSettingsStore: (
    selector?: (state: typeof mockCreateSettingsStore) => unknown,
  ) => (selector ? selector(mockCreateSettingsStore) : mockCreateSettingsStore),
}));

vi.mock("@multica/core/issues/mutations", () => ({
  useCreateIssue: () => ({ mutateAsync: mockCreateIssue }),
  useCreateCommentSubIssue: () => ({
    mutateAsync: ({ anchorCommentId, data }: {
      anchorCommentId: string;
      data: unknown;
    }) => mockCreateCommentSubIssue(anchorCommentId, data),
  }),
  useUpdateIssue: () => ({ mutate: mockUpdateIssue, mutateAsync: mockUpdateIssue }),
}));

vi.mock("@multica/core/labels", () => ({
  useAttachLabelToIssue: () => ({ mutateAsync: mockAttachLabel }),
}));

vi.mock("@multica/core/properties", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/properties")>();
  return {
    ...actual,
    useSetIssueProperty: () => ({
      mutateAsync: ({ issueId, propertyId, value }: {
        issueId: string;
        propertyId: string;
        value: string | number | boolean | string[];
      }) => mockSetIssueProperty(issueId, propertyId, value),
    }),
  };
});


// Hoisted ApiError class so both the vi.mock factory and the tests below
// can construct/instanceof-check the same identity. vi.mock is hoisted, so
// a normal `class` declaration above it would still be in the TDZ at mock
// evaluation time.
const { ApiError } = vi.hoisted(() => {
  class ApiErrorImpl extends Error {
    readonly status: number;
    readonly statusText: string;
    readonly body?: unknown;
    constructor(message: string, status: number, statusText: string, body?: unknown) {
      super(message);
      this.name = "ApiError";
      this.status = status;
      this.statusText = statusText;
      this.body = body;
    }
  }
  return { ApiError: ApiErrorImpl };
});

vi.mock("@multica/core/api", async () => {
  // Pull real `parseWithFallback` + `DuplicateIssueErrorBodySchema` from the
  // schema modules so the drift-fallback branch in create-issue.tsx runs the
  // actual validation logic (not a stub). Only `ApiError` is local — the
  // component imports it from this module and the cross-realm `instanceof`
  // check requires a single class identity.
  const { parseWithFallback } = await vi.importActual<typeof import("@multica/core/api/schema")>(
    "@multica/core/api/schema",
  );
  const { DuplicateIssueErrorBodySchema } = await vi.importActual<
    typeof import("@multica/core/api/schemas")
  >("@multica/core/api/schemas");
  return {
    api: {
      createCommentSubIssue: mockCreateCommentSubIssue,
      listProperties: mockListProperties,
      listProjects: mockListProjects,
      setIssueProperty: mockSetIssueProperty,
      uploadFile: mockApiUploadFile,
      startWorkspaceTrial: mockStartWorkspaceTrial,
    },
    ApiError,
    parseWithFallback,
    DuplicateIssueErrorBodySchema,
  };
});

vi.mock("../editor", async () => {
  // Real submit gate (pure React) driven by the mock editor's
  // `hasActiveUploads` / `onUploadingChange`.
  const uploadGate = await vi.importActual<typeof import("../editor/use-upload-gate")>(
    "../editor/use-upload-gate",
  );
  const composer = await vi.importActual<typeof import("../editor/use-composer-submit")>(
    "../editor/use-composer-submit",
  );
  const ContentEditor = forwardRef(({ defaultValue, onUpdate, onSubmit, onUploadFile, onUploadingChange, placeholder, attachments }: any, ref: any) => {
    contentEditorRenders.count += 1;
    const valueRef = useRef(defaultValue || "");
    const [value, setValue] = useState(defaultValue || "");
    const textareaRef = useRef<HTMLTextAreaElement>(null);
    // Mirrors the real editor's `uploading` node attrs: the placeholder is in
    // the doc from before the await until the upload settles, and the host
    // hears about it through onUploadingChange.
    const inFlightRef = useRef(0);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
      focus: () => textareaRef.current?.focus(),
      clearContent: () => {
        valueRef.current = "";
        setValue("");
      },
      uploadFile: async (file: File) => {
        inFlightRef.current += 1;
        if (inFlightRef.current === 1) onUploadingChange?.(true);
        try {
          return await onUploadFile?.(file, `mock-upload-${++mockUploadIdSeq}`);
        } finally {
          inFlightRef.current -= 1;
          if (inFlightRef.current === 0) onUploadingChange?.(false);
        }
      },
      insertText: (text: string) => {
        valueRef.current += text;
        setValue(valueRef.current);
        onUpdate?.(valueRef.current);
        return true;
      },
      hasActiveUploads: () => inFlightRef.current > 0,
      // Placeholder rebuild contract: the real handle draws a card for an
      // upload the document is not showing and reports whether it landed.
      // Mocks track ids only — no document to draw into.
      insertUploadPlaceholder: () => true,
      settleUploadPlaceholder: () => false,
    }));
    return (
      <>
        <textarea
          ref={textareaRef}
          value={value}
          placeholder={placeholder}
          data-attachments-count={attachments?.length ?? 0}
          onChange={(e) => {
            valueRef.current = e.target.value;
            setValue(e.target.value);
            onUpdate?.(e.target.value);
          }}
          // Stands in for createSubmitShortcutExtension with the default
          // `send` binding (Mod+Enter). Plain Enter stays a newline.
          onKeyDown={(e) => {
            if ((e.metaKey || e.ctrlKey) && e.key === "Enter") onSubmit?.();
          }}
        />
      </>
    );
  });
  ContentEditor.displayName = "ContentEditor";

  // Mirrors the real split: plain Enter is the keymap's `onSubmit` path, the
  // configured `send` chord (default Mod+Enter) is `onSubmitShortcut`. The
  // real component never routes plain Enter to onSubmitShortcut.
  const TitleEditor = forwardRef(
    ({ defaultValue, placeholder, onChange, onSubmit, onSubmitShortcut }: any, ref: any) => {
      const [value, setValue] = useState(defaultValue || "");
      const inputRef = useRef<HTMLInputElement>(null);
      useImperativeHandle(ref, () => ({
        getText: () => value,
        focus: () => inputRef.current?.focus(),
        focusAtCoords: () => inputRef.current?.focus(),
      }));
      return (
        <input
          ref={inputRef}
          value={value}
          placeholder={placeholder}
          onChange={(e) => {
            setValue(e.target.value);
            onChange?.(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key !== "Enter") return;
            if (e.metaKey || e.ctrlKey) onSubmitShortcut?.();
            else onSubmit?.();
          }}
        />
      );
    },
  );
  TitleEditor.displayName = "TitleEditor";

  return {
    ...uploadGate,
    ...composer,
    useFileDropZone: () => ({ isDragOver: false, dropZoneProps: {} }),
    FileDropOverlay: () => null,
    ContentEditor,
    TitleEditor,
  };
});

vi.mock("../issues/components", () => ({
  StatusIcon: ({ status }: { status: string }) => <span data-testid="status-icon">{status}</span>,
  StatusPicker: () => <div data-testid="status-picker" />,
  // Surface onUpdate so tests can drive a field-only edit (priority is not
  // part of the draft's recoverable content).
  PriorityPicker: ({ onUpdate }: { onUpdate: (u: { priority: string }) => void }) => (
    <div data-testid="priority-picker" onClick={() => onUpdate({ priority: "high" })} />
  ),
  StagePicker: () => <div data-testid="stage-picker" />,
  // Surface open/onOpenChange so tests can assert progressive-disclosure
  // behavior (mounted only when the user has opted in or has a value).
  StartDatePicker: ({ open, onOpenChange }: { open?: boolean; onOpenChange?: (v: boolean) => void }) => (
    <div
      data-testid="start-date-picker"
      data-open={open ? "true" : "false"}
      onClick={() => onOpenChange?.(false)}
    />
  ),
  // Due date now shares the start-date overflow pattern, so surface
  // open/onOpenChange to assert it too.
  DueDatePicker: ({ open, onOpenChange }: { open?: boolean; onOpenChange?: (v: boolean) => void }) => (
    <div
      data-testid="due-date-picker"
      data-open={open ? "true" : "false"}
      onClick={() => onOpenChange?.(false)}
    />
  ),
  // Labels can now be hidden via Settings → Preferences → Issue creation and revealed from the
  // overflow, so surface open/onOpenChange like the date pickers.
  LabelPicker: ({ open, onOpenChange }: { open?: boolean; onOpenChange?: (v: boolean) => void }) => (
    <div
      data-testid="label-picker"
      data-open={open ? "true" : "false"}
      onClick={() => onOpenChange?.(false)}
    />
  ),
}));

vi.mock("../issues/components/pickers/assignee-picker", () => ({
  useRecordAssigneePick: () => mockRecordAssigneePick,
}));

// QuickAssigneeBar has its own dedicated suite (quick-assignee-bar.test.tsx);
// here we surface buttons to drive manual picks and clearing.
vi.mock("./quick-assignee-bar", () => ({
  QuickAssigneeBar: ({
    assigneeType,
    assigneeId,
    onChange,
  }: {
    assigneeType?: "member" | "agent" | "squad";
    assigneeId?: string;
    onChange: (type?: "member" | "agent" | "squad", id?: string) => void;
  }) => (
    <div
      data-testid="quick-assignee-bar"
      data-assignee-type={assigneeType ?? "none"}
      data-assignee-id={assigneeId ?? "none"}
    >
      <button type="button" onClick={() => onChange("member", "alice")}>pick alice</button>
      <button type="button" onClick={() => onChange("agent", "bot")}>pick bot</button>
      <button type="button" onClick={() => onChange(undefined, undefined)}>clear assignee</button>
    </div>
  ),
}));

vi.mock("../issues/components/pickers/custom-property-picker", () => ({
  CustomPropertyValueInput: ({ property, onChange, open }: any) => (
    <button
      type="button"
      aria-label={`Edit ${property.name}`}
      data-open={open ? "true" : "false"}
      onClick={() => onChange("option-enterprise")}
    >
      {property.name}
    </button>
  ),
  CustomPropertyValueDisplay: ({ value }: any) => <span>{String(value)}</span>,
}));

vi.mock("../projects/components/project-picker", () => ({
  ProjectPicker: ({ projectId, onUpdate, recordPicks }: any) => (
    <>
      <button
        type="button"
        data-testid="project-picker"
        data-record-picks={recordPicks}
        data-project-id={projectId ?? "none"}
        onClick={() => onUpdate({ project_id: "proj-1" })}
      >
        Project {projectId ?? "none"}
      </button>
      <button
        type="button"
        data-testid="project-picker-clear"
        onClick={() => onUpdate({ project_id: null })}
      >
        Clear project
      </button>
    </>
  ),
}));

vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children }: { children: React.ReactNode }) => <div data-testid="dialog-root">{children}</div>,
  DialogContent: ({ children, className }: { children: React.ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
  DialogTitle: ({ children, className }: { children: React.ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => ({
  DropdownMenu: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  DropdownMenuContent: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  // `render` mirrors Base UI: an item can BE another element (an <AppLink>).
  // The real Item gives that element role="button", which is what the queries
  // below match on.
  DropdownMenuItem: ({
    children,
    onClick,
    render,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
    render?: ReactElement<{ role?: string; children?: ReactNode }>;
  }) =>
    render ? (
      cloneElement(render, { role: "button" }, children)
    ) : (
      <button type="button" onClick={onClick}>{children}</button>
    ),
  DropdownMenuSeparator: () => null,
  DropdownMenuSub: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuSubTrigger: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  DropdownMenuSubContent: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock("./issue-picker-modal", () => ({
  IssuePickerCommand: ({ excludeIds, onSelect, onOpenChange }: {
    excludeIds: string[];
    onSelect: (issue: Pick<Issue, "id" | "identifier" | "priority">) => void;
    onOpenChange: (open: boolean) => void;
  }) => ["TES-1", "TES-2", "TES-3"].filter((id) => !excludeIds.includes(id)).map((id) => (
    <button key={id} onClick={() => {
      onSelect({ id, identifier: id, priority: "none" });
      onOpenChange(false);
    }}>{id}</button>
  )),
}));

vi.mock("@multica/ui/components/ui/tooltip", () => ({
  Tooltip: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipTrigger: ({ render }: { render: React.ReactNode }) => <>{render}</>,
  TooltipContent: ({ children }: { children: React.ReactNode }) => <>{children}</>,
  TooltipProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock("@multica/ui/components/ui/button", () => ({
  Button: ({
    children,
    disabled,
    onClick,
    type = "button",
    ...rest
  }: {
    children: React.ReactNode;
    disabled?: boolean;
    onClick?: () => void;
    type?: "button" | "submit" | "reset";
    // The real Button spreads the rest onto the element; forwarding them keeps
    // accessibility props (aria-busy / aria-disabled) assertable here.
    [key: string]: unknown;
  }) => (
    <button type={type} disabled={disabled} onClick={onClick} {...rest}>
      {children}
    </button>
  ),
}));

vi.mock("@multica/ui/components/ui/switch", () => ({
  Switch: ({
    checked,
    onCheckedChange,
  }: {
    checked: boolean;
    onCheckedChange: (v: boolean) => void;
  }) => (
    <input
      aria-label="Create another"
      type="checkbox"
      checked={checked}
      onChange={(e) => onCheckedChange(e.target.checked)}
    />
  ),
}));

vi.mock("@multica/ui/components/common/file-upload-button", () => ({
  FileUploadButton: ({ onSelect, size }: { onSelect: (file: File) => void; size?: string }) => (
    <button type="button" data-size={size} onClick={() => onSelect(new File(["test"], "test.txt"))}>
      Upload file
    </button>
  ),
}));

vi.mock("@multica/ui/lib/utils", () => ({
  cn: (...values: Array<string | false | null | undefined>) => values.filter(Boolean).join(" "),
}));

vi.mock("sonner", () => ({
  toast: {
    dismiss: mockToastDismiss,
    error: mockToastError,
    success: mockToastSuccess,
    warning: mockToastWarning,
  },
}));

import {
  CreateIssueModal,
  CreateIssuePanel,
} from "./create-issue";

function createQueryClient() {
  return new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
}

function renderModal(element: React.ReactElement, queryClient?: QueryClient) {
  const qc = queryClient ?? createQueryClient();
  return render(
    <I18nWrapper>
      <QueryClientProvider client={qc}>{element}</QueryClientProvider>
    </I18nWrapper>,
  );
}

type TestProject = { id: string; title?: string; archived_at?: string | null };

function renderWithProjects(element: React.ReactElement, projects: TestProject[]) {
  const queryClient = createQueryClient();
  queryClient.setQueryDefaults(projectKeys.list("ws-test"), { staleTime: Infinity });
  queryClient.setQueryData(projectKeys.list("ws-test"), {
    projects,
    total: projects.length,
  });
  return {
    queryClient,
    view: renderModal(element, queryClient),
  };
}

async function waitForProjectsLoaded(queryClient: QueryClient) {
  await waitFor(() =>
    expect(queryClient.getQueryState(projectKeys.list("ws-test"))?.status).toBe("success"),
  );
}

describe("CreateIssueModal", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListProjects.mockReset();
    mockParentIssue.value = null;
    mockQuickCreateStore.keepOpen = false;
    mockCreateSettingsStore.issueCreateFields = DEFAULT_ISSUE_CREATE_FIELDS;
    mockCreateSettingsStore.defaultProjectByUser = {};
    configStore.getState().setIssueAutoTitleConfig({
      supported: false,
      llmEnabled: false,
    });
    mockSetKeepOpen.mockImplementation((v: boolean) => {
      mockQuickCreateStore.keepOpen = v;
    });
    // Reset the unified draft mock so per-test seeding (assignee, project, …)
    // doesn't leak into the next test in the suite.
    mockDraftStore.draft = emptyIssueDraft();
    mockDraftStore.lastAssigneeType = undefined;
    mockDraftStore.lastAssigneeId = undefined;
    mockDraftStore.batchContinuationBaseline = undefined;
    mockSetLastAssignee.mockImplementation((type, id) => {
      mockDraftStore.lastAssigneeType = type;
      mockDraftStore.lastAssigneeId = id;
    });
    // Each write rebuilds `draft`, matching the real store — the keep-open
    // baseline is held by reference and must not see later edits.
    mockSetDraft.mockImplementation((patch: Partial<ReturnType<typeof emptyIssueDraft>>) => {
      mockDraftStore.draft = {
        ...mockDraftStore.draft,
        ...patch,
      };
    });
    mockBeginBatchContinuation.mockImplementation(() => {
      mockDraftStore.batchContinuationBaseline = mockDraftStore.draft;
    });
    const resetMockDraft = () => {
      const next = emptyIssueDraft();
      next.assigneeType = mockDraftStore.lastAssigneeType;
      next.assigneeId = mockDraftStore.lastAssigneeId;
      mockDraftStore.draft = next;
      mockDraftStore.batchContinuationBaseline = undefined;
    };
    mockClearDraft.mockImplementation(resetMockDraft);
    // Mirrors the store's close-time cleanup: nothing to end without a live
    // continuation snapshot (a source-context close restored the ordinary
    // draft), a continuation whose form is still what the reset wrote loses
    // only the status the batch inherited, and one the user actually edited
    // closes as it is — inherited status included.
    mockEndBatchContinuation.mockImplementation(() => {
      const baseline = mockDraftStore.batchContinuationBaseline;
      if (!baseline) return;
      const { draft } = mockDraftStore;
      const unchanged = JSON.stringify(draft) === JSON.stringify(baseline);
      if (unchanged) {
        mockDraftStore.draft = {
          ...draft,
          status: "todo",
        };
      }
      mockDraftStore.batchContinuationBaseline = undefined;
    });
    mockApiUploadFile.mockResolvedValue({
      id: "11111111-2222-3333-4444-555555555555",
      workspace_id: "ws-test",
      issue_id: null,
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "user-1",
      filename: "shot.png",
      url: "https://cdn.example.test/shot.png",
      download_url: "https://cdn.example.test/shot.png?Signature=fresh",
      markdown_url: "https://multica-api.copilothub.ai/api/attachments/11111111-2222-3333-4444-555555555555/download",
      content_type: "image/png",
      size_bytes: 123,
      created_at: "2026-06-12T00:00:00Z",
    });
    mockCreateIssue.mockResolvedValue({
      id: "issue-123",
      identifier: "TES-123",
      title: "Ship create issue regression coverage",
      status: "todo",
      // Current backend echoes the attached labels, so the create flow skips
      // the legacy per-label attach fallback. Empty is enough — what matters
      // is that the field is present (not undefined).
      labels: [],
    });
    mockCreateCommentSubIssue.mockResolvedValue({
      id: "issue-source-child",
      identifier: "TES-124",
      title: "Create from source comment",
      status: "todo",
      labels: [],
    });
    mockAttachLabel.mockResolvedValue({ labels: [] });
    mockListProperties.mockResolvedValue({
      properties: [
        {
          id: "property-tier",
          workspace_id: "ws-test",
          name: "Customer tier",
          type: "select",
          config: {
            options: [
              { id: "option-enterprise", name: "Enterprise", color: "#3b82f6" },
            ],
          },
          position: 0,
          archived: false,
          created_at: "2026-01-01T00:00:00Z",
          updated_at: "2026-01-01T00:00:00Z",
        },
      ],
      total: 1,
    });
    mockSetIssueProperty.mockResolvedValue({
      properties: { "property-tier": "option-enterprise" },
    });
  });

  it("picks relations in place and excludes both the parent and previously added children", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.title = "Release checklist";
    mockDraftStore.draft.projectId = "project-1";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    const more = screen.getByRole("button", { name: "More options" });
    await user.click(screen.getByText("Set parent issue..."));
    const picker = await screen.findByRole("dialog", { name: "Set parent issue" });
    expect(picker).toHaveAttribute("data-slot", "popover-content");
    await user.click(screen.getByText("TES-1"));
    await user.click(screen.getByText("Add sub-issue..."));
    expect(screen.queryByText("TES-1")).toBeNull();
    await user.click(screen.getByText("TES-2"));
    await user.click(screen.getByText("Add sub-issue..."));
    expect(screen.queryByText("TES-1")).toBeNull();
    expect(screen.queryByText("TES-2")).toBeNull();
    expect(screen.getByText("TES-3")).toBeInTheDocument();
    await user.keyboard("{Escape}");
    await waitFor(() => expect(more).toHaveFocus());
    expect(screen.getByText("Sub-issue: TES-2")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenCalledWith(expect.objectContaining({
      title: "Release checklist", project_id: "project-1", parent_issue_id: "TES-1",
    }));
    await waitFor(() => expect(mockUpdateIssue).toHaveBeenCalledWith({
      id: "TES-2", parent_issue_id: "issue-123",
    }));
  });

  it("keeps the parent chip focused while fetching the replacement parent's fields", async () => {
    const user = userEvent.setup();
    mockParentIssue.value = { id: "TES-1", identifier: "TES-1", priority: "none" } as Issue;
    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ parent_issue_id: "TES-1" }} />);
    const chip = await screen.findByRole("button", { name: "Sub-issue of TES-1" });
    let resolveDetail!: (issue: Issue) => void;
    mockParentIssue.value = new Promise<Issue>((resolve) => { resolveDetail = resolve; });

    await user.click(chip);
    await user.click(await screen.findByText("TES-2"));
    await waitFor(() => expect(chip).toHaveFocus());
    expect(chip).toHaveTextContent("Sub-issue of TES-2");
    expect(screen.getByRole("button", { name: "Copy parent fields" })).toBeDisabled();

    resolveDetail({ id: "TES-2", identifier: "TES-2", priority: "high" } as Issue);
    await waitFor(() => expect(screen.getByRole("button", { name: "Copy parent fields" })).toBeEnabled());
    expect(chip).toHaveFocus();
  });

  it("applies selected parent fields to the submitted issue without replacing its scope", async () => {
    const user = userEvent.setup();
    mockParentIssue.value = {
      id: "parent-copy", identifier: "TES-10", priority: "high", labels: [],
      start_date: "2026-11-05", due_date: "2026-11-20", description: "Parent scope",
      properties: { "property-tier": "option-enterprise" },
    } as unknown as Issue;
    mockDraftStore.draft.title = "Child scope";
    mockDraftStore.draft.description = "Only implement validation";
    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ parent_issue_id: "parent-copy" }} />);
    await user.click(await screen.findByRole("button", { name: "Copy parent fields" }));
    await user.click(screen.getByRole("checkbox", { name: /Priority/ }));
    await user.click(screen.getByRole("checkbox", { name: /Start date/ }));
    await user.click(await screen.findByRole("checkbox", { name: /Customer tier/ }));
    await user.click(screen.getByRole("button", { name: "Copy 3 fields" }));
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenCalledWith(expect.objectContaining({
      title: "Child scope", description: "Only implement validation", status: "todo",
      priority: "high", start_date: "2026-11-05", due_date: undefined,
      properties: { "property-tier": "option-enterprise" }, parent_issue_id: "parent-copy",
    }));
  });

  it("exposes independently themeable sections without relying on child order", () => {
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    const sections = document.querySelectorAll<HTMLElement>('[data-mc="issue-form-section"]');
    expect(Array.from(sections, (section) => section.dataset.section).sort()).toEqual([
      "assignees", "description", "footer", "header", "properties", "title",
    ]);
    expect(document.querySelector('[data-section="header"]')).toHaveAttribute("data-expanded", "false");
    expect(screen.getByRole("button", { name: "Create issue" }).closest('[data-section="footer"]')).not.toBeNull();
  });

  it("dictates into the description and leaves creating to the button", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.title = "Voice issue";
    mockDraftStore.draft.description = "Steps:";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    expect(voiceOptions.last?.submit).toBeUndefined();
    act(() => {
      expect(voiceOptions.last?.insert(" open the inbox")).toBe(true);
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenCalledWith(expect.objectContaining({
      title: "Voice issue", description: "Steps: open the inbox",
    }));
  });

  it("uses the same attachment control as agent mode, sized to match the mic", () => {
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByRole("button", { name: "Upload file" })).not.toHaveAttribute("data-size");
  });

  it("shows success feedback with a direct path to the new issue", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    renderModal(<CreateIssueModal onClose={onClose} />);

    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "  Ship create issue regression coverage  " },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => {
      expect(mockCreateIssue).toHaveBeenCalledWith({
        title: "Ship create issue regression coverage",
        description: undefined,
        status: "todo",
        priority: "none",
        assignee_type: undefined,
        assignee_id: undefined,
        start_date: undefined,
        due_date: undefined,
        attachment_ids: undefined,
        parent_issue_id: undefined,
        project_id: undefined,
      });
    });

    expect(mockSetLastAssignee).toHaveBeenCalledWith(undefined, undefined);
    expect(mockClearDraft).toHaveBeenCalled();
    expect(onClose).toHaveBeenCalled();
    expect(mockToastSuccess).toHaveBeenCalledTimes(1);

    const [toastTitle, toastOpts] = mockToastSuccess.mock.calls[0] as [
      string,
      {
        description?: ReactElement;
        action?: { label: string; onClick: () => void };
      },
    ];
    expect(toastTitle).toBe("Issue created");
    render(<I18nWrapper>{toastOpts.description}</I18nWrapper>);
    expect(screen.getByText(/TES-123/)).toBeInTheDocument();
    expect(screen.getByText(/Ship create issue regression coverage/)).toBeInTheDocument();

    expect(toastOpts.action?.label).toBe("View issue");
    toastOpts.action?.onClick();
    expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/TES-123");
  });

  // MUL-10485: every title input event (IME composition updates included)
  // used to re-render the whole form, which made typing lag on slower
  // machines. Only the empty/non-empty flip may re-render it.
  it("does not re-render the form on each title keystroke", async () => {
    const user = userEvent.setup();
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    const title = screen.getByPlaceholderText("Issue title");

    await user.type(title, "S");
    const afterFirstKey = contentEditorRenders.count;
    await user.type(title, "hip the fix");

    expect(contentEditorRenders.count).toBe(afterFirstKey);
    expect(mockSetDraft).toHaveBeenLastCalledWith({ title: "Ship the fix" });
    expect(screen.getByRole("button", { name: "Create issue" })).not.toHaveAttribute("aria-disabled");
  });

  it("records only the assignee picked by hand and finally submitted", async () => {
    const user = userEvent.setup();
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "pick alice" }));
    await user.click(screen.getByRole("button", { name: "pick bot" }));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();

    await user.type(screen.getByPlaceholderText("Issue title"), "Assigned issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("agent", "bot"));
    expect(mockRecordAssigneePick).toHaveBeenCalledTimes(1);
    expect(mockRecordAssigneePick).toHaveBeenCalledWith("agent", "bot");
  });

  it("does not record a remembered default assignee", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.assigneeType = "member";
    mockDraftStore.draft.assigneeId = "alice";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "Default assignee");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("member", "alice"));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();
  });

  it("does not record re-picking the prefilled assignee", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.assigneeType = "member";
    mockDraftStore.draft.assigneeId = "alice";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "pick alice" }));
    await user.type(screen.getByPlaceholderText("Issue title"), "Same assignee");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("member", "alice"));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();
  });

  it("records a pick made while an earlier create was in flight with that later create", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.assigneeType = "member";
    mockDraftStore.draft.assigneeId = "alice";
    let resolveCreate!: (v: unknown) => void;
    mockCreateIssue.mockImplementationOnce(
      () => new Promise((resolve) => { resolveCreate = resolve; }),
    );
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "First");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    await user.click(screen.getByRole("button", { name: "pick bot" }));
    await act(async () => {
      resolveCreate({ id: "issue-1", identifier: "TES-1", title: "First", status: "todo", labels: [] });
    });
    // The first create submitted the prefilled assignee.
    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledTimes(1));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockRecordAssigneePick).toHaveBeenCalledTimes(1));
    expect(mockRecordAssigneePick).toHaveBeenCalledWith("agent", "bot");
  });

  it("counts a hand pick once when the kept draft is submitted again", async () => {
    const user = userEvent.setup();
    let resolveCreate!: (v: unknown) => void;
    mockCreateIssue.mockImplementationOnce(
      () => new Promise((resolve) => { resolveCreate = resolve; }),
    );
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "pick bot" }));
    await user.type(screen.getByPlaceholderText("Issue title"), "First");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    // Editing the title mid-flight keeps the draft open after success.
    await user.type(screen.getByPlaceholderText("Issue title"), " again");
    await act(async () => {
      resolveCreate({ id: "issue-1", identifier: "TES-1", title: "First", status: "todo", labels: [] });
    });
    await waitFor(() => expect(mockRecordAssigneePick).toHaveBeenCalledTimes(1));

    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledTimes(2));
    expect(mockRecordAssigneePick).toHaveBeenCalledTimes(1);
  });

  it("does not credit an earlier hand pick to a prefilled assignee", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.assigneeType = "member";
    mockDraftStore.draft.assigneeId = "alice";
    mockDraftStore.draft.assigneePick = { type: "member", id: "alice" };
    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ assignee_type: "agent", assignee_id: "bot" }} />);

    // Re-picking the prefilled assignee writes it into the draft.
    await user.click(screen.getByRole("button", { name: "pick bot" }));
    await user.type(screen.getByPlaceholderText("Issue title"), "Prefilled");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("agent", "bot"));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();
  });

  it("records a hand-picked assignee kept in a reopened draft", async () => {
    const user = userEvent.setup();
    const first = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "pick bot" }));
    first.unmount();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Reopened");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockRecordAssigneePick).toHaveBeenCalledTimes(1));
    expect(mockRecordAssigneePick).toHaveBeenCalledWith("agent", "bot");
  });

  it("starts a fresh create from todo without a remembered stage", async () => {
    const user = userEvent.setup();
    const first = renderModal(<CreateIssueModal onClose={vi.fn()} data={{
      parent_issue_id: "parent-1",
      status: "in_progress",
      stage: 2,
    }} />);

    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Follow up" },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledWith(
      expect.objectContaining({ status: "in_progress", parent_issue_id: "parent-1", stage: 2 }),
    ));
    first.unmount();
    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ parent_issue_id: "parent-1" }} />);

    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Another child" },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledWith(
      expect.objectContaining({ status: "todo", parent_issue_id: "parent-1", stage: undefined }),
    ));
  });

  it("forwards selected labels in the create payload so they attach in the same transaction", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.labelIds = [
      "aaaaaaaa-1111-2222-3333-444444444444",
      "bbbbbbbb-1111-2222-3333-444444444444",
    ];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Labeled issue" },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => {
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "Labeled issue",
          label_ids: [
            "aaaaaaaa-1111-2222-3333-444444444444",
            "bbbbbbbb-1111-2222-3333-444444444444",
          ],
        }),
      );
    });
    // Backend echoed `labels`, so the atomic path handled it — no legacy
    // per-label attach fallback should run.
    expect(mockAttachLabel).not.toHaveBeenCalled();
  });

  it("falls back to per-label attach when an older backend omits labels from the create response", async () => {
    const user = userEvent.setup();
    // Older backend: ignores label_ids and returns an issue with no `labels`
    // field (the rolling-deploy window where web is ahead of the backend).
    mockCreateIssue.mockResolvedValueOnce({
      id: "issue-123",
      identifier: "TES-123",
      title: "Labeled issue",
      status: "todo",
    });
    mockDraftStore.draft.labelIds = [
      "aaaaaaaa-1111-2222-3333-444444444444",
      "bbbbbbbb-1111-2222-3333-444444444444",
    ];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Labeled issue" },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => {
      expect(mockAttachLabel).toHaveBeenCalledTimes(2);
    });
    expect(mockAttachLabel).toHaveBeenCalledWith({
      issueId: "issue-123",
      labelId: "aaaaaaaa-1111-2222-3333-444444444444",
    });
    expect(mockAttachLabel).toHaveBeenCalledWith({
      issueId: "issue-123",
      labelId: "bbbbbbbb-1111-2222-3333-444444444444",
    });
  });

  it("records the submitted project only once creation succeeds", async () => {
    const user = userEvent.setup();
    mockListProjects.mockResolvedValue({ projects: [{ id: "proj-1" }] });
    mockCreateIssue.mockRejectedValueOnce(new Error("offline"));
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-record-picks", "false");
    await user.click(screen.getByTestId("project-picker"));
    await user.type(screen.getByPlaceholderText("Issue title"), "Project retry");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenCalledOnce();
    expect(recentProjectIds("user-1", "ws-test")).not.toContain("proj-1");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(recentProjectIds("user-1", "ws-test")[0]).toBe("proj-1"));
  });

  it("carries the current project through consecutive creates, including a mid-batch switch", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;
    mockListProjects.mockResolvedValue({ projects: [{ id: "proj-live" }, { id: "proj-1" }] });
    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ project_id: "proj-live" }} />);

    for (const [index, project] of ["proj-live", "proj-live", "proj-1", "proj-1"].entries()) {
      if (index === 2) await user.click(screen.getByTestId("project-picker"));
      await user.type(screen.getByPlaceholderText("Issue title"), "Task " + index);
      await user.click(screen.getByRole("button", { name: "Create issue" }));
      await waitFor(() => expect(mockCreateIssue).toHaveBeenNthCalledWith(
        index + 1, expect.objectContaining({ project_id: project }),
      ));
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", project);
      expect(mockDraftStore.draft.projectId).toBe(project);
    }
  });

  it("keeps status, assignee, parent, and stage for the next issue in a batch", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    mockQuickCreateStore.keepOpen = true;
    mockDraftStore.draft.assigneeType = "member";
    mockDraftStore.draft.assigneeId = "alice";

    const modal = renderModal(<CreateIssueModal onClose={onClose} data={{
      parent_issue_id: "parent-1", status: "in_progress", stage: 2,
    }} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "First follow-up issue");
    await user.type(screen.getByPlaceholderText("Add description..."), "Description to clear");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => {
      expect(mockCreateIssue).toHaveBeenCalledWith({
        title: "First follow-up issue",
        description: "Description to clear",
        status: "in_progress",
        priority: "none",
        assignee_type: "member",
        assignee_id: "alice",
        start_date: undefined,
        due_date: undefined,
        attachment_ids: undefined,
        parent_issue_id: "parent-1",
        stage: 2,
        project_id: undefined,
      });
    });

    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByPlaceholderText("Issue title")).toHaveValue("");
    expect(screen.getByPlaceholderText("Add description...")).toHaveValue("");
    expect(mockSetDraft).toHaveBeenCalledWith({
      title: "",
      description: "",
      status: "in_progress",
      priority: "none",
      assigneeType: "member",
      assigneeId: "alice",
      projectId: undefined,
      projectCleared: false,
      startDate: null,
      dueDate: null,
      labelIds: [],
      propertyValues: {},
      attachments: [],
    });

    await user.type(screen.getByPlaceholderText("Issue title"), "Second follow-up issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(2));
    expect(mockCreateIssue).toHaveBeenNthCalledWith(2, expect.objectContaining({
      title: "Second follow-up issue",
      status: "in_progress",
      assignee_type: "member",
      assignee_id: "alice",
      parent_issue_id: "parent-1",
      stage: 2,
    }));

    // An untouched continuation is not a draft: closing it drops the batch
    // defaults so the next fresh create starts from todo again.
    const endsAfterSubmit = mockEndBatchContinuation.mock.calls.length;
    modal.unmount();
    expect(mockEndBatchContinuation).toHaveBeenCalledTimes(endsAfterSubmit + 1);
    expect(mockDraftStore.draft.status).toBe("todo");
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Fresh issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(3));
    expect(mockCreateIssue).toHaveBeenNthCalledWith(3, expect.objectContaining({
      status: "todo", parent_issue_id: undefined, stage: undefined,
    }));
  });

  it("keeps a field-only edit in the next batch issue when the dialog closes", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;

    const modal = renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "First issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    // The submitted draft is consumed, leaving an untouched continuation.
    await waitFor(() => expect(mockClearDraft).toHaveBeenCalledTimes(1));
    const endsAfterSubmit = mockEndBatchContinuation.mock.calls.length;

    // Priority only — no title, body or attachment to mark the draft as content.
    await user.click(screen.getByTestId("priority-picker"));
    expect(mockSetDraft).toHaveBeenCalledWith({ priority: "high" });

    modal.unmount();

    // The explicit selection survives alongside this batch's todo status.
    expect(mockEndBatchContinuation).toHaveBeenCalledTimes(endsAfterSubmit + 1);
    expect(mockDraftStore.draft.priority).toBe("high");
    expect(mockDraftStore.draft.status).toBe("todo");

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Carried priority issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenLastCalledWith(
      expect.objectContaining({ priority: "high" }),
    ));
  });

  it("preserves an unfinished next issue instead of clearing it on close", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;
    const modal = renderModal(<CreateIssueModal onClose={vi.fn()} data={{
      status: "in_progress",
    }} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "First issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(screen.getByPlaceholderText("Issue title")).toHaveValue(""));
    await user.type(screen.getByPlaceholderText("Issue title"), "Unfinished next issue");
    modal.unmount();

    expect(mockDraftStore.draft.title).toBe("Unfinished next issue");
    expect(mockDraftStore.draft.status).toBe("in_progress");
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    expect(screen.getByPlaceholderText("Issue title")).toHaveValue("Unfinished next issue");
  });

  it("includes configured custom properties in the atomic create request", async () => {
    const user = userEvent.setup();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await screen.findByText("Customer tier");
    await user.click(screen.getByText("Customer tier"));
    await user.click(screen.getByRole("button", { name: "Edit Customer tier" }));
    await user.type(screen.getByPlaceholderText("Issue title"), "Enterprise follow-up");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledWith(
      expect.objectContaining({
        title: "Enterprise follow-up",
        properties: { "property-tier": "option-enterprise" },
      }),
    ));
    expect(mockSetIssueProperty).not.toHaveBeenCalled();
    expect(mockClearDraft).toHaveBeenCalled();
  });

  it("keeps the draft open and highlights the rejected custom property", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    mockDraftStore.draft.propertyValues = {
      "property-tier": "option-enterprise",
    };
    mockCreateIssue.mockRejectedValueOnce(
      new ApiError("Customer tier is invalid", 400, "Bad Request", {
        code: "invalid_issue_property",
        property_id: "property-tier",
        error: "Customer tier is invalid",
      }),
    );

    renderModal(<CreateIssueModal onClose={onClose} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Keep this draft");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("Customer tier is invalid"));
    expect(onClose).not.toHaveBeenCalled();
    expect(mockClearDraft).not.toHaveBeenCalled();
    expect(screen.getByPlaceholderText("Issue title")).toHaveValue("Keep this draft");
    expect(document.querySelector('[data-property-error="true"]')).not.toBeNull();
    expect(screen.getByRole("button", { name: "Edit Customer tier" })).toHaveAttribute(
      "data-open",
      "true",
    );
    expect(mockDraftStore.draft.propertyValues).toEqual({
      "property-tier": "option-enterprise",
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(mockSetDraft).not.toHaveBeenCalledWith(
      expect.objectContaining({ propertyValues: expect.anything() }),
    );
    expect(mockSetIssueProperty).not.toHaveBeenCalled();
  });

  it.each(["ordinary", "comment-source"] as const)(
    "removes only the rejected unavailable property from the %s draft before a manual retry",
    async (path) => {
      const user = userEvent.setup();
      const onClose = vi.fn();
      mockDraftStore.draft = {
        ...mockDraftStore.draft,
        title: "Keep this draft",
        description: "Keep this body",
        assigneeType: "member",
        assigneeId: "user-1",
        priority: "high",
        propertyValues: {
          "property-stale": "old value",
          "property-tier": "option-enterprise",
        },
      };
      const originalDraft = structuredClone(mockDraftStore.draft);
      if (path === "ordinary") {
        // Forward the modal's draft writes to the real persisted store, so
        // this regression also checks the workspace storage boundary.
        const { useIssueDraftStore: persistedStore } = await vi.importActual<
          typeof import("@multica/core/issues/stores/draft-store")
        >("@multica/core/issues/stores/draft-store");
        const { setCurrentWorkspace } = await import("@multica/core/platform");
        setCurrentWorkspace("property-recovery", "ws-test");
        onTestFinished(() => {
          setCurrentWorkspace(null, null);
          localStorage.removeItem("multica_issue_draft:property-recovery");
        });
        await Promise.resolve();
        persistedStore.setState({
          draft: { ...structuredClone(originalDraft), attachments: [] },
          isolatedDraftBackup: undefined,
        });
        mockSetDraft.mockImplementation((patch: Partial<ReturnType<typeof emptyIssueDraft>>) => {
          persistedStore.getState().setDraft(patch as never);
          mockDraftStore.draft = { ...mockDraftStore.draft, ...patch };
        });
      }
      const create = path === "ordinary" ? mockCreateIssue : mockCreateCommentSubIssue;
      create.mockRejectedValueOnce(
        new ApiError("Property is unavailable", 400, "Bad Request", {
          code: "invalid_issue_property",
          property_id: "property-stale",
        }),
      );
      const panel = (
        <CreateIssuePanel
          data={path === "comment-source" ? sourceContextPanelData() : undefined}
          onClose={onClose}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />
      );
      const view = renderModal(panel);
      await screen.findByRole("button", { name: "Edit Customer tier" });
      await user.click(screen.getByRole("button", { name: "Create issue" }));

      expect(await screen.findByRole("alert")).toHaveTextContent(
        "An unavailable custom property was removed from the draft. Review it before submitting again.",
      );
      const submittedIssue = (index: number) => path === "ordinary"
        ? create.mock.calls[index]?.[0]
        : create.mock.calls[index]?.[1].issue;
      // Nothing is filtered before the server identifies the invalid field.
      expect(submittedIssue(0).properties).toEqual(originalDraft.propertyValues);
      expect(create).toHaveBeenCalledTimes(1);
      expect(onClose).not.toHaveBeenCalled();
      expect(mockClearDraft).not.toHaveBeenCalled();
      expect(mockToastError).not.toHaveBeenCalled();
      expect(screen.getByPlaceholderText("Issue title")).toHaveValue("Keep this draft");
      expect(
        screen.getByPlaceholderText(
          path === "comment-source"
            ? "Describe what to do with this context..."
            : "Add description...",
        ),
      ).toHaveValue("Keep this body");
      const remainingProperties = { "property-tier": "option-enterprise" };
      expect(mockSetDraft).toHaveBeenCalledWith({ propertyValues: remainingProperties });
      expect(mockDraftStore.draft).toEqual({
        ...originalDraft,
        propertyValues: remainingProperties,
      });
      if (path === "ordinary") {
        const persisted = JSON.parse(localStorage.getItem("multica_issue_draft:property-recovery")!);
        expect(persisted.state.draft).toEqual(mockDraftStore.draft);
      }

      // A user-initiated retry reads the updated local selection, not the
      // rejected payload. Keep this retry open so reopening can check the store.
      create.mockRejectedValueOnce(new Error("Try again later"));
      await user.click(screen.getByRole("button", { name: "Create issue" }));
      await waitFor(() => expect(create).toHaveBeenCalledTimes(2));
      expect(submittedIssue(1)).toMatchObject({
        title: "Keep this draft",
        description: "Keep this body",
        assignee_type: "member",
        assignee_id: "user-1",
        status: "todo",
        priority: "high",
        properties: remainingProperties,
      });
      view.unmount();
      renderModal(panel);
      await user.click(screen.getByRole("button", { name: "Create issue" }));
      await waitFor(() => expect(create).toHaveBeenCalledTimes(3));
      expect(submittedIssue(2).properties).toEqual(remainingProperties);
      expect(mockSetIssueProperty).not.toHaveBeenCalled();
    },
  );

  it.each([undefined, "", 42, "property-not-submitted", "toString"])(
    "does not change the draft for an unlocatable property error (%s)",
    async (propertyId) => {
      const user = userEvent.setup();
      mockDraftStore.draft.title = "Keep this draft";
      mockDraftStore.draft.propertyValues = { "property-stale": "old value" };
      const originalDraft = structuredClone(mockDraftStore.draft);
      mockCreateIssue.mockRejectedValueOnce(
        new ApiError("Invalid property", 400, "Bad Request", {
          code: "invalid_issue_property",
          property_id: propertyId,
        }),
      );
      renderModal(<CreateIssueModal onClose={vi.fn()} />);
      await screen.findByText("Customer tier");
      await user.click(screen.getByRole("button", { name: "Create issue" }));

      await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("Invalid property"));
      expect(mockDraftStore.draft).toEqual(originalDraft);
      expect(mockSetDraft).not.toHaveBeenCalledWith(
        expect.objectContaining({ propertyValues: expect.anything() }),
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(document.querySelector('[data-property-error="true"]')).toBeNull();
    },
  );

  it("does not treat an unloaded property catalog as an unavailable property", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.title = "Keep this draft";
    mockDraftStore.draft.propertyValues = { "property-tier": "option-enterprise" };
    mockListProperties.mockReturnValueOnce(new Promise(() => {}));
    mockCreateIssue.mockRejectedValueOnce(
      new ApiError("Invalid property", 400, "Bad Request", {
        code: "invalid_issue_property",
        property_id: "property-tier",
      }),
    );
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastError).toHaveBeenCalledWith("Invalid property"));
    expect(mockDraftStore.draft.propertyValues).toEqual({ "property-tier": "option-enterprise" });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("preserves edits made while the unavailable-property error is pending", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.title = "Draft before submit";
    mockDraftStore.draft.propertyValues = {
      "property-stale": "old value",
      "property-tier": "option-old",
    };
    let rejectCreate!: (error: Error) => void;
    mockCreateIssue.mockImplementationOnce(() => new Promise((_, reject) => { rejectCreate = reject; }));
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await screen.findByRole("button", { name: "Edit Customer tier" });
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await user.type(screen.getByPlaceholderText("Issue title"), " with new edits");
    await user.click(screen.getByRole("button", { name: "Edit Customer tier" }));
    await act(async () => {
      rejectCreate(new ApiError("Property is unavailable", 400, "Bad Request", {
        code: "invalid_issue_property",
        property_id: "property-stale",
      }));
    });

    expect(await screen.findByRole("alert")).toBeInTheDocument();
    expect(mockDraftStore.draft.title).toBe("Draft before submit with new edits");
    expect(mockDraftStore.draft.propertyValues).toEqual({ "property-tier": "option-enterprise" });
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenNthCalledWith(2, expect.objectContaining({
      title: "Draft before submit with new edits",
      properties: { "property-tier": "option-enterprise" },
    }));
  });

  it("does not remove a property from a reopened draft after a late rejection", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.title = "Draft before submit";
    mockDraftStore.draft.propertyValues = { "property-stale": "old value" };
    let rejectCreate!: (error: Error) => void;
    mockCreateIssue.mockImplementationOnce(() => new Promise((_, reject) => { rejectCreate = reject; }));
    const view = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await screen.findByText("Customer tier");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    view.unmount();
    mockDraftStore.draft.title = "Reopened draft";
    const reopenedDraft = structuredClone(mockDraftStore.draft);
    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await act(async () => {
      rejectCreate(new ApiError("Property is unavailable", 400, "Bad Request", {
        code: "invalid_issue_property",
        property_id: "property-stale",
      }));
    });

    expect(mockDraftStore.draft).toEqual(reopenedDraft);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("persists uploads in the issue draft", async () => {
    const user = userEvent.setup();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Upload file" }));

    // Coordinator flow (MUL-5181 L2): a placeholder is written at pick time,
    // then settles into an `uploaded` entry carrying the server row.
    await waitFor(() => {
      const uploads = mockDraftStore.draft.attachments;
      expect(uploads).toHaveLength(1);
      expect(uploads[0]).toMatchObject({ status: "uploaded", filename: "shot.png" });
      expect(uploads[0]?.attachment?.id).toBe("11111111-2222-3333-4444-555555555555");
    });
    // The response-scoped signed download_url must never be persisted — the
    // draft survives dialog closes, and a stale signature would 403 the
    // preview on reopen. Durable render paths re-resolve via markdown_url.
    expect(mockDraftStore.draft.attachments[0]?.attachment?.download_url).toBe("");
  });

  it("reuses draft attachments after reopening create so pasted images can render and bind", async () => {
    const user = userEvent.setup();
    const attachment = {
      id: "11111111-2222-3333-4444-555555555555",
      workspace_id: "ws-test",
      issue_id: null,
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "user-1",
      filename: "shot.png",
      url: "https://cdn.example.test/shot.png",
      download_url: "",
      markdown_url: "https://multica-api.copilothub.ai/api/attachments/11111111-2222-3333-4444-555555555555/download",
      content_type: "image/png",
      size_bytes: 123,
      created_at: "2026-06-12T00:00:00Z",
    };
    mockDraftStore.draft.title = "Image draft";
    mockDraftStore.draft.description = `![shot.png](${attachment.markdown_url})`;
    mockDraftStore.draft.attachments = [
      {
        clientUploadId: attachment.id,
        status: "uploaded",
        filename: attachment.filename,
        size: attachment.size_bytes,
        contentType: attachment.content_type,
        attachment,
      },
    ];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByPlaceholderText("Add description...")).toHaveAttribute(
      "data-attachments-count",
      "1",
    );

    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => {
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          description: `![shot.png](${attachment.markdown_url})`,
          attachment_ids: ["11111111-2222-3333-4444-555555555555"],
        }),
      );
    });
  });

  it("prunes draft attachments the reopened description no longer references", async () => {
    const referenced = {
      id: "11111111-2222-3333-4444-555555555555",
      workspace_id: "ws-test",
      issue_id: null,
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "user-1",
      filename: "kept.png",
      url: "https://cdn.example.test/kept.png",
      download_url: "",
      markdown_url: "https://multica-api.copilothub.ai/api/attachments/11111111-2222-3333-4444-555555555555/download",
      content_type: "image/png",
      size_bytes: 123,
      created_at: "2026-06-12T00:00:00Z",
    };
    const deleted = {
      ...referenced,
      id: "99999999-8888-7777-6666-555555555555",
      filename: "deleted.png",
      url: "https://cdn.example.test/deleted.png",
      markdown_url: "https://multica-api.copilothub.ai/api/attachments/99999999-8888-7777-6666-555555555555/download",
    };
    const wrap = (att: typeof referenced): DraftUploadEntry => ({
      clientUploadId: att.id,
      status: "uploaded",
      filename: att.filename,
      size: att.size_bytes,
      contentType: att.content_type,
      attachment: att,
    });
    mockDraftStore.draft.title = "Image draft";
    mockDraftStore.draft.description = `![kept.png](${referenced.markdown_url})`;
    mockDraftStore.draft.attachments = [wrap(referenced), wrap(deleted)];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await waitFor(() => {
      expect(mockSetDraft).toHaveBeenCalledWith({
        attachments: [expect.objectContaining({ clientUploadId: referenced.id })],
      });
    });
  });

  it("mount prune keeps in-flight placeholders while dropping unreferenced uploaded rows", async () => {
    // Reopen-while-uploading: the placeholder has no body reference yet (the
    // chips are its only UI), so the mount prune must never touch it —
    // dropping it here would let the settle hit the generation guard and
    // silently discard the file.
    const orphanRow = {
      id: "99999999-8888-7777-6666-555555555555",
      workspace_id: "ws-test",
      issue_id: null,
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "user-1",
      filename: "orphan.png",
      url: "https://cdn.example.test/orphan.png",
      download_url: "",
      markdown_url: "https://multica-api.copilothub.ai/api/attachments/99999999-8888-7777-6666-555555555555/download",
      content_type: "image/png",
      size_bytes: 5,
      created_at: "2026-06-12T00:00:00Z",
    };
    mockDraftStore.draft.title = "Reopened";
    mockDraftStore.draft.attachments = [
      { clientUploadId: "c-flight", status: "uploading", filename: "mid.png", size: 9 },
      {
        clientUploadId: orphanRow.id,
        status: "uploaded",
        filename: orphanRow.filename,
        size: orphanRow.size_bytes,
        attachment: orphanRow,
      },
    ];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await waitFor(() => {
      expect(mockSetDraft).toHaveBeenCalledWith({
        attachments: [expect.objectContaining({ clientUploadId: "c-flight" })],
      });
    });
  });

  // Reporter scenario: backend rejects same-titled create with a 409 +
  // structured duplicate body. The user should land on a duplicate toast
  // pointing at the existing issue, not a generic "create failed" message.
  it("shows duplicate-issue toast with a working view-existing link", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    mockCreateIssue.mockRejectedValue(
      new ApiError("An active issue with this title already exists: MUL-7 – Login bug", 409, "Conflict", {
        code: "active_duplicate_issue",
        error: "An active issue with this title already exists: MUL-7 – Login bug",
        issue: {
          id: "issue-dup",
          identifier: "MUL-7",
          title: "Login bug",
        },
      }),
    );

    renderModal(<CreateIssueModal onClose={onClose} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Login bug");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastWarning).toHaveBeenCalledTimes(1));
    expect(mockToastError).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();

    const [dupTitle, dupOpts] = mockToastWarning.mock.calls[0] as [
      string,
      {
        description?: string;
        action?: { label: string; onClick: () => void };
      },
    ];
    expect(dupTitle).toBe("Duplicate issue");
    expect(dupOpts.description).toContain("MUL-7");
    expect(dupOpts.description).toContain("Login bug");
    expect(dupOpts.action?.label).toBe("View existing issue");

    dupOpts.action?.onClick();
    expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/MUL-7");
  });

  // Schema drift safety: server returns a 409 with a body that doesn't match
  // the duplicate schema (renamed code, missing issue object, etc.). UI must
  // not throw — it must fall back to a normal error toast carrying the
  // backend message so the user still sees a useful reason.
  it("falls back to a normal error toast when a 409 body does not match the duplicate schema", async () => {
    const user = userEvent.setup();
    mockCreateIssue.mockRejectedValue(
      new ApiError("Backend says title is taken", 409, "Conflict", {
        code: "renamed_duplicate_marker",
      }),
    );

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Login bug");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastError).toHaveBeenCalledTimes(1));
    expect(mockToastError).toHaveBeenCalledWith("Backend says title is taken");
    expect(mockToastWarning).not.toHaveBeenCalled();
  });

  // Non-409 errors with a real message: surface the backend reason rather
  // than the generic i18n fallback. This is the whole point of the issue.
  it("surfaces err.message verbatim for non-duplicate errors", async () => {
    const user = userEvent.setup();
    mockCreateIssue.mockRejectedValue(new Error("Server is overloaded, try again"));

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Anything");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastError).toHaveBeenCalledTimes(1));
    expect(mockToastError).toHaveBeenCalledWith("Server is overloaded, try again");
  });

  // Non-Error throws (string, plain object) have no `.message`. Fall back to
  // the i18n key so the user always sees something readable.
  it("falls back to the generic toast when the thrown value is not an Error", async () => {
    const user = userEvent.setup();
    mockCreateIssue.mockRejectedValue("network exploded");

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Anything");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockToastError).toHaveBeenCalledTimes(1));
    expect(mockToastError).toHaveBeenCalledWith("Failed to create issue");
  });

  // A project deleted or archived since it was picked (e.g. a failed Quick
  // Create recovered from the inbox, #12639) takes no new issues. Once the
  // project list loads it is cleared, from the draft too, so the picker and
  // the create agree instead of the server rejecting the create.
  it("clears a drafted project that no longer exists once the projects list loads", async () => {
    mockDraftStore.draft.projectId = "proj-gone";
    mockListProjects.mockResolvedValue({ projects: [] });

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none"),
    );
    expect(mockSetDraft).toHaveBeenCalledWith({
      projectId: undefined,
      projectCleared: true,
    });
  });

  it("clears an archived project passed in by the opener, and keeps a live one", async () => {
    mockListProjects.mockResolvedValue({
      projects: [
        { id: "proj-archived", title: "Old", archived_at: "2026-12-01T00:00:00Z" },
        { id: "proj-live", title: "Web", archived_at: null },
      ],
    });

    const archived = renderModal(<CreateIssueModal onClose={vi.fn()} data={{ project_id: "proj-archived" }} />);
    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none"),
    );
    archived.unmount();

    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ project_id: "proj-live" }} />);
    await waitFor(() => expect(mockListProjects).toHaveBeenCalledTimes(2));
    // Let the list settle and the sweep run before checking it kept the project.
    await act(() => new Promise((resolve) => setTimeout(resolve, 50)));
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-live");
  });

  it("opens without a project when asked for none, over an unfinished draft's project", async () => {
    const user = userEvent.setup();
    const firstOpen = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await user.click(screen.getByTestId("project-picker"));
    firstOpen.unmount();

    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ project_id: null }} />);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
  });

  it("restores an unfinished project selection after create remounts", async () => {
    const user = userEvent.setup();

    const firstOpen = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    await user.click(screen.getByTestId("project-picker"));
    expect(mockSetDraft).toHaveBeenCalledWith({ projectId: "proj-1", projectCleared: false });

    firstOpen.unmount();
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-1");
  });

  it("preselects and submits the member's live default project", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, [
      { id: "proj-default", title: "Default", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default");
    await user.type(screen.getByPlaceholderText("Issue title"), "Default project issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ title: "Default project issue", project_id: "proj-default" }),
      ),
    );
  });

  it.each([
    ["archived", [{ id: "proj-default", title: "Old", archived_at: "2026-12-01T00:00:00Z" }]],
    ["missing", []],
  ])("ignores an %s default project", async (_kind, projects) => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, projects);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    await user.type(screen.getByPlaceholderText("Issue title"), "No stale project");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "No stale project",
      project_id: undefined,
    });
  });

  it("does not submit the default project while the project list is still loading", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    let resolveProjects!: (value: unknown) => void;
    mockListProjects.mockImplementationOnce(
      () => new Promise((resolve) => { resolveProjects = resolve; }),
    );
    const queryClient = createQueryClient();
    queryClient.setQueryDefaults(projectKeys.list("ws-test"), { staleTime: Infinity });
    renderModal(<CreateIssueModal onClose={vi.fn()} />, queryClient);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
    await user.type(screen.getByPlaceholderText("Issue title"), "Before projects load");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "Before projects load",
      project_id: undefined,
    });

    await act(async () => {
      resolveProjects({
        projects: [{ id: "proj-default", title: "Default", archived_at: null }],
        total: 1,
      });
    });
    await waitForProjectsLoaded(queryClient);
    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default"),
    );
  });

  it("keeps an explicit project context over the preference and draft", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    mockDraftStore.draft.projectId = "proj-draft";
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} data={{ project_id: "proj-context" }} />, [
      { id: "proj-default", title: "Default", archived_at: null },
      { id: "proj-draft", title: "Draft", archived_at: null },
      { id: "proj-context", title: "Context", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-context");

    await user.type(screen.getByPlaceholderText("Issue title"), "Context project issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ project_id: "proj-context" }),
      ),
    );
  });

  it("keeps an explicit no-project context over the preference and draft", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    mockDraftStore.draft.projectId = "proj-draft";
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} data={{ project_id: null }} />, [
      { id: "proj-default", title: "Default", archived_at: null },
      { id: "proj-draft", title: "Draft", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    await user.type(screen.getByPlaceholderText("Issue title"), "No project issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "No project issue",
      project_id: undefined,
    });
  });

  it("prefers a drafted project over the default preference", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    mockDraftStore.draft.projectId = "proj-draft";
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, [
      { id: "proj-default", title: "Default", archived_at: null },
      { id: "proj-draft", title: "Draft", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-draft");

    await user.type(screen.getByPlaceholderText("Issue title"), "Draft project issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ project_id: "proj-draft" }),
      ),
    );
  });

  it("does not reapply the default after a manual clear, including on reopen", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    const projects = [
      { id: "proj-default", title: "Default", archived_at: null },
      { id: "proj-1", title: "Other", archived_at: null },
    ];
    const { view } = renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, projects);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default");
    await user.click(screen.getByTestId("project-picker-clear"));
    expect(mockSetDraft).toHaveBeenCalledWith({ projectId: undefined, projectCleared: true });
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    view.unmount();
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, projects);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    await user.type(screen.getByPlaceholderText("Issue title"), "Cleared default issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "Cleared default issue",
      project_id: undefined,
    });
  });

  it("does not reapply the default after a manual override while the list is loading", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    let resolveProjects!: (value: unknown) => void;
    mockListProjects.mockImplementationOnce(
      () => new Promise((resolve) => { resolveProjects = resolve; }),
    );
    const queryClient = createQueryClient();
    queryClient.setQueryDefaults(projectKeys.list("ws-test"), { staleTime: Infinity });
    renderModal(<CreateIssueModal onClose={vi.fn()} />, queryClient);

    await user.click(screen.getByTestId("project-picker"));
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-1");

    await act(async () => {
      resolveProjects({
        projects: [
          { id: "proj-default", title: "Default", archived_at: null },
          { id: "proj-1", title: "Other", archived_at: null },
        ],
        total: 2,
      });
    });
    await waitForProjectsLoaded(queryClient);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-1");

    await user.type(screen.getByPlaceholderText("Issue title"), "Overridden default issue");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ project_id: "proj-1" }),
      ),
    );
  });

  it("keeps a cleared project through keep-open when a default exists", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, [
      { id: "proj-default", title: "Default", archived_at: null },
      { id: "proj-1", title: "Other", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default");
    await user.click(screen.getByTestId("project-picker-clear"));
    await user.type(screen.getByPlaceholderText("Issue title"), "First cleared");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByPlaceholderText("Issue title")).toHaveValue(""));
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
    expect(mockDraftStore.draft.projectCleared).toBe(true);

    await user.type(screen.getByPlaceholderText("Issue title"), "Second cleared");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(2));
    expect(mockCreateIssue.mock.calls[1]?.[0]).toMatchObject({
      title: "Second cleared",
      project_id: undefined,
    });
  });

  it("keeps an untouched default through keep-open", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(<CreateIssueModal onClose={vi.fn()} />, [
      { id: "proj-default", title: "Default", archived_at: null },
    ]);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default");
    await user.type(screen.getByPlaceholderText("Issue title"), "First default");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "First default",
      project_id: "proj-default",
    });
    await waitFor(() => expect(screen.getByPlaceholderText("Issue title")).toHaveValue(""));
    expect(mockDraftStore.draft).toMatchObject({
      projectId: undefined,
      projectCleared: false,
    });
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default");

    await user.type(screen.getByPlaceholderText("Issue title"), "Second default");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(2));
    expect(mockCreateIssue.mock.calls[1]?.[0]).toMatchObject({
      title: "Second default",
      project_id: "proj-default",
    });
  });

  it("applies the default to the next keep-open issue after a pre-load submit", async () => {
    const user = userEvent.setup();
    mockQuickCreateStore.keepOpen = true;
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    let resolveProjects!: (value: unknown) => void;
    mockListProjects.mockImplementationOnce(
      () => new Promise((resolve) => { resolveProjects = resolve; }),
    );
    const queryClient = createQueryClient();
    queryClient.setQueryDefaults(projectKeys.list("ws-test"), { staleTime: Infinity });
    renderModal(<CreateIssueModal onClose={vi.fn()} />, queryClient);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
    await user.type(screen.getByPlaceholderText("Issue title"), "Before projects load");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "Before projects load",
      project_id: undefined,
    });
    await waitFor(() => expect(screen.getByPlaceholderText("Issue title")).toHaveValue(""));
    expect(mockDraftStore.draft).toMatchObject({
      projectId: undefined,
      projectCleared: false,
    });

    await act(async () => {
      resolveProjects({
        projects: [{ id: "proj-default", title: "Default", archived_at: null }],
        total: 1,
      });
    });
    await waitForProjectsLoaded(queryClient);
    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-default"),
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "After projects load");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(2));
    expect(mockCreateIssue.mock.calls[1]?.[0]).toMatchObject({
      title: "After projects load",
      project_id: "proj-default",
    });
  });

  it("does not apply the default while a parent issue is set", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(
      <CreateIssueModal onClose={vi.fn()} data={{ parent_issue_id: "parent-1" }} />,
      [{ id: "proj-default", title: "Default", archived_at: null }],
    );

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
    await user.type(screen.getByPlaceholderText("Issue title"), "Child without project");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "Child without project",
      parent_issue_id: "parent-1",
      project_id: undefined,
    });
  });

  it("drops an archived explicit project to none instead of the default", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.defaultProjectByUser = { "user-1": "proj-default" };
    renderWithProjects(
      <CreateIssueModal onClose={vi.fn()} data={{ project_id: "proj-archived" }} />,
      [
        { id: "proj-archived", title: "Old", archived_at: "2026-12-01T00:00:00Z" },
        { id: "proj-default", title: "Default", archived_at: null },
      ],
    );

    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none"),
    );
    await user.type(screen.getByPlaceholderText("Issue title"), "Archived explicit project");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
    expect(mockCreateIssue.mock.calls[0]?.[0]).toMatchObject({
      title: "Archived explicit project",
      project_id: undefined,
    });
  });

  it("keeps captured context separate from the upstream description scroller", () => {
    renderModal(
      <CreateIssuePanel
        onClose={vi.fn()}
        data={sourceContextPanelData()}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    const description = screen.getByPlaceholderText(
      "Describe what to do with this context...",
    ).parentElement;
    const sourceContext = document.querySelector<HTMLElement>('[data-slot="source-context-preview"]');

    expect(description).toHaveClass(
      "relative",
      "flex",
      "flex-1",
      "min-h-0",
      "overflow-y-auto",
      "px-4",
    );
    expect(sourceContext).toHaveClass("shrink-0");
    expect(description?.parentElement).toBe(sourceContext?.parentElement);
    // Only the formatting toolbar's mount point sits between them, so Tab
    // reaches the toolbar before the preview.
    const toolbarContainer = description?.nextElementSibling;
    expect(toolbarContainer).toHaveClass("contents");
    expect(toolbarContainer?.nextElementSibling).toBe(sourceContext);
    expect(description).not.toContainElement(sourceContext);
  });

  it("locks only a source-context parent and leaves ordinary parent controls unchanged", async () => {
    const user = userEvent.setup();
    const contextRender = renderModal(
      <CreateIssuePanel
        onClose={vi.fn()}
        data={{
          ...sourceContextPanelData(),
          parent_issue_id: "parent-uuid-1",
          parent_issue_identifier: "MUL-2534",
        }}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    expect(screen.getByTestId("manual-sub-issue-chip")).toHaveTextContent("Sub-issue of MUL-2534");
    await user.click(screen.getByRole("button", { name: "More options" }));
    expect(screen.queryByText("Set parent issue...")).toBeNull();
    expect(screen.queryByText("Remove parent")).toBeNull();

    contextRender.unmount();
    renderModal(
      <CreateIssuePanel
        onClose={vi.fn()}
        data={{
          parent_issue_id: "parent-uuid-1",
          parent_issue_identifier: "MUL-2534",
        }}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );
    await user.click(screen.getByRole("button", { name: "More options" }));
    expect(screen.getByText("Set parent issue...")).toBeInTheDocument();
  });

  it("submits source-context create through the dedicated endpoint", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.propertyValues = {
      "property-tier": "option-enterprise",
    };
    renderModal(
      <CreateIssuePanel
        onClose={vi.fn()}
        data={sourceContextPanelData()}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "Create from source comment");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockCreateCommentSubIssue).toHaveBeenCalledWith(
      "comment-source",
      {
        mode: "manual",
        capture_token: "sha256:preview-token",
        issue: expect.objectContaining({
          title: "Create from source comment",
          properties: { "property-tier": "option-enterprise" },
        }),
      },
    ));
    expect(mockCreateIssue).not.toHaveBeenCalled();
    expect(mockSetIssueProperty).not.toHaveBeenCalled();
  });

  // Start date is a low-frequency field — by default it lives behind the
  // ⋯ overflow menu and is not rendered inline. Clicking the overflow
  // entry opens it (and mounts the inline pill so the popover has an
  // anchor); closing without picking returns it to the menu-only state.
  it("hides start date behind the overflow menu and reveals it on demand", async () => {
    const user = userEvent.setup();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.queryByTestId("start-date-picker")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Set start date/i }));

    const picker = await screen.findByTestId("start-date-picker");
    expect(picker).toHaveAttribute("data-open", "true");

    await user.click(picker);

    expect(screen.queryByTestId("start-date-picker")).not.toBeInTheDocument();
  });

  it("exposes the label picker on the toolbar and keeps due date in the overflow menu", async () => {
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    // Label entry is now surfaced directly on the dialog...
    expect(screen.getByTestId("label-picker")).toBeInTheDocument();
    // ...while due date is collapsed into the ⋯ menu (no inline pill yet).
    expect(screen.queryByTestId("due-date-picker")).not.toBeInTheDocument();
    expect(
      screen.getByRole("button", { name: /Set due date/i }),
    ).toBeInTheDocument();
  });

  it("hides due date behind the overflow menu and reveals it on demand", async () => {
    const user = userEvent.setup();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.queryByTestId("due-date-picker")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Set due date/i }));

    const picker = await screen.findByTestId("due-date-picker");
    expect(picker).toHaveAttribute("data-open", "true");

    await user.click(picker);

    expect(screen.queryByTestId("due-date-picker")).not.toBeInTheDocument();
  });

  it("hides toolbar fields turned off in Settings → Preferences → Issue creation and re-reveals them from the overflow", async () => {
    const user = userEvent.setup();
    mockCreateSettingsStore.issueCreateFields = ["status", "priority", "project"];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.queryByTestId("label-picker")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Set labels/i }));

    const picker = await screen.findByTestId("label-picker");
    expect(picker).toHaveAttribute("data-open", "true");

    await user.click(picker);

    expect(screen.queryByTestId("label-picker")).not.toBeInTheDocument();
  });

  it("keeps a hidden field on the toolbar while it holds a value", () => {
    mockCreateSettingsStore.issueCreateFields = ["status", "priority", "project"];
    mockDraftStore.draft.labelIds = ["label-1"];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByTestId("label-picker")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Set labels/i })).not.toBeInTheDocument();
  });

  it("renders due date inline when enabled in Settings → Preferences → Issue creation", () => {
    mockCreateSettingsStore.issueCreateFields = [...DEFAULT_ISSUE_CREATE_FIELDS, "due_date"];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByTestId("due-date-picker")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Set due date/i })).not.toBeInTheDocument();
  });

  it("routes Customize fields to Settings → Preferences → Issue creation and closes the dialog", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();

    renderModal(<CreateIssueModal onClose={onClose} />);

    await user.click(screen.getByRole("button", { name: /Customize fields/i }));

    expect(onClose).toHaveBeenCalled();
    expect(mockPush).toHaveBeenCalledWith("/ws-test/settings?tab=preferences&section=issue");
  });

  // MUL-5181 P0: the issue draft is a SINGLETON store. A submit that outlives
  // its dialog may only consume the draft it submitted — never one the user
  // typed after closing and reopening.
  describe("stale-submit draft guard", () => {
    function renderCreatePanel(onClose = vi.fn()) {
      return renderModal(
        <CreateIssuePanel
          onClose={onClose}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );
    }

    async function startPendingCreate() {
      let resolveCreate!: (v: unknown) => void;
      mockCreateIssue.mockImplementationOnce(
        () => new Promise((resolve) => { resolveCreate = resolve; }),
      );
      const user = userEvent.setup();
      const onClose = vi.fn();
      const view = renderCreatePanel(onClose);
      await user.type(screen.getByPlaceholderText("Issue title"), "Draft A");
      fireEvent.keyDown(screen.getByPlaceholderText("Issue title"), {
        key: "Enter",
        metaKey: true,
      });
      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalled());
      return {
        view,
        onClose,
        finish: () =>
          act(async () => {
            resolveCreate({ id: "issue-9", identifier: "TES-9", title: "Draft A", status: "todo", labels: [] });
            await Promise.resolve();
          }),
      };
    }

    it("typing draft B while draft A's submit is pending survives the success (mounted)", async () => {
      const { onClose, finish } = await startPendingCreate();

      // The editor stays interactive during the request; a store write during
      // the flight replaces the singleton draft's object identity.
      mockDraftStore.draft = {
        ...emptyIssueDraft(),
        title: "Draft B",
      };

      await finish();

      expect(mockClearDraft).not.toHaveBeenCalled();
      // The dialog must not close/reset over the newer draft either.
      expect(onClose).not.toHaveBeenCalled();
      expect(mockDraftStore.draft.title).toBe("Draft B");
    });

    it("an untouched mounted submit still clears and closes", async () => {
      const { onClose, finish } = await startPendingCreate();

      await finish();

      expect(mockClearDraft).toHaveBeenCalled();
      expect(onClose).toHaveBeenCalled();
    });

    it("a late success does NOT clear a draft replaced after the dialog closed", async () => {
      const { view, finish } = await startPendingCreate();

      view.unmount();
      // The user reopened the dialog and typed draft B — the singleton store
      // now holds a different draft object than the submit snapshot.
      mockDraftStore.draft = {
        ...emptyIssueDraft(),
        title: "Draft B",
      };

      await finish();

      expect(mockClearDraft).not.toHaveBeenCalled();
      expect(mockDraftStore.draft.title).toBe("Draft B");
    });

    it("a late success still clears an untouched draft", async () => {
      const { view, finish } = await startPendingCreate();

      view.unmount();
      await finish();

      expect(mockClearDraft).toHaveBeenCalled();
    });
  });

  describe("upload submit gate", () => {
    /** Attach a file whose upload stays in flight until the caller releases it.
     *  Controls the coordinator's `api.uploadFile` promise (MUL-5181 L2). */
    function startPendingUpload() {
      let release!: (result: unknown) => void;
      mockApiUploadFile.mockImplementationOnce(
        () => new Promise((resolve) => { release = resolve; }),
      );
      fireEvent.click(screen.getByRole("button", { name: "Upload file" }));
      return { release: (result: unknown) => release(result) };
    }

    function renderPanel() {
      return renderModal(
        <CreateIssuePanel
          onClose={vi.fn()}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );
    }

    it("disables Create and shows Uploading… while an upload is in flight", async () => {
      const user = userEvent.setup();
      renderPanel();
      await user.type(screen.getByPlaceholderText("Issue title"), "Has a screenshot");

      const pending = startPendingUpload();

      const createButton = await screen.findByRole("button", { name: "Uploading..." });
      await waitFor(() => expect(createButton).toBeDisabled());
      expect(createButton).toHaveAttribute("aria-busy", "true");

      await act(async () => {
        pending.release({
          id: "att-1",
          url: "https://cdn/x.png",
          filename: "x.png",
          size_bytes: 1,
          content_type: "image/png",
        });
      });
      await waitFor(() =>
        expect(screen.getByRole("button", { name: "Create issue" })).not.toBeDisabled(),
      );
    });

    // Plain Enter in the title was removed as a create trigger in #5532 — it
    // fired from a half-typed title. MUL-4931 adds the explicit `send` chord
    // alongside it; plain Enter must stay inert.
    it("never submits create from plain Enter in the title", async () => {
      const user = userEvent.setup();
      renderPanel();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Has a screenshot");

      fireEvent.keyDown(title, { key: "Enter" });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("blocks the title send chord while an upload is in flight", async () => {
      const user = userEvent.setup();
      renderPanel();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Has a screenshot");

      startPendingUpload();

      // The chord bypasses the button, so the handler's own gate is what stops
      // this from serializing a description whose image hasn't landed yet.
      fireEvent.keyDown(title, { key: "Enter", metaKey: true });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("retries the refused original file through the description editor after starting the Business trial (MUL-10771)", async () => {
      const user = userEvent.setup();
      const { memberListOptions } = await import("@multica/core/workspace/queries");
      const { workspaceSubscriptionSummaryOptions } = await import("@multica/core/billing");

      const qc = new QueryClient({
        defaultOptions: { queries: { retry: false, staleTime: Infinity } },
      });
      qc.setQueryData(memberListOptions("ws-test").queryKey, [
        {
          id: "member-1",
          workspace_id: "ws-test",
          user_id: "user-1",
          role: "owner",
          created_at: "2026-06-01T00:00:00Z",
          name: "Alice",
          email: "alice@example.test",
          avatar_url: null,
        },
      ]);
      qc.setQueryData(workspaceSubscriptionSummaryOptions("ws-test").queryKey, {
        entitlement: {
          workspaceId: "ws-test",
          plan: "free",
          status: "active",
          seats: 1,
          limits: {
            autopilotRuns: { mode: "limited", limit: 10 },
            storageBytes: { mode: "limited", limit: 1_000_000_000 },
          },
          currentPeriodEnd: null,
          snapshotExpiresAt: null,
          version: 1,
        },
        billingInterval: null,
        humanMembers: 1,
        storageUpgrade: {
          seats: 1,
          proBytes: 10_000_000_000,
          businessBytes: 100_000_000_000,
          trialBytes: 100_000_000_000,
        },
        seatCapacity: null,
        cancelAtPeriodEnd: false,
        graceUntil: null,
        hasStripeCustomer: false,
        availableActions: {
          checkout: true,
          portal: false,
          purchaseSeats: false,
          changePlan: false,
          checkPlanChange: false,
          cancelScheduledPlanChange: false,
          purchaseAutopilotRuns: false,
          startTrial: true,
        },
        autopilotAddon: null,
        planChange: null,
        scheduledPlanChange: null,
        trial: null,
      });

      mockApiUploadFile
        .mockRejectedValueOnce(
          new ApiError("Storage limit reached", 403, "Forbidden", {
            code: "storage_limit_reached",
            used_bytes: 1_000_000_000,
            limit_bytes: 1_000_000_000,
          }),
        )
        .mockResolvedValueOnce({
          id: "22222222-3333-4444-5555-666666666666",
          workspace_id: "ws-test",
          issue_id: null,
          comment_id: null,
          chat_session_id: null,
          chat_message_id: null,
          uploader_type: "member",
          uploader_id: "user-1",
          filename: "test.txt",
          url: "https://cdn.example.test/test.txt",
          download_url: "https://cdn.example.test/test.txt",
          markdown_url:
            "https://app.example.test/api/attachments/22222222-3333-4444-5555-666666666666/download",
          content_type: "text/plain",
          size_bytes: 4,
          created_at: "2026-06-12T00:00:00Z",
        });
      mockStartWorkspaceTrial.mockResolvedValueOnce({
        entitlement: {
          plan: "business",
          seats: 1,
          limits: { storageBytes: { mode: "limited", limit: 50_000_000_000 } },
        },
        seatCapacity: null,
        availableActions: { purchaseSeats: false, startTrial: false },
      });

      renderModal(
        <CreateIssuePanel onClose={vi.fn()} isExpanded={false} setIsExpanded={vi.fn()} />,
        qc,
      );

      await user.click(screen.getByRole("button", { name: "Upload file" }));

      expect(await screen.findByText("test.txt wasn't uploaded")).toBeInTheDocument();
      const firstFile = mockApiUploadFile.mock.calls[0]?.[0];
      expect(firstFile).toBeInstanceOf(File);

      await user.click(screen.getByRole("button", { name: "Try free for 14 days" }));
      expect(await screen.findByText("Your Business trial has started")).toBeInTheDocument();
      expect(mockStartWorkspaceTrial).toHaveBeenCalledWith("storage_limit");

      await user.click(screen.getByRole("button", { name: "Upload again" }));

      await waitFor(() => expect(mockApiUploadFile).toHaveBeenCalledTimes(2));
      expect(mockApiUploadFile.mock.calls[1]?.[0]).toBe(firstFile);
      await waitFor(() => {
        expect(mockDraftStore.draft.attachments).toEqual(
          expect.arrayContaining([
            expect.objectContaining({
              status: "uploaded",
              filename: "test.txt",
              attachment: expect.objectContaining({
                id: "22222222-3333-4444-5555-666666666666",
              }),
            }),
          ]),
        );
      });
      expect(screen.queryByText("Your Business trial has started")).not.toBeInTheDocument();
    });
  });

  // MUL-4931 — create send shortcut.
  describe("send shortcut", () => {
    function renderPanel() {
      return renderModal(
        <CreateIssuePanel
          onClose={vi.fn()}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );
    }

    it("creates from the send chord in the title", async () => {
      const user = userEvent.setup();
      renderPanel();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Shortcut from title");

      fireEvent.keyDown(title, { key: "Enter", metaKey: true });

      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ title: "Shortcut from title" }),
      );
    });

    it("creates from the send chord in the description", async () => {
      const user = userEvent.setup();
      renderPanel();
      await user.type(screen.getByPlaceholderText("Issue title"), "Shortcut from body");
      const description = screen.getByPlaceholderText("Add description...");
      await user.type(description, "Body text");

      fireEvent.keyDown(description, { key: "Enter", ctrlKey: true });

      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "Shortcut from body",
          description: "Body text",
        }),
      );
    });

    it("leaves plain Enter in the description as a newline, not a create", async () => {
      const user = userEvent.setup();
      renderPanel();
      await user.type(screen.getByPlaceholderText("Issue title"), "Still typing");

      fireEvent.keyDown(screen.getByPlaceholderText("Add description..."), { key: "Enter" });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("focuses the title instead of silently doing nothing when it is empty", async () => {
      const user = userEvent.setup();
      renderPanel();
      const description = screen.getByPlaceholderText("Add description...");
      await user.type(description, "Body but no title");

      fireEvent.keyDown(description, { key: "Enter", metaKey: true });

      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
      // The shortcut path can't rely on the button's tooltip, so it has to say
      // where the problem is some other way.
      expect(screen.getByPlaceholderText("Issue title")).toHaveFocus();
    });

    it("creates once when the chord is pressed twice in the same tick", async () => {
      const user = userEvent.setup();
      // Hold the create open so both presses land inside the in-flight window.
      let release!: (v: unknown) => void;
      mockCreateIssue.mockImplementationOnce(
        () => new Promise((resolve) => { release = resolve; }),
      );
      renderPanel();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Double tap");

      // Both presses are dispatched inside ONE act, so React cannot re-render
      // between them and the second handler still closes over `submitting ===
      // false`. `fireEvent` would flush in between and hide the race — only a
      // ref that flips synchronously stops the second create here.
      await act(async () => {
        const press = () =>
          title.dispatchEvent(
            new KeyboardEvent("keydown", { key: "Enter", metaKey: true, bubbles: true }),
          );
        press();
        press();
      });

      await act(async () => {
        release({ id: "issue-1", identifier: "MUL-1", title: "Double tap", status: "todo" });
      });
      expect(mockCreateIssue).toHaveBeenCalledTimes(1);
    });

    it("renders the send keycaps on Create without renaming the button", async () => {
      const user = userEvent.setup();
      renderPanel();

      // Accessible name must stay the label alone — the keycaps are decorative.
      expect(screen.getByRole("button", { name: "Create issue" })).toBeInTheDocument();
      expect(document.querySelector("[data-slot='shortcut-keycaps']")).toBeInTheDocument();

      // And the affordance survives the empty → filled transition.
      await user.type(screen.getByPlaceholderText("Issue title"), "Now valid");
      expect(screen.getByRole("button", { name: "Create issue" })).toBeInTheDocument();
      expect(document.querySelector("[data-slot='shortcut-keycaps']")).toBeInTheDocument();
    });

    it("keeps Create focusable via aria-disabled while the title is empty", () => {
      renderPanel();
      const createButton = screen.getByRole("button", { name: "Create issue" });

      // Native `disabled` would drop it out of the tab order, hiding the
      // "Enter a title to create" tooltip from keyboard and SR users.
      expect(createButton).toHaveAttribute("aria-disabled", "true");
      expect(createButton).not.toBeDisabled();
      createButton.focus();
      expect(createButton).toHaveFocus();
    });
  });

  // MUL-6236 & MUL-11737 — unified responsive footer without mode switch.
  describe("responsive footer layout", () => {
    it("keeps upload/mic on the left and groups Create another + Create issue on the right without mode switch", () => {
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      expect(screen.queryByRole("button", { name: /Switch to Agent/i })).not.toBeInTheDocument();
      const create = screen.getByRole("button", { name: "Create issue" });
      const createAnother = screen.getByLabelText("Create another").closest("label");
      const rightGroup = create.parentElement;
      const footer = rightGroup?.parentElement;

      expect(rightGroup?.className).toContain("ml-auto");
      expect(createAnother?.parentElement).toBe(rightGroup);
      expect(footer?.className).toContain("flex-wrap");
    });
  });

  describe("parked creation & handoff-safe toast (MUL-11419)", () => {
    it("passes suppress_run when creating in a parked status and routes toast quick-start through workflow handoff confirmation", async () => {
      const user = userEvent.setup();
      mockUpdateIssue.mockReset();
      const openSpy = vi.spyOn(useModalStore.getState(), "open").mockImplementation(() => {});
      mockDraftStore.draft.status = "backlog";
      mockDraftStore.draft.assigneeType = "agent";
      mockDraftStore.draft.assigneeId = "bot";
      mockCreateIssue.mockResolvedValueOnce({
        id: "issue-parked-1",
        identifier: "MUL-99",
        title: "Parked task",
        status: "backlog",
        project_id: "proj-1",
        assignee_type: "agent",
        assignee_id: "bot",
        run_outcome: {
          target_type: "agent",
          target_id: "bot",
          status: "deferred",
          reason_code: "deferred",
        },
      });

      renderModal(<CreateIssueModal onClose={vi.fn()} />);
      await user.type(screen.getByPlaceholderText("Issue title"), "Parked task");
      await user.click(screen.getByRole("button", { name: "Create & park" }));

      await waitFor(() =>
        expect(mockCreateIssue).toHaveBeenCalledWith(
          expect.objectContaining({
            status: "backlog",
            assignee_type: "agent",
            assignee_id: "bot",
            suppress_run: true,
          }),
        ),
      );

      // Verify the unified warning toast offers "Move to Todo & start" as primary action.
      await waitFor(() => expect(mockToastWarning).toHaveBeenCalled());
      const [parkedTitle, parkedOpts] = mockToastWarning.mock.lastCall as [
        string,
        {
          action?: { label: string; onClick: () => void };
          cancel?: { label: string; onClick: () => void };
        },
      ];
      expect(parkedTitle).toBe("Issue created (paused in Backlog)");
      expect(parkedOpts.action?.label).toBe("Move to Todo & start");
      expect(parkedOpts.cancel?.label).toBe("View issue");
      parkedOpts.action?.onClick();

      expect(openSpy).toHaveBeenCalledWith("issue-workflow-handoff", {
        issueId: "issue-parked-1",
        identifier: "MUL-99",
        status: "todo",
      });
      expect(mockUpdateIssue).not.toHaveBeenCalled();
      openSpy.mockRestore();
    });

    it("surfaces run_suppressed as not started without offering Move to Todo & start", async () => {
      const user = userEvent.setup();
      mockDraftStore.draft.status = "backlog";
      mockDraftStore.draft.assigneeType = "agent";
      mockDraftStore.draft.assigneeId = "bot";
      mockCreateIssue.mockResolvedValueOnce({
        id: "issue-suppressed-1",
        identifier: "MUL-101",
        title: "Suppressed after concurrent toggle",
        status: "backlog",
        assignee_type: "agent",
        assignee_id: "bot",
        run_outcome: {
          target_type: "agent",
          target_id: "bot",
          status: "deferred",
          reason_code: "run_suppressed",
        },
      });

      renderModal(<CreateIssueModal onClose={vi.fn()} />);
      await user.type(screen.getByPlaceholderText("Issue title"), "Suppressed after concurrent toggle");
      await user.click(screen.getByRole("button", { name: "Create & park" }));

      await waitFor(() => expect(mockToastWarning).toHaveBeenCalled());
      const [suppressedTitle, suppressedOpts] = mockToastWarning.mock.lastCall as [
        string,
        { action?: { label: string } },
      ];
      expect(suppressedTitle).toBe("Issue created (not started)");
      expect(suppressedOpts.action?.label).toBe("View issue");
    });

    it("trusts server run_outcome over a stale local parked cache in the post-create toast", async () => {
      const user = userEvent.setup();
      mockDraftStore.draft.status = "backlog";
      mockDraftStore.draft.assigneeType = "agent";
      mockDraftStore.draft.assigneeId = "bot";
      mockCreateIssue.mockResolvedValueOnce({
        id: "issue-started-1",
        identifier: "MUL-100",
        title: "Already started",
        status: "backlog",
        assignee_type: "agent",
        assignee_id: "bot",
        run_outcome: {
          target_type: "agent",
          target_id: "bot",
          status: "queued",
          reason_code: "queued",
        },
      });

      renderModal(<CreateIssueModal onClose={vi.fn()} />);
      await user.type(screen.getByPlaceholderText("Issue title"), "Already started");
      await user.click(screen.getByRole("button", { name: "Create & park" }));

      await waitFor(() => expect(mockToastSuccess).toHaveBeenCalled());
      const [startedTitle, startedOpts] = mockToastSuccess.mock.lastCall as [
        string,
        { action?: { label: string } },
      ];
      expect(startedTitle).toBe("Issue created");
      expect(startedOpts.action?.label).toBe("View issue");
    });
  });

  describe("unified auto-title (MUL-11737)", () => {
    beforeEach(() => {
      configStore.getState().setIssueAutoTitleConfig({
        supported: true,
        llmEnabled: true,
      });
    });

    it("submits blank title + description with auto_title: true", async () => {
      const user = userEvent.setup();
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      expect(screen.getByPlaceholderText("Title (auto-generated if empty)")).toBeInTheDocument();
      await user.type(
        screen.getByPlaceholderText("Add description..."),
        "Fix webhook retry loop that spams 500s on timeout",
      );
      await user.click(screen.getByRole("button", { name: "Create issue" }));

      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "",
          auto_title: true,
          description: "Fix webhook retry loop that spams 500s on timeout",
        }),
      );
    });

    it("submits comment sub-issue with blank title + description using auto_title: true", async () => {
      const user = userEvent.setup();
      renderModal(
        <CreateIssuePanel
          onClose={vi.fn()}
          data={sourceContextPanelData()}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );

      await user.type(
        screen.getByPlaceholderText("Describe what to do with this context..."),
        "Follow up on the timeout regression discussed above",
      );
      await user.click(screen.getByRole("button", { name: "Create issue" }));

      await waitFor(() => expect(mockCreateCommentSubIssue).toHaveBeenCalledTimes(1));
      expect(mockCreateCommentSubIssue).toHaveBeenCalledWith(
        "comment-source",
        expect.objectContaining({
          mode: "manual",
          issue: expect.objectContaining({
            title: "",
            auto_title: true,
            description: "Follow up on the timeout regression discussed above",
          }),
        }),
      );
    });

    it("omits auto_title when the user enters an explicit title", async () => {
      const user = userEvent.setup();
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      await user.type(screen.getByPlaceholderText("Title (auto-generated if empty)"), "Explicit title");
      await user.type(screen.getByPlaceholderText("Add description..."), "Detailed body");
      await user.click(screen.getByRole("button", { name: "Create issue" }));

      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
      const payload = mockCreateIssue.mock.calls[0]?.[0];
      expect(payload.title).toBe("Explicit title");
      expect(payload.auto_title).toBeUndefined();
    });

    it("switches title placeholder to fallback copy when LLM is disabled", () => {
      configStore.getState().setIssueAutoTitleConfig({
        supported: true,
        llmEnabled: false,
      });
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      expect(
        screen.getByPlaceholderText("Title (derived from description if empty)"),
      ).toBeInTheDocument();
    });

    it("enables voice submit and Cmd/Ctrl+Enter submit from description without a title", async () => {
      const user = userEvent.setup();
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      expect(voiceOptions.last?.submit).toBeTypeOf("function");

      const description = screen.getByPlaceholderText("Add description...");
      await user.type(description, "Brain dump straight into description");
      fireEvent.keyDown(description, { key: "Enter", metaKey: true });

      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledTimes(1));
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "",
          auto_title: true,
          description: "Brain dump straight into description",
        }),
      );
    });

    it("suppresses remembered agent assignee when opening from a parked status column with an empty draft", () => {
      mockDraftStore.draft.assigneeType = "agent";
      mockDraftStore.draft.assigneeId = "bot";

      renderModal(<CreateIssueModal onClose={vi.fn()} data={{ status: "backlog" }} />);

      const bar = screen.getByTestId("quick-assignee-bar");
      expect(bar).toHaveAttribute("data-assignee-type", "none");
      expect(bar).toHaveAttribute("data-assignee-id", "none");
    });

    it("honors legacy agent_id and prompt opener data", async () => {
      const user = userEvent.setup();
      renderModal(
        <CreateIssueModal
          onClose={vi.fn()}
          data={{ agent_id: "bot", prompt: "Audit flaky tests" }}
        />,
      );

      const bar = screen.getByTestId("quick-assignee-bar");
      expect(bar).toHaveAttribute("data-assignee-type", "agent");
      expect(bar).toHaveAttribute("data-assignee-id", "bot");
      expect(screen.getByPlaceholderText("Add description...")).toHaveValue("Audit flaky tests");

      await user.click(screen.getByRole("button", { name: "Create issue" }));
      await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "",
          auto_title: true,
          description: "Audit flaky tests",
          assignee_type: "agent",
          assignee_id: "bot",
        }),
      ));
    });
  });
});
