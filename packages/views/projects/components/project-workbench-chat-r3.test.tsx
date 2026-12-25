import { forwardRef, useImperativeHandle, useRef, type ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { createChatStore, registerChatStore, useChatStore, useRecentContextStore } from "@multica/core/chat";
import { chatKeys } from "@multica/core/chat/queries";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import type { Agent, ChatDraftRestore, ChatPendingTask, MemberWithUser, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import chat from "../../locales/en/chat.json";
import common from "../../locales/en/common.json";
import editor from "../../locales/en/editor.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { ProjectWorkbenchChat } from "./project-workbench-chat";

const mocks = vi.hoisted(() => ({
  getIssue: vi.fn(),
  sendChatMessage: vi.fn(),
  listChatDraftRestores: vi.fn(),
  consumeChatDraftRestore: vi.fn(),
  getPendingChatTask: vi.fn(),
  listChatWakeups: vi.fn(),
  listChatMessagesPage: vi.fn(),
  cancelTaskById: vi.fn(),
  compactProjectChat: vi.fn(),
  messageListProps: { last: null as Record<string, unknown> | null },
  imageReplyAgent: { last: null as string | null },
  editorProps: {
    last: null as {
      value?: string;
      onUpdate?: (md: string) => void;
      onSubmit?: () => void;
      onAlternateSubmit?: () => void;
    } | null,
  },
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/ws-1/agents/${id}`,
    runtimes: () => "/ws-1/runtimes",
  }),
}));
vi.mock("@multica/core/platform", () => ({ getCurrentWsId: () => "ws-1" }));
vi.mock("@multica/core/api", () => ({
  ApiError: class ApiError extends Error {
    code?: string;
    constructor(message: string, code?: string) {
      super(message);
      this.code = code;
    }
  },
  api: {
    getIssue: mocks.getIssue,
    sendChatMessage: (...args: unknown[]) => mocks.sendChatMessage(...args),
    listChatDraftRestores: (...args: unknown[]) => mocks.listChatDraftRestores(...args),
    consumeChatDraftRestore: (...args: unknown[]) => mocks.consumeChatDraftRestore(...args),
    getPendingChatTask: (...args: unknown[]) => mocks.getPendingChatTask(...args),
    listChatWakeups: (...args: unknown[]) => mocks.listChatWakeups(...args),
    listChatMessagesPage: (...args: unknown[]) => mocks.listChatMessagesPage(...args),
    cancelTaskById: (...args: unknown[]) => mocks.cancelTaskById(...args),
    compactProjectChat: (...args: unknown[]) => mocks.compactProjectChat(...args),
  },
  dispatchReasonCode: () => undefined,
}));
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: (agent: { runtime_id?: string | null }) => Boolean(agent.runtime_id),
  useAgentPresenceDetail: () => ({ availability: "online" as const }),
  workspaceWorkingAgentsOptions: (wsId: string, type?: string, _mine?: string, _parent?: string, projectId?: string) => ({
    queryKey: ["workspaces", wsId, "working-agents", "list", type ?? "all", projectId ? `project:${projectId}` : "workspace"],
    queryFn: async () => [],
  }),
  agentTaskSnapshotOptions: (wsId: string) => ({
    queryKey: ["workspaces", wsId, "agent-task-snapshot", "list"],
    queryFn: async () => [],
  }),
}));
vi.mock("@multica/core/agents/slash-skills", () => ({
  isSlashPickableSkill: () => false,
}));
vi.mock("@multica/core/chat/use-quick-actions-pending-timeout", () => ({
  useQuickActionsPendingTimeout: () => {},
}));
vi.mock("@multica/core/chat/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/queries")>();
  return {
    ...actual,
    usePendingChatTurnPolling: () => {},
  };
});
vi.mock("@multica/core/shortcuts", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/shortcuts")>();
  return {
    ...actual,
    useShortcut: () => ({
      key: "Enter",
      modifiers: { primary: false, control: false, meta: false, alt: false, shift: false },
    }),
    alternateSubmitShortcut: () => ({
      key: "Enter",
      modifiers: { primary: false, control: false, meta: false, alt: true, shift: false },
    }),
  };
});
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => true,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn(), pathname: "/ws-1/docs", searchParams: new URLSearchParams() }),
  AppLink: ({ children, ...props }: { children?: ReactNode; href: string }) => (
    <a {...props}>{children}</a>
  ),
}));
vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => true,
}));
vi.mock("../../layout/page-header", () => ({
  CollapsedNavTrigger: () => <button type="button" data-testid="mock-collapsed-nav-trigger" />,
  usePageHeaderTitleBar: () => ({ className: "", style: undefined }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="mock-avatar" />,
}));
vi.mock("../../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("../../chat/components/chat-message-list", async () => {
  const { use } = await import("react");
  const { ImageReplyContext } = await import("../../editor/image-reply");
  return {
    ChatMessageList: (props: Record<string, unknown>) => {
      mocks.messageListProps.last = props;
      const reply = use(ImageReplyContext);
      mocks.imageReplyAgent.last = reply && "agent" in reply ? reply.agent : null;
      return <div data-testid="mock-chat-messages" />;
    },
    ChatMessageSkeleton: () => <div data-testid="mock-chat-skeleton" />,
  };
});
vi.mock("../../chat/components/use-chat-annotations", () => ({
  useChatAnnotationsFromPages: ({ enabled }: { enabled: boolean }) => ({
    draftKey: "chat:sess-wb-1",
    enabled,
    composer: { render: () => null },
    editAnnotation: vi.fn(),
    cardRef: { current: null },
    captureProps: {},
    popup: null,
    revealSourceRef: { current: null },
  }),
}));
vi.mock("../../chat/components/chat-wakeups", () => ({
  useChatWakeups: () => [],
}));
vi.mock("../../chat/components/use-chat-task-actions", () => ({
  useChatTaskActions: () => ({
    cancelChatTask: vi.fn(),
    handleSendQueuedTaskNow: vi.fn(),
    handleRemoveQueuedTask: vi.fn(),
    handleClearQueuedTasks: vi.fn(),
  }),
}));
vi.mock("../../chat/components/use-quick-actions-failure-toast", () => ({
  useQuickActionsFailureToast: () => {},
}));
vi.mock("../../chat/components/chat-add-menu", () => ({
  ChatAddMenu: () => null,
}));
vi.mock("../../voice", () => ({
  useComposerVoice: () => ({
    showStrip: false,
    rootRef: { current: null },
    onFocusCapture: () => {},
  }),
  VoiceErrorRow: () => null,
  VoiceHud: () => null,
  VoiceMicButton: () => null,
  VoiceSetupDialog: () => null,
  VoiceStrip: () => null,
}));
vi.mock("./project-wakeup-control", () => ({
  ProjectWakeupControl: () => <div data-testid="wakeup-control" />,
}));
vi.mock("./project-workbench-lead-picker", () => ({
  ProjectWorkbenchLeadPicker: () => null,
  ProjectLeadChooser: ({ onSelect }: { onSelect: (id: string) => void }) => (
    <button data-testid="lead-chooser" onClick={() => onSelect("agent-c")} />
  ),
}));
vi.mock("./project-icon", () => ({
  ProjectIcon: () => null,
}));
vi.mock("../../editor", () => {
  const ContentEditor = forwardRef(function MockContentEditor(
    props: {
      value?: string;
      onUpdate?: (md: string) => void;
      onSubmit?: () => void;
      onAlternateSubmit?: () => void;
    },
    ref,
  ) {
    const valRef = useRef(props.value ?? "");
    valRef.current = props.value ?? "";
    mocks.editorProps.last = props;
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valRef.current,
      flushPendingUpdate: () => null,
      clearContent: () => {
        valRef.current = "";
        props.onUpdate?.("");
      },
      adoptContent: (v: string) => {
        valRef.current = v;
      },
      focus: () => {},
      hasActiveUploads: () => false,
      insertText: () => false,
      insertMarkdownAtEnd: () => false,
      uploadFile: () => {},
    }));
    return (
      <textarea
        data-testid="workbench-chat-editor"
        value={props.value ?? ""}
        onChange={(e) => {
          valRef.current = e.target.value;
          props.onUpdate?.(e.target.value);
        }}
      />
    );
  });
  return {
    ContentEditor,
    FileDropOverlay: () => null,
    useFileDropZone: () => ({ isDragOver: false, dropZoneProps: {} }),
    useUploadGate: () => ({
      uploading: false,
      isBlocked: () => false,
      onUploadingChange: () => {},
    }),
    useComposerSubmit: ({
      editorRef,
      onSubmit,
    }: {
      editorRef: { current: { getMarkdown: () => string } | null };
      onSubmit: (content: string) => Promise<boolean>;
    }) => ({
      submitting: false,
      submit: async () => {
        const md = editorRef.current?.getMarkdown() ?? "";
        if (!md.trim()) return;
        await onSubmit(md);
      },
    }),
  };
});
vi.mock("../../editor/use-coordinated-uploads", () => ({
  useCoordinatedUploads: () => ({
    uploads: [],
    attachments: [],
    handleUpload: vi.fn(),
    gate: { uploading: false, isBlocked: () => false },
    storageRefusal: null,
    dismissStorageRefusal: () => {},
  }),
}));

const SESSION_ID = "sess-wb-1";
const PROJECT_BASE: Project = {
  id: "proj-wb-1",
  workspace_id: "ws-1",
  title: "Workbench R3 Test",
  description: "Goals",
  description_revision: 1,
  status: "in_progress",
  priority: "none",
  lead_agent_id: "agent-a",
  chat_session_id: SESSION_ID,
  archived_at: null,
} as unknown as Project;

const AGENTS: Agent[] = [
  { id: "agent-a", workspace_id: "ws-1", name: "Lead A", runtime_id: "rt-a", owner_id: "user-1", permission_mode: "private", archived_at: null } as unknown as Agent,
  { id: "agent-b-nort", workspace_id: "ws-1", name: "Lead B", runtime_id: null, owner_id: "user-1", permission_mode: "private", archived_at: null } as unknown as Agent,
  { id: "agent-c", workspace_id: "ws-1", name: "Lead C", runtime_id: "rt-c", owner_id: "user-1", permission_mode: "private", archived_at: null } as unknown as Agent,
  { id: "agent-revoked", workspace_id: "ws-1", name: "Revoked Lead", runtime_id: "rt-r", owner_id: "other-user", permission_mode: "private", archived_at: null } as unknown as Agent,
];

function makeQueryClient() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 0 } },
  });
  qc.setQueryData(agentListOptions("ws-1").queryKey, AGENTS);
  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    { user_id: "user-1", role: "admin" } as unknown as MemberWithUser,
  ]);
  return qc;
}

function renderWorkbenchChat(qc: QueryClient, project: Project = PROJECT_BASE, visible = true, onSwapLeadAgent = vi.fn()) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { chat, common, editor, issues, projects } }}>
        <ProjectWorkbenchChat
          visible={visible}
          project={project}
          sessionId={project.chat_session_id ?? ""}
          onSwapLeadAgent={onSwapLeadAgent}
          onToggleRightPanel={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("ProjectWorkbenchChat Round 3 regressions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    // clearAllMocks leaves captured props alone; drop the previous test's.
    mocks.messageListProps.last = null;
    const chatStore = createChatStore({
      storage: { getItem: () => null, setItem: () => {}, removeItem: () => {} },
    });
    registerChatStore(chatStore);
    chatStore.setState({
      inputDrafts: {},
      inputDraftAttachments: {},
      appliedDraftRestoreIds: [],
      pendingSendRestores: {},
    });
    useCommentComposerStore.setState({ runningAgentReply: "steer" });
    mocks.listChatDraftRestores.mockResolvedValue({ restores: [] });
    mocks.consumeChatDraftRestore.mockResolvedValue(undefined);
    mocks.listChatWakeups.mockResolvedValue({ wakeups: [] });
    mocks.listChatMessagesPage.mockResolvedValue({ messages: [], limit: 50, has_more: false });
    mocks.getPendingChatTask.mockResolvedValue(null);
    mocks.sendChatMessage.mockImplementation(
      async (_sid: string, _content: string, _atts: unknown, opts?: { queue?: boolean }) => ({
        message_id: `msg-${Date.now()}`,
        task_id: "task-next",
        created_at: new Date().toISOString(),
        supports_queue: true,
        queued: opts?.queue === true,
        steered: opts?.queue !== true,
      }),
    );
  });

  it("asks a member without a chat to choose, and does not let them write before", async () => {
    const onSelect = vi.fn();
    const project = { ...PROJECT_BASE, lead_agent_id: null, chat_session_id: null };
    renderWorkbenchChat(makeQueryClient(), project, true, onSelect);

    expect(screen.getByText(/Only you can see this conversation/)).toBeInTheDocument();
    expect(screen.queryByTestId("wakeup-control")).not.toBeInTheDocument();
    expect(screen.queryByTestId("project-chat-starter-0")).not.toBeInTheDocument();
    expect(mocks.editorProps.last).toMatchObject({ placeholder: "Choose a Lead Agent to start" });
    expect(screen.getByTestId("workbench-chat-editor").closest("[aria-disabled=true]")).not.toBeNull();
    fireEvent.click(screen.getByTestId("lead-chooser"));
    expect(onSelect).toHaveBeenCalledExactlyOnceWith("agent-c");
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();
  });

  it("loads recent context only for a visible workbench chat", () => {
    useRecentContextStore.getState().recordVisit("ws-1", { type: "issue", id: "recent" });
    mocks.getIssue.mockResolvedValue({ id: "recent", identifier: "MUL-1" });
    const hidden = renderWorkbenchChat(makeQueryClient(), PROJECT_BASE, false);
    expect(mocks.getIssue).not.toHaveBeenCalled();
    hidden.unmount();
    renderWorkbenchChat(makeQueryClient());
    expect(mocks.getIssue).toHaveBeenCalledWith("recent", { workspace: { workspaceId: "ws-1" } });
    act(() => useRecentContextStore.setState({ byWorkspace: {} }));
  });

  it("Must-fix #1 (P0): forwards the queue choice from the default, Alt+Send, and a queue default", async () => {
    const qc = makeQueryClient();
    const runningPending: ChatPendingTask = {
      task_id: "task-running-1",
      status: "running",
      created_at: new Date().toISOString(),
      supports_queue: true,
      can_supplement: true,
      queued_tasks: [],
    };
    mocks.getPendingChatTask.mockResolvedValue(runningPending);
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), runningPending);

    renderWorkbenchChat(qc);
    const editor = screen.getByTestId("workbench-chat-editor");

    // 1. Send follows the steer default -> queue is false (steers into the running turn).
    fireEvent.change(editor, { target: { value: "Steer now" } });
    fireEvent.click(await screen.findByRole("button", { name: "Steer" }));
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Steer now",
      undefined,
      { queue: false, preserveOrder: true, workspace: { workspaceId: "ws-1" } },
    );

    // 2. One-shot alternate shortcut (Alt+Send) while steering -> { queue: true }.
    fireEvent.change(editor, { target: { value: "Queue via Alt+Enter" } });
    await act(async () => {
      mocks.editorProps.last?.onAlternateSubmit?.();
    });
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(2));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via Alt+Enter",
      undefined,
      { queue: true, preserveOrder: false, workspace: { workspaceId: "ws-1" } },
    );

    // 3. With queue as the default, the button queues -> { queue: true }.
    act(() => {
      useCommentComposerStore.setState({ runningAgentReply: "after_run" });
    });
    fireEvent.change(editor, { target: { value: "Queue via button" } });
    fireEvent.click(await screen.findByRole("button", { name: "Queue message" }));
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(3));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via button",
      undefined,
      { queue: true, preserveOrder: false, workspace: { workspaceId: "ws-1" } },
    );

    // 4. ...and so does the primary shortcut -> { queue: true }.
    fireEvent.change(editor, { target: { value: "Queue via Enter" } });
    await act(async () => {
      mocks.editorProps.last?.onSubmit?.();
    });
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(4));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via Enter",
      undefined,
      { queue: true, preserveOrder: false, workspace: { workspaceId: "ws-1" } },
    );
  });

  it("Must-fix #4 (P1): refetches draft restores on consecutive Lead swaps and backfills FIFO after existing input clears", async () => {
    const qc = makeQueryClient();
    const draftKey = `project-workbench:${PROJECT_BASE.id}`;
    // User already has active input in the composer before swapping Lead.
    useChatStore.getState().setInputDraft(draftKey, "In-progress typing");

    const restore1: ChatDraftRestore = {
      id: "restore-1",
      chat_session_id: SESSION_ID,
      content: "First restored follow-up",
    };
    const restore2: ChatDraftRestore = {
      id: "restore-2",
      chat_session_id: SESSION_ID,
      content: "Second restored follow-up",
    };

    let serverRestores: ChatDraftRestore[] = [];
    mocks.listChatDraftRestores.mockImplementation(async () => ({ restores: serverRestores }));
    mocks.consumeChatDraftRestore.mockImplementation(async (_sid: string, restoreId: string) => {
      serverRestores = serverRestores.filter((r) => r.id !== restoreId);
    });

    const view = renderWorkbenchChat(qc, PROJECT_BASE);
    await waitFor(() => expect(mocks.listChatDraftRestores).toHaveBeenCalledTimes(1));

    // Swap 1: Lead A -> Lead B (no runtime). Backend persists two restores.
    serverRestores = [restore1, restore2];
    view.rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { chat, common, editor, issues, projects } }}>
          <ProjectWorkbenchChat
            project={{ ...PROJECT_BASE, lead_agent_id: "agent-b-nort" }}
            sessionId={SESSION_ID}
            onSwapLeadAgent={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(mocks.listChatDraftRestores).toHaveBeenCalledTimes(2));

    // Swap 2 (consecutive): Lead B -> Lead C (with runtime) -> must refetch again without page reload.
    view.rerender(
      <QueryClientProvider client={qc}>
        <I18nProvider locale="en" resources={{ en: { chat, common, editor, issues, projects } }}>
          <ProjectWorkbenchChat
            project={{ ...PROJECT_BASE, lead_agent_id: "agent-c" }}
            sessionId={SESSION_ID}
            onSwapLeadAgent={vi.fn()}
          />
        </I18nProvider>
      </QueryClientProvider>,
    );
    await waitFor(() => expect(mocks.listChatDraftRestores).toHaveBeenCalledTimes(3));

    // Existing composer input must NOT be clobbered and neither restore consumed yet.
    expect((screen.getByTestId("workbench-chat-editor") as HTMLTextAreaElement).value).toBe("In-progress typing");
    expect(mocks.consumeChatDraftRestore).not.toHaveBeenCalled();

    // Clearing existing input immediately backfills restore1 (FIFO) and consumes ONLY restore1.
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), { target: { value: "" } });
    await waitFor(() =>
      expect((screen.getByTestId("workbench-chat-editor") as HTMLTextAreaElement).value).toBe("First restored follow-up"),
    );
    await waitFor(() => expect(mocks.consumeChatDraftRestore).toHaveBeenCalledWith(SESSION_ID, "restore-1"));
    expect(mocks.consumeChatDraftRestore).toHaveBeenCalledTimes(1);

    // Clearing restore1 immediately backfills restore2 and consumes restore2.
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), { target: { value: "" } });
    await waitFor(() =>
      expect((screen.getByTestId("workbench-chat-editor") as HTMLTextAreaElement).value).toBe("Second restored follow-up"),
    );
    await waitFor(() => expect(mocks.consumeChatDraftRestore).toHaveBeenCalledWith(SESSION_ID, "restore-2"));
    expect(mocks.consumeChatDraftRestore).toHaveBeenCalledTimes(2);
  });

  it("MUL-11728: surfaces revoked invoke permission up front with banner and blocks sends in Space", async () => {
    const qc = makeQueryClient();
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), {
      task_id: "11111111-1111-4111-8111-111111111111",
      status: "running",
      supports_queue: true,
      queued_tasks: [],
    });
    renderWorkbenchChat(qc, { ...PROJECT_BASE, lead_agent_id: "agent-revoked" });

    expect(
      await screen.findByText(/no longer have permission to run Revoked Lead/i),
    ).toBeInTheDocument();
    expect(screen.queryByTestId("project-chat-starter-0")).not.toBeInTheDocument();

    fireEvent.change(screen.getByTestId("workbench-chat-editor"), { target: { value: "should not send" } });
    await act(async () => {
      mocks.editorProps.last?.onSubmit?.();
    });
    expect(mocks.sendChatMessage).not.toHaveBeenCalled();
    // The banner shows before the messages load, and the list only after.
    expect(await screen.findByTestId("mock-chat-messages")).toBeInTheDocument();
    expect(
      (mocks.messageListProps.last?.queue as Record<string, unknown> | undefined)?.sendNowDisabled,
    ).toBe(true);
  });

  it("MUL-11728: wires selection annotations, image lightbox reply, and system-turn queue filtering in Space", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: "11111111-1111-4111-8111-111111111111",
      status: "running",
      supports_queue: true,
      can_supplement: true,
      queued_tasks: [
        {
          task_id: "task-wakeup",
          status: "queued",
          created_at: "2026-12-21T00:00:01Z",
          wakeup_id: "wk-1",
        },
        {
          task_id: "task-human",
          status: "queued",
          created_at: "2026-12-21T00:00:02Z",
          message_id: "msg-h-1",
          message_kind: "message",
          content: "Human queued item",
        },
      ],
    };
    mocks.getPendingChatTask.mockResolvedValue(pending);
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);

    renderWorkbenchChat(qc);

    expect(await screen.findByTestId("mock-chat-messages")).toBeInTheDocument();
    expect(mocks.messageListProps.last?.annotations).toBeTruthy();
    expect(mocks.imageReplyAgent.last).toBe("Lead A");
    expect(
      (
        ((mocks.messageListProps.last?.queue as { tasks?: Array<{ task_id: string }> } | undefined)?.tasks) ?? []
      ).map((t) => t.task_id),
    ).toEqual([
      "task-human",
    ]);
  });

  it("renders CollapsedNavTrigger in the workbench chat header so mobile and collapsed-sidebar users can reopen navigation", () => {
    const qc = makeQueryClient();
    renderWorkbenchChat(qc);

    const header = screen.getByTestId("project-workbench-chat").querySelector("header");
    expect(header?.querySelector('[data-testid="mock-collapsed-nav-trigger"]')).toBeTruthy();
  });

  it("shows the shortcut in the right sidebar button's tooltip", async () => {
    renderWorkbenchChat(makeQueryClient());
    const button = screen.getByTestId("project-workbench-toggle-right-btn");
    expect(button).toHaveAccessibleName("Toggle right sidebar");
    act(() => button.focus());
    const keycap = await screen.findByTitle("Enter");
    expect(keycap.closest('[data-slot="tooltip-content"]')).toHaveTextContent("Toggle right sidebar");
  });

  it("MUL-11913: triggers manual Organize context from the header menu and appends the divider notice", async () => {
    const qc = makeQueryClient();
    mocks.compactProjectChat.mockResolvedValue({
      compacted: true,
      already_compact: false,
      summary_updated: true,
      notice_message: {
        id: "notice-compact-1",
        chat_session_id: SESSION_ID,
        role: "assistant",
        content: "Earlier context organized",
        task_id: null,
        message_kind: "project_notice",
        created_at: "2026-12-22T22:00:00Z",
      },
    });
    qc.setQueryData(chatKeys.messages(SESSION_ID), []);

    renderWorkbenchChat(qc);

    fireEvent.click(screen.getByRole("button", { name: projects.page.row_menu }));
    const action = await screen.findByTestId("project-chat-compact-action");
    expect(action).not.toHaveAttribute("aria-disabled", "true");
    fireEvent.click(action);

    await waitFor(() => {
      expect(mocks.compactProjectChat).toHaveBeenCalledWith("proj-wb-1");
    });
    expect(qc.getQueryData<Array<{ id: string }>>(chatKeys.messages(SESSION_ID))?.map((m) => m.id)).toContain(
      "notice-compact-1",
    );
  });

  it("MUL-11913: disables Organize context while a turn is running", async () => {
    const qc = makeQueryClient();
    const pending: ChatPendingTask = {
      task_id: "11111111-1111-4111-8111-111111111111",
      status: "running",
    };
    mocks.getPendingChatTask.mockResolvedValue(pending);
    qc.setQueryData(chatKeys.pendingTask(SESSION_ID), pending);

    renderWorkbenchChat(qc);

    fireEvent.click(screen.getByRole("button", { name: projects.page.row_menu }));
    const action = await screen.findByTestId("project-chat-compact-action");
    expect(action).toHaveAttribute("aria-disabled", "true");
  });
});
