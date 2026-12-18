// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { configStore } from "@multica/core/config";
import { setCurrentWorkspace } from "@multica/core/platform";
import type { Agent, AgentConversationStarter } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import {
  AgentAdvancedSettings,
  type AdvancedSection,
} from "./agent-advanced-settings";

// Leaving General is driven through the real settings dialog; the other
// sections and the execution pickers are stubs.
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: undefined, isSuccess: false }),
}));
vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => <div data-testid="avatar-upload" />,
}));
vi.mock("./inspector/model-picker", () => ({
  ModelPicker: () => <div data-testid="model-picker" />,
}));
vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: () => <div data-testid="runtime-picker" />,
}));
vi.mock("./inspector/thinking-prop-row", () => ({
  ThinkingSettingField: () => <div data-testid="thinking-field" />,
}));
vi.mock("./inspector/service-tier-setting-field", () => ({
  ServiceTierSettingField: () => <div data-testid="service-tier-field" />,
}));
vi.mock("./agent-access-settings", () => ({
  AgentAccessSettings: () => <div>agent-access-settings</div>,
}));
vi.mock("./tabs/skills-tab", () => ({ SkillsTab: () => null }));
vi.mock("./tabs/env-tab", () => ({ EnvTab: () => null }));
vi.mock("./tabs/custom-args-tab", () => ({ CustomArgsTab: () => null }));
vi.mock("./tabs/mcp-config-tab", () => ({ McpConfigTab: () => null }));
vi.mock("./tabs/agent-apps-tab", () => ({ AgentAppsTab: () => null }));
vi.mock("./tabs/qoder-agent-tab", () => ({ QoderAgentTab: () => null }));
vi.mock("./tabs/runtime-config-tab", () => ({ RuntimeConfigTab: () => null }));

function makeAgent(
  id: string,
  starters: AgentConversationStarter[] = [],
): Agent {
  return {
    id,
    workspace_id: "workspace-1",
    name: "Lambda",
    description: "Coding agent",
    runtime_id: "runtime-1",
    avatar_url: null,
    conversation_starters: starters,
    max_concurrent_tasks: 1,
  } as unknown as Agent;
}

type Update = (id: string, data: Record<string, unknown>) => Promise<void>;

interface HarnessProps {
  agent: Agent;
  onUpdate: Update;
  canEdit?: boolean;
  /** Set by the page itself, as on browser back/forward. */
  urlSection?: AdvancedSection | null;
}

// Mirrors the agent page: the dialog asks to change section, the page owns it,
// and a URL change can move it without asking the dialog.
function Harness({ agent, onUpdate, canEdit = true, urlSection }: HarnessProps) {
  const [section, setSection] = useState<AdvancedSection | null>("general");
  const [lastUrlSection, setLastUrlSection] = useState(urlSection);
  if (urlSection !== lastUrlSection) {
    setLastUrlSection(urlSection);
    setSection(urlSection ?? null);
  }
  return (
    <AgentAdvancedSettings
      agent={agent}
      runtime={null}
      runtimes={[]}
      members={[]}
      onUpdate={onUpdate}
      currentUserId="user-1"
      canEdit={canEdit}
      section={section}
      onSectionChange={setSection}
    />
  );
}

function renderSettings(agent = makeAgent("agent-1"), onUpdate?: Update) {
  const update = vi.fn<Update>(onUpdate ?? (async () => {}));
  const view = renderWithI18n(<Harness agent={agent} onUpdate={update} />);
  const rerender = (props: Partial<HarnessProps>) =>
    view.rerender(<Harness agent={agent} onUpdate={update} {...props} />);
  return { update, rerender, unmount: view.unmount };
}

async function startStarter(
  user: ReturnType<typeof userEvent.setup>,
  { complete }: { complete: boolean },
) {
  await user.click(screen.getByRole("button", { name: "Customize" }));
  await user.type(screen.getByLabelText("Suggestion 1 label"), "Review");
  if (complete) {
    await user.type(screen.getByLabelText("Suggestion 1 prompt"), "Check it");
  }
}

const generalClosed = () =>
  waitFor(() => expect(screen.queryByLabelText("Name")).toBeNull());

const reviewStarter = {
  conversation_starters: [{ label: "Review", prompt: "Check it" }],
};

