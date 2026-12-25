import { describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import { chatKeys } from "@multica/core/chat/queries";
import { api } from "@multica/core/api";
import type { Attachment, ChatMessage, ChatQuickAction, TaskMessagePayload } from "@multica/core/types";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
import type { ReactElement } from "react";
import enChat from "../../locales/en/chat.json";
import enCommon from "../../locales/en/common.json";
import zhHansAgents from "../../locales/zh-Hans/agents.json";
import zhHansChat from "../../locales/zh-Hans/chat.json";

const retryWakeupMutate = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/chat/mutations", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/chat/mutations")>();
  return {
    ...actual,
    useRetryChatWakeup: () => ({ mutate: retryWakeupMutate, isPending: false }),
  };
});

// A zero-height jsdom viewport needs an eager list. Use the real row keys
// so the live-to-persisted handoff still exercises React reconciliation.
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
  }) => {
    return (
      <div data-follow-at-bottom={String(following)}>
        {data.map((item, i) => (
          <div key={item.key} data-row-key={item.key}>
            {itemContent(i, item)}
          </div>
        ))}
        {footer}
      </div>
    );
  },
}));

import { ChatMessageList, extractUserBubbleMedia } from "./chat-message-list";
import { markSteeredMessageId, resetChatViewMemory } from "./chat-view-memory";

vi.mock("@multica/core/hooks", async (load) => ({
  ...await load<typeof import("@multica/core/hooks")>(), useWorkspaceId: () => "workspace",
}));
vi.mock("@multica/core/api", async (load) => ({
  ...await load<typeof import("@multica/core/api")>(),
  api: { getTaskToolApprovals: vi.fn(), decideTaskToolApproval: vi.fn() },
}));

const TEST_RESOURCES = { en: { chat: enChat, common: enCommon } };
const TASK_ID = "6af44cbe-80ab-4dfe-b07d-bd3cfd588f4d";

function taskMsg(
  seq: number,
  type: TaskMessagePayload["type"],
  extra: Partial<TaskMessagePayload> = {},
): TaskMessagePayload {
  return { task_id: TASK_ID, seq, type, ...extra } as TaskMessagePayload;
}

function pdfAttachment(id: string): Attachment {
  return {
    id,
    workspace_id: "workspace-1",
    issue_id: null,
    comment_id: null,
    chat_session_id: "session-1",
    chat_message_id: null,
    uploader_type: "member",
    uploader_id: "member-1",
    filename: "report.pdf",
    url: "/uploads/report.pdf",
    download_url: `/api/attachments/${id}/download`,
    markdown_url: `/api/attachments/${id}/download`,
    content_type: "application/pdf",
    size_bytes: 1024,
    created_at: "2026-09-17T00:00:00Z",
  };
}

// A streaming timeline whose middle (tool steps) is non-empty, so the live
// footer renders the "N steps" outer fold.
const INITIAL_MESSAGES: TaskMessagePayload[] = [
  taskMsg(0, "text", { content: "Looking into it. " }),
  taskMsg(1, "tool_use", { tool: "Bash", input: { command: "go test ./..." } }),
  taskMsg(2, "tool_result", { tool: "Bash", output: "ok" }),
];

function renderList(qc: QueryClient) {
  qc.setQueryData(chatKeys.taskMessages(TASK_ID), INITIAL_MESSAGES);
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <QueryClientProvider client={qc}>
        <ChatMessageList
          messages={[]}
          pendingTask={{ task_id: TASK_ID, status: "running" }}
          availability={undefined}
        />
      </QueryClientProvider>
    </I18nProvider>,
  );
}

function sessionView(qc: QueryClient) {
  return function view(
    messages: Parameters<typeof ChatMessageList>[0]["messages"],
    pendingTask: Parameters<typeof ChatMessageList>[0]["pendingTask"],
  ) {
    return (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList messages={messages} pendingTask={pendingTask} availability="online" />
        </QueryClientProvider>
      </I18nProvider>
    );
  };
}

function pushTaskMessage(qc: QueryClient, msg: TaskMessagePayload) {
  // Mirrors useRealtimeSync's task:message handler: a new array lands in the
  // shared task-messages cache on every streamed message.
  act(() => {
    qc.setQueryData<TaskMessagePayload[]>(
      chatKeys.taskMessages(TASK_ID),
      (old = []) => [...old, msg],
    );
  });
}

it("allows the pending tool from the original live chat", async () => {
  const qc = new QueryClient();
  vi.mocked(api.getTaskToolApprovals).mockResolvedValue({ pending: ["call"], can_decide: true });
  renderList(qc);
  pushTaskMessage(qc, taskMsg(3, "tool_use", {
    tool: "Bash", input: { command: "pwd" }, call_id: "call", content: "agents-api:approval-request",
  }));
  fireEvent.click(await screen.findByRole("button", { name: "Allow once" }));
  await screen.findByText("Decision received");
  expect(api.decideTaskToolApproval).toHaveBeenCalledWith(TASK_ID, "call", "allow");
});

describe("ChatMessageList steer receipts", () => {
  it.each(["", "Read both documents"])("keeps every attachment on the rejected user message with caption %j", (content) => {
    const attachments = [
      pdfAttachment("11111111-2222-3333-4444-555555555555"),
      { ...pdfAttachment("11111111-2222-3333-4444-666666666666"), filename: "appendix.pdf" },
    ];
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "original", chat_session_id: "session-1", task_id: null, role: "user",
              content, created_at: "", attachments, steer_status: "rejected",
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
    const row = screen.getByText("appendix.pdf").closest<HTMLElement>("[data-row-key]")!;
    if (content) expect(within(row).getByText(content)).toBeInTheDocument();
    expect(within(row).getByRole("status")).toHaveTextContent(enChat.message_list.steer_receipt.rejected);
    for (const file of attachments) expect(within(row).getByText(file.filename)).toBeInTheDocument();
  });

  it.each(["submitted", "accepted", "applied", "rejected", "unknown"] as const)(
    "shows the %s receipt on the original user bubble only",
    (steer_status) => {
      const user: ChatMessage = {
        id: "original", chat_session_id: "session", task_id: null, role: "user",
        content: "Keep the first section", created_at: "", steer_status,
      };
      render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={new QueryClient()}>
            <ChatMessageList
              messages={[user, { ...user, id: "reply", role: "assistant", content: "Agent reply" }]}
              pendingTask={null}
              availability="online"
            />
          </QueryClientProvider>
        </I18nProvider>,
      );

      const row = screen.getByText(user.content).closest<HTMLElement>("[data-row-key]")!;
      const label = enChat.message_list.steer_receipt[steer_status];
      expect(within(row).getByRole("status")).toHaveTextContent(label);
      expect(screen.getAllByText(label)).toHaveLength(1);
    },
  );
});

describe("ChatMessageList live follow (#6697)", () => {
  it("starts following on a fresh visit", () => {
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const list = container.querySelector("[data-follow-at-bottom]");
    expect(list).toHaveAttribute("data-follow-at-bottom", "true");
  });

  it("does not follow while older history is being prepended", () => {
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[]}
            pendingTask={null}
            availability="online"
            isFetchingOlderMessages
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(container.querySelector("[data-follow-at-bottom]")).toHaveAttribute(
      "data-follow-at-bottom",
      "false",
    );
  });
});

