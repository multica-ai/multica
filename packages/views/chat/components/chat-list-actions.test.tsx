// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { chatKeys } from "@multica/core/chat/queries";
import type { ChatSession } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { ChatListActions } from "./chat-list-actions";

const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockToastInfo = vi.hoisted(() => vi.fn());

vi.mock("sonner", () => ({
  toast: {
    success: mockToastSuccess,
    error: mockToastError,
    info: mockToastInfo,
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));

function makeSession(overrides: Partial<ChatSession> = {}): ChatSession {
  return {
    id: "s1",
    workspace_id: "ws-1",
    agent_id: "a1",
    creator_id: "u1",
    title: "Chat",
    status: "active",
    has_unread: false,
    unread_count: 0,
    pinned: false,
    created_at: "2026-12-16T08:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    ...overrides,
  };
}

describe("ChatListActions", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    mockToastSuccess.mockReset();
    mockToastError.mockReset();
    mockToastInfo.mockReset();
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    vi.restoreAllMocks();
  });

  it("renders nothing on archived tab", () => {
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="archived"
          sessions={[makeSession()]}
          runningSessionIds={new Set()}
        />
      </QueryClientProvider>,
    );
    expect(screen.queryByRole("button", { name: "More actions" })).not.toBeInTheDocument();
  });

  it("disables bulk actions when nothing is eligible or only protected sessions exist", () => {
    const protectedSessions = [
      makeSession({ id: "pinned", pinned: true, unread_count: 0, has_unread: false }),
      makeSession({ id: "running", unread_count: 0, has_unread: false }),
      makeSession({
        id: "bound",
        is_current_channel_route: true,
        unread_count: 0,
        has_unread: false,
      }),
    ];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={protectedSessions}
          runningSessionIds={new Set(["running"])}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);

    expect(screen.getByRole("menuitem", { name: "Mark all as read" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: "Archive all read" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: "Archive all" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("calls mark-all-read, confirms archive-all with protected note, and fires Undo batch unarchive", async () => {
    const markAllChatSessionsRead = vi.fn().mockResolvedValue({ count: 1, ids: ["unread"] });
    const archiveAllChatSessions = vi
      .fn()
      .mockResolvedValue({ count: 2, ids: ["read", "unread"] });
    const batchUnarchiveChatSessions = vi
      .fn()
      .mockResolvedValue({ count: 2, ids: ["read", "unread"] });
    setApiInstance({
      markAllChatSessionsRead,
      archiveAllChatSessions,
      batchUnarchiveChatSessions,
    } as unknown as ApiClient);

    const sessions = [
      makeSession({ id: "read", unread_count: 0, has_unread: false }),
      makeSession({ id: "unread", unread_count: 2, has_unread: true }),
      makeSession({ id: "pinned", pinned: true }),
      makeSession({ id: "bound", is_current_channel_route: true }),
    ];
    qc.setQueryData(chatKeys.sessions("ws-1"), sessions);
    const onBatchArchived = vi.fn();

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          onBatchArchived={onBatchArchived}
        />
      </QueryClientProvider>,
    );

    // 1. Mark all read.
    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Mark all as read" }));

    await waitFor(() => expect(markAllChatSessionsRead).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(mockToastSuccess).toHaveBeenCalledWith("Marked 1 chat as read"),
    );

    // 2. Open Archive all confirmation dialog -> verify count title + protected line only.
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));

    expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();
    expect(
      screen.getByText("2 protected chats kept (pinned, running, channel-bound)."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/10s after archiving/)).not.toBeInTheDocument();
    expect(screen.queryByText(/eligible active chats in this workspace/)).not.toBeInTheDocument();
    expect(screen.queryByText(/cancelled permanently/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(archiveAllChatSessions).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(onBatchArchived).toHaveBeenCalledWith(["read", "unread"]));

    // 3. Verify Undo toast action invokes batch-unarchive.
    const archiveToastCall = mockToastSuccess.mock.calls.at(-1)!;
    expect(archiveToastCall[0]).toBe("Archived 2 chats");
    const toastOpts = archiveToastCall[1] as {
      description?: string;
      action?: { label: string; onClick: () => void };
    };
    expect(toastOpts.description).toContain("2 protected chats kept");
    expect(toastOpts.description).toContain("Undo within 10s");
    toastOpts.action?.onClick();

    await waitFor(() =>
      expect(batchUnarchiveChatSessions).toHaveBeenCalledWith(["read", "unread"]),
    );
  });

  it("disables bulk archive actions and offers retry when archiveGuardStatus is error", () => {
    const onRetry = vi.fn();
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={[
            makeSession({ id: "read", unread_count: 0, has_unread: false }),
            makeSession({ id: "unread", unread_count: 1, has_unread: true }),
          ]}
          runningSessionIds={new Set()}
          archiveGuardStatus="error"
          onRetryArchiveGuard={onRetry}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);

    expect(screen.getByRole("menuitem", { name: "Mark all as read" })).not.toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: "Archive all read" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: "Archive all" })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(
      screen.getByText(/Couldn't verify running or wakeup status/),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "Retry status check" }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("confirms before Archive all read when eligible chats have active wakeups and uses server counts", async () => {
    const archiveAllReadChatSessions = vi.fn().mockResolvedValue({
      count: 2,
      ids: ["read-wake", "read-plain"],
      protected_count: 3,
      cancelled_wakeup_count: 1,
    });
    const batchUnarchiveChatSessions = vi.fn().mockResolvedValue({
      count: 2,
      ids: ["read-wake", "read-plain"],
    });
    setApiInstance({
      archiveAllReadChatSessions,
      batchUnarchiveChatSessions,
    } as unknown as ApiClient);

    const sessions = [
      makeSession({ id: "read-wake", unread_count: 0, has_unread: false }),
      makeSession({ id: "read-plain", unread_count: 0, has_unread: false }),
    ];
    qc.setQueryData(chatKeys.sessions("ws-1"), sessions);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set(["read-wake"])}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all read" }));

    expect(archiveAllReadChatSessions).not.toHaveBeenCalled();
    expect(screen.getByText("Archive 2 read chats?")).toBeInTheDocument();
    expect(screen.queryByText(/protected chat/)).not.toBeInTheDocument();
    const wakeupWarning = screen.getByText(
      "1 chat's wakeup will be cancelled permanently. Undo won't restore it.",
    );
    expect(wakeupWarning).toBeInTheDocument();
    expect(wakeupWarning).toHaveClass("text-destructive");
    expect(wakeupWarning).not.toHaveClass("font-medium");

    fireEvent.click(screen.getByRole("button", { name: "Archive read" }));

    await waitFor(() => expect(archiveAllReadChatSessions).toHaveBeenCalledTimes(1));
    const archiveToastCall = mockToastSuccess.mock.calls.at(-1)!;
    expect(archiveToastCall[0]).toBe("Archived 2 chats");
    const toastOpts = archiveToastCall[1] as {
      description?: string;
      action?: { label: string; onClick: () => void };
    };
    expect(toastOpts.description).toContain("3 protected chats kept");
    expect(toastOpts.description).toContain("Cancelled 1 active wakeup");
    expect(toastOpts.description).toContain("cancelled wakeups cannot be restored");

    toastOpts.action?.onClick();
    await waitFor(() =>
      expect(mockToastSuccess).toHaveBeenLastCalledWith(
        "Restored 2 chats (cancelled wakeups remain cancelled)",
      ),
    );
  });

  it("omits AlertDialogDescription when neither protected nor wakeup sessions exist", () => {
    const sessions = [
      makeSession({ id: "plain-1" }),
      makeSession({ id: "plain-2" }),
    ];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set()}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));

    expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();
    const dialog = screen.getByRole("alertdialog");
    expect(dialog).not.toHaveAttribute("aria-describedby");
    expect(document.querySelector('[data-slot="alert-dialog-description"]')).toBeNull();
    expect(screen.getByRole("button", { name: "Cancel" })).toBeInTheDocument();
    const confirmBtn = screen.getByRole("button", { name: "Archive" });
    expect(confirmBtn).toBeInTheDocument();
    expect(document.activeElement).not.toBe(confirmBtn);
  });

  it("renders only the protected line when protected > 0 and wakeup === 0", () => {
    const sessions = [
      makeSession({ id: "plain-1" }),
      makeSession({ id: "pinned-1", pinned: true }),
    ];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set()}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));

    expect(screen.getByText("Archive 1 chat?")).toBeInTheDocument();
    expect(
      screen.getByText("1 protected chat kept (pinned, running, channel-bound)."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/cancelled permanently/)).not.toBeInTheDocument();
  });

  it("renders only the wakeup line on Archive all when protected === 0 and wakeup > 0", () => {
    const sessions = [
      makeSession({ id: "wake-1" }),
      makeSession({ id: "unread-1", has_unread: true, unread_count: 1 }),
    ];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set(["wake-1"])}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));

    expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();
    expect(
      screen.getByText("1 chat's wakeup will be cancelled permanently. Undo won't restore it."),
    ).toBeInTheDocument();
    expect(screen.queryByText(/protected chat/)).not.toBeInTheDocument();
  });

  it("renders both protected and wakeup lines on Archive all read and Archive all when both > 0", () => {
    const sessions = [
      makeSession({ id: "read-wake-1" }),
      makeSession({ id: "read-wake-2" }),
      makeSession({ id: "pinned-1", pinned: true }),
      makeSession({ id: "running-1" }),
    ];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set(["running-1"])}
          waitingSessionIds={new Set(["read-wake-1", "read-wake-2"])}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all read" }));

    expect(screen.getByText("Archive 2 read chats?")).toBeInTheDocument();
    expect(
      screen.getByText("2 protected chats kept (pinned, running, channel-bound)."),
    ).toBeInTheDocument();
    expect(
      screen.getByText("2 chats' wakeups will be cancelled permanently. Undo won't restore them."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Archive read" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));

    expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();
    expect(
      screen.getByText("2 protected chats kept (pinned, running, channel-bound)."),
    ).toBeInTheDocument();
    expect(
      screen.getByText("2 chats' wakeups will be cancelled permanently. Undo won't restore them."),
    ).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Archive" })).toBeInTheDocument();
  });

  it("auto-closes dialog when archivable count drops to 0 and stays closed if sessions return", async () => {
    const activeSessions = [
      makeSession({ id: "eligible-1" }),
      makeSession({ id: "eligible-2" }),
    ];
    const archivedSessions = activeSessions.map((s) => ({
      ...s,
      status: "archived" as const,
    }));

    const renderActions = (
      list: ChatSession[],
      waiting: ReadonlySet<string> = new Set(),
    ) => (
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={list}
          runningSessionIds={new Set()}
          waitingSessionIds={waiting}
        />
      </QueryClientProvider>
    );

    const view = renderWithI18n(renderActions(activeSessions));
    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));
    expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();

    view.rerender(renderActions(archivedSessions));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    expect(screen.queryByText(/Archive 0 /)).not.toBeInTheDocument();

    // Subsequent Undo in another window must not reopen the dismissed dialog.
    view.rerender(renderActions(activeSessions));
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    // Same for Archive all read with wakeup.
    const wakeSessions = [makeSession({ id: "read-wake" })];
    const archivedWake = [{ ...wakeSessions[0]!, status: "archived" as const }];
    const waiting = new Set(["read-wake"]);
    view.rerender(renderActions(wakeSessions, waiting));

    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all read" }));
    expect(screen.getByText("Archive 1 read chat?")).toBeInTheDocument();

    view.rerender(renderActions(archivedWake, waiting));
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    expect(screen.queryByText(/Archive 0 /)).not.toBeInTheDocument();

    view.rerender(renderActions(wakeSessions, waiting));
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
  });

  it("closes dialog on backdrop click without firing archive mutation, while ignoring clicks inside content", async () => {
    const archiveAllChatSessions = vi.fn().mockResolvedValue({ count: 1, ids: ["read-wake"] });
    const archiveAllReadChatSessions = vi.fn().mockResolvedValue({ count: 1, ids: ["read-wake"] });
    setApiInstance({
      archiveAllChatSessions,
      archiveAllReadChatSessions,
    } as unknown as ApiClient);

    const sessions = [makeSession({ id: "read-wake" })];
    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set(["read-wake"])}
        />
      </QueryClientProvider>,
    );

    const trigger = screen.getByRole("button", { name: "More actions" });

    // Archive all
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all" }));
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    fireEvent.click(document.querySelector('[data-slot="alert-dialog-content"]')!);
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    fireEvent.click(document.querySelector('[data-slot="alert-dialog-overlay"]')!);
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    expect(archiveAllChatSessions).not.toHaveBeenCalled();

    // Archive all read (with wakeup)
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Archive all read" }));
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    fireEvent.click(document.querySelector('[data-slot="alert-dialog-content"]')!);
    expect(screen.getByRole("alertdialog")).toBeInTheDocument();

    fireEvent.click(document.querySelector('[data-slot="alert-dialog-overlay"]')!);
    await waitFor(() => {
      expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();
    });
    expect(archiveAllReadChatSessions).not.toHaveBeenCalled();
  });

  it("distinguishes affected chat count before archive from cancelled wakeup count in toast for zh-Hans", async () => {
    const batchUnarchiveChatSessions = vi.fn().mockResolvedValue({ count: 1, ids: ["read-wake"] });
    const archiveAllReadChatSessions = vi.fn().mockResolvedValue({
      count: 1,
      ids: ["read-wake"],
      protected_count: 1,
      cancelled_wakeup_count: 2,
    });
    setApiInstance({
      archiveAllReadChatSessions,
      batchUnarchiveChatSessions,
    } as unknown as ApiClient);

    const sessions = [
      makeSession({ id: "read-wake", unread_count: 0, has_unread: false }),
      makeSession({ id: "pinned-1", pinned: true, unread_count: 0, has_unread: false }),
    ];
    qc.setQueryData(chatKeys.sessions("ws-1"), sessions);

    renderWithI18n(
      <QueryClientProvider client={qc}>
        <ChatListActions
          tab="chats"
          sessions={sessions}
          runningSessionIds={new Set()}
          waitingSessionIds={new Set(["read-wake"])}
        />
      </QueryClientProvider>,
      { locale: "zh-Hans" },
    );

    const trigger = screen.getByRole("button", { name: "更多操作" });
    fireEvent.pointerDown(trigger);
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "归档全部已读" }));

    expect(screen.getByText("归档 1 条已读对话？")).toBeInTheDocument();
    expect(screen.getByText("保留 1 条（置顶、运行中、渠道绑定）")).toBeInTheDocument();
    expect(screen.getByText("1 条对话的唤醒将永久取消，撤销无法恢复")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "归档已读" }));

    await waitFor(() => expect(archiveAllReadChatSessions).toHaveBeenCalledTimes(1));
    const archiveToastCall = mockToastSuccess.mock.calls.at(-1)!;
    expect(archiveToastCall[0]).toBe("已归档 1 条对话");
    const toastOpts = archiveToastCall[1] as {
      description?: string;
      action?: { label: string; onClick: () => void };
    };
    expect(toastOpts.description).toContain("已保留 1 条受保护会话");
    expect(toastOpts.description).toContain("同时永久取消了 2 个有效唤醒。");

    toastOpts.action?.onClick();
    await waitFor(() =>
      expect(mockToastSuccess).toHaveBeenLastCalledWith(
        "已恢复 1 条对话（已取消的唤醒不会恢复）",
      ),
    );
  });
});