describe("AgentDetailInspector leaving General", () => {
  beforeEach(() => {
    configStore.getState().setAgentConversationStartersSupported(true);
    setCurrentWorkspace("acme", "workspace-1");
  });

  afterEach(() => {
    cleanup();
    setCurrentWorkspace(null, null);
    act(() => {
      configStore.getState().setAgentConversationStartersSupported(false);
    });
  });

  it.each([true, false])(
    "saves a starter on close only once it is complete (complete=%s)",
    async (complete) => {
      const user = userEvent.setup();
      const { update } = renderSettings();

      await startStarter(user, { complete });
      await user.click(screen.getByRole("button", { name: "Close" }));
      await generalClosed();

      expect(update).toHaveBeenCalledTimes(complete ? 1 : 0);
      if (complete) expect(update).toHaveBeenCalledWith("agent-1", reviewStarter);
    },
  );

  it("saves a starter when Escape closes settings", async () => {
    const user = userEvent.setup();
    const { update } = renderSettings();

    await startStarter(user, { complete: true });
    await user.keyboard("{Escape}");
    await generalClosed();

    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", reviewStarter);
  });

  it("saves a starter when another section is opened", async () => {
    const user = userEvent.setup();
    const { update } = renderSettings();

    await startStarter(user, { complete: true });
    await user.click(screen.getByRole("tab", { name: "Access" }));

    expect(await screen.findByText("agent-access-settings")).toBeInTheDocument();
    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", reviewStarter);
  });

  it("saves a starter when browser back closes settings", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();

    await startStarter(user, { complete: true });
    rerender({ urlSection: null });
    await generalClosed();

    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", reviewStarter);
  });

  it("saves removing the last starter", async () => {
    const user = userEvent.setup();
    const { update } = renderSettings(
      makeAgent("agent-1", [{ label: "Old", prompt: "Old prompt" }]),
    );

    await user.click(screen.getByRole("button", { name: "Edit suggestion 1" }));
    await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
    await user.click(screen.getByRole("button", { name: "Close" }));
    await generalClosed();

    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", {
      conversation_starters: [],
    });
  });

  it("saves a name typed just before Escape", async () => {
    const user = userEvent.setup();
    const { update } = renderSettings();

    await user.type(screen.getByLabelText("Name"), " 2");
    await user.keyboard("{Escape}");
    await generalClosed();

    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", {
      name: "Lambda 2",
    });
  });

  it("does not write back starters it never edited", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings(
      makeAgent("agent-1", [{ label: "Mine", prompt: "Old" }]),
    );

    // Someone else saves new starters while this form is open.
    const theirs = [{ label: "Theirs", prompt: "New" }];
    rerender({ agent: makeAgent("agent-1", theirs) });
    expect(await screen.findAllByText("Theirs")).not.toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Close" }));
    await generalClosed();

    expect(update).not.toHaveBeenCalled();
  });

  it("queues an edit reverted while the previous save is in flight", async () => {
    const user = userEvent.setup();
    let finishFirstSave = () => {};
    const { update } = renderSettings(
      makeAgent("agent-1", [{ label: "Review", prompt: "Check" }]),
      (_id, _data) =>
        update.mock.calls.length === 1
          ? new Promise<void>((resolve) => {
              finishFirstSave = resolve;
            })
          : Promise.resolve(),
    );

    await user.click(screen.getByRole("button", { name: "Edit suggestion 1" }));
    const prompt = screen.getByLabelText("Suggestion 1 prompt");
    await user.type(prompt, " it");
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1), {
      timeout: 2000,
    });

    // Back to the saved value while "Check it" is still saving, then leave.
    await user.type(prompt, "{Backspace}{Backspace}{Backspace}");
    await user.click(screen.getByRole("button", { name: "Close" }));
    await generalClosed();
    finishFirstSave();

    await waitFor(() => expect(update).toHaveBeenCalledTimes(2));
    expect(update.mock.calls.map(([, data]) => data)).toEqual([
      { conversation_starters: [{ label: "Review", prompt: "Check it" }] },
      { conversation_starters: [{ label: "Review", prompt: "Check" }] },
    ]);
  });

  it("keeps a pending starter with the agent it was written for", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();

    await startStarter(user, { complete: true });
    rerender({ agent: makeAgent("agent-2") });

    expect(await screen.findByRole("button", { name: "Customize" })).toBeInTheDocument();
    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", reviewStarter);
  });

  it("drops a pending starter once the user has signed out", async () => {
    const user = userEvent.setup();
    const { update, unmount } = renderSettings();

    await startStarter(user, { complete: true });
    // Logout clears the workspace before the shell unmounts the page.
    setCurrentWorkspace(null, null);
    unmount();

    expect(update).not.toHaveBeenCalled();
  });

  it("drops a pending starter once edit access is lost", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();

    await startStarter(user, { complete: true });
    rerender({ canEdit: false });
    await user.click(screen.getByRole("button", { name: "Close" }));
    await generalClosed();

    expect(update).not.toHaveBeenCalled();
  });
});
