// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { VirtuosoMockContext } from "react-virtuoso";
import { ApiClient, setApiInstance } from "@multica/core/api";
import { useChatFilterStore } from "@multica/core/chat/filter-store";
import { chatKeys } from "@multica/core/chat/queries";
import type { Agent, ChatSession } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import { renderWithI18n } from "../../test/i18n";

const setActiveSession = vi.fn();
const markAllReadMutateAsync = vi.fn();
const archiveAllReadMutateAsync = vi.fn();
const archiveAllMutateAsync = vi.fn();

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => (
    <span data-testid={`avatar-${actorId}`} />
  ),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/agents", () => ({
  useWorkspacePresenceMap: () => ({ byAgent: new Map() }),
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (s: { setActiveSession: typeof setActiveSession }) => unknown) =>
    selector({ setActiveSession }),
}));

vi.mock("@multica/core/chat/mutations", () => ({
  useDeleteChatSession: () => ({ mutate: vi.fn(), isPending: false }),
  useSetChatSessionPinned: () => ({ mutate: vi.fn(), isPending: false }),
  useSetChatSessionArchived: () => ({ mutate: vi.fn(), isPending: false }),
  useUpdateChatSession: () => ({ mutate: vi.fn(), isPending: false }),
  useMarkAllChatSessionsRead: () => ({ mutateAsync: markAllReadMutateAsync, isPending: false }),
  useArchiveAllChatSessions: () => ({ mutateAsync: archiveAllMutateAsync, isPending: false }),
  useArchiveAllReadChatSessions: () => ({
    mutateAsync: archiveAllReadMutateAsync,
    isPending: false,
  }),
}));

import { ChatThreadList } from "./chat-thread-list";

function makeSession(overrides: Partial<ChatSession> & Pick<ChatSession, "id">): ChatSession {
  return {
    workspace_id: "ws-1",
    agent_id: "agent-1",
    creator_id: "user-1",
    title: `Chat ${overrides.id}`,
    status: "active",
    has_unread: false,
    unread_count: 0,
    last_message: null,
    pinned: false,
    created_at: "2026-12-16T08:00:00Z",
    updated_at: "2026-12-16T10:00:00Z",
    ...overrides,
  };
}

function validWakeup(sessionId: string, id = `w-${sessionId}`) {
  return {
    id,
    chat_session_id: sessionId,
    agent_id: "agent-1",
    title: "Follow up",
    instruction: "Check later",
    kind: "at",
    condition: null,
    interval_seconds: null,
    fire_at: "2026-12-17T00:00:00Z",
    next_eval_at: "2026-12-17T00:00:00Z",
    expires_at: "2026-12-18T00:00:00Z",
    status: "active",
    end_reason: null,
    ended_at: null,
    check_count: 0,
    last_check_note: null,
    last_checked_at: null,
    last_task_id: null,
    last_fired_at: null,
    last_error: null,
    source_message_id: null,
    source_task_id: null,
    created_at: "2026-12-16T00:00:00Z",
    updated_at: "2026-12-16T00:00:00Z",
  };
}

function jsonResponse(body: unknown, status = 200) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

const agent = { id: "agent-1", name: "Alpha" } as unknown as Agent;

const sessions: ChatSession[] = [
  makeSession({
    id: "s-unread",
    has_unread: true,
    unread_count: 1,
    updated_at: "2026-12-16T11:00:00Z",
  }),
  makeSession({
    id: "s-wakeup",
    has_unread: false,
    unread_count: 0,
    updated_at: "2026-12-16T10:00:00Z",
  }),
];

function openMoreActionsMenu(menuAria = enChat.bulk.menu_aria) {
  const trigger = screen.getByRole("button", { name: menuAria });
  fireEvent.pointerDown(trigger);
  fireEvent.click(trigger);
}