describe("ChatMessageList live timeline (MUL-3960 regression)", () => {
  it("does not remount the live timeline when a streamed message arrives", async () => {
    const qc = new QueryClient();
    renderList(qc);

    // Paired tool_use + tool_result count as 1 step (buildSteps).
    const foldTrigger = await screen.findByRole("button", { name: /1 step/i });
    const streamRootBefore = foldTrigger.closest('[data-slot="chat-thinking-stream"]');

    pushTaskMessage(
      qc,
      taskMsg(3, "tool_use", { tool: "Read", input: { file_path: "/tmp/x" } }),
    );

    // The stream re-renders in place: same DOM node, updated step count.
    const updatedTrigger = await screen.findByRole("button", { name: /2 steps/i });
    expect(updatedTrigger.closest('[data-slot="chat-thinking-stream"]')).toBe(streamRootBefore);
    expect(document.contains(foldTrigger)).toBe(true);
  });

  it("keeps a user-toggled streaming fold state across messages and across settle", async () => {
    resetChatViewMemory();
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), INITIAL_MESSAGES);
    const view = sessionView(qc);
    const { rerender } = render(view([], { task_id: TASK_ID, status: "running" }));

    // Active runs expand by default so steps appear live as they arrive.
    const foldTrigger = await screen.findByRole("button", { name: /1 step/i });
    expect(foldTrigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Run go test ./..." })).toBeInTheDocument();

    // Manually collapse and re-open to record explicit user preference.
    act(() => {
      foldTrigger.click();
    });
    expect(foldTrigger).toHaveAttribute("aria-expanded", "false");
    act(() => {
      foldTrigger.click();
    });
    expect(foldTrigger).toHaveAttribute("aria-expanded", "true");

    pushTaskMessage(
      qc,
      taskMsg(3, "tool_use", { tool: "Read", input: { file_path: "/tmp/x" } }),
    );

    // A streamed message must not reset the user's expanded state.
    const updatedTrigger = await screen.findByRole("button", { name: /2 steps/i });
    expect(updatedTrigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Run go test ./..." })).toBeInTheDocument();

    // Settling preserves the fold the reader explicitly opened.
    rerender(view([{
      id: "persisted-answer",
      chat_session_id: "session-1",
      role: "assistant",
      content: "Done.",
      task_id: TASK_ID,
      created_at: "2026-09-17T00:00:00Z",
    }], null));
    const settledTrigger = await screen.findByRole("button", { name: /2 steps/i });
    expect(settledTrigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Run go test ./..." })).toBeInTheDocument();
  });

  it("keeps the command step clean after an unnamed empty result", async () => {
    const qc = new QueryClient();
    renderList(qc);
    pushTaskMessage(qc, taskMsg(3, "tool_use", {
      tool: "exec_command",
      input: { command: "git diff --quiet" },
    }));
    pushTaskMessage(qc, taskMsg(4, "tool_result", { output: "" }));

    const fold = await screen.findByRole("button", { name: /2 steps/i });
    expect(fold).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Run git diff --quiet" })).toBeInTheDocument();
    expect(screen.queryByText("Result")).not.toBeInTheDocument();
  });

  it("lifts only the latest narration above the active timeline while a tool runs", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool: "Read", input: { path: "/tmp/x" } }),
      taskMsg(1, "text", { content: "Let me check the workspace configuration first." }),
      taskMsg(2, "tool_use", { tool: "Bash", input: { command: "pnpm run build" } }),
      taskMsg(3, "text", { content: "Please approve the sample request, then I can continue." }),
      taskMsg(4, "tool_use", { tool: "Bash", input: { command: "pnpm run synthetic-check" } }),
    ]);
    render(sessionView(qc)([], { task_id: TASK_ID, status: "running" }));

    const fold = await screen.findByRole("button", { name: /3 steps/i });
    expect(fold).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByRole("button", { name: "Run pnpm run synthetic-check" })).toBeInTheDocument();
    const narration = screen.getByText("Please approve the sample request, then I can continue.");
    // Chronological order: the lifted narration precedes the active live
    // ThinkingStream at the bottom frontier.
    expect(narration.compareDocumentPosition(fold) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // Once the trailing answer starts streaming, the timeline auto-collapses
    // and the narration rejoins the folded history.
    pushTaskMessage(qc, taskMsg(5, "text", { content: "All checks passed." }));
    expect(await screen.findByText("All checks passed.")).toBeInTheDocument();
    expect(
      screen.queryByText("Please approve the sample request, then I can continue."),
    ).not.toBeInTheDocument();

    // Expanding the fold keeps both earlier narrations readable as history.
    fireEvent.click(await screen.findByRole("button", { name: /3 steps/i }));
    expect(
      screen.getByText("Let me check the workspace configuration first."),
    ).toBeInTheDocument();
    expect(
      screen.getByText("Please approve the sample request, then I can continue."),
    ).toBeInTheDocument();
  });

  it("keeps the lifted narration outside the fold when only whitespace streams after a tool", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool: "Read", input: { path: "/tmp/x" } }),
      taskMsg(1, "text", { content: "Please approve the sample request, then I can continue." }),
      taskMsg(2, "tool_use", { tool: "Bash", input: { command: "pnpm run synthetic-check" } }),
    ]);
    render(sessionView(qc)([], { task_id: TASK_ID, status: "running" }));

    await screen.findByRole("button", { name: /2 steps/i });
    await screen.findByText("Please approve the sample request, then I can continue.");

    // Whitespace after the last tool lands in `final`, but it is not an
    // answer yet: the narration must stay lifted and no empty answer block
    // may appear.
    pushTaskMessage(qc, taskMsg(3, "text", { content: "\n\n" }));
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
    });
    const fold = screen.getByRole("button", { name: /2 steps/i });
    expect(fold).toHaveAttribute("aria-expanded", "true");
    const narration = screen.getByText("Please approve the sample request, then I can continue.");
    expect(narration.compareDocumentPosition(fold) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(narration.closest("[data-slot='collapsible-content']")).toBeNull();
  });

  it("applies an embedded surface content transform to streamed text", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "text", {
        content:
          "Draft ready.\n<agent_draft>{\"name\":\"Hidden protocol\"}</agent_draft>",
      }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[]}
            pendingTask={{ task_id: TASK_ID, status: "running" }}
            availability="online"
            transformContent={(content) =>
              content.replace(
                /<agent_draft>[\s\S]*?<\/agent_draft>/g,
                "",
              )
            }
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Draft ready.")).toBeInTheDocument();
    expect(screen.queryByText(/Hidden protocol/)).not.toBeInTheDocument();
  });

  it("hides a partial quick-actions protocol footer while text streams", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "text", {
        content:
          "Draft ready.\n```quick-actions\n[{\"label\":\"Hidden suggestion\"",
      }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[]}
            pendingTask={{ task_id: TASK_ID, status: "running" }}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Draft ready.")).toBeInTheDocument();
    expect(screen.queryByText(/Hidden suggestion/)).not.toBeInTheDocument();
  });

  it("keeps attachments visible when a settled content transform removes their inline reference", async () => {
    const attachmentId = "11111111-2222-3333-4444-555555555555";
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "transformed-attachment",
              chat_session_id: "session-1",
              role: "assistant",
              content:
                `<agent_draft>!file[report.pdf](/api/attachments/${attachmentId}/download)</agent_draft>` +
                "Visible answer",
              task_id: null,
              created_at: "2026-09-17T00:00:00Z",
              attachments: [pdfAttachment(attachmentId)],
            }]}
            pendingTask={null}
            availability="online"
            transformContent={(content) =>
              content.replace(/<agent_draft>[\s\S]*<\/agent_draft>/, "")
            }
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Visible answer")).toBeInTheDocument();
    expect(screen.getByText("report.pdf")).toBeInTheDocument();
  });

  it("does not offer Copy for an attachment-only reply", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "attachment-only",
              chat_session_id: "session-1",
              role: "assistant",
              content: "",
              task_id: null,
              created_at: "2026-09-17T00:00:00Z",
              attachments: [
                pdfAttachment("11111111-2222-3333-4444-555555555555"),
              ],
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("report.pdf")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Copy" })).not.toBeInTheDocument();
  });

  it("renders the canonical settled answer while preserving preface prose outside the WorkLog", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "text", { content: "first timeline fragment" }),
      taskMsg(1, "thinking", { content: "checking" }),
      taskMsg(2, "text", { content: "second timeline fragment" }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[{
              id: "settled-answer",
              chat_session_id: "session-1",
              role: "assistant",
              content: "Complete canonical answer",
              task_id: TASK_ID,
              created_at: "2026-09-17T00:00:00Z",
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Complete canonical answer")).toBeInTheDocument();
    expect(screen.getAllByText("Complete canonical answer")).toHaveLength(1);
    const foldTrigger = screen.getByText("1 step");
    // Preface stays visible above the settled WorkLog rather than being swallowed (U4).
    expect(screen.getByText("first timeline fragment")).toBeInTheDocument();
    expect(screen.queryByText("second timeline fragment")).not.toBeInTheDocument();

    fireEvent.click(foldTrigger);
    expect(screen.getByText("checking")).toBeInTheDocument();
    expect(screen.queryByText("second timeline fragment")).not.toBeInTheDocument();
    expect(screen.getAllByText("Complete canonical answer")).toHaveLength(1);
  });

  it("keeps the answer node mounted across the live-to-settled handoff", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool: "Read", input: { path: "/tmp/x" } }),
      taskMsg(1, "text", { content: "Intermediate narration" }),
      taskMsg(2, "thinking", { content: "Checking the result" }),
      taskMsg(3, "text", { content: "Stable final answer" }),
    ]);

    const view = sessionView(qc);
    const { rerender } = render(
      view([], { task_id: TASK_ID, status: "running" }),
    );
    const answerBefore = await screen.findByText("Stable final answer");
    const streamingFold = screen.getByText("2 steps").closest("button");
    // Once final answer text is streaming, thinking auto-folds cleanly.
    expect(streamingFold).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByText("Checking the result")).not.toBeInTheDocument();

    rerender(view([{
      id: "persisted-answer",
      chat_session_id: "session-1",
      role: "assistant",
      content: "Stable final answer",
      task_id: TASK_ID,
      created_at: "2026-09-17T00:00:00Z",
    }], null));

    expect(await screen.findByText("Stable final answer")).toBe(answerBefore);
    expect(screen.getByText("2 steps")).toBeInTheDocument();
    expect(screen.queryByText("Intermediate narration")).not.toBeInTheDocument();
  });

  it("marks only the settled answer as an annotation source, without remounting it", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool: "Read", input: { path: "/tmp/x" } }),
      taskMsg(1, "text", { content: "Stable final answer" }),
    ]);
    const revealSourceRef: { current: ((messageId: string) => boolean) | null } = { current: null };
    const annotations = {
      cardRef: () => {},
      captureProps: {
        "data-annotation-thread": "chat:session-1" as const,
        onPointerDown: () => {}, onPointerUp: () => {}, onKeyUp: () => {}, onKeyDown: () => {},
      },
      popup: <></>,
      revealSourceRef,
    };
    const view = (
      messages: Parameters<typeof ChatMessageList>[0]["messages"],
      pendingTask: Parameters<typeof ChatMessageList>[0]["pendingTask"],
    ) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList messages={messages} pendingTask={pendingTask} availability="online" annotations={annotations} />
        </QueryClientProvider>
      </I18nProvider>
    );

    const { rerender, container } = render(view([], { task_id: TASK_ID, status: "running" }));
    const answerBefore = await screen.findByText("Stable final answer");
    expect(container.querySelector("[data-comment-content]")).toBeNull();
    expect(revealSourceRef.current?.("persisted-answer")).toBe(false);

    rerender(view([{
      id: "persisted-answer",
      chat_session_id: "session-1",
      role: "assistant",
      content: "Stable final answer",
      task_id: TASK_ID,
      created_at: "2026-09-17T00:00:00Z",
    }], null));

    const answer = await screen.findByText("Stable final answer");
    expect(answer).toBe(answerBefore);
    expect(answer.closest("[data-comment-content]")?.getAttribute("data-comment-content")).toBe("persisted-answer");
    expect(answer.closest("[data-annotation-thread]")).not.toBeNull();
  });
});

