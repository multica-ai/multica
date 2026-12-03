import { describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import type { Agent } from "@multica/core/types";
import enChat from "../../locales/en/chat.json";
import enIssues from "../../locales/en/issues.json";
import enLayout from "../../locales/en/layout.json";

const openModal = vi.fn();

vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: openModal }) },
}));
vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorId }: { actorId: string }) => <span data-testid={`avatar-${actorId}`} />,
}));
vi.mock("../../extensions", () => ({
  getProjectFoldersExtension: () => ({
    AddMenuItems: () => <div role="menuitem">New folder</div>,
  }),
}));

import { ChatCreateMenu } from "./chat-create-menu";

const resources = { en: { chat: enChat, issues: enIssues, layout: enLayout } };

function agent(id: string): Agent {
  return {
    id,
    name: id,
    owner_id: "user-1",
    workspace_id: "ws-1",
    runtime_id: "runtime-1",
    description: "",
    instructions: "",
    avatar_url: null,
    runtime_mode: "local",
    runtime_config: {},
    custom_args: [],
    visibility: "workspace",
    permission_mode: "public_to",
    invocation_targets: [{ target_type: "workspace", target_id: null }],
    status: "idle",
    max_concurrent_tasks: 1,
    model: "sonnet",
    skills: [],
    created_at: new Date(0).toISOString(),
    updated_at: new Date(0).toISOString(),
    archived_at: null,
    archived_by: null,
  };
}

function renderMenu(agents: Agent[], onStart = vi.fn()) {
  render(
    <I18nProvider locale="en" resources={resources}>
      <ChatCreateMenu agents={agents} userId="user-1" onStart={onStart} />
    </I18nProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: enChat.window.new_chat_tooltip }));
  return { onStart };
}

describe("ChatCreateMenu", () => {
  it("offers project and chat creation from the plus menu", () => {
    renderMenu([]);
    expect(screen.getByRole("menuitem", { name: enLayout.panels.work.new_project })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: "New folder" })).toBeInTheDocument();
    expect(screen.getByRole("menuitem", { name: enChat.window.new_chat_tooltip })).toBeInTheDocument();
  });

  it("opens the create-project modal", () => {
    renderMenu([]);
    fireEvent.click(screen.getByRole("menuitem", { name: enLayout.panels.work.new_project }));
    expect(openModal).toHaveBeenCalledWith("create-project");
  });

  it("starts a single-agent chat from the menu", () => {
    const only = agent("Alpha");
    const { onStart } = renderMenu([only]);
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.window.new_chat_tooltip }));
    expect(onStart).toHaveBeenCalledWith(only);
  });

  it("opens the agent picker before starting a multi-agent chat", () => {
    const choices = [agent("Alpha"), agent("Beta")];
    const { onStart } = renderMenu(choices);
    fireEvent.click(screen.getByRole("menuitem", { name: enChat.window.new_chat_tooltip }));
    const dialog = screen.getByRole("dialog");
    fireEvent.click(within(dialog).getByText("Beta"));
    expect(onStart).toHaveBeenCalledWith(choices[1]);
  });
});
