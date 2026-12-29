import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent, ChatSession } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enCommon from "../../locales/en/common.json";

const updateMutate = vi.hoisted(() => vi.fn());
const pushMock = vi.hoisted(() => vi.fn());
const openInDesktopMock = vi.hoisted(() => vi.fn());
const navState = vi.hoisted(() => ({ hasOpenInDesktop: false }));
const topics = vi.hoisted(() => ({ enabled: false }));
const setBudget = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/agents/${id}`,
    chatSession: (id: string) => `/acme/chat?session=${id}`,
  }),
}));

vi.mock("@multica/core/chat/mutations", () => ({
  useUpdateChatSession: () => ({ mutate: updateMutate }),
  useDeleteChatSession: () => ({ mutate: vi.fn() }),
  useSetChatSessionArchived: () => ({ mutate: vi.fn() }),
  useSetChatSessionTopicContextBudget: () => ({ mutateAsync: setBudget, isPending: false }),
}));

vi.mock("./use-chat-topics", () => ({
  useChatTopicsEnabled: () => topics.enabled,
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: (selector: (state: { setActiveSession: () => void }) => unknown) =>
    selector({ setActiveSession: vi.fn() }),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: () => null,
}));

vi.mock("./chat-wakeups", () => ({
  ChatWakeupHeaderButton: () => null,
  useChatWakeups: () => [],
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ children, href }: { children: React.ReactNode; href: string }) => (
    <a href={href}>{children}</a>
  ),
  useNavigation: () => ({
    push: pushMock,
    ...(navState.hasOpenInDesktop ? { openInDesktop: openInDesktopMock } : {}),
  }),
}));

import { ChatSessionHeader } from "./chat-session-header";

const TEST_RESOURCES = { en: { chat: enChat, common: enCommon } };
const RENAME_LABEL = enChat.header.rename;
const OUTSIDE_LABEL = "Outside control";

const session: ChatSession = {
  id: "session-1",
  workspace_id: "ws-1",
  agent_id: "agent-1",
  creator_id: "user-1",
  title: "Original title",
  status: "active",
  has_unread: false,
  unread_count: 0,
  last_message: null,
  pinned: false,
  created_at: new Date(0).toISOString(),
  updated_at: new Date(0).toISOString(),
};

describe("ChatSessionHeader breadcrumb", () => {
  it("leads with the agent as a link to its page, then the chat title", () => {
    const agent = { id: "agent-1", name: "Lambda" } as Agent;
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={agent} />
      </I18nProvider>,
    );

    const header = within(screen.getByRole("banner"));
    const agentLink = header.getByRole("link", { name: "Lambda" });
    expect(agentLink).toHaveAttribute("href", "/agents/agent-1");
    const title = header.getByRole("button", { name: "Original title" });
    expect(agentLink).not.toContainElement(title);
    expect(
      agentLink.compareDocumentPosition(title) & Node.DOCUMENT_POSITION_FOLLOWING,
    ).toBeTruthy();
  });

  it("opens the session menu on single-click and enters rename from it", () => {
    const agent = { id: "agent-1", name: "Lambda" } as Agent;
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={agent} />
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Original title" }));
    // Single-click opens menu rather than immediately turning into an input.
    expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Agent settings" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "Archive chat" })).toBeInTheDocument();

    fireEvent.click(screen.getByRole("menuitem", { name: "Rename chat" }));
    expect(screen.getByRole("textbox", { name: RENAME_LABEL })).toHaveValue("Original title");
  });

  it("shows Open in Desktop on web and passes the chat session URL", () => {
    navState.hasOpenInDesktop = true;
    openInDesktopMock.mockReset();
    const agent = { id: "agent-1", name: "Lambda" } as Agent;
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={agent} />
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Original title" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Open in Desktop" }));
    expect(openInDesktopMock).toHaveBeenCalledWith("/acme/chat?session=session-1");
    navState.hasOpenInDesktop = false;
  });

  it("enters inline rename directly on double-click without leaving the menu open", () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>,
    );

    const titleBtn = screen.getByRole("button", { name: "Original title" });
    fireEvent.click(titleBtn);
    fireEvent.dblClick(titleBtn);

    expect(screen.getByRole("textbox", { name: RENAME_LABEL })).toHaveValue("Original title");
    expect(screen.queryByRole("menuitem", { name: "Archive chat" })).not.toBeInTheDocument();
  });

  it("opens the agent's settings from the ⋯ menu", () => {
    const agent = { id: "agent-1", name: "Lambda" } as Agent;
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={agent} />
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Agent settings" }));
    expect(pushMock).toHaveBeenCalledWith("/agents/agent-1?view=general");
  });

  it("offers no agent settings when the chat's agent is unavailable", () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(screen.getByRole("menuitem", { name: "Rename chat" })).toBeInTheDocument();
    expect(
      screen.queryByRole("menuitem", { name: "Agent settings" }),
    ).not.toBeInTheDocument();
  });

  it("shows only the title when the chat's agent is unavailable", () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>,
    );

    const header = within(screen.getByRole("banner"));
    expect(header.queryByRole("link")).not.toBeInTheDocument();
    expect(header.getByRole("button", { name: "Original title" })).toBeInTheDocument();
  });
});

function startRename(): HTMLInputElement {
  render(
    <>
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>
      <button type="button">{OUTSIDE_LABEL}</button>
    </>,
  );
  fireEvent.dblClick(screen.getByRole("button", { name: "Original title" }));
  return screen.getByRole("textbox", { name: RENAME_LABEL });
}

describe("ChatSessionHeader rename keyboard behavior", () => {
  beforeEach(() => {
    updateMutate.mockReset();
  });

  it.each([
    ["standard composition signal", { isComposing: true, keyCode: 13 }],
    ["Safari composition signal", { isComposing: false, keyCode: 229 }],
  ])("keeps editing when Enter carries the %s", (_name, eventInit) => {
    const input = startRename();
    fireEvent.change(input, { target: { value: "yanjiu" } });

    fireEvent.keyDown(input, { key: "Enter", ...eventInit });

    expect(updateMutate).not.toHaveBeenCalled();
    expect(input).toBeInTheDocument();
    expect(input).toHaveValue("yanjiu");
  });

  it("submits when the page goes away", () => {
    const input = startRename();
    fireEvent.change(input, { target: { value: "Renamed chat" } });

    fireEvent(window, new Event("pagehide"));

    expect(updateMutate).toHaveBeenCalledExactlyOnceWith({
      sessionId: "session-1",
      title: "Renamed chat",
    });
  });

  it("submits once on a normal Enter", () => {
    const input = startRename();
    fireEvent.change(input, { target: { value: "Renamed chat" } });

    fireEvent.keyDown(input, { key: "Enter", isComposing: false, keyCode: 13 });

    expect(updateMutate).toHaveBeenCalledTimes(1);
    expect(updateMutate).toHaveBeenCalledWith({
      sessionId: "session-1",
      title: "Renamed chat",
    });
    expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
  });

  it("defers blur submission until an active composition ends", () => {
    const input = startRename();
    const outside = screen.getByRole("button", { name: OUTSIDE_LABEL });
    fireEvent.change(input, { target: { value: "yanjiu" } });
    fireEvent.compositionStart(input);

    act(() => {
      outside.focus();
    });

    expect(updateMutate).not.toHaveBeenCalled();
    expect(input).toBeInTheDocument();
    expect(outside).toHaveFocus();

    fireEvent.change(input, { target: { value: "研究" } });
    fireEvent.compositionEnd(input);

    expect(updateMutate).toHaveBeenCalledTimes(1);
    expect(updateMutate).toHaveBeenCalledWith({
      sessionId: "session-1",
      title: "研究",
    });
    expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
  });

  it("closes without saving a partial value when compositionend does not arrive", async () => {
    const input = startRename();
    const outside = screen.getByRole("button", { name: OUTSIDE_LABEL });
    fireEvent.change(input, { target: { value: "yanjiu" } });
    fireEvent.compositionStart(input);

    act(() => {
      outside.focus();
    });

    await waitFor(() => {
      expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
    });
    expect(updateMutate).not.toHaveBeenCalled();
    expect(screen.getByText("Original title")).toBeInTheDocument();
  });

  it("still submits the current value when focus moves outside", () => {
    const input = startRename();
    const outside = screen.getByRole("button", { name: OUTSIDE_LABEL });
    fireEvent.change(input, { target: { value: "Blurred title" } });

    act(() => {
      outside.focus();
    });

    expect(updateMutate).toHaveBeenCalledTimes(1);
    expect(updateMutate).toHaveBeenCalledWith({
      sessionId: "session-1",
      title: "Blurred title",
    });
    expect(outside).toHaveFocus();
  });

  it.each([
    ["standard composition signal", { isComposing: true, keyCode: 27 }],
    ["Safari composition signal", { isComposing: false, keyCode: 229 }],
  ])("keeps editing when Escape carries the %s", (_name, eventInit) => {
    const input = startRename();
    fireEvent.change(input, { target: { value: "yanjiu" } });

    fireEvent.keyDown(input, { key: "Escape", ...eventInit });

    expect(updateMutate).not.toHaveBeenCalled();
    expect(input).toBeInTheDocument();
    expect(input).toHaveValue("yanjiu");
  });

  it("still cancels the edit on Escape", () => {
    const input = startRename();
    fireEvent.change(input, { target: { value: "Discard me" } });

    fireEvent.keyDown(input, { key: "Escape" });

    expect(updateMutate).not.toHaveBeenCalled();
    expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
    expect(screen.getByText("Original title")).toBeInTheDocument();
  });

  it("resets inline rename state when switching to another session", () => {
    const nextSession: ChatSession = {
      ...session,
      id: "session-2",
      title: "Next session",
    };
    const { rerender } = render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>,
    );
    fireEvent.dblClick(screen.getByRole("button", { name: "Original title" }));
    expect(screen.getByRole("textbox", { name: RENAME_LABEL })).toBeInTheDocument();

    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={nextSession} agent={null} />
      </I18nProvider>,
    );

    expect(screen.queryByRole("textbox", { name: RENAME_LABEL })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Next session" })).toBeInTheDocument();
  });
});

describe("ChatSessionHeader topic context", () => {
  const CONTEXT = enChat.topics.context;

  beforeEach(() => {
    topics.enabled = false;
    setBudget.mockReset();
    setBudget.mockResolvedValue(session);
  });

  function renderHeader() {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <ChatSessionHeader session={session} agent={null} />
      </I18nProvider>,
    );
  }

  it("is not offered when the chat has no topics", () => {
    renderHeader();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    expect(screen.getByRole("menuitem", { name: "Rename chat" })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: CONTEXT.menu })).not.toBeInTheDocument();
  });

  it("opens the setting from the ⋯ menu, saves, and returns focus to the menu button", async () => {
    topics.enabled = true;
    renderHeader();
    const trigger = screen.getByRole("button", { name: "More actions" });
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: CONTEXT.menu }));

    const dialog = await screen.findByRole("dialog", { name: CONTEXT.title });
    const input = within(dialog).getByRole("textbox", { name: CONTEXT.budget_label });
    fireEvent.change(input, { target: { value: "40000" } });
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: CONTEXT.save }));
    });
    expect(setBudget).toHaveBeenCalledWith({ sessionId: "session-1", budget: 40_000 });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("closes on Escape without saving", async () => {
    topics.enabled = true;
    renderHeader();
    fireEvent.click(screen.getByRole("button", { name: "More actions" }));
    fireEvent.click(screen.getByRole("menuitem", { name: CONTEXT.menu }));
    const dialog = await screen.findByRole("dialog", { name: CONTEXT.title });
    fireEvent.keyDown(dialog, { key: "Escape" });
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(setBudget).not.toHaveBeenCalled();
  });
});