describe("ChatMessageList tool rows (#8835 regression)", () => {
  // An HTTP-proxy MCP tool (treg's `call`) passes `query` as an object of URL
  // parameters. The row summary returned it as-is, React threw on an object
  // child, and expanding the settled fold took down the whole chat.
  it("expands a settled fold whose tool input carries non-string summary fields", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", {
        tool: "mcp__treg__call",
        input: {
          endpoint_id: "zerobounce.people.email.verify",
          query: { email: "a@example.com" },
        },
      }),
      taskMsg(1, "tool_result", {
        tool: "mcp__treg__call",
        output: "{\"status\": 200, \"body\": {\"email_status\": \"Verified\"}}",
      }),
      taskMsg(2, "tool_use", { tool: "Read", input: { path: { dir: "/tmp" } } }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[{
              id: "settled-answer",
              chat_session_id: "session-1",
              role: "assistant",
              content: "The email is verified.",
              task_id: TASK_ID,
              created_at: "2026-09-25T00:00:00Z",
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    fireEvent.click(await screen.findByRole("button", { name: /2 steps/i }));

    expect(
      screen.getByText("mcp__treg__call · zerobounce.people.email.verify"),
    ).toBeInTheDocument();
    expect(screen.getByText("Read")).toBeInTheDocument();
  });

  it("localizes the multi-file patch summary", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", {
        tool: "apply_patch",
        input: {
          changes: [
            { path: "src/a.go", kind: "update", diff: "@@\n+x" },
            { path: "src/b.go", kind: "add", content: "y" },
          ],
        },
      }),
    ]);

    render(
      <I18nProvider
        locale="zh-Hans"
        resources={{ "zh-Hans": { chat: zhHansChat, agents: zhHansAgents } }}
      >
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[]}
            pendingTask={{ task_id: TASK_ID, status: "running" }}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect((await screen.findAllByText(/src\/a\.go，另有 1 个文件/)).length).toBeGreaterThan(0);
  });
});

describe("ChatMessageList command tool rows", () => {
  it("renders a long MCP tool name and summary legibly and keeps the step silently inspectable", async () => {
    const tool = "mcp__company-knowledge-base__search_documents_with_filters";
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool, input: { query: "release checklist" } }),
    ]);
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList messages={[]} pendingTask={{ task_id: TASK_ID, status: "running" }} availability="online" />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );
    const stepsContainer = document.querySelector<HTMLElement>("[data-slot='thinking-steps']")!;
    const trigger = within(stepsContainer).getByRole("button", {
      name: `${tool} · release checklist`,
    });

    fireEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(document.querySelector("[data-slot='thinking-step-detail']")).toHaveTextContent("release checklist");
  });

  it("reveals the full fold header label in a tooltip when the header truncates", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", { tool: "web_search", input: { query: "release checklist" } }),
    ]);
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList messages={[]} pendingTask={{ task_id: TASK_ID, status: "running" }} availability="online" />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );
    const trigger = await screen.findByRole("button", { name: /1 step/i });
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    const label = trigger.querySelector<HTMLElement>("span.truncate")!;
    label.style.overflowX = "hidden";
    Object.defineProperties(label, {
      scrollWidth: { value: 360 },
      clientWidth: { value: 120 },
    });

    await act(async () => { trigger.focus(); });
    expect(trigger).toHaveFocus();
    expect(document.querySelector("[data-slot='tooltip-content']")).toHaveTextContent("Searching the web · web_search");
  });

  it("shows a command line by line on click, not as escaped JSON", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "tool_use", {
        tool: "Bash",
        input: { command: "pnpm test\npnpm lint", description: "Run checks" },
      }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[]}
            pendingTask={{ task_id: TASK_ID, status: "running" }}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const stepsContainer = document.querySelector<HTMLElement>("[data-slot='thinking-steps']")!;
    fireEvent.click(within(stepsContainer).getByRole("button", { name: /Run pnpm test/ }));

    // CommandDetailSurface renders command verbatim in a foreground <pre> and
    // extra params separately underneath without JSON-escaping the command.
    const pres = Array.from(stepsContainer.querySelectorAll("pre"));
    const commandPre = pres.find((pre) => pre.textContent === "pnpm test\npnpm lint");
    expect(commandPre).toBeDefined();
    expect(commandPre).toHaveClass("text-foreground");
    expect(screen.queryByText(/"command":/)).not.toBeInTheDocument();
    expect(pres.some((pre) => pre.textContent?.includes('"description": "Run checks"'))).toBe(true);
  });
});

describe("ChatMessageList footer spacing", () => {
  it("keeps the bottom inset when no task is pending", () => {
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "assistant-idle",
                chat_session_id: "session-idle",
                role: "assistant",
                content: "Idle reply",
                task_id: null,
                created_at: "2026-08-12T00:00:00Z",
              },
            ]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const list = container.querySelector("[data-row-key]")?.parentElement;
    expect(list?.lastElementChild).toHaveClass("pb-4");
    expect(screen.queryByText(/working|queued/i)).not.toBeInTheDocument();
  });
});

describe("ChatMessageList quick actions", () => {
  it("renders up to three suggestions and sends the visible label", async () => {
    const qc = new QueryClient();
    const onQuickAction = vi.fn();
    const firstAction = { label: "Draft the brief", prompt: "Draft the complete launch brief", primary: true };
    const quickActions = [
      firstAction,
      { label: "Make a checklist", prompt: "Create a two-week launch checklist" },
      { label: "Define success", prompt: "Define the activation success metric" },
    ];

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[{
              id: "assistant-1",
              chat_session_id: "session-1",
              role: "assistant",
              content: "The plan is ready.",
              task_id: null,
              created_at: "2026-07-22T00:00:00Z",
              quick_actions: quickActions,
            }]}
            pendingTask={null}
            availability="online"
            onQuickAction={onQuickAction}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByRole("button", { name: "Draft the brief" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Make a checklist" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Define success" })).toBeEnabled();
    fireEvent.click(screen.getByRole("button", { name: "Draft the brief" }));
    expect(onQuickAction).toHaveBeenCalledWith({
      ...firstAction,
      prompt: firstAction.label,
    });
  });

  it("hides suggestions while another reply is running or chat is read-only", () => {
    const qc = new QueryClient();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[{
              id: "assistant-1",
              chat_session_id: "session-1",
              role: "assistant",
              content: "Ready.",
              task_id: null,
              created_at: "2026-07-22T00:00:00Z",
              quick_actions: [{ label: "Continue", prompt: "Continue" }],
            }]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            quickActionsDisabled
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(screen.queryByRole("button", { name: "Continue" })).toBeNull();
    expect(screen.queryByText("Follow-up questions")).toBeNull();
  });

  it("removes suggestions in the commit that adds the sent message", async () => {
    const qc = new QueryClient();
    const reply = {
      id: "assistant-1",
      chat_session_id: "session-1",
      role: "assistant" as const,
      content: "Ready.",
      task_id: null,
      created_at: "2026-07-22T00:00:00Z",
      quick_actions: [{ label: "Continue", prompt: "Continue" }],
    };
    const view = (sent: boolean) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={sent
              ? [reply, { ...reply, id: "optimistic:1", role: "user" as const, content: "Next", quick_actions: undefined }]
              : [reply]}
            pendingTask={sent ? { task_id: "optimistic:1", status: "queued" } : null}
            availability="online"
            onQuickAction={vi.fn()}
            quickActionsDisabled={sent}
          />
        </QueryClientProvider>
      </I18nProvider>
    );
    const { rerender } = render(view(false));
    await screen.findByRole("button", { name: "Continue" });

    rerender(view(true));
    expect(screen.getByText("Next")).toBeInTheDocument();
    // Not an exiting copy either: it would hold its height, then pull the text down.
    expect(screen.queryByText("Continue")).toBeNull();
  });

  it("renders suggestions only on the trailing assistant turn and retires older turns", async () => {
    const qc = new QueryClient();
    const { rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[
              {
                id: "assistant-1",
                chat_session_id: "session-1",
                role: "assistant",
                content: "First reply.",
                task_id: "task-1",
                created_at: "2026-07-22T00:00:00Z",
                quick_actions: [{ label: "Old suggestion", prompt: "Old suggestion" }],
              },
              {
                id: "user-2",
                chat_session_id: "session-1",
                role: "user",
                content: "Next prompt",
                task_id: "task-2",
                created_at: "2026-07-22T00:01:00Z",
              },
              {
                id: "assistant-2",
                chat_session_id: "session-1",
                role: "assistant",
                content: "Second reply.",
                task_id: "task-2",
                created_at: "2026-07-22T00:02:00Z",
                quick_actions: [{ label: "Latest suggestion", prompt: "Latest suggestion" }],
              },
            ]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByRole("button", { name: "Latest suggestion" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Old suggestion" })).toBeNull();

    // Once the user sends another message, the latest assistant turn's suggestions retire immediately.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[
              {
                id: "assistant-1",
                chat_session_id: "session-1",
                role: "assistant",
                content: "First reply.",
                task_id: "task-1",
                created_at: "2026-07-22T00:00:00Z",
                quick_actions: [{ label: "Old suggestion", prompt: "Old suggestion" }],
              },
              {
                id: "user-2",
                chat_session_id: "session-1",
                role: "user",
                content: "Next prompt",
                task_id: "task-2",
                created_at: "2026-07-22T00:01:00Z",
              },
              {
                id: "assistant-2",
                chat_session_id: "session-1",
                role: "assistant",
                content: "Second reply.",
                task_id: "task-2",
                created_at: "2026-07-22T00:02:00Z",
                quick_actions: [{ label: "Latest suggestion", prompt: "Latest suggestion" }],
              },
              {
                id: "user-3",
                chat_session_id: "session-1",
                role: "user",
                content: "Another prompt",
                task_id: null,
                created_at: "2026-07-22T00:03:00Z",
              },
            ]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    await waitFor(() => {
      expect(screen.queryByRole("button", { name: "Latest suggestion" })).toBeNull();
    });
    expect(screen.queryByText("Follow-up questions")).toBeNull();
  });

  it("retires suggestions immediately without animation under reduced motion", async () => {
    useAppearanceStore.getState().set({ reduceMotion: true });
    try {
      const qc = new QueryClient();
      const { rerender } = render(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "assistant-1",
                  chat_session_id: "session-1",
                  role: "assistant",
                  content: "Ready.",
                  task_id: "task-1",
                  created_at: "2026-07-22T00:00:00Z",
                  quick_actions: [{ label: "Ship it", prompt: "Ship it" }],
                },
              ]}
              pendingTask={null}
              availability="online"
              onQuickAction={vi.fn()}
            />
          </QueryClientProvider>
        </I18nProvider>,
      );

      expect(await screen.findByRole("button", { name: "Ship it" })).toBeEnabled();

      rerender(
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "assistant-1",
                  chat_session_id: "session-1",
                  role: "assistant",
                  content: "Ready.",
                  task_id: "task-1",
                  created_at: "2026-07-22T00:00:00Z",
                  quick_actions: [{ label: "Ship it", prompt: "Ship it" }],
                },
                {
                  id: "user-2",
                  chat_session_id: "session-1",
                  role: "user",
                  content: "Ship it",
                  task_id: null,
                  created_at: "2026-07-22T00:01:00Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onQuickAction={vi.fn()}
            />
          </QueryClientProvider>
        </I18nProvider>,
      );

      expect(screen.queryByRole("button", { name: "Ship it" })).toBeNull();
    } finally {
      useAppearanceStore.setState({ ...DEFAULT_APPEARANCE });
    }
  });

  it("regenerates suggestions from the fixed header button and dims rows while pending", async () => {
    const qc = new QueryClient();
    const onRegenerate = vi.fn();
    const message = {
      id: "assistant-1",
      chat_session_id: "session-1",
      role: "assistant" as const,
      content: "Ready.",
      task_id: "task-1",
      created_at: "2026-07-22T00:00:00Z",
      quick_actions: [{ label: "Continue", prompt: "Continue" }],
    };

    const { rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[message]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            onRegenerateQuickActions={onRegenerate}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const refreshBtn = await screen.findByRole("button", { name: "Regenerate suggestions" });
    fireEvent.click(refreshBtn);
    expect(onRegenerate).toHaveBeenCalledWith(message);

    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[message]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            onRegenerateQuickActions={onRegenerate}
            quickActionsPendingMessageId="assistant-1"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(screen.getByRole("button", { name: "Continue" })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Regenerate suggestions" })).toBeDisabled();
  });
});

