// @vitest-environment jsdom
// Store-backed lifecycle tests cover keep-open continuations and
// parent-before-child layout cleanup without mocking the draft store.
import { forwardRef, useEffect, useImperativeHandle, useRef, useState, type ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

type VoiceOptions = { insert: (text: string) => boolean; submit?: () => void };
const voiceOptions = vi.hoisted(() => ({ last: null as VoiceOptions | null }));
const editorDebounce = vi.hoisted(() => ({ hold: false }));
const focusDescription = vi.hoisted(() => vi.fn());

vi.mock("../voice", () => ({
  useComposerVoice: (options: VoiceOptions) => {
    voiceOptions.last = options;
    return { rootRef: () => {}, onFocusCapture: () => {} };
  },
  VoiceDialogFooter: ({ children }: { children: ReactNode }) => children,
  VoiceMicButton: () => null,
}));

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enModals from "../locales/en/modals.json";
import enEditor from "../locales/en/editor.json";
import enIssues from "../locales/en/issues.json";

const TEST_RESOURCES = {
  en: { common: enCommon, modals: enModals, editor: enEditor, issues: enIssues },
};

const { SOURCE_CONTEXT_PREVIEW } = vi.hoisted(() => ({
  SOURCE_CONTEXT_PREVIEW: {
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
}));

const mockCreateIssue = vi.hoisted(() => vi.fn());
const mockCreateCommentSubIssue = vi.hoisted(() => vi.fn());
const mockListProperties = vi.hoisted(() => vi.fn());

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

vi.mock("../navigation/context", () => ({
  useNavigation: () => ({ push: vi.fn() }),
  useOptionalNavigation: () => ({ push: vi.fn() }),
}));

vi.mock("@multica/core/paths", () => ({
  issueRouteRef: (issue: { id: string; identifier?: string | null }) => issue.identifier || issue.id,
  useCurrentWorkspace: () => ({ name: "Test Workspace" }),
  useWorkspacePaths: () => ({
    issueDetail: (id: string) => `/ws-test/issues/${id}`,
    settings: () => "/ws-test/settings",
  }),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-test",
}));

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1" } };
  return {
    useAuthStore: Object.assign(
      (selector: (s: typeof state) => unknown) => selector(state),
      { getState: () => state },
    ),
  };
});

vi.mock("@multica/core/issues/queries", () => ({
  issueDetailOptions: (wsId: string, id: string) => ({
    queryKey: ["issues", wsId, "detail", id],
    queryFn: () => Promise.resolve(null),
  }),
  childIssuesOptions: (wsId: string, id: string) => ({
    queryKey: ["issues", wsId, "children", id],
    queryFn: () => Promise.resolve([]),
  }),
  sourceContextPreviewOptions: (wsId: string, anchorCommentId: string) => ({
    queryKey: ["issues", wsId, "source-context", anchorCommentId],
    queryFn: () => Promise.resolve(SOURCE_CONTEXT_PREVIEW),
  }),
}));

