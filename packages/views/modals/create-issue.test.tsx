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
import { useModalStore } from "@multica/core/modals";
import type { Issue } from "@multica/core/types";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enModals from "../locales/en/modals.json";
import enEditor from "../locales/en/editor.json";
import enIssues from "../locales/en/issues.json";

const TEST_RESOURCES = {
  // `editor` carries the shared upload-gate copy ("Uploading...").
  en: { common: enCommon, modals: enModals, editor: enEditor, issues: enIssues },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

const mockParentIssue = vi.hoisted(() => ({ value: null as Issue | null }));
const mockWorkspaceSettings = vi.hoisted(() => ({ value: {} as Record<string, unknown> }));
const mockPush = vi.hoisted(() => vi.fn());
const mockCreateIssue = vi.hoisted(() => vi.fn());
const mockUpdateIssue = vi.hoisted(() => vi.fn());
const mockRecordAssigneePick = vi.hoisted(() => vi.fn());
const assigneePickerProps = vi.hoisted(() => ({ recordPicks: undefined as boolean | undefined }));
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
const mockSetShared = vi.hoisted(() => vi.fn());
const mockSetManual = vi.hoisted(() => vi.fn());
const mockSetAgent = vi.hoisted(() => vi.fn());
const mockSetActiveMode = vi.hoisted(() => vi.fn());
const mockBeginBatchContinuation = vi.hoisted(() => vi.fn());
const mockClearDraft = vi.hoisted(() => vi.fn());
const mockEndBatchContinuation = vi.hoisted(() => vi.fn());
const mockSetLastAssignee = vi.hoisted(() => vi.fn());
const mockSetKeepOpen = vi.hoisted(() => vi.fn());
const mockToastCustom = vi.hoisted(() => vi.fn());
const mockToastDismiss = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
// Uploads flow through the module-level coordinator, which calls
// `api.uploadFile(file, ctx, signal)` (MUL-5181 L2). Tests drive uploads by
// mocking that call; it resolves a plain server Attachment row.
const mockApiUploadFile = vi.hoisted(() => vi.fn());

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
  shared: {
    projectId: undefined as string | undefined,
    priority: "none" as "none" | "low" | "medium" | "high" | "urgent",
    dueDate: null as string | null,
    attachments: [] as DraftUploadEntry[],
  },
  manual: {
    title: "",
    description: "",
    status: "todo" as string,
    startDate: null as string | null,
    assigneeType: undefined as "agent" | "squad" | "member" | undefined,
    assigneeId: undefined as string | undefined,
    assigneePick: undefined as { type: "agent" | "squad" | "member"; id: string } | undefined,
    labelIds: [] as string[],
    propertyValues: {} as Record<string, string | number | boolean | string[]>,
  },
  agent: {
    prompt: "",
    actorType: undefined as "agent" | "squad" | undefined,
    actorId: undefined as string | undefined,
  },
  activeMode: "manual" as "manual" | "agent",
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
  setShared: mockSetShared,
  setManual: mockSetManual,
  setAgent: mockSetAgent,
  setActiveMode: mockSetActiveMode,
  beginBatchContinuation: mockBeginBatchContinuation,
  endBatchContinuation: mockEndBatchContinuation,
  clearDraft: mockClearDraft,
  setLastAssignee: mockSetLastAssignee,
  hasDraft: () => !!(
    mockDraftStore.draft.manual.title ||
    mockDraftStore.draft.manual.description ||
    mockDraftStore.draft.agent.prompt ||
    Object.keys(mockDraftStore.draft.manual.propertyValues).length > 0 ||
    mockDraftStore.draft.shared.attachments.some((upload) =>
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

type ManualCreateField =
  | "status"
  | "priority"
  | "assignee"
  | "labels"
  | "project"
  | "due_date"
  | "start_date";

const DEFAULT_MANUAL_FIELDS: ManualCreateField[] = [
  "status",
  "priority",
  "assignee",
  "labels",
  "project",
];

const mockCreateSettingsStore = {
  manualCreateFields: DEFAULT_MANUAL_FIELDS as ManualCreateField[],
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

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useCurrentWorkspace: () => ({ name: "Test Workspace", settings: mockWorkspaceSettings.value }),
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/ws-test/issues/${id}`,
    settings: () => "/ws-test/settings",
  }),
}));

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
  useUpdateIssue: () => ({ mutate: mockUpdateIssue }),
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
    // Mirrors the real editor's `uploading` node attrs: the placeholder is in
    // the doc from before the await until the upload settles, and the host
    // hears about it through onUploadingChange.
    const inFlightRef = useRef(0);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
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
  // Surface onUpdate so tests can drive manual picks.
  AssigneePicker: ({ onUpdate, recordPicks }: {
    onUpdate: (u: { assignee_type: string; assignee_id: string }) => void;
    recordPicks?: boolean;
  }) => {
    assigneePickerProps.recordPicks = recordPicks;
    return (
      <div data-testid="assignee-picker">
        <button type="button" onClick={() => onUpdate({ assignee_type: "member", assignee_id: "alice" })}>pick alice</button>
        <button type="button" onClick={() => onUpdate({ assignee_type: "agent", assignee_id: "bot" })}>pick bot</button>
      </div>
    );
  },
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
  ProjectPicker: ({ projectId, onUpdate }: any) => (
    <button
      type="button"
      data-testid="project-picker"
      data-project-id={projectId ?? "none"}
      onClick={() => onUpdate({ project_id: "proj-1" })}
    >
      Project {projectId ?? "none"}
    </button>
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
  IssuePickerModal: () => null,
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
    custom: mockToastCustom,
    dismiss: mockToastDismiss,
    error: mockToastError,
  },
}));

import {
  CreateIssueModal,
  ManualCreatePanel,
} from "./create-issue";

function renderModal(element: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <I18nWrapper>
      <QueryClientProvider client={qc}>{element}</QueryClientProvider>
    </I18nWrapper>,
  );
}

describe("CreateIssueModal", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockListProjects.mockReset();
    mockParentIssue.value = null;
    mockWorkspaceSettings.value = {};
    mockQuickCreateStore.keepOpen = false;
    mockCreateSettingsStore.manualCreateFields = DEFAULT_MANUAL_FIELDS;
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
    mockSetShared.mockImplementation((patch: Partial<typeof mockDraftStore.draft.shared>) => {
      mockDraftStore.draft = {
        ...mockDraftStore.draft,
        shared: { ...mockDraftStore.draft.shared, ...patch },
      };
    });
    mockSetManual.mockImplementation((patch: Partial<typeof mockDraftStore.draft.manual>) => {
      mockDraftStore.draft = {
        ...mockDraftStore.draft,
        manual: { ...mockDraftStore.draft.manual, ...patch },
      };
    });
    mockSetAgent.mockImplementation((patch: Partial<typeof mockDraftStore.draft.agent>) => {
      mockDraftStore.draft = {
        ...mockDraftStore.draft,
        agent: { ...mockDraftStore.draft.agent, ...patch },
      };
    });
    mockBeginBatchContinuation.mockImplementation(() => {
      mockDraftStore.batchContinuationBaseline = mockDraftStore.draft;
    });
    const resetMockDraft = () => {
      const next = emptyIssueDraft();
      next.manual.assigneeType = mockDraftStore.lastAssigneeType;
      next.manual.assigneeId = mockDraftStore.lastAssigneeId;
      mockDraftStore.draft = next;
      mockDraftStore.batchContinuationBaseline = undefined;
    };
    mockClearDraft.mockImplementation(resetMockDraft);
    // Mirrors the store's close-time cleanup: nothing to end without a live
    // continuation snapshot (a source-context close restored the ordinary
    // draft), a continuation whose manual form is still what the reset wrote
    // loses only the status the batch inherited, and one the user actually
    // edited closes as it is — inherited status included. The agent slot and
    // `activeMode` stay out of the comparison: a mode switch is not an edit.
    mockEndBatchContinuation.mockImplementation(() => {
      const baseline = mockDraftStore.batchContinuationBaseline;
      if (!baseline) return;
      const { draft } = mockDraftStore;
      const unchanged =
        JSON.stringify({ shared: draft.shared, manual: draft.manual }) ===
        JSON.stringify({ shared: baseline.shared, manual: baseline.manual });
      if (unchanged) {
        mockDraftStore.draft = {
          ...draft,
          manual: { ...draft.manual, status: "todo" },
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

  it("applies selected parent fields to the submitted issue without replacing its scope", async () => {
    const user = userEvent.setup();
    mockParentIssue.value = {
      id: "parent-copy", identifier: "TES-10", priority: "high", labels: [],
      start_date: "2026-11-05", due_date: "2026-11-20", description: "Parent scope",
      properties: { "property-tier": "option-enterprise" },
    } as unknown as Issue;
    mockDraftStore.draft.manual.title = "Child scope";
    mockDraftStore.draft.manual.description = "Only implement validation";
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

  it("dictates into the description and leaves creating to the button", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.title = "Voice issue";
    mockDraftStore.draft.manual.description = "Steps:";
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
    expect(mockToastCustom).toHaveBeenCalledTimes(1);

    const renderToast = mockToastCustom.mock.calls[0]?.[0];
    expect(typeof renderToast).toBe("function");

    render(renderToast("toast-1"));

    expect(screen.getByText("Issue created")).toBeInTheDocument();
    expect(screen.getByText(/TES-123/)).toBeInTheDocument();
    expect(screen.getByText(/Ship create issue regression coverage/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "View issue" }));

    expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/TES-123");
    expect(mockToastDismiss).toHaveBeenCalledWith("toast-1");
  });

  it("holds a create without a project when the workspace requires one", async () => {
    const user = userEvent.setup();
    mockWorkspaceSettings.value = { require_issue_project: true };
    mockListProjects.mockResolvedValue({ projects: [{ id: "proj-1", title: "Web", archived_at: null }] });
    mockCreateSettingsStore.manualCreateFields = DEFAULT_MANUAL_FIELDS.filter((f) => f !== "project");

    renderModal(<CreateIssueModal onClose={vi.fn()} />);
    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Needs a project" },
    });
    const create = screen.getByRole("button", { name: "Create issue" });
    // The project field shows even when hidden in preferences.
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");
    expect(create).toHaveAttribute("aria-disabled", "true");
    await user.click(create);
    expect(mockCreateIssue).not.toHaveBeenCalled();

    await user.click(screen.getByTestId("project-picker"));
    // The button leaves its tooltip once ready, so query it again.
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Create issue" })).not.toHaveAttribute("aria-disabled"),
    );
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(expect.objectContaining({ project_id: "proj-1" })),
    );
  });

  it("lets a sub-issue through without its own project, since it takes the parent's", async () => {
    const user = userEvent.setup();
    mockWorkspaceSettings.value = { require_issue_project: true };

    renderModal(<CreateIssueModal onClose={vi.fn()} data={{ parent_issue_id: "parent-1" }} />);
    fireEvent.change(screen.getByPlaceholderText("Issue title"), {
      target: { value: "Child without its own project" },
    });
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({ parent_issue_id: "parent-1", project_id: undefined }),
      ),
    );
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
    expect(mockSetManual).toHaveBeenLastCalledWith({ title: "Ship the fix" });
    expect(screen.getByRole("button", { name: "Create issue" })).not.toHaveAttribute("aria-disabled");
  });

  it("records only the assignee picked by hand and finally submitted", async () => {
    const user = userEvent.setup();
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    // The picker leaves recording to the dialog.
    expect(assigneePickerProps.recordPicks).toBe(false);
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
    mockDraftStore.draft.manual.assigneeType = "member";
    mockDraftStore.draft.manual.assigneeId = "alice";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.type(screen.getByPlaceholderText("Issue title"), "Default assignee");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("member", "alice"));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();
  });

  it("does not record re-picking the prefilled assignee", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.assigneeType = "member";
    mockDraftStore.draft.manual.assigneeId = "alice";
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "pick alice" }));
    await user.type(screen.getByPlaceholderText("Issue title"), "Same assignee");
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() => expect(mockSetLastAssignee).toHaveBeenCalledWith("member", "alice"));
    expect(mockRecordAssigneePick).not.toHaveBeenCalled();
  });

  it("records a pick made while an earlier create was in flight with that later create", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.assigneeType = "member";
    mockDraftStore.draft.manual.assigneeId = "alice";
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
    mockDraftStore.draft.manual.assigneeType = "member";
    mockDraftStore.draft.manual.assigneeId = "alice";
    mockDraftStore.draft.manual.assigneePick = { type: "member", id: "alice" };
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
    mockDraftStore.draft.manual.labelIds = [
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
    mockDraftStore.draft.manual.labelIds = [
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

  it("keeps status, assignee, parent, and stage for the next issue in a batch", async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    mockQuickCreateStore.keepOpen = true;
    mockDraftStore.draft.manual.assigneeType = "member";
    mockDraftStore.draft.manual.assigneeId = "alice";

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
    expect(mockSetManual).toHaveBeenCalledWith({
      title: "",
      description: "",
      status: "in_progress",
      assigneeType: "member",
      assigneeId: "alice",
      startDate: null,
      labelIds: [],
      propertyValues: {},
    });
    expect(mockSetShared).toHaveBeenCalledWith({
      priority: "none",
      projectId: undefined,
      dueDate: null,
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
    expect(mockDraftStore.draft.manual.status).toBe("todo");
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
    expect(mockSetShared).toHaveBeenCalledWith({ priority: "high" });

    modal.unmount();

    // The explicit selection survives alongside this batch's todo status.
    expect(mockEndBatchContinuation).toHaveBeenCalledTimes(endsAfterSubmit + 1);
    expect(mockDraftStore.draft.shared.priority).toBe("high");
    expect(mockDraftStore.draft.manual.status).toBe("todo");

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

    expect(mockDraftStore.draft.manual.title).toBe("Unfinished next issue");
    expect(mockDraftStore.draft.manual.status).toBe("in_progress");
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
    mockDraftStore.draft.manual.propertyValues = {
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
    expect(mockDraftStore.draft.manual.propertyValues).toEqual({
      "property-tier": "option-enterprise",
    });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(mockSetManual).not.toHaveBeenCalledWith(
      expect.objectContaining({ propertyValues: expect.anything() }),
    );
    expect(mockSetIssueProperty).not.toHaveBeenCalled();
  });

  it.each(["ordinary", "comment-source"] as const)(
    "removes only the rejected unavailable property from the %s draft before a manual retry",
    async (path) => {
      const user = userEvent.setup();
      const onClose = vi.fn();
      mockDraftStore.draft.manual = {
        ...mockDraftStore.draft.manual,
        title: "Keep this draft",
        description: "Keep this body",
        assigneeType: "member",
        assigneeId: "user-1",
        propertyValues: {
          "property-stale": "old value",
          "property-tier": "option-enterprise",
        },
      };
      mockDraftStore.draft.shared.priority = "high";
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
          draft: { ...structuredClone(originalDraft), shared: { ...originalDraft.shared, attachments: [] } },
          isolatedDraftBackup: undefined,
        });
        mockSetManual.mockImplementation((patch: Partial<typeof mockDraftStore.draft.manual>) => {
          persistedStore.getState().setManual(patch);
          mockDraftStore.draft.manual = { ...mockDraftStore.draft.manual, ...patch };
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
        <ManualCreatePanel
          data={path === "comment-source" ? sourceContextPanelData() : undefined}
          onClose={onClose}
          onSwitchMode={vi.fn()}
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
      expect(submittedIssue(0).properties).toEqual(originalDraft.manual.propertyValues);
      expect(create).toHaveBeenCalledTimes(1);
      expect(onClose).not.toHaveBeenCalled();
      expect(mockClearDraft).not.toHaveBeenCalled();
      expect(mockToastError).not.toHaveBeenCalled();
      expect(screen.getByPlaceholderText("Issue title")).toHaveValue("Keep this draft");
      expect(screen.getByPlaceholderText("Add description...")).toHaveValue("Keep this body");
      const remainingProperties = { "property-tier": "option-enterprise" };
      expect(mockSetManual).toHaveBeenCalledWith({ propertyValues: remainingProperties });
      expect(mockDraftStore.draft).toEqual({
        ...originalDraft,
        manual: { ...originalDraft.manual, propertyValues: remainingProperties },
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
      mockDraftStore.draft.manual.title = "Keep this draft";
      mockDraftStore.draft.manual.propertyValues = { "property-stale": "old value" };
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
      expect(mockSetManual).not.toHaveBeenCalledWith(
        expect.objectContaining({ propertyValues: expect.anything() }),
      );
      expect(screen.queryByRole("alert")).not.toBeInTheDocument();
      expect(document.querySelector('[data-property-error="true"]')).toBeNull();
    },
  );

  it("does not treat an unloaded property catalog as an unavailable property", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.title = "Keep this draft";
    mockDraftStore.draft.manual.propertyValues = { "property-tier": "option-enterprise" };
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
    expect(mockDraftStore.draft.manual.propertyValues).toEqual({ "property-tier": "option-enterprise" });
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it("preserves edits made while the unavailable-property error is pending", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.title = "Draft before submit";
    mockDraftStore.draft.manual.propertyValues = {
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
    expect(mockDraftStore.draft.manual.title).toBe("Draft before submit with new edits");
    expect(mockDraftStore.draft.manual.propertyValues).toEqual({ "property-tier": "option-enterprise" });
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(mockCreateIssue).toHaveBeenNthCalledWith(2, expect.objectContaining({
      title: "Draft before submit with new edits",
      properties: { "property-tier": "option-enterprise" },
    }));
  });

  it("does not remove a property from a reopened draft after a late rejection", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.title = "Draft before submit";
    mockDraftStore.draft.manual.propertyValues = { "property-stale": "old value" };
    let rejectCreate!: (error: Error) => void;
    mockCreateIssue.mockImplementationOnce(() => new Promise((_, reject) => { rejectCreate = reject; }));
    const view = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    await screen.findByText("Customer tier");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    view.unmount();
    mockDraftStore.draft.manual.title = "Reopened draft";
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

  it("persists manual-mode uploads in the issue draft", async () => {
    const user = userEvent.setup();

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await user.click(screen.getByRole("button", { name: "Upload file" }));

    // Coordinator flow (MUL-5181 L2): a placeholder is written at pick time,
    // then settles into an `uploaded` entry carrying the server row.
    await waitFor(() => {
      const uploads = mockDraftStore.draft.shared.attachments;
      expect(uploads).toHaveLength(1);
      expect(uploads[0]).toMatchObject({ status: "uploaded", filename: "shot.png" });
      expect(uploads[0]?.attachment?.id).toBe("11111111-2222-3333-4444-555555555555");
    });
    // The response-scoped signed download_url must never be persisted — the
    // draft survives dialog closes, and a stale signature would 403 the
    // preview on reopen. Durable render paths re-resolve via markdown_url.
    expect(mockDraftStore.draft.shared.attachments[0]?.attachment?.download_url).toBe("");
  });

  it("reuses draft attachments after reopening manual create so pasted images can render and bind", async () => {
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
    mockDraftStore.draft.manual.title = "Image draft";
    mockDraftStore.draft.manual.description = `![shot.png](${attachment.markdown_url})`;
    mockDraftStore.draft.shared.attachments = [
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
    mockDraftStore.draft.manual.title = "Image draft";
    mockDraftStore.draft.manual.description = `![kept.png](${referenced.markdown_url})`;
    mockDraftStore.draft.shared.attachments = [wrap(referenced), wrap(deleted)];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await waitFor(() => {
      expect(mockSetShared).toHaveBeenCalledWith({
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
    mockDraftStore.draft.manual.title = "Reopened";
    mockDraftStore.draft.shared.attachments = [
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
      expect(mockSetShared).toHaveBeenCalledWith({
        attachments: [expect.objectContaining({ clientUploadId: "c-flight" })],
      });
    });
  });

  // Manual → agent must seed the agent actor from the picked squad. Without
  // this the agent panel silently falls back to the persisted actor / first
  // visible agent and the user loses the squad they just chose in manual.
  it("seeds the agent actor from the picked squad when switching to agent mode", async () => {
    mockDraftStore.draft.manual.assigneeType = "squad";
    mockDraftStore.draft.manual.assigneeId = "squad-1";
    const user = userEvent.setup();
    const onSwitchMode = vi.fn();

    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={onSwitchMode}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "Refactor auth");
    await user.click(screen.getByRole("button", { name: /Switch to Agent/i }));

    expect(onSwitchMode).toHaveBeenCalledTimes(1);
    // Prompt assist-init + squad actor land in the unified agent draft.
    expect(mockSetAgent).toHaveBeenCalledWith({ prompt: "Refactor auth" });
    expect(mockSetAgent).toHaveBeenCalledWith({
      actorType: "squad",
      actorId: "squad-1",
    });
    // Actor rides the store, not the carry; no parent here → carry is null.
    expect(onSwitchMode.mock.calls[0]?.[0]).toBeNull();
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

    await waitFor(() => expect(mockToastCustom).toHaveBeenCalledTimes(1));
    expect(mockToastError).not.toHaveBeenCalled();
    expect(onClose).not.toHaveBeenCalled();

    const renderToast = mockToastCustom.mock.calls[0]?.[0];
    expect(typeof renderToast).toBe("function");
    render(renderToast("toast-dup"));

    expect(screen.getByText("Duplicate issue")).toBeInTheDocument();
    expect(screen.getByText(/MUL-7/)).toBeInTheDocument();
    expect(screen.getByText(/Login bug/)).toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "View existing issue" }));
    expect(mockPush).toHaveBeenCalledWith("/ws-test/issues/MUL-7");
    expect(mockToastDismiss).toHaveBeenCalledWith("toast-dup");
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
    expect(mockToastCustom).not.toHaveBeenCalled();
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

  // Manual → agent must preserve the picked project. It now rides the shared
  // draft slot rather than the carry: the switch commits the (data-seeded)
  // project into `shared` so the agent panel reads it from there.
  it("commits the picked project to the shared draft when switching to agent mode", async () => {
    const user = userEvent.setup();
    const onSwitchMode = vi.fn();

    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={onSwitchMode}
        data={{ project_id: "proj-1" }}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "Refactor auth");

    await user.click(screen.getByRole("button", { name: /Switch to Agent/i }));

    expect(onSwitchMode).toHaveBeenCalledTimes(1);
    expect(mockSetShared).toHaveBeenCalledWith(
      expect.objectContaining({ projectId: "proj-1" }),
    );
    expect(mockSetAgent).toHaveBeenCalledWith({ prompt: "Refactor auth" });
  });

  // A project deleted or archived since it was picked (e.g. a failed Quick
  // Create recovered from the inbox, #12639) takes no new issues. Once the
  // project list loads it is cleared, from the draft too, so the picker and
  // the create agree instead of the server rejecting the create.
  it("clears a drafted project that no longer exists once the projects list loads", async () => {
    mockDraftStore.draft.shared.projectId = "proj-gone";
    mockListProjects.mockResolvedValue({ projects: [] });

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    await waitFor(() =>
      expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none"),
    );
    expect(mockSetShared).toHaveBeenCalledWith({ projectId: undefined });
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

  it("restores an unfinished project selection after manual create remounts", async () => {
    const user = userEvent.setup();

    const firstOpen = renderModal(<CreateIssueModal onClose={vi.fn()} />);
    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "none");

    await user.click(screen.getByTestId("project-picker"));
    expect(mockSetShared).toHaveBeenCalledWith({ projectId: "proj-1" });

    firstOpen.unmount();
    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByTestId("project-picker")).toHaveAttribute("data-project-id", "proj-1");
  });

  // Manual → agent must forward parent_issue_id when the modal was opened
  // from "Add sub issue". Before this, the agent panel received no parent
  // context and the new issue was filed as a standalone — silently dropping
  // the sub-issue intent set by openCreateSubIssue. The parent_issue_identifier
  // tags along so the agent panel can render a "Sub-issue of MUL-XX" chip
  // without an extra round-trip.
  //
  // The identifier fallback matters here: the mocked issueDetailOptions
  // resolves to null (parent query not hydrated), so without the
  // `data.parent_issue_identifier` fallback the agent chip would render as
  // "Sub-issue of " with an empty tail. The UUID alone still wires the
  // sub-issue relationship correctly, but the visible affordance breaks.
  it("forwards parent_issue_id and falls back to seeded identifier when switching to agent mode", async () => {
    const user = userEvent.setup();
    const onSwitchMode = vi.fn();

    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={onSwitchMode}
        data={{
          parent_issue_id: "parent-uuid-1",
          parent_issue_identifier: "MUL-2534",
        }}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "Refactor auth");
    await user.click(screen.getByRole("button", { name: /Switch to Agent/i }));

    expect(onSwitchMode).toHaveBeenCalledTimes(1);
    // The parent context is not persisted (a per-invocation intent), so it
    // still rides the carry channel. The prompt rides the store now.
    expect(onSwitchMode.mock.calls[0]?.[0]).toEqual({
      parent_issue_id: "parent-uuid-1",
      parent_issue_identifier: "MUL-2534",
    });
    expect(mockSetAgent).toHaveBeenCalledWith({ prompt: "Refactor auth" });
  });

  it("keeps captured context separate from the upstream description scroller", () => {
    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={vi.fn()}
        data={sourceContextPanelData()}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    const description = screen.getByPlaceholderText("Add description...").parentElement;
    const sourceContext = document.querySelector<HTMLElement>('[data-slot="source-context-preview"]');

    expect(description).toHaveClass(
      "relative",
      "flex",
      "flex-1",
      "min-h-0",
      "overflow-y-auto",
      "px-5",
    );
    expect(sourceContext).toHaveClass("shrink-0");
    expect(description?.parentElement).toBe(sourceContext?.parentElement);
    expect(description?.nextElementSibling).toBe(sourceContext);
    expect(description).not.toContainElement(sourceContext);
  });

  it("locks only a source-context parent and leaves ordinary parent controls unchanged", async () => {
    const user = userEvent.setup();
    const contextRender = renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={vi.fn()}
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
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={vi.fn()}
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

  it("submits source-context manual create through the dedicated endpoint", async () => {
    const user = userEvent.setup();
    mockDraftStore.draft.manual.propertyValues = {
      "property-tier": "option-enterprise",
    };
    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={vi.fn()}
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
    mockCreateSettingsStore.manualCreateFields = ["status", "priority", "assignee", "project"];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.queryByTestId("label-picker")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: /Set labels/i }));

    const picker = await screen.findByTestId("label-picker");
    expect(picker).toHaveAttribute("data-open", "true");

    await user.click(picker);

    expect(screen.queryByTestId("label-picker")).not.toBeInTheDocument();
  });

  it("keeps a hidden field on the toolbar while it holds a value", () => {
    mockCreateSettingsStore.manualCreateFields = ["status", "priority", "assignee", "project"];
    mockDraftStore.draft.manual.labelIds = ["label-1"];

    renderModal(<CreateIssueModal onClose={vi.fn()} />);

    expect(screen.getByTestId("label-picker")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Set labels/i })).not.toBeInTheDocument();
  });

  it("renders due date inline when enabled in Settings → Preferences → Issue creation", () => {
    mockCreateSettingsStore.manualCreateFields = [...DEFAULT_MANUAL_FIELDS, "due_date"];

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

  // MUL-5181: switching to agent must PRESERVE the manual draft. The agent
  // prompt is assist-init'd from title + description (a one-time convenience
  // when the agent slot is empty), but the manual title/description are left
  // untouched so a later agent→manual switch restores them verbatim — no
  // concatenate-then-clear, no duplication on round-trips.
  it("assist-inits the agent prompt from title and description without clearing the manual draft", async () => {
    const user = userEvent.setup();

    renderModal(
      <ManualCreatePanel
        onClose={vi.fn()}
        onSwitchMode={vi.fn()}
        isExpanded={false}
        setIsExpanded={vi.fn()}
      />,
    );

    await user.type(screen.getByPlaceholderText("Issue title"), "Update");
    await user.type(screen.getByPlaceholderText("Add description..."), "Some body");

    mockSetManual.mockClear();
    mockSetAgent.mockClear();
    await user.click(screen.getByRole("button", { name: /Switch to Agent/i }));

    // Agent prompt seeded from the manual content...
    expect(mockSetAgent).toHaveBeenCalledWith({ prompt: "Update\n\nSome body" });
    // ...and the manual slot is never cleared.
    expect(mockSetManual).not.toHaveBeenCalledWith(
      expect.objectContaining({ title: "" }),
    );
    expect(mockSetManual).not.toHaveBeenCalledWith(
      expect.objectContaining({ description: "" }),
    );
  });

  // MUL-4808 — manual create had no upload gate at all: Create, Enter on the
  // title, and Switch to Agent would each fix the draft while an image was
  // still uploading, dropping it from the description with no warning.
  // MUL-5181 P0: the issue draft is a SINGLETON store. A submit that outlives
  // its dialog may only consume the draft it submitted — never one the user
  // typed after closing and reopening.
  describe("stale-submit draft guard", () => {
    function renderManualPanel(onClose = vi.fn()) {
      return renderModal(
        <ManualCreatePanel
          onClose={onClose}
          onSwitchMode={vi.fn()}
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
      const view = renderManualPanel(onClose);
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
        manual: { ...emptyIssueDraft().manual, title: "Draft B" },
      };

      await finish();

      expect(mockClearDraft).not.toHaveBeenCalled();
      // The dialog must not close/reset over the newer draft either.
      expect(onClose).not.toHaveBeenCalled();
      expect(mockDraftStore.draft.manual.title).toBe("Draft B");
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
        manual: { ...emptyIssueDraft().manual, title: "Draft B" },
      };

      await finish();

      expect(mockClearDraft).not.toHaveBeenCalled();
      expect(mockDraftStore.draft.manual.title).toBe("Draft B");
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

    function renderManual(onSwitchMode = vi.fn()) {
      const view = renderModal(
        <ManualCreatePanel
          onClose={vi.fn()}
          onSwitchMode={onSwitchMode}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );
      return { ...view, onSwitchMode };
    }

    it("disables Create and shows Uploading… while an upload is in flight", async () => {
      const user = userEvent.setup();
      renderManual();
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
    it("never submits manual create from plain Enter in the title", async () => {
      const user = userEvent.setup();
      renderManual();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Has a screenshot");

      fireEvent.keyDown(title, { key: "Enter" });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("blocks the title send chord while an upload is in flight", async () => {
      const user = userEvent.setup();
      renderManual();
      const title = screen.getByPlaceholderText("Issue title");
      await user.type(title, "Has a screenshot");

      startPendingUpload();

      // The chord bypasses the button, so the handler's own gate is what stops
      // this from serializing a description whose image hasn't landed yet.
      fireEvent.keyDown(title, { key: "Enter", metaKey: true });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("blocks Switch to Agent while an upload is in flight", async () => {
      const user = userEvent.setup();
      const onSwitchMode = vi.fn();
      renderManual(onSwitchMode);
      await user.type(screen.getByPlaceholderText("Issue title"), "Has a screenshot");

      startPendingUpload();

      // The switch packs the description into an agent prompt and clears the
      // manual draft — doing that mid-upload loses the image for good.
      const switchButton = screen.getByRole("button", { name: /Switch to Agent/i });
      await waitFor(() => expect(switchButton).toBeDisabled());
      fireEvent.click(switchButton);
      expect(onSwitchMode).not.toHaveBeenCalled();
    });
  });

  // MUL-4931 — manual create had no submit shortcut at all, while agent create
  // has had one all along.
  describe("send shortcut", () => {
    function renderManual() {
      return renderModal(
        <ManualCreatePanel
          onClose={vi.fn()}
          onSwitchMode={vi.fn()}
          isExpanded={false}
          setIsExpanded={vi.fn()}
        />,
      );
    }

    it("creates from the send chord in the title", async () => {
      const user = userEvent.setup();
      renderManual();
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
      renderManual();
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
      renderManual();
      await user.type(screen.getByPlaceholderText("Issue title"), "Still typing");

      fireEvent.keyDown(screen.getByPlaceholderText("Add description..."), { key: "Enter" });
      await Promise.resolve();
      expect(mockCreateIssue).not.toHaveBeenCalled();
    });

    it("focuses the title instead of silently doing nothing when it is empty", async () => {
      const user = userEvent.setup();
      renderManual();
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
      renderManual();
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
      renderManual();

      // Accessible name must stay the label alone — the keycaps are decorative.
      expect(screen.getByRole("button", { name: "Create issue" })).toBeInTheDocument();
      expect(document.querySelector("[data-slot='shortcut-keycaps']")).toBeInTheDocument();

      // And the affordance survives the empty → filled transition.
      await user.type(screen.getByPlaceholderText("Issue title"), "Now valid");
      expect(screen.getByRole("button", { name: "Create issue" })).toBeInTheDocument();
      expect(document.querySelector("[data-slot='shortcut-keycaps']")).toBeInTheDocument();
    });

    it("keeps Create focusable via aria-disabled while the title is empty", () => {
      renderManual();
      const createButton = screen.getByRole("button", { name: "Create issue" });

      // Native `disabled` would drop it out of the tab order, hiding the
      // "Enter a title to create" tooltip from keyboard and SR users.
      expect(createButton).toHaveAttribute("aria-disabled", "true");
      expect(createButton).not.toBeDisabled();
      createButton.focus();
      expect(createButton).toHaveFocus();
    });
  });

  // MUL-6236 — the manual panel shares the agent panel's phone treatment; it
  // is one tap away behind "Switch to Manual", so it hit the same bugs.
  describe("phone layout", () => {

    it("keeps every footer control a direct child of the grid container", () => {
      renderModal(<CreateIssueModal onClose={vi.fn()} />);

      const switchToAgent = screen.getByRole("button", { name: /Switch to Agent/i });
      const create = screen.getByRole("button", { name: "Create issue" });

      // Grid placement only sees direct children — re-wrapping either control
      // collapses the 2x2 phone footer back to one jammed row.
      const footer = switchToAgent.parentElement;
      expect(footer?.className).toContain("grid-cols-[auto_1fr]");
      expect(footer?.className).toContain("sm:flex");
      expect(create.parentElement).toBe(footer);
      expect(create.className).toContain("justify-self-end");
    });
  });

  describe("parked creation & handoff-safe toast (MUL-11419)", () => {
    it("passes suppress_run when creating in a parked status and routes toast quick-start through workflow handoff confirmation", async () => {
      const user = userEvent.setup();
      mockUpdateIssue.mockReset();
      const openSpy = vi.spyOn(useModalStore.getState(), "open").mockImplementation(() => {});
      mockDraftStore.draft.manual.status = "backlog";
      mockDraftStore.draft.manual.assigneeType = "agent";
      mockDraftStore.draft.manual.assigneeId = "bot";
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

      // Render the custom toast produced by onSubmit and click "Move to Todo & start".
      const renderToast = mockToastCustom.mock.lastCall?.[0] as ((id: string) => ReactElement) | undefined;
      expect(renderToast).toBeTypeOf("function");
      const toastView = render(<I18nWrapper>{renderToast!("toast-1")}</I18nWrapper>);
      expect(toastView.getByText("Issue created (paused in Backlog)")).toBeInTheDocument();
      await user.click(toastView.getByRole("button", { name: "Move to Todo & start" }));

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
      mockDraftStore.draft.manual.status = "backlog";
      mockDraftStore.draft.manual.assigneeType = "agent";
      mockDraftStore.draft.manual.assigneeId = "bot";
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

      await waitFor(() => expect(mockToastCustom).toHaveBeenCalled());
      const renderToast = mockToastCustom.mock.lastCall?.[0] as ((id: string) => ReactElement) | undefined;
      const toastView = render(<I18nWrapper>{renderToast!("toast-suppressed")}</I18nWrapper>);
      expect(toastView.getByText("Issue created (not started)")).toBeInTheDocument();
      expect(toastView.queryByRole("button", { name: "Move to Todo & start" })).not.toBeInTheDocument();
    });

    it("trusts server run_outcome over a stale local parked cache in the post-create toast", async () => {
      const user = userEvent.setup();
      mockDraftStore.draft.manual.status = "backlog";
      mockDraftStore.draft.manual.assigneeType = "agent";
      mockDraftStore.draft.manual.assigneeId = "bot";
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

      await waitFor(() => expect(mockToastCustom).toHaveBeenCalled());
      const renderToast = mockToastCustom.mock.lastCall?.[0] as ((id: string) => ReactElement) | undefined;
      const toastView = render(<I18nWrapper>{renderToast!("toast-2")}</I18nWrapper>);
      expect(toastView.getByText("Issue created")).toBeInTheDocument();
      expect(toastView.queryByRole("button", { name: "Move to Todo & start" })).not.toBeInTheDocument();
    });
  });
});