describe("ChatMessageList follow-ups after context compaction", () => {
  const reply: ChatMessage = {
    id: "reply",
    chat_session_id: "session",
    role: "assistant",
    task_id: "task-1",
    content: "The plan is ready.",
    created_at: "2026-07-22T00:00:00Z",
  };
  const divider: ChatMessage = {
    ...reply,
    id: "divider",
    task_id: null,
    message_kind: "project_notice",
    content: "Earlier context organized",
    created_at: "2026-07-22T00:01:00Z",
  };
  const action = { label: "Make a checklist", prompt: "Make a checklist" };
  const suggested = { ...reply, quick_actions: [action] };

  function setup() {
    const qc = new QueryClient();
    const onQuickAction = vi.fn();
    const onEditQuickAction = vi.fn();
    const onRegenerateQuickActions = vi.fn();
    const view = (messages: ChatMessage[], running = false) => (
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={messages}
            pendingTask={running ? { task_id: "task-2", status: "running" } : null}
            availability="online"
            onQuickAction={onQuickAction}
            onEditQuickAction={onEditQuickAction}
            onRegenerateQuickActions={onRegenerateQuickActions}
          />
        </QueryClientProvider>
      </I18nProvider>
    );
    return { view, onQuickAction, onEditQuickAction, onRegenerateQuickActions };
  }

  it("keeps actions on the reply while the divider becomes the scroll target", async () => {
    const { view, onQuickAction, onEditQuickAction, onRegenerateQuickActions } = setup();
    const { rerender } = render(view([suggested]));
    const chip = await screen.findByRole("button", { name: action.label });
    rerender(view([suggested, divider]));
    expect(screen.getByTestId("project-chat-context-compacted").closest("[data-chat-live-end]")).toBeTruthy();
    expect(screen.getByRole("button", { name: action.label })).toBe(chip);
    // Exiting rows remain mounted but become inert during the collapse.
    expect(chip.closest("[inert]")).toBeNull();
    expect(chip.closest('[data-mc="chat-message"]')).toHaveTextContent(reply.content);

    fireEvent.click(chip, { shiftKey: true });
    expect(onEditQuickAction).toHaveBeenCalledWith(action);
    expect(onQuickAction).not.toHaveBeenCalled();
    const refresh = screen.getByRole("button", { name: "Regenerate suggestions" });
    fireEvent.click(refresh);
    expect(onRegenerateQuickActions).toHaveBeenCalledWith(suggested);
    await waitFor(() => expect(chip).toBeEnabled());
    fireEvent.click(chip);
    expect(onQuickAction).toHaveBeenCalledWith(action);

    const next: ChatMessage = { ...reply, id: "user", role: "user", task_id: "task-2", content: action.label };
    rerender(view([suggested, divider, next]));
    await waitFor(() => expect(screen.queryByRole("button", { name: action.label })).toBeNull());
  });

  it("shows late suggestions once and restores them from history", async () => {
    const { view } = setup();
    const { rerender, unmount } = render(view([reply, divider]));
    rerender(view([suggested, divider]));
    expect(await screen.findByRole("button", { name: action.label })).toBeEnabled();
    unmount();
    render(view([suggested, divider]));
    expect(await screen.findByRole("button", { name: action.label })).toBeEnabled();
  });

  it.each([
    ["a user message", { role: "user", content: "Next" }],
    ["a failed reply", { failure_reason: "agent_error", content: "Failed" }],
    ["a silent reply", { message_kind: "no_response", content: "" }],
    ["a lead change", { message_kind: "project_notice", content: "Switched Lead Agent to Atlas." }],
    ["a normal reply with the same text", { content: divider.content }],
  ] as const)("does not revive late suggestions across %s", (_, boundary) => {
    const { view } = setup();
    const next = { ...reply, id: "next", task_id: null, ...boundary };
    const { rerender } = render(view([reply, next, divider]));
    rerender(view([suggested, next, divider]));
    expect(screen.queryByRole("button", { name: action.label })).toBeNull();
  });

  it("does not revive late suggestions during a live run", () => {
    const { view } = setup();
    const { rerender } = render(view([reply, divider], true));
    rerender(view([suggested, divider], true));
    expect(screen.queryByRole("button", { name: action.label })).toBeNull();
  });
});

describe("ChatMessageList quick action direct send & shift-click edit", () => {
  const legacyAction = {
    label: "Implement it",
    prompt: "Help me implement this approach with extra invented scope",
    primary: true,
  };
  const expectedAction = {
    ...legacyAction,
    prompt: legacyAction.label,
  };

  function renderWithAction(props: {
    onQuickAction?: (quickAction: ChatQuickAction) => void;
    onEditQuickAction?: (quickAction: ChatQuickAction) => void;
  }) {
    return render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "assistant-1",
              chat_session_id: "session-1",
              role: "assistant",
              content: "The plan is ready.",
              task_id: null,
              created_at: "2026-07-22T00:00:00Z",
              quick_actions: [legacyAction],
            }]}
            pendingTask={null}
            availability="online"
            onQuickAction={props.onQuickAction ?? vi.fn()}
            onEditQuickAction={props.onEditQuickAction}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
  }

  it("does not open a hover preview card or render a redundant heading", async () => {
    renderWithAction({ onQuickAction: vi.fn(), onEditQuickAction: vi.fn() });

    const chip = await screen.findByRole("button", { name: "Implement it" });
    expect(screen.queryByText("Follow-up questions")).toBeNull();
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      fireEvent.pointerEnter(chip);
      fireEvent.mouseEnter(chip);
      fireEvent.mouseOver(chip);
      await act(async () => {
        vi.advanceTimersByTime(600);
      });
      expect(screen.queryByText(legacyAction.prompt)).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
      expect(screen.queryByRole("button", { name: "Send" })).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("wraps unbroken long labels cleanly without overflowing narrow panes", async () => {
    const longLabel = "Review getLatestAssistantMessageWithQuickActionsForConversation";
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "assistant-1",
              chat_session_id: "session-1",
              role: "assistant",
              content: "Done.",
              task_id: null,
              created_at: "2026-07-22T00:00:00Z",
              quick_actions: [{ label: longLabel, prompt: longLabel }],
            }]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            onEditQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const textNode = await screen.findByText(longLabel);
    expect(textNode.className).toContain("wrap-anywhere");
  });

  it("sends the visible label on plain click and puts it in the composer on shift-click", async () => {
    const onQuickAction = vi.fn();
    const onEditQuickAction = vi.fn();
    renderWithAction({ onQuickAction, onEditQuickAction });

    const chip = await screen.findByRole("button", { name: "Implement it" });
    fireEvent.click(chip, { shiftKey: true });
    expect(onEditQuickAction).toHaveBeenCalledWith(expectedAction);
    expect(onQuickAction).not.toHaveBeenCalled();

    fireEvent.click(chip);
    expect(onQuickAction).toHaveBeenCalledWith(expectedAction);
    expect(onEditQuickAction).toHaveBeenCalledTimes(1);
  });

  it("falls back to sending the visible label on shift-click where there is no composer", async () => {
    const onQuickAction = vi.fn();
    renderWithAction({ onQuickAction });

    fireEvent.click(await screen.findByRole("button", { name: "Implement it" }), { shiftKey: true });
    expect(onQuickAction).toHaveBeenCalledWith(expectedAction);
  });
});

describe("ChatMessageList quick actions skeleton", () => {
  const assistantMessage = {
    id: "assistant-1",
    chat_session_id: "session-1",
    role: "assistant" as const,
    content: "The plan is ready.",
    task_id: null,
    created_at: "2026-07-22T00:00:00Z",
  };

  it("renders chip skeletons for the message awaiting its supplement", () => {
    const qc = new QueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[assistantMessage]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            quickActionsPendingMessageId="assistant-1"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect(container.querySelectorAll('[aria-hidden] [data-slot="skeleton"]').length).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: /suggested/i })).toBeNull();
  });

  it("shows no skeleton for other messages or without onQuickAction", () => {
    const qc = new QueryClient();
    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[assistantMessage]}
            pendingTask={null}
            availability="online"
            quickActionsPendingMessageId="assistant-1"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
    expect(container.querySelector('[aria-hidden] [data-slot="skeleton"]')).toBeNull();
  });
});