describe("ChatThreadList bulk archive guard end-to-end", () => {
  let qc: QueryClient;

  beforeEach(() => {
    qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    setApiInstance(new ApiClient("https://api.example.test"));
    useChatFilterStore.getState().clearTabFilters("ws-1", "chats");
    markAllReadMutateAsync.mockReset().mockResolvedValue({ count: 1, ids: ["s-unread"] });
    archiveAllReadMutateAsync.mockReset().mockResolvedValue({ count: 1, ids: ["s-wakeup"] });
    archiveAllMutateAsync.mockReset().mockResolvedValue({ count: 2, ids: ["s-unread", "s-wakeup"] });
  });

  afterEach(() => {
    cleanup();
    qc.clear();
    vi.unstubAllGlobals();
  });

  function renderGuardList(
    wakeupsHandler: () => Response,
    pendingHandler: () => Response = () => jsonResponse({ tasks: [] }, 200),
    locale: "en" | "zh-Hans" | "zh-Hant" = "en",
  ) {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: string | URL | Request) => {
        const url = new URL(input instanceof Request ? input.url : String(input));
        if (url.pathname === "/api/chat/my-wakeups") return wakeupsHandler();
        if (url.pathname === "/api/chat/pending-tasks") return pendingHandler();
        throw new Error(`Unexpected fetch path: ${url.pathname}`);
      }),
    );

    return renderWithI18n(
      <QueryClientProvider client={qc}>
        <VirtuosoMockContext.Provider value={{ viewportHeight: 560, itemHeight: 56 }}>
          <ChatThreadList
            sessions={sessions}
            agents={[agent]}
            activeSessionId={null}
            onSelectSession={vi.fn()}
            onArchive={vi.fn()}
          />
        </VirtuosoMockContext.Provider>
      </QueryClientProvider>,
      { locale },
    );
  }

  it("disables bulk archive on my-wakeups 404, keeps mark-all-read enabled, and recovers with wakeup warning on retry", async () => {
    let returnWakeup = false;
    renderGuardList(() =>
      returnWakeup
        ? jsonResponse([validWakeup("s-wakeup")], 200)
        : jsonResponse({ error: "not found" }, 404),
    );

    openMoreActionsMenu();
    await waitFor(() => {
      expect(screen.getByText(enChat.bulk.guard_error)).toBeInTheDocument();
    });

    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.mark_all_read })).not.toHaveAttribute(
      "aria-disabled",
      "true",
    );

    returnWakeup = true;
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.bulk.guard_retry }));

    await waitFor(() => {
      expect(screen.queryByText(enChat.bulk.guard_loading)).not.toBeInTheDocument();
    });

    openMoreActionsMenu();
    await waitFor(() => {
      expect(
        screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read }),
      ).not.toHaveAttribute("aria-disabled", "true");
    });
    expect(screen.queryByText(enChat.bulk.guard_error)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read }));

    await waitFor(() => {
      expect(screen.getByText("Archive 1 read chat?")).toBeInTheDocument();
    });
    expect(
      screen.getByText(
        "1 chat's wakeup will be cancelled permanently. Undo won't restore it.",
      ),
    ).toBeInTheDocument();
    expect(archiveAllReadMutateAsync).not.toHaveBeenCalled();
  });

  it("disables bulk archive when my-wakeups returns a 200 non-array object", async () => {
    renderGuardList(() => jsonResponse({ wakeups: [] }, 200));

    openMoreActionsMenu();
    await waitFor(() => {
      expect(screen.getByText(enChat.bulk.guard_error)).toBeInTheDocument();
    });
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.mark_all_read })).not.toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.guard_retry })).toBeInTheDocument();
  });

  it("disables bulk archive when my-wakeups returns a 200 array containing a malformed item", async () => {
    renderGuardList(() => jsonResponse([{ bad: true }], 200));

    openMoreActionsMenu();
    await waitFor(() => {
      expect(screen.getByText(enChat.bulk.guard_error)).toBeInTheDocument();
    });
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.mark_all_read })).not.toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("disables bulk archive when pending-tasks returns a malformed 200 payload", async () => {
    renderGuardList(
      () => jsonResponse([], 200),
      () => jsonResponse({}, 200),
    );

    openMoreActionsMenu();
    await waitFor(() => {
      expect(screen.getByText(enChat.bulk.guard_error)).toBeInTheDocument();
    });
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.mark_all_read })).not.toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("allows confirmed empty wakeup list [] without warning and skips read confirmation", async () => {
    renderGuardList(() => jsonResponse([], 200));

    openMoreActionsMenu();
    await waitFor(() => {
      expect(
        screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read }),
      ).not.toHaveAttribute("aria-disabled", "true");
    });
    expect(screen.queryByText(enChat.bulk.guard_error)).not.toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: enChat.bulk.guard_retry })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read }));
    await waitFor(() => {
      expect(archiveAllReadMutateAsync).toHaveBeenCalledTimes(1);
    });
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument();

    openMoreActionsMenu();
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.bulk.archive_all }));
    await waitFor(() => {
      expect(screen.getByText("Archive 2 chats?")).toBeInTheDocument();
    });
    expect(screen.queryByText(/cancelled permanently/)).not.toBeInTheDocument();
    expect(document.querySelector('[data-slot="alert-dialog-description"]')).toBeNull();
  });

  it("locks bulk archive again if a subsequent wakeup refetch fails with 404", async () => {
    let failWakeups = false;
    renderGuardList(() =>
      failWakeups
        ? jsonResponse({ error: "not found" }, 404)
        : jsonResponse([], 200),
    );

    openMoreActionsMenu();
    await waitFor(() => {
      expect(
        screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read }),
      ).not.toHaveAttribute("aria-disabled", "true");
    });
    fireEvent.keyDown(document, { key: "Escape" });

    failWakeups = true;
    await qc.invalidateQueries({ queryKey: chatKeys.myWakeups("ws-1") });

    openMoreActionsMenu();
    await waitFor(() => {
      expect(screen.getByText(enChat.bulk.guard_error)).toBeInTheDocument();
    });
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all_read })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
    expect(screen.getByRole("menuitem", { name: enChat.bulk.archive_all })).toHaveAttribute(
      "aria-disabled",
      "true",
    );
  });

  it("reports affected chat session count in zh-Hans and zh-Hant when one session has multiple active wakeups", async () => {
    const multipleWakeupsHandler = () =>
      jsonResponse([validWakeup("s-wakeup", "w-1"), validWakeup("s-wakeup", "w-2")], 200);

    renderGuardList(multipleWakeupsHandler, undefined, "zh-Hans");
    openMoreActionsMenu("更多操作");
    await waitFor(() => {
      expect(screen.getByRole("menuitem", { name: "归档全部已读" })).not.toHaveAttribute(
        "aria-disabled",
        "true",
      );
    });

    fireEvent.click(screen.getByRole("menuitem", { name: "归档全部已读" }));
    expect(screen.getByText("归档 1 条已读对话？")).toBeInTheDocument();
    expect(screen.getByText("1 条对话的唤醒将永久取消，撤销无法恢复")).toBeInTheDocument();
    expect(screen.queryByText(/其中 \d+ 条唤醒/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "取消" }));
    openMoreActionsMenu("更多操作");
    fireEvent.click(screen.getByRole("menuitem", { name: "归档全部" }));
    expect(screen.getByText("归档 2 条对话？")).toBeInTheDocument();
    expect(screen.getByText("1 条对话的唤醒将永久取消，撤销无法恢复")).toBeInTheDocument();

    cleanup();

    renderGuardList(multipleWakeupsHandler, undefined, "zh-Hant");
    openMoreActionsMenu("更多操作");
    await waitFor(() => {
      expect(screen.getByRole("menuitem", { name: "歸檔全部已讀" })).not.toHaveAttribute(
        "aria-disabled",
        "true",
      );
    });

    fireEvent.click(screen.getByRole("menuitem", { name: "歸檔全部已讀" }));
    expect(screen.getByText("歸檔 1 條已讀對話？")).toBeInTheDocument();
    expect(screen.getByText("1 條對話的喚醒將永久取消，復原無法恢復")).toBeInTheDocument();
  });
});
