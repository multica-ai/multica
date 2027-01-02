// @vitest-environment jsdom

import { forwardRef, useEffect, useImperativeHandle, useRef, type ReactElement, type ReactNode } from "react";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { toast } from "sonner";
import { ApiError } from "@multica/core/api";
import { I18nProvider } from "@multica/core/i18n/react";
import { createChatStore, registerChatStore, useChatStore } from "@multica/core/chat";
import { chatKeys, chatSessionsOptions } from "@multica/core/chat/queries";
import { useCommentDraftStore } from "@multica/core/issues/stores";
import { agentListOptions, memberListOptions } from "@multica/core/workspace/queries";
import { projectListOptions } from "@multica/core/projects/queries";
import type {
  Agent,
  Attachment,
  ChatDraftRestore,
  ChatMessage,
  ChatMessagesPage,
  ChatSession,
  MemberWithUser,
  Project,
} from "@multica/core/types";
import chat from "../../locales/en/chat.json";
import common from "../../locales/en/common.json";
import editor from "../../locales/en/editor.json";
import issues from "../../locales/en/issues.json";
import projects from "../../locales/en/projects.json";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { ChatPage } from "../chat-page";
import { ChatWindow } from "./chat-window";
import { resetChatViewMemory } from "./chat-view-memory";
import { ProjectWorkbenchChat } from "../../projects/components/project-workbench-chat";

const mocks = vi.hoisted(() => ({
  listCommits: [] as { rows: number; follows: boolean }[],
  sendChatMessage: vi.fn(),
  cancelTaskById: vi.fn(),
  listChatDraftRestores: vi.fn(),
  consumeChatDraftRestore: vi.fn(),
  listChatMessagesPage: vi.fn(),
  getPendingChatTask: vi.fn(),
  listChatSessionWakeups: vi.fn(),
  listPendingChatTasks: vi.fn(),
  createChatSession: vi.fn(),
  markChatSessionRead: vi.fn(),
  listAppRequests: vi.fn(),
  listTaskMessages: vi.fn(),
}));