describe("ChatMessageList reply timing caption", () => {
  // Built from local components so the caption is stable in any host timezone;
  // the matcher tolerates the hour's leading zero differing between Node and
  // browser Intl ("2:32 PM" vs "02:32 PM").
  const now = new Date();
  const todayAt = (h: number, m: number) =>
    new Date(now.getFullYear(), now.getMonth(), now.getDate(), h, m).toISOString();

  it("appends the wall-clock time to the elapsed caption for direct replies without a thinking header", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "timed-reply",
              chat_session_id: "s1",
              role: "assistant",
              content: "Done.",
              task_id: null,
              created_at: todayAt(14, 32),
              elapsed_ms: 38000,
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText(/Replied in 38s · 0?2:32 PM/)).toBeInTheDocument();
  });

  it("omits duplicate Replied in Xs when the ThinkingStream header already reports Worked for Xs", async () => {
    const qc = new QueryClient();
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(0, "thinking", { content: "Checking config" }),
      taskMsg(1, "text", { content: "All set." }),
    ]);
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[{
              id: "timed-process-reply",
              chat_session_id: "s1",
              role: "assistant",
              content: "All set.",
              task_id: TASK_ID,
              created_at: todayAt(14, 32),
              elapsed_ms: 18000,
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Worked for 18s")).toBeInTheDocument();
    expect(screen.getByText(/2:32 PM/)).toBeInTheDocument();
    expect(screen.queryByText(/Replied in/)).not.toBeInTheDocument();
  });

  it("shows the time alone for legacy replies without elapsed_ms", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[{
              id: "legacy-reply",
              chat_session_id: "s1",
              role: "assistant",
              content: "Done.",
              task_id: null,
              created_at: todayAt(14, 32),
            }]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText(/2:32 PM/)).toBeInTheDocument();
    expect(screen.queryByText(/Replied in/)).not.toBeInTheDocument();
  });

  it("timestamps stopped and failed replies distinctly", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "stopped-reply",
                chat_session_id: "s1",
                role: "assistant",
                content: "",
                task_id: null,
                created_at: todayAt(14, 32),
                elapsed_ms: 12000,
                failure_reason: "manual",
              },
              {
                id: "failed-reply",
                chat_session_id: "s1",
                role: "assistant",
                content: "upstream timeout",
                task_id: null,
                created_at: todayAt(14, 35),
                elapsed_ms: 15000,
                failure_reason: "timeout",
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText(enChat.message_list.stopped_label)).toBeInTheDocument();
    expect(screen.getByText(/Took 12s · 0?2:32 PM/)).toBeInTheDocument();
    expect(screen.getByText(enChat.message_list.failure_title.timeout)).toBeInTheDocument();
    expect(screen.getByText(/Took 15s · 0?2:35 PM/)).toBeInTheDocument();
  });
});

describe("ChatMessageList onboarding kickoff", () => {
  it("hides the product-authored kickoff while rendering Mika's reply", async () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "kickoff",
                chat_session_id: "s1",
                role: "user",
                content: "INTERNAL ONBOARDING PROMPT",
                task_id: TASK_ID,
                created_at: new Date(0).toISOString(),
                message_kind: "onboarding_kickoff",
              },
              {
                id: "reply",
                chat_session_id: "s1",
                role: "assistant",
                content: "Hi, I'm Mika.",
                task_id: TASK_ID,
                created_at: new Date(1).toISOString(),
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Hi, I'm Mika.")).toBeInTheDocument();
    expect(
      screen.queryByText("INTERNAL ONBOARDING PROMPT"),
    ).not.toBeInTheDocument();
  });
});

describe("ChatMessageList wakeup turns", () => {
  it("renders the wakeup input as a divider and the creating reply's card", async () => {
    const now = Date.now();
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "promise",
                chat_session_id: "s1",
                role: "assistant",
                content: "I'll tell you when it merges.",
                task_id: "task-1",
                created_at: new Date(0).toISOString(),
              },
              {
                id: "wake-input",
                chat_session_id: "s1",
                role: "user",
                content: "",
                task_id: "task-2",
                created_at: new Date(1).toISOString(),
                message_kind: "wakeup",
                wakeup_id: "w-1",
              },
              {
                id: "report",
                chat_session_id: "s1",
                role: "assistant",
                content: "It merged.",
                task_id: "task-2",
                created_at: new Date(2).toISOString(),
              },
            ]}
            wakeups={[
              {
                id: "w-1",
                chat_session_id: "s1",
                agent_id: "agent-1",
                title: "PR #42 merged",
                instruction: "Report",
                kind: "condition",
                interval_seconds: null,
                fire_at: null,
                next_eval_at: new Date(now).toISOString(),
                expires_at: new Date(now).toISOString(),
                status: "fired",
                end_reason: "condition",
                ended_at: new Date(now).toISOString(),
                check_count: 0,
                last_check_note: null,
                last_checked_at: null,
                last_task_id: "task-2",
                last_fired_at: new Date(now).toISOString(),
                last_error: null,
                source_message_id: null,
                source_task_id: "task-1",
                created_at: new Date(now).toISOString(),
                updated_at: new Date(now).toISOString(),
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("It merged.")).toBeInTheDocument();
    expect(screen.getByText("Back to report · it happened · PR #42 merged")).toBeInTheDocument();
    expect(screen.getByText("Will report back: PR #42 merged")).toBeInTheDocument();
    expect(screen.getByText("Reported back")).toBeInTheDocument();
    expect(document.querySelectorAll('[data-mc="chat-bubble"]')).toHaveLength(0);
  });

  it("deduplicates active wakeups only on the latest turn and preserves quiet historical receipts", async () => {
    const now = Date.now();
    const activeWakeup = {
      id: "w-active",
      chat_session_id: "s1",
      agent_id: "agent-1",
      title: "DEMO-42 finished",
      instruction: "Report back",
      kind: "condition" as const,
      interval_seconds: null,
      fire_at: null,
      next_eval_at: new Date(now + 60_000).toISOString(),
      expires_at: new Date(now + 7 * 86_400_000).toISOString(),
      status: "active" as const,
      end_reason: null,
      ended_at: null,
      check_count: 0,
      last_check_note: null,
      last_checked_at: null,
      last_task_id: null,
      last_fired_at: null,
      last_error: null,
      source_message_id: null,
      source_task_id: "task-2",
      created_at: new Date(now).toISOString(),
      updated_at: new Date(now).toISOString(),
    };
    const endedWakeup = {
      ...activeWakeup,
      id: "w-ended",
      title: "Earlier check",
      status: "fired" as const,
      source_task_id: "task-2",
    };
    const reply = {
      id: "reply-2",
      chat_session_id: "s1",
      role: "assistant" as const,
      content: "Reminder set.",
      task_id: "task-2",
      created_at: new Date(now).toISOString(),
      quick_actions: [{ label: "Check status now", prompt: "Check status now" }],
    };
    const nextUserMessage = {
      id: "user-3",
      chat_session_id: "s1",
      role: "user" as const,
      content: "Also check the nightly logs",
      task_id: "task-3",
      created_at: new Date(now + 10_000).toISOString(),
    };

    const { container, rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[reply]}
            wakeups={[activeWakeup, endedWakeup]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const receipt = await screen.findByText("Will report back: DEMO-42 finished");
    const followUp = screen.getByRole("button", { name: "Check status now" });
    // Inline receipt precedes follow-up suggestions in document order.
    expect(receipt.compareDocumentPosition(followUp) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();

    // When ChatWakeupStrip is rendered above the composer, active wakeups are
    // not duplicated inline on the trailing turn while ended receipts stay.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[reply]}
            wakeups={[activeWakeup, endedWakeup]}
            hideActiveWakeupCards
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(screen.queryByText("Will report back: DEMO-42 finished")).toBeNull();
    expect(screen.getByText("Will report back: Earlier check")).toBeInTheDocument();
    expect(container.querySelector('[data-slot="chat-wakeup-cards"]')).not.toBeNull();

    // Once the conversation moves on to a new user turn, the earlier reply
    // retains its lightweight creation receipt without repeating live timing.
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[reply, nextUserMessage]}
            wakeups={[activeWakeup, endedWakeup]}
            hideActiveWakeupCards
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(screen.getByText("Will report back: DEMO-42 finished")).toBeInTheDocument();
    expect(screen.queryByText(/ends in/i)).toBeNull();
    expect(screen.getByText("Will report back: Earlier check")).toBeInTheDocument();
  });

  it("keeps ended wakeup receipts and report Retry button on timed-out and stopped turns", async () => {
    const now = Date.now();
    const failedReportWakeup = {
      id: "w-failed-report",
      chat_session_id: "s1",
      agent_id: "agent-1",
      title: "Nightly build finished",
      instruction: "Report build status",
      kind: "condition" as const,
      interval_seconds: null,
      fire_at: null,
      next_eval_at: new Date(now - 60_000).toISOString(),
      expires_at: new Date(now + 86_400_000).toISOString(),
      status: "fired" as const,
      end_reason: null,
      ended_at: new Date(now - 30_000).toISOString(),
      check_count: 1,
      last_check_note: null,
      last_checked_at: null,
      last_task_id: "report-task-1",
      last_task_status: "failed",
      last_fired_at: new Date(now - 30_000).toISOString(),
      last_error: null,
      source_message_id: null,
      source_task_id: "task-timeout",
      created_at: new Date(now - 120_000).toISOString(),
      updated_at: new Date(now - 30_000).toISOString(),
    };
    const stoppedTurnWakeup = {
      ...failedReportWakeup,
      id: "w-stopped-turn",
      title: "Staging smoke test",
      source_task_id: "task-manual",
      last_task_id: "report-task-2",
      last_task_status: "cancelled",
    };

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "reply-timeout",
                chat_session_id: "s1",
                role: "assistant",
                content: "Upstream timed out",
                failure_reason: "timeout",
                task_id: "task-timeout",
                created_at: new Date(now - 120_000).toISOString(),
              },
              {
                id: "reply-manual",
                chat_session_id: "s1",
                role: "assistant",
                content: "Stopped by user",
                failure_reason: "manual",
                task_id: "task-manual",
                created_at: new Date(now - 60_000).toISOString(),
              },
            ]}
            wakeups={[failedReportWakeup, stoppedTurnWakeup]}
            hideActiveWakeupCards
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    expect(await screen.findByText("Will report back: Nightly build finished")).toBeInTheDocument();
    expect(screen.getByText("Will report back: Staging smoke test")).toBeInTheDocument();
    const retryButtons = screen.getAllByRole("button", { name: enChat.wakeup.retry });
    expect(retryButtons).toHaveLength(2);

    retryWakeupMutate.mockClear();
    fireEvent.click(retryButtons[0]!);
    expect(retryWakeupMutate).toHaveBeenCalledWith(
      { sessionId: "s1", wakeupId: "w-failed-report" },
      expect.anything(),
    );
  });
});