vi.mock("../issues/hooks/use-issue-trigger-preview", () => ({
  useIssueTriggerPreview: () => ({ triggers: [], totalCount: 0, isLoading: false }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Agent" }),
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("@multica/core/issues/mutations", () => ({
  useCreateIssue: () => ({ mutateAsync: mockCreateIssue }),
  useCreateCommentSubIssue: () => ({
    mutateAsync: ({ anchorCommentId, data }: { anchorCommentId: string; data: unknown }) =>
      mockCreateCommentSubIssue(anchorCommentId, data),
  }),
  useUpdateIssue: () => ({ mutate: vi.fn() }),
}));

vi.mock("@multica/core/labels", () => ({
  useAttachLabelToIssue: () => ({ mutateAsync: vi.fn() }),
}));

vi.mock("@multica/core/properties", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/properties")>();
  return {
    ...actual,
    useSetIssueProperty: () => ({ mutateAsync: vi.fn() }),
  };
});

vi.mock("@multica/core/api", async () => {
  const { parseWithFallback } = await vi.importActual<typeof import("@multica/core/api/schema")>(
    "@multica/core/api/schema",
  );
  const { DuplicateIssueErrorBodySchema } = await vi.importActual<
    typeof import("@multica/core/api/schemas")
  >("@multica/core/api/schemas");
  return {
    api: {
      listProperties: mockListProperties,
      listAgents: async () => [
        { id: "agent-default", name: "Default Agent", owner_id: "user-1", runtime_id: "runtime-1", archived_at: null },
        { id: "agent-x", name: "Agent X", owner_id: "user-1", runtime_id: "runtime-1", archived_at: null },
      ],
      listMembers: async () => [{ user_id: "user-1", name: "Alice", role: "admin" }],
      listSquads: async () => [],
      listRuntimes: async () => [{ id: "runtime-1", metadata: { cli_version: "1.2.3" } }],
      listProjects: async () => ({
        projects: [{ id: "proj-1", title: "Web", archived_at: null }],
      }),
      uploadFile: vi.fn(),
    },
    ApiError,
    parseWithFallback,
    DuplicateIssueErrorBodySchema,
  };
});

vi.mock("../editor", async () => {
  const uploadGate = await vi.importActual<typeof import("../editor/use-upload-gate")>(
    "../editor/use-upload-gate",
  );
  const composer = await vi.importActual<typeof import("../editor/use-composer-submit")>(
    "../editor/use-composer-submit",
  );

  const ContentEditor = forwardRef(({ defaultValue, onUpdate, placeholder, flushPendingOnUnmount }: any, ref: any) => {
    const valueRef = useRef(defaultValue || "");
    const [value, setValue] = useState(defaultValue || "");
    const latestRef = useRef({ onUpdate, flushPendingOnUnmount });
    latestRef.current = { onUpdate, flushPendingOnUnmount };
    const pendingRef = useRef(false);
    useEffect(() => () => {
      if (!pendingRef.current || !latestRef.current.flushPendingOnUnmount) return;
      pendingRef.current = false;
      latestRef.current.onUpdate?.(valueRef.current);
    }, []);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
      flushPendingUpdate: () => {
        if (!pendingRef.current) return undefined;
        pendingRef.current = false;
        return valueRef.current;
      },
      clearContent: () => {
        pendingRef.current = false;
        valueRef.current = "";
        setValue("");
      },
      hasActiveUploads: () => false,
      focus: focusDescription,
      insertUploadPlaceholder: () => true,
      settleUploadPlaceholder: () => false,
    }));
    return (
      <textarea
        value={value}
        placeholder={placeholder}
        onChange={(e) => {
          pendingRef.current = true;
          valueRef.current = e.target.value;
          setValue(e.target.value);
          if (!editorDebounce.hold) onUpdate?.(e.target.value);
        }}
      />
    );
  });
  ContentEditor.displayName = "ContentEditor";

  const TitleEditor = forwardRef(
    ({ defaultValue, placeholder, onChange, onSubmit }: any, ref: any) => {
      const valueRef = useRef(defaultValue || "");
      const [value, setValue] = useState(defaultValue || "");
      const inputRef = useRef<HTMLInputElement>(null);
      useImperativeHandle(ref, () => ({
        getText: () => valueRef.current,
        focus: () => inputRef.current?.focus(),
        focusAtCoords: () => inputRef.current?.focus(),
      }));
      return (
        <input
          ref={inputRef}
          value={value}
          placeholder={placeholder}
          onChange={(e) => {
            valueRef.current = e.target.value;
            setValue(e.target.value);
            onChange?.(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter") onSubmit?.();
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
  StatusPicker: ({ onUpdate }: { onUpdate: (u: { status: string }) => void }) => (
    <button type="button" data-testid="status-picker" onClick={() => onUpdate({ status: "done" })} />
  ),
  PriorityPicker: ({ onUpdate }: { onUpdate: (u: { priority: string }) => void }) => (
    <button type="button" data-testid="priority-picker" onClick={() => onUpdate({ priority: "high" })} />
  ),
  PriorityIcon: () => null,
  StagePicker: () => <div data-testid="stage-picker" />,
  StartDatePicker: () => <div data-testid="start-date-picker" />,
  DueDatePicker: () => <div data-testid="due-date-picker" />,
  LabelPicker: () => <div data-testid="label-picker" />,
}));

vi.mock("./quick-assignee-bar", () => ({
  QuickAssigneeBar: ({
    assigneeId,
    onChange,
  }: {
    assigneeId?: string;
    onChange: (type?: "member" | "agent" | "squad", id?: string) => void;
  }) => (
    <div data-testid="quick-assignee-bar" data-assignee-id={assigneeId ?? "none"}>
      <button type="button" onClick={() => onChange(undefined, undefined)}>Clear assignee</button>
      <button type="button" onClick={() => onChange("member", "alice")}>Assign Alice</button>
      <button type="button" onClick={() => onChange("agent", "agent-x")}>Assign Agent X</button>
    </div>
  ),
}));

vi.mock("../projects/components/project-picker", () => ({
  ProjectPicker: () => <div data-testid="project-picker" />,
}));

vi.mock("@multica/ui/components/ui/dialog", () => ({
  Dialog: ({ children }: { children: ReactNode }) => <div>{children}</div>,
  DialogContent: ({ children, className }: { children: ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
  DialogTitle: ({ children, className }: { children: ReactNode; className?: string }) => (
    <div className={className}>{children}</div>
  ),
}));

vi.mock("@multica/ui/components/ui/dropdown-menu", () => {
  const Pass = ({ children }: { children: ReactNode }) => <>{children}</>;
  return {
    DropdownMenu: Pass,
    DropdownMenuTrigger: ({ render }: { render: ReactNode }) => <>{render}</>,
    DropdownMenuContent: Pass,
    DropdownMenuItem: ({ children, onClick }: { children: ReactNode; onClick?: () => void }) => (
      <button type="button" onClick={onClick}>{children}</button>
    ),
    DropdownMenuSeparator: () => null,
    DropdownMenuSub: Pass,
    DropdownMenuSubTrigger: Pass,
    DropdownMenuSubContent: Pass,
  };
});

vi.mock("@multica/ui/components/ui/tooltip", () => {
  const Pass = ({ children }: { children: ReactNode }) => <>{children}</>;
  return {
    Tooltip: Pass,
    TooltipTrigger: ({ render }: { render: ReactNode }) => <>{render}</>,
    TooltipContent: Pass,
    TooltipProvider: Pass,
  };
});

vi.mock("@multica/ui/components/ui/button", () => ({
  Button: ({
    children,
    disabled,
    onClick,
    type = "button",
    ...rest
  }: {
    children: ReactNode;
    disabled?: boolean;
    onClick?: () => void;
    type?: "button" | "submit" | "reset";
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
  FileUploadButton: () => null,
}));

vi.mock("@multica/ui/lib/utils", () => ({
  cn: (...values: Array<string | false | null | undefined>) => values.filter(Boolean).join(" "),
}));

vi.mock("sonner", () => ({
  toast: { custom: vi.fn(), dismiss: vi.fn(), error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));

vi.mock("./issue-picker-modal", () => ({
  IssuePickerCommand: () => null,
}));

import { CreateIssuePanel } from "./create-issue";
import { CreateIssueDialog } from "./create-issue-dialog";
import { configStore } from "@multica/core/config";
import {
  createIssueDraftStore,
  useIssueDraftStore,
  type IssueCreateDraft,
} from "@multica/core/issues/stores/draft-store";
import { useQuickCreateStore } from "@multica/core/issues/stores/quick-create-store";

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
  labelIds: [],
  propertyValues: {},
  attachments: [],
});

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

function renderUi(element: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <I18nWrapper>
      <QueryClientProvider client={qc}>{element}</QueryClientProvider>
    </I18nWrapper>,
  );
}

const draftState = () => useIssueDraftStore.getState();

beforeEach(() => {
  vi.clearAllMocks();
  editorDebounce.hold = false;
  configStore.getState().setIssueAutoTitleConfig({ supported: false, llmEnabled: false });
  useIssueDraftStore.setState({
    draft: emptyDraft(),
    isolatedDraftBackup: undefined,
    batchContinuationBaseline: undefined,
    lastAssigneeType: undefined,
    lastAssigneeId: undefined,
  });
  useQuickCreateStore.setState({ keepOpen: false, lastActorType: null, lastActorId: null });
  mockListProperties.mockResolvedValue({ properties: [] });
  const createdIssue = {
    id: "issue-1",
    identifier: "MUL-1",
    title: "Created",
    status: "todo",
    labels: [],
  };
  mockCreateIssue.mockResolvedValue(createdIssue);
  mockCreateCommentSubIssue.mockResolvedValue(createdIssue);
});

async function submitAndKeepOpen(user: ReturnType<typeof userEvent.setup>) {
  await user.type(screen.getByPlaceholderText("Issue title"), "First batch issue");
  await user.click(screen.getByRole("button", { name: "Create issue" }));
  await waitFor(() => expect(draftState().batchContinuationBaseline).toBeDefined());
  expect(screen.getByPlaceholderText("Issue title")).toHaveValue("");
}

describe("keep-open continuation cleanup", () => {
  it("normalizes an untouched continuation back to todo on close", async () => {
    const user = userEvent.setup();
    useQuickCreateStore.setState({ keepOpen: true });

    const modal = renderUi(<CreateIssueDialog onClose={vi.fn()} data={{ status: "in_progress" }} />);
    await submitAndKeepOpen(user);
    expect(draftState().draft.status).toBe("in_progress");

    modal.unmount();

    expect(draftState().draft.status).toBe("todo");
    expect(draftState().batchContinuationBaseline).toBeUndefined();
    expect(draftState().hasDraft()).toBe(false);
  });

  it("keeps a priority-only edit as-is, inherited batch status included", async () => {
    const user = userEvent.setup();
    useQuickCreateStore.setState({ keepOpen: true });

    const modal = renderUi(<CreateIssueDialog onClose={vi.fn()} data={{ status: "in_progress" }} />);
    await submitAndKeepOpen(user);

    await user.click(screen.getByTestId("priority-picker"));
    expect(draftState().draft.priority).toBe("high");

    modal.unmount();

    expect(draftState().draft.priority).toBe("high");
    expect(draftState().draft.status).toBe("in_progress");
  });

  it("keeps a status the user explicitly selected in the continuation", async () => {
    const user = userEvent.setup();
    useQuickCreateStore.setState({ keepOpen: true });

    const modal = renderUi(<CreateIssueDialog onClose={vi.fn()} data={{ status: "in_progress" }} />);
    await submitAndKeepOpen(user);

    await user.click(screen.getByTestId("status-picker"));

    modal.unmount();

    expect(draftState().draft.status).toBe("done");
  });

  it("restores the ordinary draft when a source-context keep-open session closes", async () => {
    const user = userEvent.setup();
    useQuickCreateStore.setState({ keepOpen: true });
    useIssueDraftStore.setState({
      draft: {
        ...emptyDraft(),
        priority: "high",
        status: "backlog",
      },
    });

    const modal = renderUi(
      <CreateIssueDialog
        onClose={() => {}}
        data={{ anchor_comment_id: "comment-source" }}
      />,
    );
    await screen.findByPlaceholderText("Issue title");
    await submitAndKeepOpen(user);

    modal.unmount();

    expect(draftState().isolatedDraftBackup).toBeUndefined();
    expect(draftState().draft.priority).toBe("high");
    expect(draftState().draft.status).toBe("backlog");

    renderUi(<CreateIssueDialog onClose={vi.fn()} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Ordinary follow-up");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenLastCalledWith(
        expect.objectContaining({ status: "backlog", priority: "high" }),
      ),
    );
  });
});

describe("description edits still inside the debounce window on close", () => {
  it("keeps the last description when the dialog is dismissed right after typing", async () => {
    const user = userEvent.setup();
    useIssueDraftStore.setState({
      draft: { ...emptyDraft(), title: "Kept title", description: "Old body" },
    });
    const modal = renderUi(<CreateIssueDialog onClose={vi.fn()} />);
    editorDebounce.hold = true;
    const body = screen.getByPlaceholderText("Add description...");
    await user.clear(body);
    await user.type(body, "New body");
    expect(draftState().draft.description).toBe("Old body");

    modal.unmount();

    expect(draftState().draft.title).toBe("Kept title");
    expect(draftState().draft.description).toBe("New body");
  });

  it("drops an isolated session's late edit instead of writing it into the ordinary draft", async () => {
    const user = userEvent.setup();
    useIssueDraftStore.setState({
      draft: { ...emptyDraft(), title: "Ordinary", description: "Ordinary body" },
    });
    const modal = renderUi(
      <CreateIssueDialog
        onClose={vi.fn()}
        data={{ isolated_draft: true, initial_title: "Selection", initial_description: "Quoted" }}
      />,
    );
    editorDebounce.hold = true;
    const body = await screen.findByPlaceholderText("Add description...");
    await user.type(body, " edited");

    modal.unmount();

    expect(draftState().isolatedDraftBackup).toBeUndefined();
    expect(draftState().draft.title).toBe("Ordinary");
    expect(draftState().draft.description).toBe("Ordinary body");
  });

  it("counts a pending description as an edit of the keep-open continuation", async () => {
    const user = userEvent.setup();
    useQuickCreateStore.setState({ keepOpen: true });

    const modal = renderUi(<CreateIssueDialog onClose={vi.fn()} data={{ status: "in_progress" }} />);
    await submitAndKeepOpen(user);
    editorDebounce.hold = true;
    await user.type(screen.getByPlaceholderText("Add description..."), "Second body");

    modal.unmount();

    expect(draftState().draft.description).toBe("Second body");
    expect(draftState().draft.status).toBe("in_progress");
    expect(draftState().batchContinuationBaseline).toBeUndefined();
  });
});

describe("command palette prompt seed preserves existing ordinary draft", () => {
  const existingAttachment = {
    clientUploadId: "11111111-2222-3333-4444-555555555555",
    status: "uploaded" as const,
    filename: "spec.png",
    size: 42,
    contentType: "image/png",
    attachment: {
      id: "11111111-2222-3333-4444-555555555555",
      workspace_id: "ws-test",
      issue_id: null,
      comment_id: null,
      chat_session_id: null,
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "user-1",
      filename: "spec.png",
      url: "https://cdn.example.test/spec.png",
      download_url: "",
      markdown_url: "https://app.example.test/api/attachments/11111111-2222-3333-4444-555555555555/download",
      content_type: "image/png",
      size_bytes: 42,
      created_at: "2026-06-12T00:00:00Z",
    },
  };

  function seedOrdinaryDraftWithAttachment() {
    useIssueDraftStore.setState({
      draft: {
        ...emptyDraft(),
        title: "Existing ordinary title",
        description: `Existing body ![spec.png](${existingAttachment.attachment.markdown_url})`,
        assigneeType: "member",
        assigneeId: "user-1",
        attachments: [existingAttachment],
      },
      isolatedDraftBackup: undefined,
      batchContinuationBaseline: undefined,
    });
  }

  it("keeps ordinary title, description, and attachments intact when closing a ⌘K seeded dialog without submitting", async () => {
    seedOrdinaryDraftWithAttachment();
    const expectedDraft = structuredClone(draftState().draft);

    const modal = renderUi(
      <CreateIssueDialog
        onClose={vi.fn()}
        data={{ prompt: "Search query from palette", isolated_draft: true }}
      />,
    );

    expect(await screen.findByPlaceholderText("Issue title")).toHaveValue("");
    expect(screen.getByPlaceholderText("Add description...")).toHaveValue(
      "Search query from palette",
    );

    modal.unmount();

    expect(draftState().isolatedDraftBackup).toBeUndefined();
    expect(draftState().draft).toEqual(expectedDraft);
  });

  it("keeps ordinary title, description, and attachments intact after submitting a ⌘K seeded dialog", async () => {
    const user = userEvent.setup();
    configStore.getState().setIssueAutoTitleConfig({ supported: true, llmEnabled: true });
    seedOrdinaryDraftWithAttachment();
    const expectedDraft = structuredClone(draftState().draft);
    const onClose = vi.fn();

    const modal = renderUi(
      <CreateIssueDialog
        onClose={onClose}
        data={{ prompt: "Search query from palette", project_id: "proj-1", isolated_draft: true }}
      />,
    );

    expect(await screen.findByPlaceholderText("Add description...")).toHaveValue(
      "Search query from palette",
    );
    await user.click(screen.getByRole("button", { name: "Create issue" }));

    await waitFor(() =>
      expect(mockCreateIssue).toHaveBeenCalledWith(
        expect.objectContaining({
          title: "",
          auto_title: true,
          description: "Search query from palette",
          project_id: "proj-1",
        }),
      ),
    );
    expect(onClose).toHaveBeenCalledTimes(1);

    modal.unmount();

    expect(draftState().isolatedDraftBackup).toBeUndefined();
    expect(draftState().draft).toEqual(expectedDraft);
  });
});

describe("issue tab composer", () => {
  it("places the caret at the end of the description when returning to a draft", async () => {
    configStore.getState().setIssueAutoTitleConfig({ supported: true, llmEnabled: true });
    const useDraft = createIssueDraftStore("tab-resume");
    useDraft.getState().setDraft({ description: "First sentence." });
    renderUi(<CreateIssuePanel tab={{ useDraft, registryKey: "resume", onCreated: vi.fn() }} />);
    await waitFor(() => expect(focusDescription).toHaveBeenCalledWith("end"));
  });

  it("keeps a typed title visible when auto-title support arrives after the tab opened", async () => {
    const user = userEvent.setup();
    const useDraft = createIssueDraftStore("tab-late-config");
    const tab = { useDraft, registryKey: "late-config", onCreated: vi.fn() };
    renderUi(<CreateIssuePanel tab={tab} />);
    await user.type(screen.getByPlaceholderText("Issue title"), "Keep my title");

    act(() => {
      configStore.getState().setIssueAutoTitleConfig({ supported: true, llmEnabled: false });
    });
    await user.click(screen.getByRole("button", { name: "Assign Agent X" }));
    expect(screen.queryByRole("button", { name: "Add title" })).toBeNull();
    expect(screen.getByDisplayValue("Keep my title")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(mockCreateIssue).toHaveBeenCalledWith(
      expect.objectContaining({ title: "Keep my title", assignee_type: "agent", assignee_id: "agent-x" }),
    ));
  });

  it("exposes a required title immediately on servers without auto-title", () => {
    const useDraft = createIssueDraftStore("tab-required");
    const tab = { useDraft, registryKey: "required", onCreated: vi.fn() };
    renderUi(<CreateIssuePanel tab={tab} />);
    expect(screen.getByPlaceholderText("Issue title")).toBeVisible();
    expect(screen.queryByRole("button", { name: "Add title" })).toBeNull();
  });

  it("submits a description alone, preserving both drafts on failure and clearing only the tab on success", async () => {
    const user = userEvent.setup();
    configStore.getState().setIssueAutoTitleConfig({ supported: true, llmEnabled: true });
    draftState().setDraft({ title: "Dialog draft" });
    const useDraft = createIssueDraftStore("tab-retry");
    const tab = { useDraft, registryKey: "retry", onCreated: vi.fn() };
    mockCreateIssue.mockRejectedValueOnce(new Error("offline"));
    renderUi(<CreateIssuePanel tab={tab} />);
    expect(screen.getByRole("button", { name: "Add title" })).toBeVisible();
    expect(screen.getByText("Create another").closest('[data-section="footer"]')).toBeNull();
    await user.type(screen.getByRole("textbox"), "Fix search");
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(useDraft.getState().tabSubmitting).toBe(false));
    expect(useDraft.getState().draft.description).toBe("Fix search");
    expect(tab.onCreated).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    await waitFor(() => expect(tab.onCreated).toHaveBeenCalledOnce());
    expect(mockCreateIssue).toHaveBeenLastCalledWith(expect.objectContaining({
      description: "Fix search", title: "", auto_title: true,
    }));
    expect(useDraft.getState().draft.description).toBe("");
    expect(draftState().draft.title).toBe("Dialog draft");
  });

  it("retains the batch fields if the tab unmounts before creation completes", async () => {
    const user = userEvent.setup();
    const useDraft = createIssueDraftStore("tab-batch");
    const tab = { useDraft, registryKey: "batch", onCreated: vi.fn() };
    const fields = { status: "in_progress", projectId: "proj-1", assigneeType: "member", assigneeId: "user-1" } as const;
    useDraft.getState().setDraft({ ...fields, title: "Batch", priority: "high" });
    useQuickCreateStore.setState({ keepOpen: true });
    let finish!: () => void;
    mockCreateIssue.mockImplementationOnce(() => new Promise((resolve) => {
      finish = () => resolve({ id: "issue-1", identifier: "MUL-1", title: "Batch", status: "in_progress" });
    }));
    const view = renderUi(<CreateIssuePanel tab={tab} />);
    await user.click(screen.getByRole("button", { name: "Create issue" }));
    expect(useDraft.getState().tabSubmitting).toBe(true);
    view.unmount();
    finish();
    await waitFor(() => expect(useDraft.getState().tabSubmitting).toBe(false));
    expect(tab.onCreated).not.toHaveBeenCalled();
    expect(useDraft.getState().draft).toMatchObject({ ...fields, title: "", priority: "none" });
  });
});