vi.mock("@multica/core/hooks", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/hooks")>()),
  useWorkspaceId: () => "ws-1",
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (sel: (s: { user: { id: string } }) => unknown) =>
    sel({ user: { id: "user-1" } }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
  useWorkspaceSlug: () => "acme",
  useRequiredWorkspaceSlug: () => "acme",
  useWorkspacePaths: () => ({
    chat: () => "/acme/chat",
    newAgent: () => "/acme/agents/new",
    agentDetail: (id: string) => `/acme/agents/${id}`,
    runtimes: () => "/acme/runtimes",
  }),
}));
vi.mock("@multica/core/platform", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/platform")>()),
  getCurrentWsId: () => "ws-1",
  getCurrentSlug: () => "acme",
}));
vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ...actual,
    api: {
      ...actual.api,
      sendChatMessage: (...args: unknown[]) => mocks.sendChatMessage(...args),
      cancelTaskById: (...args: unknown[]) => mocks.cancelTaskById(...args),
      listChatDraftRestores: (...args: unknown[]) => mocks.listChatDraftRestores(...args),
      consumeChatDraftRestore: (...args: unknown[]) => mocks.consumeChatDraftRestore(...args),
      listChatMessagesPage: (...args: unknown[]) => mocks.listChatMessagesPage(...args),
      getPendingChatTask: (...args: unknown[]) => mocks.getPendingChatTask(...args),
      listChatSessionWakeups: (...args: unknown[]) => mocks.listChatSessionWakeups(...args),
      listPendingChatTasks: (...args: unknown[]) => mocks.listPendingChatTasks(...args),
      createChatSession: (...args: unknown[]) => mocks.createChatSession(...args),
      markChatSessionRead: (...args: unknown[]) => mocks.markChatSessionRead(...args),
      listTaskMessages: (...args: unknown[]) => mocks.listTaskMessages(...args),
    },
  };
});
vi.mock("@multica/core/agents", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/agents")>();
  return {
    ...actual,
    isAgentRuntimeBound: (agent: { runtime_id?: string | null }) => Boolean(agent.runtime_id),
    useAgentPresenceDetail: () => ({ availability: "online" as const }),
    useWorkspaceAgentAvailability: () => "online" as const,
  };
});
vi.mock("@multica/core/chat/queries", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/queries")>();
  return {
    ...actual,
    usePendingChatTurnPolling: () => {},
  };
});
vi.mock("@multica/core/appearance", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/appearance")>()),
  useReducedMotion: () => true,
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => false,
  useIsCompact: () => false,
}));
vi.mock("./chat-virtual-list", () => ({
  ChatVirtualList: ({
    data,
    itemContent,
    footer,
    following,
  }: {
    data: { key: string }[];
    itemContent: (i: number, item: unknown) => ReactElement;
    footer: ReactElement;
    following: boolean;
  }) => (
    <div ref={() => void mocks.listCommits.push({ rows: data.length, follows: following })}>
      {data.map((item, i) => (
        <div key={item.key}>{itemContent(i, item)}</div>
      ))}
      {footer}
    </div>
  ),
}));
vi.mock("../../editor", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../editor")>()),
  useFileDropZone: () => ({ isDragOver: false, dropZoneProps: {} }),
  FileDropOverlay: () => null,
  ContentEditor: forwardRef(function MockContentEditor(
    props: {
      defaultValue?: string;
      value?: string;
      onUpdate?: (md: string) => void;
      placeholder?: string;
      ariaLabel?: string;
    },
    ref: React.Ref<unknown>,
  ) {
    const valueRef = useRef(props.value ?? props.defaultValue ?? "");
    const inputRef = useRef<HTMLTextAreaElement>(null);
    useEffect(() => {
      if (props.value !== undefined) {
        valueRef.current = props.value;
        if (inputRef.current) inputRef.current.value = props.value;
      }
    }, [props.value]);
    useImperativeHandle(ref, () => ({
      getMarkdown: () => valueRef.current,
      clearContent: () => {
        valueRef.current = "";
        if (inputRef.current) inputRef.current.value = "";
      },
      focus: () => {},
      blur: () => {},
      uploadFile: async () => {},
      hasActiveUploads: () => false,
      insertUploadPlaceholder: () => true,
      settleUploadPlaceholder: () => false,
      insertMarkdownAtEnd: (md: string) => {
        valueRef.current = `${valueRef.current}\n\n${md}`.trim();
        if (inputRef.current) inputRef.current.value = valueRef.current;
        props.onUpdate?.(valueRef.current);
        return true;
      },
      flushPendingUpdate: () => null,
      adoptContent: (markdown: string) => {
        valueRef.current = markdown;
        if (inputRef.current) inputRef.current.value = markdown;
      },
    }));
    return (
      <textarea
        ref={inputRef}
        data-testid="chat-composer"
        aria-label={props.ariaLabel ?? "Message"}
        defaultValue={props.value ?? props.defaultValue ?? ""}
        placeholder={props.placeholder}
        onChange={(e) => {
          valueRef.current = e.target.value;
          props.onUpdate?.(e.target.value);
        }}
      />
    );
  }),
}));
vi.mock("./use-chat-resize", () => ({
  useChatResize: () => ({
    renderWidth: 420,
    renderHeight: 600,
    isAtMax: false,
    boundsReady: true,
    isDragging: false,
    toggleExpand: () => {},
    startDrag: () => {},
  }),
}));
vi.mock("./use-chat-context-items", () => ({ useChatContextItems: () => [] }));
vi.mock("./use-chat-project-context-support", () => ({
  useChatProjectContextSupport: () => true,
}));
vi.mock("./use-chat-session-prefetch", () => ({
  useChatSessionPrefetch: () => vi.fn(),
}));
vi.mock("./chat-add-menu", () => ({ ChatAddMenu: () => null }));
vi.mock("../../common/app-requests", () => ({ ChatAppRequests: () => null }));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));
vi.mock("../../common/use-app-foreground", () => ({
  useAppForeground: () => true,
}));
const shell = vi.hoisted(() => ({ workspaceV1: false }));
vi.mock("../../layout/app-shell-context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../layout/app-shell-context")>()),
  useListColumnCollapsed: () => false,
  useAppShell: () => (shell.workspaceV1 ? { workspaceV1: true } : null),
}));
vi.mock("../../layout/page-header", () => ({
  CollapsedNavTrigger: () => null,
  PageHeader: ({ children }: { children?: ReactNode }) => <div>{children}</div>,
  usePageHeaderTitleBar: () => ({ className: "", style: undefined }),
}));
vi.mock("../../search/register-context", () => ({
  useRegisterCommandBarContext: () => {},
}));
vi.mock("../../issues/components/issue-peek", () => ({
  IssuePeekHost: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("./chat-peek-scope", () => ({ ChatPeekScope: () => null }));
vi.mock("../../projects/components/project-wakeup-control", () => ({
  ProjectWakeupControl: () => null,
}));
vi.mock("../../projects/components/project-workbench-lead-picker", () => ({
  ProjectWorkbenchLeadPicker: () => null,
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

const TEST_RESOURCES = { en: { common, chat, editor, issues, projects } };

const SESSION_A = "sess-a";
const SESSION_B = "sess-b";
const SESSION_SPACE = "sess-space";
const TASK_1 = "11111111-1111-4111-8111-111111111111";
const TASK_2 = "22222222-2222-4222-8222-222222222222";
const TASK_B = "33333333-3333-4333-8333-333333333333";

const agent: Agent = {
  id: "agent-1",
  workspace_id: "ws-1",
  runtime_id: "rt-1",
  name: "Lambda",
  description: "",
  avatar_url: null,
  runtime_mode: "local",
  runtime_config: {},
  custom_args: [],
  visibility: "workspace",
  permission_mode: "public_to",
  invocation_targets: [{ target_type: "workspace", target_id: null }],
  status: "idle",
  max_concurrent_tasks: 1,
  model: "",
  owner_id: "user-1",
  skills: [],
  created_at: "2026-12-20T00:00:00Z",
  updated_at: "2026-12-20T00:00:00Z",
  archived_at: null,
  archived_by: null,
};

const sessionA: ChatSession = {
  id: SESSION_A,
  workspace_id: "ws-1",
  agent_id: agent.id,
  creator_id: "user-1",
  title: "Session A",
  status: "active",
  has_unread: false,
  created_at: "2026-12-20T00:00:00Z",
  updated_at: "2026-12-20T00:00:00Z",
};

const sessionB: ChatSession = {
  ...sessionA,
  id: SESSION_B,
  title: "Session B",
};

const spaceProject: Project = {
  id: "proj-1",
  workspace_id: "ws-1",
  title: "Space One",
  description: "Space description",
  icon: null,
  status: "in_progress",
  priority: "medium",
  lead_type: "agent",
  lead_id: agent.id,
  lead_agent_id: agent.id,
  chat_session_id: SESSION_SPACE,
  visibility: "workspace",
  created_at: "2026-12-20T00:00:00Z",
  updated_at: "2026-12-20T00:00:00Z",
  archived_at: null,
} as unknown as Project;

function assistantMessage(id: string, sessionId: string, content: string, createdAt: string): ChatMessage {
  return {
    id,
    chat_session_id: sessionId,
    role: "assistant",
    content,
    task_id: null,
    created_at: createdAt,
  };
}

function makeQueryClient() {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(agentListOptions("ws-1").queryKey, [agent]);
  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    { user_id: "user-1", role: "owner" } as unknown as MemberWithUser,
  ]);
  qc.setQueryData(chatSessionsOptions("ws-1").queryKey, [sessionA, sessionB]);
  qc.setQueryData(projectListOptions("ws-1").queryKey, { projects: [spaceProject], total: 1 });
  qc.setQueryData(chatKeys.pendingTasks("ws-1"), { tasks: [] });
  for (const sid of [SESSION_A, SESSION_B, SESSION_SPACE]) {
    qc.setQueryData(chatKeys.messagesPage(sid), {
      pages: [
        {
          messages: [assistantMessage(`msg-${sid}`, sid, `Reply in ${sid}`, "2026-12-20T00:01:00Z")],
          limit: 50,
          has_more: false,
        } satisfies ChatMessagesPage,
      ],
      pageParams: [null],
    });
    qc.setQueryData(chatKeys.pendingTask(sid), {});
    qc.setQueryData(chatKeys.wakeups(sid), []);
    qc.setQueryData(chatKeys.draftRestores(sid), { restores: [] });
  }
  return qc;
}

function countMessagesPageObservers(qc: QueryClient, sessionId?: string): number {
  if (sessionId) {
    return qc.getQueryCache().find({ queryKey: chatKeys.messagesPage(sessionId) })?.getObserversCount() ?? 0;
  }
  return qc
    .getQueryCache()
    .findAll({ queryKey: chatKeys.messagesPageAll() })
    .reduce((sum, query) => sum + query.getObserversCount(), 0);
}

function makeNavigation(search = `session=${SESSION_A}`): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/chat",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (path) => path,
  };
}

function renderWithProviders(qc: QueryClient, ui: ReactNode, search = `session=${SESSION_A}`) {
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <NavigationProvider value={makeNavigation(search)}>
          {ui}
        </NavigationProvider>
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("Shared conversation integration (in-flight Stop & messagesPage observer consolidation)", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    mocks.listCommits.length = 0;
    const memory = new Map<string, string>();
    registerChatStore(
      createChatStore({
        storage: {
          getItem: (k) => memory.get(k) ?? null,
          setItem: (k, v) => void memory.set(k, v),
          removeItem: (k) => void memory.delete(k),
        },
      }),
    );
    useCommentDraftStore.setState({ drafts: {} });
    mocks.listChatDraftRestores.mockResolvedValue({ restores: [] });
    mocks.consumeChatDraftRestore.mockResolvedValue(undefined);
    mocks.listChatMessagesPage.mockResolvedValue({ messages: [], limit: 50, has_more: false });
    mocks.getPendingChatTask.mockResolvedValue({});
    mocks.listChatSessionWakeups.mockResolvedValue([]);
    mocks.listPendingChatTasks.mockResolvedValue({ tasks: [] });
    mocks.markChatSessionRead.mockResolvedValue(undefined);
    mocks.listTaskMessages.mockResolvedValue([]);
  });

  describe("Must-fix #3: single messagesPage observer per surface and 0 when ChatWindow closes", () => {
    it("registers exactly 1 messagesPage observer on full-page ChatPage", () => {
      const qc = makeQueryClient();
      useChatStore.setState({ activeSessionId: SESSION_A });

      renderWithProviders(qc, <ChatPage />);

      expect(countMessagesPageObservers(qc, SESSION_A)).toBe(1);
      expect(countMessagesPageObservers(qc)).toBe(1);
    });

    it("registers exactly 1 messagesPage observer on Space ProjectWorkbenchChat", () => {
      const qc = makeQueryClient();

      renderWithProviders(
        qc,
        <ProjectWorkbenchChat
          project={spaceProject}
          sessionId={SESSION_SPACE}
          onSwapLeadAgent={vi.fn()}
        />,
      );

      expect(countMessagesPageObservers(qc, SESSION_SPACE)).toBe(1);
      expect(countMessagesPageObservers(qc)).toBe(1);
    });

    it("keeps 0 messagesPage observers on closed ChatWindow, 1 when open, and drops to 0 after close", async () => {
      const qc = makeQueryClient();
      useChatStore.setState({ activeSessionId: SESSION_A, isOpen: false });

      renderWithProviders(qc, <ChatWindow />);

      expect(countMessagesPageObservers(qc, SESSION_A)).toBe(0);
      expect(countMessagesPageObservers(qc)).toBe(0);

      // Opening ChatWindow mounts ChatWindowMessages as the sole messagesPage observer.
      act(() => {
        useChatStore.setState({ isOpen: true });
      });
      await waitFor(() => {
        expect(countMessagesPageObservers(qc, SESSION_A)).toBe(1);
        expect(countMessagesPageObservers(qc)).toBe(1);
      });

      // Closing ChatWindow unmounts ChatWindowMessages and drops every messagesPage observer.
      act(() => {
        useChatStore.setState({ isOpen: false });
      });
      await waitFor(() => {
        expect(countMessagesPageObservers(qc, SESSION_A)).toBe(0);
        expect(countMessagesPageObservers(qc)).toBe(0);
      });
    });

    it("reuses ChatWindow's single messagesPage observer when a saved annotation loads older history", async () => {
      const qc = makeQueryClient();
      const newestCursor = { created_at: "2026-12-20T00:01:00Z", id: `msg-${SESSION_A}` };
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), {
        pages: [
          {
            messages: [assistantMessage(`msg-${SESSION_A}`, SESSION_A, "Newest answer", "2026-12-20T00:01:00Z")],
            limit: 50,
            has_more: true,
            next_cursor: newestCursor,
          } satisfies ChatMessagesPage,
        ],
        pageParams: [null],
      });
      mocks.listChatMessagesPage.mockResolvedValue({
        messages: [assistantMessage("msg-older", SESSION_A, "Older answer text", "2026-12-20T00:00:30Z")],
        limit: 50,
        has_more: false,
      } satisfies ChatMessagesPage);
      useCommentDraftStore.getState().addAnnotation(`chat:${SESSION_A}`, {
        id: "ann-older",
        sourceCommentId: "msg-older",
        sourceActorName: "Lambda",
        quote: "Older answer",
        note: "Saved note on older reply",
        start: 0,
        prefix: "",
        suffix: " text",
      });
      useChatStore.setState({ activeSessionId: SESSION_A, isOpen: true });

      renderWithProviders(qc, <ChatWindow />);

      expect(await screen.findByText("Newest answer")).toBeInTheDocument();
      expect(countMessagesPageObservers(qc, SESSION_A)).toBe(1);
      expect(countMessagesPageObservers(qc)).toBe(1);

      // Open the saved annotations popover and click the saved annotation to jump to its older source.
      fireEvent.click(screen.getByRole("button", { name: /1 annotation/i }));
      const editBtn = await screen.findByRole("button", { name: /Edit annotation 1/i });
      fireEvent.click(editBtn);

      expect(await screen.findByText("Older answer text")).toBeInTheDocument();
      expect(mocks.listChatMessagesPage).toHaveBeenCalledTimes(1);
      expect(countMessagesPageObservers(qc, SESSION_A)).toBe(1);
      expect(countMessagesPageObservers(qc)).toBe(1);

      // Closing ChatWindow releases the single observer completely.
      act(() => {
        useChatStore.setState({ isOpen: false });
      });
      await waitFor(() => {
        expect(countMessagesPageObservers(qc, SESSION_A)).toBe(0);
        expect(countMessagesPageObservers(qc)).toBe(0);
      });
    });
  });

  describe("Must-fix #2: real-click Stop button during delayed first send across all three surfaces", () => {
    it.each([
      {
        label: "full-page Chat",
        sessionId: SESSION_A,
        draftKey: SESSION_A,
        mount: (qc: QueryClient) => {
          useChatStore.setState({ activeSessionId: SESSION_A });
          return renderWithProviders(qc, <ChatPage />);
        },
      },
      {
        label: "floating ChatWindow",
        sessionId: SESSION_A,
        draftKey: SESSION_A,
        mount: (qc: QueryClient) => {
          useChatStore.setState({ activeSessionId: SESSION_A, isOpen: true });
          return renderWithProviders(qc, <ChatWindow />);
        },
      },
      {
        label: "Space ProjectWorkbenchChat",
        sessionId: SESSION_SPACE,
        draftKey: `project-workbench:${spaceProject.id}`,
        mount: (qc: QueryClient) =>
          renderWithProviders(
            qc,
            <ProjectWorkbenchChat
              project={spaceProject}
              sessionId={SESSION_SPACE}
              onSwapLeadAgent={vi.fn()}
            />,
          ),
      },
    ])(
      "stops an in-flight first send via real Stop click on $label, restores prompt once, and leaves next send unaffected",
      async ({ sessionId, draftKey, mount }) => {
        const qc = makeQueryClient();
        let resolveFirstSend!: (value: unknown) => void;
        mocks.sendChatMessage.mockReturnValueOnce(
          new Promise((resolve) => {
            resolveFirstSend = resolve;
          }),
        );
        const durableRestores: ChatDraftRestore[] = [];
        mocks.listChatDraftRestores.mockImplementation(async () => ({
          restores: [...durableRestores],
        }));
        mocks.consumeChatDraftRestore.mockImplementation(async (_sid: string, restoreId: string) => {
          const idx = durableRestores.findIndex((r) => r.id === restoreId);
          if (idx >= 0) durableRestores.splice(idx, 1);
        });
        mocks.cancelTaskById.mockImplementation(async (taskId: string) => {
          durableRestores.push({
            id: "msg-inflight-1",
            chat_session_id: sessionId,
            content: "cancel this first send",
            attachments: [],
          });
          return {
            id: taskId,
            cancelled_chat_message: {
              chat_session_id: sessionId,
              message_id: "msg-inflight-1",
              content: "cancel this first send",
              restore_to_input: true,
              attachments: [],
            },
          };
        });

        mount(qc);

        const composer = screen.getByTestId("chat-composer") as HTMLTextAreaElement;
        fireEvent.change(composer, { target: { value: "cancel this first send" } });

        // Click the real Send button.
        const sendBtn = screen.getByRole("button", { name: chat.input.send_tooltip });
        fireEvent.click(sendBtn);

        // While sendChatMessage is still awaiting a task id, the real Stop button is clickable.
        const stopBtn = await screen.findByRole("button", { name: chat.input.stop_tooltip });
        expect(stopBtn).toBeEnabled();

        // Real user click on Stop; button immediately exits Stop mode so it cannot double-fire.
        fireEvent.click(stopBtn);
        await waitFor(() =>
          expect(screen.queryByRole("button", { name: chat.input.stop_tooltip })).not.toBeInTheDocument(),
        );

        // Now the delayed first send resolves with its server task id.
        await act(async () => {
          resolveFirstSend({
            message_id: "msg-inflight-1",
            task_id: TASK_1,
            created_at: "2026-12-20T00:02:00Z",
            supports_queue: true,
          });
        });

        // Only this first send is cancelled, and the prompt is restored exactly once.
        await waitFor(() => expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1));
        expect(mocks.cancelTaskById).toHaveBeenCalledWith(TASK_1, {
          queuedAction: "edit",
          sessionId,
          workspace: { workspaceId: "ws-1" },
        });
        await waitFor(() => expect(composer.value).toBe("cancel this first send"));
        expect(useChatStore.getState().inputDrafts[draftKey]).toBe("cancel this first send");
        await waitFor(() => expect(mocks.consumeChatDraftRestore).toHaveBeenCalledTimes(1));

        // Next send on the same surface succeeds without being cancelled.
        mocks.sendChatMessage.mockResolvedValueOnce({
          message_id: "msg-second-2",
          task_id: TASK_2,
          created_at: "2026-12-20T00:03:00Z",
          supports_queue: true,
        });
        fireEvent.change(composer, { target: { value: "second send stays live" } });
        const nextSendBtn = await screen.findByRole("button", { name: chat.input.send_tooltip });
        fireEvent.click(nextSendBtn);

        await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(2));
        expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1);
      },
    );

    it("does not expose or mis-trigger Stop after switching sessions while a send is in flight", async () => {
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.pendingTask(SESSION_B), {
        task_id: TASK_B,
        status: "running",
        supports_queue: true,
        queued_tasks: [],
      });
      useChatStore.setState({ activeSessionId: SESSION_A, isOpen: true });

      let resolveSendA!: (value: unknown) => void;
      mocks.sendChatMessage.mockReturnValueOnce(
        new Promise((resolve) => {
          resolveSendA = resolve;
        }),
      );
      mocks.cancelTaskById.mockResolvedValue({ id: TASK_B });

      renderWithProviders(qc, <ChatWindow />);

      const composer = screen.getByTestId("chat-composer") as HTMLTextAreaElement;
      fireEvent.change(composer, { target: { value: "session A prompt" } });
      fireEvent.click(screen.getByRole("button", { name: chat.input.send_tooltip }));

      // Stop is visible on Session A while its first send is in flight.
      await screen.findByRole("button", { name: chat.input.stop_tooltip });

      // Switch to Session B (which has its own running task TASK_B).
      act(() => {
        useChatStore.setState({ activeSessionId: SESSION_B });
      });

      // Clicking Stop on Session B cancels ONLY TASK_B, never Session A's in-flight send.
      const stopBtnB = await screen.findByRole("button", { name: chat.input.stop_tooltip });
      fireEvent.click(stopBtnB);
      await waitFor(() => expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1));
      expect(mocks.cancelTaskById).toHaveBeenCalledWith(TASK_B, {
        workspace: { workspaceId: "ws-1" },
      });

      // Session A's delayed send resolves cleanly and is NOT cancelled.
      await act(async () => {
        resolveSendA({
          message_id: "msg-a-keep",
          task_id: TASK_1,
          created_at: "2026-12-20T00:02:00Z",
          supports_queue: true,
        });
      });
      expect(mocks.cancelTaskById).toHaveBeenCalledTimes(1);
    });

    it("hides Stop when switching from an in-flight send to an idle session", async () => {
      const qc = makeQueryClient();
      useChatStore.setState({ activeSessionId: SESSION_A, isOpen: true });

      let resolveSendA!: (value: unknown) => void;
      mocks.sendChatMessage.mockReturnValueOnce(
        new Promise((resolve) => {
          resolveSendA = resolve;
        }),
      );

      renderWithProviders(qc, <ChatWindow />);

      const composer = screen.getByTestId("chat-composer") as HTMLTextAreaElement;
      fireEvent.change(composer, { target: { value: "session A prompt" } });
      fireEvent.click(screen.getByRole("button", { name: chat.input.send_tooltip }));

      await screen.findByRole("button", { name: chat.input.stop_tooltip });

      // Switching to idle Session B hides Stop completely (no accidental cancel).
      act(() => {
        useChatStore.setState({ activeSessionId: SESSION_B });
      });
      await waitFor(() =>
        expect(screen.queryByRole("button", { name: chat.input.stop_tooltip })).not.toBeInTheDocument(),
      );

      // Returning to Session A while still in flight restores the Stop button.
      act(() => {
        useChatStore.setState({ activeSessionId: SESSION_A });
      });
      expect(await screen.findByRole("button", { name: chat.input.stop_tooltip })).toBeEnabled();

      // Resolving Session A without clicking Stop never cancels it.
      await act(async () => {
        resolveSendA({
          message_id: "msg-a-idle-switch",
          task_id: TASK_1,
          created_at: "2026-12-20T00:02:00Z",
          supports_queue: true,
        });
      });
      expect(mocks.cancelTaskById).not.toHaveBeenCalled();
    });
  });

  describe("A sent message keeps the row it was first drawn in", () => {
    const text = "check the last run";
    const surfaces: [string, string, () => ReactNode][] = [
      ["chat page", SESSION_A, () => <ChatPage />],
      ["chat window", SESSION_A, () => { useChatStore.setState({ isOpen: true }); return <ChatWindow />; }],
      ["project chat", SESSION_SPACE, () => (
        <ProjectWorkbenchChat project={spaceProject} sessionId={SESSION_SPACE} onSwapLeadAgent={vi.fn()} />
      )],
    ];
    const bubbles = () => [...document.querySelectorAll('[data-role="user"], [data-slot="chat-queue-bubble"]')];

    function deferSend(sessionId: string) {
      let resolve!: (value: unknown) => void;
      mocks.sendChatMessage.mockReturnValueOnce(new Promise((r) => { resolve = r; }));
      mocks.listChatMessagesPage.mockImplementation(async () => stored(sessionId));
      return () => act(async () => {
        resolve({ message_id: "msg-sent", task_id: TASK_1, created_at: "2026-12-20T00:02:00Z", supports_queue: true });
      });
    }
    function stored(sessionId: string): ChatMessagesPage {
      const messages = [assistantMessage(`msg-${sessionId}`, sessionId, "Earlier reply", "2026-12-20T00:01:00Z")];
      if (mocks.sendChatMessage.mock.calls.length > 0) {
        messages.push({ ...assistantMessage("msg-sent", sessionId, text, "2026-12-20T00:02:00Z"), role: "user", task_id: TASK_1 });
      }
      return {
        messages,
        limit: 50,
        has_more: false,
      };
    }
    function send() {
      fireEvent.change(screen.getByTestId("chat-composer"), { target: { value: text } });
      fireEvent.click(document.querySelector('[data-slot="chat-send-button"] button')!);
    }
    /** The realtime event, which can be ahead of the send response. */
    const receive = (qc: QueryClient, sessionId: string) => act(() => {
      qc.setQueryData(chatKeys.messagesPage(sessionId), { pages: [stored(sessionId)], pageParams: [null] });
    });

    beforeEach(() => {
      resetChatViewMemory();
      useChatStore.setState({ activeSessionId: SESSION_A });
    });

    it.each(surfaces)("%s: when the realtime message arrives before the send response", async (_label, sessionId, ui) => {
      const qc = makeQueryClient();
      const respond = deferSend(sessionId);
      renderWithProviders(qc, ui());
      send();
      await waitFor(() => expect(bubbles()).toHaveLength(1));
      const bubble = bubbles()[0];

      receive(qc, sessionId);
      expect(bubbles()).toEqual([bubble]);

      await respond();
      expect(bubbles()).toEqual([bubble]);
    });

    it.each(surfaces)("%s: when the send response arrives first", async (_label, sessionId, ui) => {
      const qc = makeQueryClient();
      const respond = deferSend(sessionId);
      renderWithProviders(qc, ui());
      send();
      await waitFor(() => expect(bubbles()).toHaveLength(1));
      const bubble = bubbles()[0];

      await respond();
      expect(bubbles()).toEqual([bubble]);
    });

    it.each(surfaces)("%s: when the message waits behind a running reply", async (_label, sessionId, ui) => {
      const qc = makeQueryClient();
      const running = { task_id: TASK_B, status: "running", supports_queue: true, queued_tasks: [] };
      qc.setQueryData(chatKeys.pendingTask(sessionId), running);
      mocks.getPendingChatTask.mockImplementation(async () => mocks.sendChatMessage.mock.calls.length === 0 ? running : {
        ...running,
        queued_tasks: [{ task_id: TASK_1, message_id: "msg-sent", status: "queued", created_at: "2026-12-20T00:02:00Z", content: text }],
      });
      const respond = deferSend(sessionId);
      renderWithProviders(qc, ui());
      send();
      await waitFor(() => expect(bubbles()).toHaveLength(1));
      const bubble = bubbles()[0];

      receive(qc, sessionId);
      expect(bubbles()).toEqual([bubble]);

      await respond();
      expect(bubbles()).toEqual([bubble]);
    });
  });

  describe("Quote reply", () => {
    const older = assistantMessage("msg-old", SESSION_A, "Plan A: **move** the toggle", "2026-12-20T00:00:30Z");
    const mine: ChatMessage = {
      ...assistantMessage("msg-mine", SESSION_A, "", "2026-12-20T00:02:00Z"),
      role: "user",
      attachments: [{ id: "att-1", filename: "mock.png", content_type: "image/png", url: "/mock.png" }],
    } as unknown as ChatMessage;

    function page(messages: ChatMessage[], hasMore = false) {
      return {
        pages: [{
          messages,
          limit: 50,
          has_more: hasMore,
          next_cursor: hasMore ? { created_at: messages[0]!.created_at, id: messages[0]!.id } : null,
        } satisfies ChatMessagesPage],
        pageParams: [null],
      };
    }
    const bar = () => document.querySelector('[data-slot="chat-quote-bar"]');
    const line = () => document.querySelector('[data-slot="quoted-message"]');
    const composer = () => screen.getByTestId("chat-composer") as HTMLTextAreaElement;
    const quoteButtons = () => screen.queryAllByRole("button", { name: "Reply" });

    beforeEach(() => {
      shell.workspaceV1 = true;
      resetChatViewMemory();
      useChatStore.setState({ activeSessionId: SESSION_A });
    });
    afterEach(() => {
      shell.workspaceV1 = false;
    });

    const surfaces: [string, string, () => ReactNode][] = [
      ["chat page", SESSION_A, () => <ChatPage />],
      ["chat window", SESSION_A, () => { useChatStore.setState({ isOpen: true }); return <ChatWindow />; }],
      ["project chat", SESSION_SPACE, () => (
        <ProjectWorkbenchChat project={spaceProject} sessionId={SESSION_SPACE} onSwapLeadAgent={vi.fn()} />
      )],
    ];
    it.each(surfaces)("sends the quoted message with the text on the %s", async (_name, sessionId, surface) => {
      const qc = makeQueryClient();
      mocks.sendChatMessage.mockResolvedValue({
        message_id: "msg-sent", task_id: TASK_1, created_at: "2026-12-20T00:03:00Z", supports_queue: true,
      });
      // Hold the refetch after the send: this checks the row the send itself writes.
      mocks.listChatMessagesPage.mockReturnValue(new Promise(() => {}));
      renderWithProviders(qc, surface());

      fireEvent.click((await screen.findAllByRole("button", { name: "Reply" }))[0]!);
      expect(bar()).toHaveTextContent(`Lambda · Reply in ${sessionId}`);
      fireEvent.change(composer(), { target: { value: "change this" } });
      const send = screen.getByRole("button", { name: /^Send/ });
      await waitFor(() => expect(send).not.toBeDisabled());
      fireEvent.click(send);

      await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
      const [sentTo, text, , options] = mocks.sendChatMessage.mock.calls[0]!;
      expect([sentTo, text, options.quotedMessage.id]).toEqual([sessionId, "change this", `msg-${sessionId}`]);
      // The bar leaves with the draft; the sent bubble carries the quote.
      expect(bar()).toBeNull();
      expect(line()).toHaveTextContent(`Lambda · Reply in ${sessionId}`);
      await waitFor(() => expect(qc.getQueryData<{ pages: ChatMessagesPage[] }>(chatKeys.messagesPage(sessionId))
        ?.pages[0]?.messages.find((m) => m.id === "msg-sent")?.quoted_message?.id).toBe(`msg-${sessionId}`));
    });

    it.each([
      [chat.message_list.retry_action, true],
      [chat.message_list.resend_action, true],
      [chat.message_list.retry_action, false],
      [chat.message_list.resend_action, false],
    ] as const)("%s uses the original quote only when enabled (multica_v1=%s)", async (name, enabled) => {
      shell.workspaceV1 = enabled;
      const qc = makeQueryClient();
      const quote = { id: older.id, role: older.role, content: older.content };
      const draftQuote = { id: "msg-other", role: "assistant", content: "Plan B" } as const;
      useChatStore.getState().setInputDraftQuote(SESSION_A, draftQuote);
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([
        {
          ...assistantMessage("msg-reply", SESSION_A, "change this", "2026-12-20T00:01:00Z"),
          role: "user", task_id: TASK_1, quoted_message: quote,
        },
        {
          ...assistantMessage("msg-failed", SESSION_A, "disconnected", "2026-12-20T00:02:00Z"),
          task_id: TASK_2, input_task_id: TASK_1, failure_reason: "agent_error.provider_network",
        },
      ]));
      mocks.sendChatMessage.mockResolvedValue({
        message_id: "msg-resent", task_id: "task-new", created_at: "2026-12-20T00:03:00Z",
      });
      renderWithProviders(qc, <ChatPage />);

      fireEvent.click(screen.getByRole("button", { name }));

      await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
      const [sentTo, text, , options] = mocks.sendChatMessage.mock.calls[0]!;
      expect([sentTo, text]).toEqual([SESSION_A, "change this"]);
      expect(options.quotedMessage).toEqual(enabled ? quote : undefined);
      expect(useChatStore.getState().inputDraftQuotes[SESSION_A]).toEqual(draftQuote);
    });

    it.each([
      [chat.message_list.retry_action, { attachment_ids: ["copy-1"] }, null],
      [chat.message_list.resend_action, { attachment_ids: ["copy-1"] }, null],
      // A server that predates resend_message_id sends the text alone.
      [chat.message_list.retry_action, {}, chat.input.attachment_bind_failed_toast],
      [
        chat.message_list.retry_action,
        new ApiError("full", 403, "Forbidden", { code: "storage_limit_reached" }),
        chat.input.storage_full_toast,
      ],
    ] as const)("%s asks the server to copy the message's files (%j)", async (name, outcome, warning) => {
      const qc = makeQueryClient();
      const file = { id: "att-1", filename: "mock.png", content_type: "image/png", url: "/mock.png" };
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([
        {
          ...assistantMessage("msg-ask", SESSION_A, "use this", "2026-12-20T00:01:00Z"),
          role: "user", task_id: TASK_1, attachments: [file as Attachment],
        },
        {
          ...assistantMessage("msg-failed", SESSION_A, "disconnected", "2026-12-20T00:02:00Z"),
          task_id: TASK_2, input_task_id: TASK_1, failure_reason: "agent_error.provider_network",
        },
      ]));
      if (outcome instanceof ApiError) mocks.sendChatMessage.mockRejectedValue(outcome);
      else mocks.sendChatMessage.mockResolvedValue({
        message_id: "msg-resent", task_id: "task-new", created_at: "2026-12-20T00:03:00Z", ...outcome,
      });
      const error = vi.spyOn(toast, "error");
      // Hold the refetch after the send: this checks the row the send itself writes.
      mocks.listChatMessagesPage.mockReturnValue(new Promise(() => {}));
      renderWithProviders(qc, <ChatPage />);

      fireEvent.click(screen.getByRole("button", { name }));

      await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
      const [sentTo, text, ids, options] = mocks.sendChatMessage.mock.calls[0]!;
      expect([sentTo, text, ids, options.resendMessageId]).toEqual([SESSION_A, "use this", undefined, "msg-ask"]);
      await waitFor(() => expect(qc.getQueryData<{ pages: ChatMessagesPage[] }>(chatKeys.messagesPage(SESSION_A))
        ?.pages[0]?.messages.some((m) => m.id === "msg-resent")).toBe(!(outcome instanceof ApiError)));
      if (warning) await waitFor(() => expect(error).toHaveBeenCalledWith(warning));
      else expect(error).not.toHaveBeenCalled();
      error.mockRestore();
    });

    describe("scroll position after sending", () => {
      const EXTENT = 2000;
      const VIEWPORT = 400;
      const following = () => mocks.listCommits.at(-1)!.follows;

      /** jsdom has no layout: give the list one, resting at the live end. */
      function layOut() {
        // The message list, not the Chat page's session list beside it.
        const el = document.querySelector<HTMLElement>("[data-tab-scroll-root]:not([data-chat-session-scroller])")!;
        const at = { top: EXTENT - VIEWPORT, height: EXTENT };
        Object.defineProperties(el, {
          scrollHeight: { configurable: true, get: () => at.height },
          clientHeight: { configurable: true, get: () => VIEWPORT },
          scrollTop: { configurable: true, get: () => at.top, set: (v: number) => { at.top = v; } },
        });
        act(() => void el.dispatchEvent(new Event("scroll")));
        return {
          scrollUp: (px: number) => act(() => {
            el.dispatchEvent(new WheelEvent("wheel", { deltaY: -px }));
            at.top -= px;
            el.dispatchEvent(new Event("scroll"));
          }),
        };
      }
      const quoteMessage = async () => {
        fireEvent.click((await screen.findAllByRole("button", { name: "Reply" }))[0]!);
      };
      const annotate = async (sessionId: string) => {
        act(() => void useCommentDraftStore.getState().addAnnotation(`chat:${sessionId}`, {
          id: "ann-1", sourceCommentId: `msg-${sessionId}`, sourceActorName: "Lambda",
          quote: "Reply", note: "Say more", start: 0, prefix: "", suffix: " in",
        }));
      };
      async function send(sessionId: string, surface: ReactNode, { scrolledUp, quote }: {
        scrolledUp: boolean;
        quote?: (sessionId: string) => Promise<void>;
      }) {
        mocks.sendChatMessage.mockResolvedValue({
          message_id: "msg-sent", task_id: TASK_1, created_at: "2026-12-20T00:03:00Z", supports_queue: true,
        });
        mocks.listChatMessagesPage.mockReturnValue(new Promise(() => {}));
        renderWithProviders(makeQueryClient(), surface);
        const list = layOut();
        if (scrolledUp) {
          list.scrollUp(600);
          expect(following()).toBe(false);
        }
        await quote?.(sessionId);
        fireEvent.change(composer(), { target: { value: "change this" } });
        const button = screen.getByRole("button", { name: /^Send/ });
        await waitFor(() => expect(button).not.toBeDisabled());
        fireEvent.click(button);
        await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(document.querySelectorAll('[data-role="user"]')).toHaveLength(1));
      }

      it.each(surfaces)("stays put for a message quote while reading history on the %s", async (_name, sessionId, surface) => {
        await send(sessionId, surface(), { scrolledUp: true, quote: quoteMessage });
        expect(following()).toBe(false);
      });
      it.each(surfaces)("stays put for an annotation while reading history on the %s", async (_name, sessionId, surface) => {
        await send(sessionId, surface(), { scrolledUp: true, quote: annotate });
        expect(following()).toBe(false);
      });
      it.each([["message quote", quoteMessage], ["annotation", annotate]])("keeps following at the live end after a %s", async (_name, quote) => {
        await send(SESSION_A, <ChatPage />, { scrolledUp: false, quote });
        expect(following()).toBe(true);
      });
      it("still returns to the live end for a message without a quote", async () => {
        await send(SESSION_A, <ChatPage />, { scrolledUp: true });
        expect(following()).toBe(true);
      });
    });

    it("keeps one quote per chat and clears it without touching the text", () => {
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([older, mine]));
      renderWithProviders(qc, <ChatPage />);
      fireEvent.change(composer(), { target: { value: "half written" } });

      // An attachment-only message is named by its file.
      fireEvent.click(quoteButtons()[1]!);
      expect(bar()).toHaveTextContent("You · mock.png");
      fireEvent.click(quoteButtons()[0]!);
      expect(bar()).toHaveTextContent("Lambda · Plan A: move the toggle");
      expect(document.querySelectorAll('[data-slot="chat-quote-bar"]')).toHaveLength(1);

      act(() => useChatStore.setState({ activeSessionId: SESSION_B }));
      expect(bar()).toBeNull();
      act(() => useChatStore.setState({ activeSessionId: SESSION_A }));
      expect(bar()).toHaveTextContent("Plan A");

      fireEvent.click(screen.getByRole("button", { name: "Remove quote" }));
      expect(bar()).toBeNull();
      expect(composer().value).toBe("half written");
    });

    it("gives text and quote back when the server refuses the quote", async () => {
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([older]));
      mocks.sendChatMessage.mockRejectedValue(
        new ApiError("gone", 409, "Conflict", { code: "quoted_message_unavailable" }),
      );
      renderWithProviders(qc, <ChatPage />);
      fireEvent.click(quoteButtons()[0]!);
      fireEvent.change(composer(), { target: { value: "change this" } });
      const send = screen.getByRole("button", { name: /^Send/ });
      await waitFor(() => expect(send).not.toBeDisabled());
      fireEvent.click(send);

      await waitFor(() => expect(composer().value).toBe("change this"));
      expect(bar()).toHaveTextContent("Plan A");
      expect(line()).toBeNull();
    });

    it("restores the quote of a cancelled message, but never over a quote being written", async () => {
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([older]));
      qc.setQueryData(chatKeys.draftRestores(SESSION_A), {
        restores: [{
          id: "msg-cancelled", chat_session_id: SESSION_A, content: "bring this back",
          quoted_message: { id: "msg-other", role: "assistant", content: "Plan B" },
        }],
      });
      useChatStore.getState().setInputDraftQuote(SESSION_A, { id: "msg-old", role: "assistant", content: "Plan A" });
      renderWithProviders(qc, <ChatPage />);
      expect(bar()).toHaveTextContent("Plan A");
      expect(composer().value).toBe("");

      fireEvent.click(screen.getByRole("button", { name: "Remove quote" }));
      await waitFor(() => expect(composer().value).toBe("bring this back"));
      expect(bar()).toHaveTextContent("Plan B");
    });

    it("jumps from a sent quote to an original that is not loaded yet", async () => {
      const qc = makeQueryClient();
      const reply: ChatMessage = {
        ...assistantMessage("msg-reply", SESSION_A, "change this", "2026-12-20T00:05:00Z"),
        role: "user",
        quoted_message: { id: "msg-old", role: "assistant", content: older.content },
      };
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([reply], true));
      mocks.listChatMessagesPage.mockResolvedValue({ messages: [older], limit: 50, has_more: false });
      renderWithProviders(qc, <ChatPage />);

      expect(mocks.listCommits.at(-1)).toEqual({ rows: 1, follows: true });
      fireEvent.click(line()!);
      await waitFor(() => expect(document.querySelector('[data-comment-highlighted="true"]'))
        .toHaveTextContent("Plan A: move the toggle"));
      expect(mocks.listChatMessagesPage).toHaveBeenCalledTimes(1);
      // A list still following the live end scrolls back down when the page lands.
      expect(mocks.listCommits.find((commit) => commit.rows === 2)).toEqual({ rows: 2, follows: false });
    });

    it("offers no quote on notices, failures and unsent messages, and no link to a deleted original", () => {
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([
        { ...older, id: "notice", message_kind: "project_notice" },
        { ...older, id: "failed", failure_reason: "agent_error" },
        { ...older, id: "silent", content: "", message_kind: "no_response" },
        { ...older, id: "optimistic:1", role: "user", quoted_message: { id: "gone", unavailable: true } },
      ]));
      renderWithProviders(qc, <ChatPage />);
      expect(quoteButtons()).toHaveLength(0);
      expect(line()).toHaveTextContent("Original message unavailable");
      expect(line()!.tagName).toBe("SPAN");
    });

    it("shows nothing and sends no quote while multica_v1 is off", async () => {
      shell.workspaceV1 = false;
      const qc = makeQueryClient();
      qc.setQueryData(chatKeys.messagesPage(SESSION_A), page([
        older,
        { ...mine, content: "hi", quoted_message: { id: "msg-old", role: "assistant", content: "Plan A" } },
      ]));
      useChatStore.getState().setInputDraftQuote(SESSION_A, { id: "msg-old" });
      renderWithProviders(qc, <ChatPage />);
      expect(quoteButtons()).toHaveLength(0);
      expect(bar()).toBeNull();
      expect(line()).toBeNull();

      fireEvent.change(composer(), { target: { value: "plain" } });
      const send = screen.getByRole("button", { name: /^Send/ });
      await waitFor(() => expect(send).not.toBeDisabled());
      fireEvent.click(send);
      await waitFor(() => expect(mocks.sendChatMessage).toHaveBeenCalledTimes(1));
      expect(mocks.sendChatMessage.mock.calls[0]![3].quotedMessage).toBeUndefined();
    });

    it("keeps banner, placeholder, and Send tooltip in agreement when an archived chat has an unbound agent", async () => {
      const qc = makeQueryClient();
      qc.setQueryData(agentListOptions("ws-1").queryKey, [
        { ...agent, runtime_id: "" },
      ]);
      qc.setQueryData(chatSessionsOptions("ws-1").queryKey, [
        { ...sessionA, status: "archived" },
        sessionB,
      ]);

      renderWithProviders(qc, <ChatPage />);

      expect(screen.getByRole("status")).toHaveTextContent(
        "This conversation is archived and read-only.",
      );
      expect(composer()).toHaveAttribute("placeholder", "This chat is archived");
      const sendButton = screen.getByRole("button", { name: /^Send/ });
      expect(sendButton).toHaveAttribute("aria-disabled", "true");
      act(() => sendButton.focus());
      expect(await screen.findByText("This chat is archived")).toBeInTheDocument();
      expect(screen.queryByText("Bind a runtime to continue")).toBeNull();
    });
  });
});