describe("ChatMessageList channel quote presentation", () => {
  it("renders channel quote content semantically without exposing protocol metadata", async () => {
    const content =
      "> The image contains a celebration emoji.\n\n" +
      "Can you still see this image?";

    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "channel-user-message",
                chat_session_id: "s1",
                role: "user",
                content,
                task_id: TASK_ID,
                created_at: new Date(0).toISOString(),
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const quote = await screen.findByText("The image contains a celebration emoji.");
    expect(quote.closest("blockquote")).not.toBeNull();
    expect(screen.getByText("Can you still see this image?")).toBeInTheDocument();
    expect(container).not.toHaveTextContent("quoted_message");
    expect(container).not.toHaveTextContent("private-message-id");
    expect(container).not.toHaveTextContent("private-platform-id");
  });

  it("renders a structured channel quote as a semantic list", async () => {
    const content =
      "> Any heading:\n>\n" +
      "> - Plain text item\n" +
      "> - Another item\n" +
      "> - [Labeled reference](https://example.com/reference)\n\n" +
      "Verify this information";

    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "channel-source-list",
                chat_session_id: "s1",
                role: "user",
                content,
                task_id: TASK_ID,
                created_at: new Date(0).toISOString(),
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const quote = container.querySelector("blockquote");
    expect(quote).not.toBeNull();
    expect(await screen.findByText("Any heading:")).toBeInTheDocument();
    expect(quote?.querySelectorAll("li")).toHaveLength(3);
    expect(quote?.querySelector('a[href="https://example.com/reference"]')).toHaveTextContent(
      "Labeled reference",
    );
    expect(screen.getByText("Verify this information")).toBeInTheDocument();
  });

  it("keeps text around quoted RichText media and separates current RichText", async () => {
    const content =
      "> Quoted rich text before\n>\n" +
      "> ![Quoted image](https://example.com/quoted.png)\n>\n" +
      "> Quoted rich text after\n\n" +
      "Current rich text\n\n" +
      "![Current image](https://example.com/current.png)";

    const { container } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "channel-rich-text",
                chat_session_id: "s1",
                role: "user",
                content,
                task_id: TASK_ID,
                created_at: new Date(0).toISOString(),
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const quote = container.querySelector("blockquote");
    expect(quote).not.toBeNull();
    expect(quote).toHaveTextContent("Quoted rich text before");
    expect(quote).toHaveTextContent("Quoted rich text after");
    expect(quote?.querySelector('img[alt="Quoted image"]')).not.toBeNull();
    expect(quote?.querySelector('img[alt="Current image"]')).toBeNull();
    expect(screen.getByText("Current rich text")).toBeInTheDocument();
    expect(container.querySelector('img[alt="Current image"]')).not.toBeNull();
  });
});

