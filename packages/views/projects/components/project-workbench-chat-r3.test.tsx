import { forwardRef, useImperativeHandle, useRef, type ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { chatKeys } from "@multica/core/chat/queries";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { agentListOptions } from "@multica/core/workspace/queries";
import type { Agent, ChatDraftRestore, ChatPendingTask, Project } from "@multica/core/types";
import { beforeEach, describe, expect, it, vi } from "vitest";
import chat from "../../locales/en/chat.json";
import common from "../../locales/en/common.json";
import editor from "../../locales/en/editor.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { ProjectWorkbenchChat } from "./project-workbench-chat";

const mocks = vi.hoisted(() => ({
  sendChatMessage: vi.fn(),
  listChatDraftRestores: vi.fn(),
  consumeChatDraftRestore: vi.fn(),
  getPendingChatTask: vi.fn(),
  listChatWakeups: vi.fn(),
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
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/ws-1/agents/${id}`,
    runtimes: () => "/ws-1/runtimes",
  }),
}));
vi.mock("@multica/core/platform", () => ({ getCurrentWsId: () => "ws-1" }));
vi.mock("@multica/core/api", () => ({
  api: {
    sendChatMessage: (...args: unknown[]) => mocks.sendChatMessage(...args),
    listChatDraftRestores: (...args: unknown[]) => mocks.listChatDraftRestores(...args),
    consumeChatDraftRestore: (...args: unknown[]) => mocks.consumeChatDraftRestore(...args),
    getPendingChatTask: (...args: unknown[]) => mocks.getPendingChatTask(...args),
    listChatWakeups: (...args: unknown[]) => mocks.listChatWakeups(...args),
  },
  dispatchReasonCode: () => undefined,
}));
vi.mock("@multica/core/agents", () => ({
  isAgentRuntimeBound: (agent: { runtime_id?: string | null }) => Boolean(agent.runtime_id),
  useAgentPresenceDetail: () => ({ availability: "online" as const }),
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
vi.mock("@multica/core/appearance", () => ({
  useReducedMotion: () => true,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn(), replace: vi.fn() }),
  AppLink: ({ children, ...props }: { children?: ReactNode; href: string }) => (
    <a {...props}>{children}</a>
  ),
}));
vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => true,
}));
vi.mock("../../layout/page-header", () => ({
  usePageHeaderTitleBar: () => ({ className: "", style: undefined }),
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="mock-avatar" />,
}));
vi.mock("../../common/app-requests", () => ({
  ChatAppRequests: () => null,
}));
vi.mock("../../chat/components/chat-window-messages", () => ({
  ChatWindowMessages: ({ children }: { children?: ReactNode }) => (
    <div data-testid="mock-chat-messages">{children}</div>
  ),
}));
vi.mock("../../chat/components/chat-queue", () => ({
  ChatQueue: () => null,
}));
vi.mock("../../chat/components/chat-wakeups", () => ({
  useChatWakeups: () => [],
}));
vi.mock("../../chat/components/use-chat-context-items", () => ({
  useChatContextItems: () => [],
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
  ProjectWakeupControl: () => null,
}));
vi.mock("./project-workbench-lead-picker", () => ({
  ProjectWorkbenchLeadPicker: () => null,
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
  { id: "agent-a", workspace_id: "ws-1", name: "Lead A", runtime_id: "rt-a", archived_at: null } as unknown as Agent,
  { id: "agent-b-nort", workspace_id: "ws-1", name: "Lead B", runtime_id: null, archived_at: null } as unknown as Agent,
  { id: "agent-c", workspace_id: "ws-1", name: "Lead C", runtime_id: "rt-c", archived_at: null } as unknown as Agent,
];

function makeQueryClient() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 0 } },
  });
  qc.setQueryData(agentListOptions("ws-1").queryKey, AGENTS);
  return qc;
}

function renderWorkbenchChat(qc: QueryClient, project: Project = PROJECT_BASE) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { chat, common, editor, issues, projects } }}>
        <ProjectWorkbenchChat
          project={project}
          sessionId={SESSION_ID}
          onSwapLeadAgent={vi.fn()}
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("ProjectWorkbenchChat Round 3 regressions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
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

  it("Must-fix #1 (P0): forwards explicit Queue choice via button, primary shortcut, and alternate shortcut", async () => {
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

    // Wait for Steer | Queue mode selector to appear.
    const queueRadio = await screen.findByRole("radio", { name: "Queue" });
    const steerRadio = screen.getByRole("radio", { name: "Steer" });
    expect(steerRadio).toHaveAttribute("aria-checked", "true");

    // 1. Button click in Queue mode -> { queue: true }.
    fireEvent.click(queueRadio);
    expect(queueRadio).toHaveAttribute("aria-checked", "true");
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), {
      target: { value: "Queue via button" },
    });
    fireEvent.click(screen.getByRole("button", { name: "Queue message" }));
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via button",
      undefined,
      { queue: true, workspace: { workspaceId: "ws-1" } },
    );

    // 2. Primary keyboard shortcut in Queue mode -> { queue: true }.
    fireEvent.click(screen.getByRole("radio", { name: "Queue" }));
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), {
      target: { value: "Queue via Enter" },
    });
    await act(async () => {
      mocks.editorProps.last?.onSubmit?.();
    });
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(2));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via Enter",
      undefined,
      { queue: true, workspace: { workspaceId: "ws-1" } },
    );

    // 3. One-shot alternate shortcut while in Steer mode -> { queue: true }.
    expect(screen.getByRole("radio", { name: "Steer" })).toHaveAttribute("aria-checked", "true");
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), {
      target: { value: "Queue via Alt+Enter" },
    });
    await act(async () => {
      mocks.editorProps.last?.onAlternateSubmit?.();
    });
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(3));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Queue via Alt+Enter",
      undefined,
      { queue: true, workspace: { workspaceId: "ws-1" } },
    );

    // 4. Explicit Steer mode -> queue is undefined (steers into running turn).
    fireEvent.change(screen.getByTestId("workbench-chat-editor"), {
      target: { value: "Steer now" },
    });
    fireEvent.click(screen.getByRole("button", { name: /^Send/i }));
    await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(4));
    expect(mocks.sendChatMessage).toHaveBeenLastCalledWith(
      SESSION_ID,
      "Steer now",
      undefined,
      { queue: undefined, workspace: { workspaceId: "ws-1" } },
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
});