describe("ChatMessageList failure copy (MUL-5370 regression)", () => {
  // The backend moved to the refined taxonomy (agent_error.*) in MUL-2946 but
  // the copy map stayed on the six coarse values, so an exact-key lookup
  // missed every refined reason and fell through to the generic fallback.
  // A user whose skill bundle download stalled was told only "Something went
  // wrong", and the maintainer debugging it had nothing better to go on.
  function renderFailure(reason: string) {
    return render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "m1",
                chat_session_id: "s1",
                role: "assistant",
                content: "skill bundle unavailable: skill \"x\"",
                task_id: null,
                created_at: new Date(0).toISOString(),
                failure_reason: reason,
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
  }

  const FALLBACK = enChat.message_list.failure.fallback;

  it("explains revoked access with a rebind action rather than a generic retry", async () => {
    renderFailure("runtime_access_revoked");
    expect(await screen.findByText(enChat.message_list.failure.runtime_access_revoked)).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("renders dedicated copy for a stalled skill bundle download", async () => {
    renderFailure("skill_bundle_unavailable");
    expect(
      await screen.findByText(enChat.message_list.failure.skill_bundle_unavailable),
    ).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("renders dedicated copy for a failed environment preparation", async () => {
    // #7913. Without an entry of its own this reason has no agent_error
    // family to degrade into, so it would land on the generic fallback —
    // and the one thing the reader needs to know is that the problem is on
    // the machine running the agent, which the fallback cannot say.
    renderFailure("environment_prepare_failed");
    expect(
      await screen.findByText(
        enChat.message_list.failure.environment_prepare_failed,
      ),
    ).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("tells the reader to restore or relink a deleted project folder", async () => {
    // MUL-9665. The reason has no agent_error family to degrade into, so
    // without an entry it would land on the generic fallback, which cannot
    // say the folder is gone or where to fix it.
    renderFailure("local_directory_missing");
    expect(
      await screen.findByText(enChat.message_list.failure.local_directory_missing),
    ).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("renders dedicated recovery copy for persisted runtime access denial", async () => {
    renderFailure("runtime_access_denied");
    expect(
      await screen.findByText(enChat.message_list.failure.runtime_access_denied),
    ).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("renders dedicated copy for a refined reason the map names", async () => {
    renderFailure("agent_error.provider_network");
    expect(
      await screen.findByText(enChat.message_list.failure.provider_network),
    ).toBeInTheDocument();
  });

  it("shows content-filter guidance instead of network recovery (GH #11978)", async () => {
    renderFailure("agent_error.provider_content_filter");
    expect(
      await screen.findByText(enChat.message_list.failure.provider_content_filter),
    ).toBeInTheDocument();
    expect(
      screen.queryByText(enChat.message_list.failure.provider_network),
    ).not.toBeInTheDocument();
  });

  it("degrades an unnamed refined reason to its agent_error family", async () => {
    renderFailure("agent_error.unknown");
    expect(
      await screen.findByText(enChat.message_list.failure.agent_error),
    ).toBeInTheDocument();
    expect(screen.queryByText(FALLBACK)).not.toBeInTheDocument();
  });

  it("degrades a reason newer than this build to its agent_error family", async () => {
    renderFailure("agent_error.some_future_bucket");
    expect(
      await screen.findByText(enChat.message_list.failure.agent_error),
    ).toBeInTheDocument();
  });

  it("still falls back when neither the reason nor its family is known", async () => {
    renderFailure("something_entirely_new");
    expect(await screen.findByText(FALLBACK)).toBeInTheDocument();
  });

  it("renders dedicated action card and deduplicated details for unavailable models (MUL-11898)", async () => {
    const duplicatedRaw =
      'invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized; agy stderr: error: invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized';
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[
              {
                id: "m-model",
                chat_session_id: "s1",
                role: "assistant",
                content: duplicatedRaw,
                task_id: "task-model",
                created_at: new Date(0).toISOString(),
                failure_reason: "agent_error.model_not_found_or_unavailable",
              },
            ]}
            pendingTask={undefined}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const card = await screen.findByText(
      enChat.message_list.failure_title.model_not_found_or_unavailable,
    );
    expect(card.closest('[data-slot="chat-failure-bubble"]')).toHaveAttribute(
      "data-failure-category",
      "action",
    );
    expect(
      screen.getByText(enChat.message_list.failure.model_not_found_or_unavailable),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.show_details }));
    const pre = document.querySelector("pre");
    expect(pre).not.toBeNull();
    expect(pre?.textContent).toBe(
      'invalid model selection (--model "gemini-4-neon-high" --effort ""): model gemini-4-neon-high is not recognized',
    );
    expect(pre?.className).toContain("break-words");
    expect(pre?.className).not.toContain("break-all");
    expect(
      screen.getByRole("button", { name: enChat.message_list.copy_action }),
    ).toBeInTheDocument();
  });

  it("routes context overflow to Start new chat and suppresses futile Retry (MUL-11898)", async () => {
    const onNewChat = vi.fn();
    const onResendMessage = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={new QueryClient()}>
            <ChatMessageList
              messages={[
                {
                  id: "u-ctx",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Continue analyzing the whole repo",
                  task_id: "task-ctx",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-ctx",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "prompt token count exceeds limit",
                  task_id: "task-ctx",
                  failure_reason: "agent_error.context_overflow",
                  created_at: "2026-12-21T00:01:05Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onNewChat={onNewChat}
              onResendMessage={onResendMessage}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const newChatBtn = await screen.findByRole("button", {
      name: enChat.message_list.start_new_chat,
    });
    expect(
      screen.queryByRole("button", { name: enChat.message_list.retry_action }),
    ).toBeNull();
    fireEvent.click(newChatBtn);
    expect(onNewChat).toHaveBeenCalledTimes(1);
    expect(onResendMessage).not.toHaveBeenCalled();
  });

  it("renders interrupted WorkLog above the failure card in chronological order (MUL-11898)", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(1, "tool_use", { tool: "Read", input: { file_path: "src/app.ts" } }),
      taskMsg(2, "tool_result", { tool: "Read", output: "ok" }),
    ]);

    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={qc}>
          <ChatMessageList
            messages={[
              {
                id: "a-worklog-fail",
                chat_session_id: "s1",
                role: "assistant",
                content: "stream disconnected",
                task_id: TASK_ID,
                elapsed_ms: 18000,
                failure_reason: "agent_error.provider_network",
                created_at: "2026-12-21T00:01:05Z",
              },
            ]}
            pendingTask={null}
            availability="online"
          />
        </QueryClientProvider>
      </I18nProvider>,
    );

    const thinking = await waitFor(() => {
      const el = document.querySelector('[data-slot="chat-thinking-stream"]');
      expect(el).not.toBeNull();
      return el!;
    });
    const bubble = document.querySelector('[data-slot="chat-failure-bubble"]')!;
    expect(
      Boolean(thinking.compareDocumentPosition(bubble) & Node.DOCUMENT_POSITION_FOLLOWING),
    ).toBe(true);
  });
});

describe("ChatMessageList onboarding starter cards", () => {
  // The opening self-describes: the completion path stamps Mika's reply to the
  // hidden kickoff with message_kind "onboarding_opening" (the kickoff row
  // itself never reaches clients).
  const opening = {
    id: "opening",
    chat_session_id: "s1",
    role: "assistant" as const,
    content: "Hi, I'm Mika.",
    task_id: null,
    created_at: new Date(1).toISOString(),
    message_kind: "onboarding_opening" as const,
    quick_actions: [{ label: "LLM chip", prompt: "llm prompt" }],
  };

  function renderCards(overrides: Partial<Parameters<typeof ChatMessageList>[0]> = {}) {
    return render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <QueryClientProvider client={new QueryClient()}>
          <ChatMessageList
            messages={[opening]}
            pendingTask={null}
            availability="online"
            onQuickAction={vi.fn()}
            {...overrides}
          />
        </QueryClientProvider>
      </I18nProvider>,
    );
  }

  it("renders the three cards under the opening and hides that turn's chips", async () => {
    renderCards();
    expect(
      await screen.findByRole("button", { name: "Get a board up in minutes" }),
    ).toBeEnabled();
    expect(screen.getByRole("button", { name: "Hand me one thing first" })).toBeEnabled();
    expect(
      screen.getByRole("button", { name: "Let the daily digest write itself" }),
    ).toBeEnabled();
    // The cards own the opening's suggestion strip — no chip row beside them.
    expect(screen.queryByRole("button", { name: "LLM chip" })).toBeNull();
    expect(screen.queryByText("Follow-up questions")).toBeNull();
  });

  it("sends the card's fixed prompt through the quick-action path", async () => {
    const onQuickAction = vi.fn();
    renderCards({ onQuickAction });
    fireEvent.click(
      await screen.findByRole("button", { name: "Get a board up in minutes" }),
    );
    expect(onQuickAction).toHaveBeenCalledWith({
      label: "Get a board up in minutes",
      prompt: "Turn our current goals into a project board",
    });
  });

  it("follows the chips' disabled rule while a task runs", async () => {
    renderCards({ quickActionsDisabled: true });
    expect(
      await screen.findByRole("button", { name: "Get a board up in minutes" }),
    ).toBeDisabled();
  });

  it("renders ordinary chips, not cards, for an unstamped assistant turn", async () => {
    renderCards({ messages: [{ ...opening, message_kind: "message" as const }] });
    expect(await screen.findByRole("button", { name: "LLM chip" })).toBeEnabled();
    expect(
      screen.queryByRole("button", { name: "Get a board up in minutes" }),
    ).toBeNull();
  });

  it("attaches cards only to the stamped opening; later turns keep chips", async () => {
    const followUp = {
      id: "follow-up",
      chat_session_id: "s1",
      role: "assistant" as const,
      content: "Anything else?",
      task_id: null,
      created_at: new Date(2).toISOString(),
      quick_actions: [{ label: "Later chip", prompt: "later" }],
    };
    renderCards({ messages: [opening, followUp] });
    expect(
      await screen.findByRole("button", { name: "Get a board up in minutes" }),
    ).toBeEnabled();
    expect(screen.getByRole("button", { name: "Later chip" })).toBeEnabled();
  });
});

describe("ChatMessageList FailureBubble Retry task matching (U4)", () => {
  it("hides Retry on wakeup or unmatched failures instead of resending a prior user command", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const onResendMessage = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "u-1",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Create task ABC",
                  task_id: "task-user-1",
                  created_at: "2026-12-21T00:00:01Z",
                },
                {
                  id: "a-1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Created ABC",
                  task_id: "task-user-1",
                  created_at: "2026-12-21T00:00:02Z",
                },
                {
                  id: "w-1",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "wakeup",
                  content: "Scheduled wakeup check",
                  task_id: "task-wakeup-2",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-2",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Timed out waiting for agent",
                  task_id: "task-wakeup-2",
                  failure_reason: "timeout",
                  created_at: "2026-12-21T00:02:00Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={onResendMessage}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    expect(screen.queryByRole("button", { name: enChat.message_list.retry_action })).toBeNull();
  });

  it("binds Retry strictly to the matching failed user task prompt", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const onResendMessage = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "u-1",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Create task ABC",
                  task_id: "task-user-1",
                  created_at: "2026-12-21T00:00:01Z",
                },
                {
                  id: "a-1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Created ABC",
                  task_id: "task-user-1",
                  created_at: "2026-12-21T00:00:02Z",
                },
                {
                  id: "u-2",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Check staging logs",
                  task_id: "task-user-2",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-2",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Agent error",
                  task_id: "task-user-2",
                  failure_reason: "agent_error",
                  created_at: "2026-12-21T00:01:05Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={onResendMessage}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const retryBtn = screen.getByRole("button", { name: enChat.message_list.retry_action });
    fireEvent.click(retryBtn);
    expect(onResendMessage).toHaveBeenCalledTimes(1);
    expect(onResendMessage).toHaveBeenCalledWith(
      expect.objectContaining({ id: "u-2", content: "Check staging logs" }),
    );
  });

  const makeTestWakeup = (overrides: Partial<import("@multica/core/types").ChatWakeup>): import("@multica/core/types").ChatWakeup => ({
    id: "wk-1",
    chat_session_id: "s1",
    agent_id: "agent-1",
    title: "Wait for CI",
    instruction: "Report",
    kind: "condition",
    interval_seconds: null,
    fire_at: null,
    next_eval_at: "2026-12-21T00:01:00Z",
    expires_at: "2026-12-22T00:00:00Z",
    status: "fired",
    end_reason: "condition",
    ended_at: "2026-12-21T00:01:00Z",
    check_count: 0,
    last_check_note: null,
    last_checked_at: null,
    last_task_id: null,
    last_task_status: "failed",
    last_fired_at: "2026-12-21T00:01:00Z",
    last_error: null,
    source_message_id: null,
    source_task_id: null,
    created_at: "2026-12-21T00:00:00Z",
    updated_at: "2026-12-21T00:01:05Z",
    ...overrides,
  });

  it("offers dedicated Retry report / Retry check-in actions for wakeup and project check-in failures (MUL-11898)", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const onResendMessage = vi.fn();
    const onRetryWakeup = vi.fn();
    const onRetryProjectCheckin = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "w-1",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "wakeup",
                  wakeup_id: "wk-1",
                  content: "Scheduled wakeup check",
                  task_id: "task-wakeup-1",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-w1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "429 rate limited",
                  task_id: "task-wakeup-1",
                  failure_reason: "agent_error.provider_capacity_or_rate_limit",
                  created_at: "2026-12-21T00:01:05Z",
                },
                {
                  id: "pc-1",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "project_checkin",
                  content: "Project check-in",
                  task_id: "task-checkin-1",
                  created_at: "2026-12-21T00:02:00Z",
                },
                {
                  id: "a-pc1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "invalid model selection",
                  task_id: "task-checkin-1",
                  failure_reason: "agent_error.model_not_found_or_unavailable",
                  created_at: "2026-12-21T00:02:05Z",
                },
              ]}
              wakeups={[
                makeTestWakeup({
                  id: "wk-1",
                  last_task_id: "task-wakeup-1",
                  last_task_status: "failed",
                }),
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={onResendMessage}
              onRetryWakeup={onRetryWakeup}
              onRetryProjectCheckin={onRetryProjectCheckin}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.retry_report }));
    expect(onRetryWakeup).toHaveBeenCalledWith("wk-1");

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.retry_checkin }));
    expect(onRetryProjectCheckin).toHaveBeenCalledTimes(1);
    expect(onResendMessage).not.toHaveBeenCalled();
  });

  it("matches auto-retried user, wakeup, and project check-in failures via input_task_id while loading WorkLog from task_id (MUL-11898)", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const FINAL_ATTEMPT_USER_TASK = "00000000-0000-4000-8000-000000000201";
    const ROOT_USER_TASK = "00000000-0000-4000-8000-000000000101";
    const ROOT_WAKEUP_TASK = "00000000-0000-4000-8000-000000000102";
    const FINAL_WAKEUP_TASK = "00000000-0000-4000-8000-000000000202";
    const ROOT_CHECKIN_TASK = "00000000-0000-4000-8000-000000000103";
    const FINAL_CHECKIN_TASK = "00000000-0000-4000-8000-000000000203";

    qc.setQueryData(chatKeys.taskMessages(FINAL_ATTEMPT_USER_TASK), [
      taskMsg(1, "tool_use", { tool: "Read", input: { file_path: "src/retry.ts" } }),
      taskMsg(2, "tool_result", { tool: "Read", output: "ok" }),
    ]);

    const onResendMessage = vi.fn();
    const onRetryWakeup = vi.fn();
    const onRetryProjectCheckin = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "u-auto",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Inspect flaky retry",
                  task_id: ROOT_USER_TASK,
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-auto",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "stream disconnected",
                  task_id: FINAL_ATTEMPT_USER_TASK,
                  input_task_id: ROOT_USER_TASK,
                  failure_reason: "agent_error.provider_network",
                  created_at: "2026-12-21T00:01:20Z",
                },
                {
                  id: "w-auto",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "wakeup",
                  wakeup_id: "wk-auto",
                  content: "",
                  task_id: ROOT_WAKEUP_TASK,
                  created_at: "2026-12-21T00:02:00Z",
                },
                {
                  id: "a-w-auto",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "stream disconnected",
                  task_id: FINAL_WAKEUP_TASK,
                  input_task_id: ROOT_WAKEUP_TASK,
                  failure_reason: "agent_error.provider_network",
                  created_at: "2026-12-21T00:02:20Z",
                },
                {
                  id: "pc-auto",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "project_checkin",
                  content: "",
                  task_id: ROOT_CHECKIN_TASK,
                  created_at: "2026-12-21T00:03:00Z",
                },
                {
                  id: "a-pc-auto",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "stream disconnected",
                  task_id: FINAL_CHECKIN_TASK,
                  input_task_id: ROOT_CHECKIN_TASK,
                  failure_reason: "agent_error.provider_network",
                  created_at: "2026-12-21T00:03:20Z",
                },
              ]}
              wakeups={[
                makeTestWakeup({
                  id: "wk-auto",
                  last_task_id: ROOT_WAKEUP_TASK,
                  last_task_status: "failed",
                }),
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={onResendMessage}
              onRetryWakeup={onRetryWakeup}
              onRetryProjectCheckin={onRetryProjectCheckin}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    // WorkLog for the auto-retried user turn still loads from the final attempt task_id.
    await waitFor(() => {
      expect(document.querySelector('[data-slot="chat-thinking-stream"]')).not.toBeNull();
    });

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.retry_action }));
    expect(onResendMessage).toHaveBeenCalledWith(
      expect.objectContaining({ id: "u-auto", content: "Inspect flaky retry" }),
    );

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.retry_report }));
    expect(onRetryWakeup).toHaveBeenCalledWith("wk-auto");

    fireEvent.click(screen.getByRole("button", { name: enChat.message_list.retry_checkin }));
    expect(onRetryProjectCheckin).toHaveBeenCalledTimes(1);
  });

  it("hides Retry report on an older failed wakeup card once the wakeup retry has succeeded (MUL-11898)", () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const onRetryWakeup = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "w-old",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "wakeup",
                  wakeup_id: "wk-done",
                  content: "",
                  task_id: "task-wk-old",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-w-old",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "429 rate limited",
                  task_id: "task-wk-old",
                  failure_reason: "agent_error.provider_capacity_or_rate_limit",
                  created_at: "2026-12-21T00:01:05Z",
                },
                {
                  id: "w-new",
                  chat_session_id: "s1",
                  role: "user",
                  message_kind: "wakeup",
                  wakeup_id: "wk-done",
                  content: "",
                  task_id: "task-wk-new",
                  created_at: "2026-12-21T00:02:00Z",
                },
                {
                  id: "a-w-new",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "CI passed.",
                  task_id: "task-wk-new",
                  created_at: "2026-12-21T00:02:10Z",
                },
              ]}
              wakeups={[
                makeTestWakeup({
                  id: "wk-done",
                  last_task_id: "task-wk-new",
                  last_task_status: "completed",
                }),
              ]}
              pendingTask={null}
              availability="online"
              onRetryWakeup={onRetryWakeup}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    expect(screen.queryByRole("button", { name: enChat.message_list.retry_report })).toBeNull();
  });

  it("offers Retry in fresh context with project-context guidance when Project main chat hits context overflow (MUL-11898)", async () => {
    const onResendMessage = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={new QueryClient()}>
            <ChatMessageList
              messages={[
                {
                  id: "u-proj-ctx",
                  chat_session_id: "s-proj",
                  role: "user",
                  content: "Summarize all project blockers",
                  task_id: "task-proj-ctx",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-proj-ctx",
                  chat_session_id: "s-proj",
                  role: "assistant",
                  content: "context length exceeded",
                  task_id: "task-proj-ctx",
                  failure_reason: "agent_error.context_overflow",
                  created_at: "2026-12-21T00:01:05Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              freshContextMode="project"
              onResendMessage={onResendMessage}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    expect(
      await screen.findByText(enChat.message_list.project_fresh_context_guidance),
    ).toBeInTheDocument();
    const retryFreshBtn = screen.getByRole("button", {
      name: enChat.message_list.retry_fresh_context,
    });
    fireEvent.click(retryFreshBtn);
    expect(onResendMessage).toHaveBeenCalledWith(
      expect.objectContaining({ id: "u-proj-ctx", content: "Summarize all project blockers" }),
    );
  });

  it("treats cleanup_unconfirmed and cleanup_blocked as non-retryable action blockers (MUL-11898)", () => {
    const onResendMessage = vi.fn();

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={new QueryClient()}>
            <ChatMessageList
              messages={[
                {
                  id: "u-clean-1",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Run deploy",
                  task_id: "task-clean-1",
                  created_at: "2026-12-21T00:01:00Z",
                },
                {
                  id: "a-clean-1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "process cleanup unconfirmed",
                  task_id: "task-clean-1",
                  failure_reason: "cleanup_unconfirmed",
                  created_at: "2026-12-21T00:01:05Z",
                },
                {
                  id: "u-clean-2",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Run deploy again",
                  task_id: "task-clean-2",
                  created_at: "2026-12-21T00:02:00Z",
                },
                {
                  id: "a-clean-2",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "blocked by previous unconfirmed cleanup",
                  task_id: "task-clean-2",
                  failure_reason: "cleanup_blocked",
                  created_at: "2026-12-21T00:02:05Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={onResendMessage}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const cards = document.querySelectorAll('[data-slot="chat-failure-bubble"]');
    expect(cards).toHaveLength(2);
    for (const card of cards) {
      expect(card).toHaveAttribute("data-failure-category", "action");
    }
    expect(screen.queryByRole("button", { name: enChat.message_list.retry_action })).toBeNull();
  });
});

describe("UserMessageBubble steer pending state and media layout (U2/U3)", () => {
  function imageAttachment(id: string, filename: string): Attachment {
    return {
      id,
      workspace_id: "workspace-1",
      issue_id: null,
      comment_id: null,
      chat_session_id: "s1",
      chat_message_id: null,
      uploader_type: "member",
      uploader_id: "member-1",
      filename,
      url: `/uploads/${filename}`,
      download_url: `/api/attachments/${id}/download`,
      markdown_url: `/api/attachments/${id}/download`,
      content_type: "image/png",
      size_bytes: 2048,
      created_at: "2026-12-21T00:00:00Z",
    };
  }

  it("shows Steer · Waiting to be read while the steered turn is active and settles after completion", () => {
    resetChatViewMemory();
    markSteeredMessageId("u-steer");
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const steeredMsg = {
      id: "u-steer",
      chat_session_id: "s1",
      role: "user" as const,
      content: "Also check dark mode",
      task_id: TASK_ID,
      created_at: "2026-12-21T00:00:05Z",
    };

    const { rerender } = render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[steeredMsg]}
              pendingTask={{ task_id: TASK_ID, status: "running" }}
              availability="online"
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const marker = document.querySelector('[data-slot="steer-intent-marker"]');
    expect(marker).toHaveAttribute("data-steer-state", "pending");
    expect(marker).toHaveTextContent(enChat.input.steer_waiting);

    rerender(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                steeredMsg,
                {
                  id: "a-done",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Checked dark mode too.",
                  task_id: TASK_ID,
                  created_at: "2026-12-21T00:00:10Z",
                },
              ]}
              pendingTask={null}
              availability="online"
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const settledMarker = document.querySelector('[data-slot="steer-intent-marker"]');
    expect(settledMarker).toHaveAttribute("data-steer-state", "delivered");
    expect(settledMarker).toHaveTextContent(enChat.input.steer);
  });

  it("lifts user images outside the text bubble into a 2-column grid while keeping quoted/fenced images untouched", () => {
    const img1 = imageAttachment("img-1", "before.png");
    const img2 = imageAttachment("img-2", "after.png");
    const pdf = pdfAttachment("pdf-1");

    const extracted = extractUserBubbleMedia(
      "![before.png](/api/attachments/img-1/download)\n\nCompare these two",
      [img1, img2, pdf],
    );
    expect(extracted.media.map((a) => a.id)).toEqual(["img-1", "img-2"]);
    expect(extracted.files.map((a) => a.id)).toEqual(["pdf-1"]);
    expect(extracted.remainingContent).toBe("Compare these two");

    // Quoted or fenced markdown images stay inside the text body.
    const quoted = extractUserBubbleMedia(
      "> ![before.png](/api/attachments/img-1/download)\nNote on image",
      [img1],
    );
    expect(quoted.media).toEqual([]);
    expect(quoted.remainingContent).toContain("> ![before.png]");

    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "u-media",
                  chat_session_id: "s1",
                  role: "user",
                  content: "![before.png](/api/attachments/img-1/download)\n\nCompare these two",
                  attachments: [img1, img2],
                  task_id: "t-media",
                  created_at: "2026-12-21T00:00:05Z",
                },
              ]}
              pendingTask={null}
              availability="online"
              onResendMessage={vi.fn()}
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const mediaGrid = document.querySelector('[data-slot="user-message-media"]');
    expect(mediaGrid).not.toBeNull();
    expect(mediaGrid).toHaveAttribute("data-layout", "grid");
    const bubble = document.querySelector('[data-mc="chat-bubble"]');
    expect(bubble).not.toBeNull();
    expect(bubble?.contains(mediaGrid)).toBe(false);
    // Single DOM copy of Copy & Resend actions (responsive side/below via flex-col-reverse / @lg:flex-row).
    expect(screen.getAllByRole("button", { name: enChat.message_list.copy_action })).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: enChat.message_list.resend_action })).toHaveLength(1);
  });

  it("keeps a live status header below streamed commentary text while a task is still running", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(chatKeys.taskMessages(TASK_ID), [
      taskMsg(1, "text", { content: "Checking tomorrow's weather in Shanghai." }),
    ]);

    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={qc}>
            <ChatMessageList
              messages={[
                {
                  id: "u-weather",
                  chat_session_id: "s1",
                  role: "user",
                  content: "Check Shanghai weather tomorrow",
                  task_id: TASK_ID,
                  created_at: "2026-12-21T00:00:00Z",
                },
              ]}
              pendingTask={{
                task_id: TASK_ID,
                status: "running",
                created_at: "2026-12-21T00:00:00Z",
              }}
              availability="online"
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    expect(
      await screen.findByText("Checking tomorrow's weather in Shanghai."),
    ).toBeInTheDocument();
    const liveStatus = document.querySelector(
      '[data-slot="chat-thinking-stream"][data-phase="pre-stream"]',
    );
    expect(liveStatus).not.toBeNull();
    expect(liveStatus).toHaveTextContent(enChat.status_pill.stages.typing);
  });

  it("renders canonical context-compacted project_notice as a localized hairline divider (MUL-11913)", () => {
    render(
      <TooltipProvider>
        <I18nProvider locale="en" resources={TEST_RESOURCES}>
          <QueryClientProvider client={new QueryClient()}>
            <ChatMessageList
              messages={[
                {
                  id: "n-compact-1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Earlier context organized",
                  task_id: null,
                  message_kind: "project_notice",
                  created_at: "2026-12-22T22:00:00Z",
                },
                {
                  id: "n-swap-1",
                  chat_session_id: "s1",
                  role: "assistant",
                  content: "Switched Lead Agent to Emacs.",
                  task_id: null,
                  message_kind: "project_notice",
                  created_at: "2026-12-22T22:01:00Z",
                },
              ]}
              pendingTask={null}
              availability="online"
            />
          </QueryClientProvider>
        </I18nProvider>
      </TooltipProvider>,
    );

    const divider = screen.getByTestId("project-chat-context-compacted");
    expect(divider).toHaveTextContent(enChat.message_list.context_compacted_notice);
    expect(screen.getByTestId("project-chat-notice")).toHaveTextContent("Switched Lead Agent to Emacs.");
  });
});
