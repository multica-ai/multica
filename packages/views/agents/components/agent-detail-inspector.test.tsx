// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useAuthStore } from "@multica/core/auth";
import { configStore } from "@multica/core/config";
import { getCurrentWsId } from "@multica/core/platform";
import type { Agent, AgentConversationStarter, AgentRuntime, User } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { signInForTest, signOutForTest } from "../../test/session";
import { AgentDetailInspector } from "./agent-detail-inspector";
import { AgentAdvancedSettings, type AdvancedSection } from "./agent-advanced-settings";

vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-query")>()),
  useQuery: () => ({ data: undefined, isSuccess: false }),
}));
vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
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

const baseAgent = {
  id: "agent-1",
  workspace_id: "workspace-1",
  name: "Lambda",
  description: "Coding agent",
  runtime_id: "runtime-1",
  avatar_url: null,
  conversation_starters: [],
  max_concurrent_tasks: 1,
} as unknown as Agent;

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));

function renderInspector({
  agent = baseAgent,
  runtime = null,
  onUpdate,
}: {
  agent?: Agent;
  runtime?: AgentRuntime | null;
  onUpdate?: (id: string, data: Record<string, unknown>) => Promise<void>;
} = {}) {
  const spy = vi.fn(onUpdate ?? (async (_id: string, _data: Record<string, unknown>) => {}));
  renderWithI18n(
    <AgentDetailInspector
      agent={agent}
      runtime={runtime}
      runtimes={[]}
      members={[]}
      currentUserId="user-1"
      canEdit
      onUpdate={spy}
    />,
  );
  return spy;
}

describe("AgentDetailInspector profile", () => {
  const initial = { ...baseAgent, description: "Old description" } as unknown as Agent;
  let setAgent: (patch: Partial<Agent>) => void;

  function renderProfileHarness(onUpdate: (id: string, data: Record<string, unknown>) => Promise<void>) {
    function Harness() {
      const [agent, set] = useState(initial);
      setAgent = (patch) => act(() => set((current) => ({ ...current, ...patch })));
      return (
        <AgentDetailInspector
          agent={agent}
          runtime={null}
          runtimes={[]}
          members={[]}
          currentUserId="user-1"
          canEdit
          onUpdate={onUpdate}
        />
      );
    }
    renderWithI18n(<Harness />);
  }

  beforeEach(() => {
    vi.useFakeTimers();
    signInForTest();
  });

  afterEach(() => {
    cleanup();
    signOutForTest();
    vi.useRealTimers();
  });

  it("saves a rename without writing back a description changed elsewhere", async () => {
    const onUpdate = vi.fn(async () => {});
    renderProfileHarness(onUpdate);

    setAgent({ description: "New description" });
    expect(screen.getByLabelText("Description")).toHaveValue("New description");
    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Mu" } });
    await advance(1000);

    expect(onUpdate).toHaveBeenCalledExactlyOnceWith("agent-1", { name: "Mu" });
  });

  it("saves a concurrency limit when the page goes away", async () => {
    const onUpdate = vi.fn(async () => {});
    renderProfileHarness(onUpdate);

    const input = screen.getByLabelText("Concurrency");
    input.focus();
    fireEvent.change(input, { target: { value: "3" } });
    fireEvent(window, new Event("pagehide"));
    await advance(0);

    expect(onUpdate).toHaveBeenCalledExactlyOnceWith("agent-1", { max_concurrent_tasks: 3 });
  });

  it("keeps the typed name when an optimistic save is rolled back", async () => {
    renderProfileHarness(async (_id, data) => {
      setAgent(data);
      await new Promise((resolve) => setTimeout(resolve, 100));
      setAgent({ name: "Lambda" });
    });

    fireEvent.change(screen.getByLabelText("Name"), { target: { value: "Mu" } });
    await advance(1000);

    expect(screen.getByLabelText("Name")).toHaveValue("Mu");
  });
});

// The description counter, the autosave gate and the server all count Unicode
// code points. 128 emoji are 256 UTF-16 units, which the old `description.length`
// gate refused to save while the counter read 128 / 255.
describe("AgentDetailInspector description limit", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    signInForTest();
  });

  afterEach(() => {
    cleanup();
    signOutForTest();
    vi.useRealTimers();
  });

  it("saves 128 emoji: counter and autosave both count code points", async () => {
    const onUpdate = renderInspector();
    const value = "😀".repeat(128);

    fireEvent.change(screen.getByLabelText("Description"), {
      target: { value },
    });

    expect(screen.getByText("128 / 255")).toBeInTheDocument();
    await advance(1000);
    expect(onUpdate).toHaveBeenCalledWith("agent-1", { description: value });
  });

  it("does not save 256 emoji and says by how much it is over", async () => {
    const onUpdate = renderInspector();

    fireEvent.change(screen.getByLabelText("Description"), {
      target: { value: "😀".repeat(256) },
    });

    expect(screen.getByText(/256 \/ 255/)).toHaveClass("text-destructive");
    await advance(1200);
    expect(onUpdate).not.toHaveBeenCalled();
  });

  it("has no UTF-16 maxLength on the textarea", () => {
    renderInspector();
    expect(screen.getByLabelText("Description")).not.toHaveAttribute("maxlength");
  });
});

describe("AgentDetailInspector conversation starters", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    configStore.getState().setAgentConversationStartersSupported(true);
    signInForTest();
  });

  afterEach(() => {
    cleanup();
    signOutForTest();
    act(() => {
      configStore.getState().setAgentConversationStartersSupported(false);
    });
    vi.useRealTimers();
  });

  it("lives in the profile beside a new-chat preview", () => {
    renderInspector();

    expect(screen.getByText("Conversation starters")).toBeInTheDocument();
    expect(screen.getByText("Using 3 built-in suggestions")).toBeInTheDocument();
    expect(screen.getByText("New chat preview")).toBeInTheDocument();
    expect(screen.getByText("Chat with Lambda")).toBeInTheDocument();
  });

  it("autosaves once a starter is complete, and not before", async () => {
    const onUpdate = renderInspector();

    fireEvent.click(screen.getByRole("button", { name: "Customize" }));
    fireEvent.change(screen.getByLabelText("Suggestion 1 label"), {
      target: { value: "Review my PR" },
    });
    await advance(1000);
    expect(onUpdate).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText("Suggestion 1 prompt"), {
      target: { value: "Review it." },
    });
    await advance(1000);

    expect(onUpdate).toHaveBeenCalledWith("agent-1", {
      conversation_starters: [{ label: "Review my PR", prompt: "Review it." }],
    });
  });

  it("offers starters and a chat preview for a Qoder agent", () => {
    renderInspector({
      runtime: { id: "runtime-1", provider: "qoder_cloud" } as AgentRuntime,
    });

    expect(screen.getByText("Conversation starters")).toBeInTheDocument();
    expect(screen.getByText("New chat preview")).toBeInTheDocument();
  });

  it("omits the editor on a backend that does not persist starters", () => {
    configStore.getState().setAgentConversationStartersSupported(false);
    renderInspector();

    expect(screen.queryByText("Conversation starters")).toBeNull();
    expect(screen.getByText("What can you help with?")).toBeInTheDocument();
  });
});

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
  currentUserId?: string | null;
  canEdit?: boolean;
  /** Set by the page itself, as on browser back/forward. */
  urlSection?: AdvancedSection | null;
}

// Mirrors the agent page: the dialog asks to change section, the page owns it,
// and a URL change can move it without asking the dialog.
function Harness({
  agent, onUpdate, currentUserId = "user-1", canEdit = true, urlSection,
}: HarnessProps) {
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
      currentUserId={currentUserId}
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
  _user: ReturnType<typeof userEvent.setup>,
  { complete }: { complete: boolean },
) {
  fireEvent.click(screen.getByRole("button", { name: "Customize" }));
  fireEvent.change(screen.getByLabelText("Suggestion 1 label"), {
    target: { value: "Review" },
  });
  if (complete) {
    fireEvent.change(screen.getByLabelText("Suggestion 1 prompt"), {
      target: { value: "Check it" },
    });
  }
}

const generalClosed = () =>
  waitFor(() => expect(screen.queryByLabelText("Name")).toBeNull());

const reviewStarter = {
  conversation_starters: [{ label: "Review", prompt: "Check it" }],
};

const flushAutosave = () => act(() => vi.advanceTimersByTimeAsync(900));

describe("AgentDetailInspector leaving General", () => {
  beforeEach(() => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    configStore.getState().setAgentConversationStartersSupported(true);
    signInForTest();
  });

  afterEach(() => {
    vi.useRealTimers();
    cleanup();
    signOutForTest();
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
    await flushAutosave();
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));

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

  it("saves a starter when the page unmounts within the workspace", async () => {
    const user = userEvent.setup();
    const { update, unmount } = renderSettings();

    await startStarter(user, { complete: true });
    unmount();

    expect(update).toHaveBeenCalledExactlyOnceWith("agent-1", reviewStarter);
  });

  it("drops a pending starter once the user has signed out", async () => {
    const auth = signInForTest();
    const user = userEvent.setup();
    const { update, unmount } = renderSettings();

    await startStarter(user, { complete: true });
    // Logout ends the session before the shell unmounts the page.
    auth.getState().logout();
    unmount();

    expect(update).not.toHaveBeenCalled();
  });

  it("drops a pending starter once a cookie session has expired", async () => {
    const auth = signInForTest({ cookieAuth: true });
    const user = userEvent.setup();
    const { update, unmount } = renderSettings();

    await startStarter(user, { complete: true });
    auth.getState().sessionExpired();
    // Expiry clears the user but keeps the workspace.
    expect(getCurrentWsId()).toBe("workspace-1");
    unmount();

    expect(update).not.toHaveBeenCalled();
  });

  it("does not send a queued starter after logout", async () => {
    const auth = signInForTest();
    const user = userEvent.setup();
    let finishFirstSave = () => {};
    const { update } = renderSettings(
      makeAgent("agent-1", [{ label: "Review", prompt: "Check" }]),
      () =>
        new Promise<void>((resolve) => {
          finishFirstSave = resolve;
        }),
    );

    await user.click(screen.getByRole("button", { name: "Edit suggestion 1" }));
    const prompt = screen.getByLabelText("Suggestion 1 prompt");
    await user.type(prompt, " it");
    await flushAutosave();
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    // Queued behind the save in flight, then the user signs out.
    await user.type(prompt, " again");
    await user.keyboard("{Escape}");
    await generalClosed();
    auth.getState().logout();
    await act(async () => finishFirstSave());

    expect(update).toHaveBeenCalledTimes(1);
  });

  it("follows starters changed elsewhere after an empty row is removed", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();

    await user.click(screen.getByRole("button", { name: "Customize" }));
    await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
    rerender({ agent: makeAgent("agent-1", [{ label: "Theirs", prompt: "New" }]) });
    expect(await screen.findAllByText("Theirs")).not.toHaveLength(0);
    await user.keyboard("{Escape}");
    await generalClosed();

    expect(update).not.toHaveBeenCalled();
  });

  it("follows starters changed elsewhere after the server trimmed a save", async () => {
    const user = userEvent.setup();
    let finishSave = () => {};
    const { update, rerender } = renderSettings(makeAgent("agent-1"), () =>
      new Promise<void>((resolve) => {
        finishSave = resolve;
      }),
    );

    await startStarter(user, { complete: true });
    await user.type(screen.getByLabelText("Suggestion 1 prompt"), " ");
    await flushAutosave();
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    // The page applies the optimistic patch, then the trimmed response.
    rerender({
      agent: makeAgent("agent-1", [{ label: "Review", prompt: "Check it " }]),
    });
    await act(async () => {
      rerender({ agent: makeAgent("agent-1", reviewStarter.conversation_starters) });
      finishSave();
    });
    // The field keeps what was typed.
    expect(screen.getByLabelText("Suggestion 1 prompt")).toHaveValue("Check it ");
    rerender({ agent: makeAgent("agent-1", [{ label: "Theirs", prompt: "New" }]) });
    expect(await screen.findAllByText("Theirs")).not.toHaveLength(0);
    await user.keyboard("{Escape}");
    await generalClosed();

    expect(update).toHaveBeenCalledTimes(1);
  });

  it("follows a name changed elsewhere after an edit is undone", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();

    const nameInput = screen.getByLabelText("Name");
    await user.type(nameInput, "X{Backspace}");
    rerender({ agent: { ...makeAgent("agent-1"), name: "Renamed" } });
    await waitFor(() => expect(nameInput).toHaveValue("Renamed"));
    await user.keyboard("{Escape}");
    await generalClosed();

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

  it("does not submit the previous user's draft when the mounted page changes users", async () => {
    const update = vi.fn<Update>(async () => {});
    const agent = makeAgent("agent-1");
    function Page() {
      const id = useAuthStore((state) => state.user?.id ?? null);
      return <Harness agent={agent} currentUserId={id} onUpdate={update} />;
    }
    const user = userEvent.setup();
    renderWithI18n(<Page />);
    await startStarter(user, { complete: true });
    act(() => useAuthStore.getState().setUser({ id: "user-2" } as User));
    await user.keyboard("{Escape}");
    await generalClosed();
    expect(update).not.toHaveBeenCalled();
  });

  it.each(["starters", "name"])(
    "retains %s when the optimistic update rolls back",
    async (field) => {
      // Use a real query subscription for the page. The rollback is written
      // before rejection but the form can receive the updated props later.
      const { QueryClient, useQuery } = await vi.importActual<
        typeof import("@tanstack/react-query")
      >("@tanstack/react-query");
      const qc = new QueryClient();
      const key = ["agents"];
      const initial = makeAgent("agent-1");
      qc.setQueryData(key, [initial]);
      let fail = () => {};
      const onUpdate = vi.fn<Update>(async (_, data) => {
        qc.setQueryData(key, [{ ...initial, ...data }]);
        await new Promise<void>((resolve) => { fail = resolve; });
        qc.setQueryData(key, [initial]);
        void qc.invalidateQueries({ queryKey: key });
        throw new Error("Rejected");
      });
      function Page() {
        const { data } = useQuery<Agent[]>({
          queryKey: key,
          queryFn: async () => [initial],
          staleTime: Infinity,
        }, qc);
        return (
          <>
            <output data-testid="cache">{JSON.stringify(data)}</output>
            <Harness agent={data![0]!} onUpdate={onUpdate} />
          </>
        );
      }
      renderWithI18n(<Page />);
      const user = userEvent.setup();
      if (field === "starters") await startStarter(user, { complete: true });
      else await user.type(screen.getByLabelText("Name"), "X");
      const expected = field === "starters" ? "Check it" : "LambdaX";
      const label = field === "starters" ? "Suggestion 1 prompt" : "Name";
      const cache = screen.getByTestId("cache");
      await flushAutosave();
      await waitFor(() => expect(cache).toHaveTextContent(expected));
      await act(async () => fail());
      await waitFor(() => expect(cache).not.toHaveTextContent(expected));
      expect(screen.queryByLabelText(label)).toHaveValue(expected);
    },
  );

  it("follows a remote rename after saving a name with a trailing space", async () => {
    const user = userEvent.setup();
    const { update, rerender } = renderSettings();
    await user.type(screen.getByLabelText("Name"), "X ");
    await flushAutosave();
    await waitFor(() => expect(update).toHaveBeenCalledExactlyOnceWith(
      "agent-1", { name: "LambdaX" },
    ));
    rerender({ agent: { ...makeAgent("agent-1"), name: "LambdaX" } });
    rerender({ agent: { ...makeAgent("agent-1"), name: "Theirs" } });
    await user.keyboard("{Escape}");
    await generalClosed();
    expect(update.mock.calls.map(([, data]) => data)).toEqual([{ name: "LambdaX" }]);
  });

  it.each(["space during save", "undo before rejection"])(
    "does not replace a remote starter after %s",
    async (scenario) => {
      const user = userEvent.setup();
      let finish = () => {};
      const { update, rerender } = renderSettings(makeAgent("agent-1"), async () => {
        await new Promise<void>((resolve) => { finish = resolve; });
        if (scenario === "undo before rejection") throw new Error("Rejected");
      });
      await startStarter(user, { complete: true });
      await flushAutosave();
      await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
      // The optimistic cache now contains the starter in the outgoing request.
      rerender({ agent: makeAgent("agent-1", reviewStarter.conversation_starters) });
      if (scenario === "space during save") {
        await user.type(screen.getByLabelText("Suggestion 1 prompt"), " ");
        await act(async () => finish());
      } else {
        await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
        await act(async () => finish());
        rerender({ agent: makeAgent("agent-1") });
      }
      expect(update).toHaveBeenCalledTimes(1);
      rerender({ agent: makeAgent("agent-1", [{ label: "Theirs", prompt: "New" }]) });
      await user.keyboard("{Escape}");
      await generalClosed();
      expect(update.mock.calls.map(([, data]) => data)).toEqual([reviewStarter]);
    },
  );

  it("follows a newer starter list that replaces a failed save's rollback", async () => {
    const user = userEvent.setup();
    let finish = () => {};
    const { update, rerender } = renderSettings(makeAgent("agent-1"), async () => {
      await new Promise<void>((resolve) => {
        finish = resolve;
      });
      throw new Error("Rejected");
    });

    await startStarter(user, { complete: true });
    await flushAutosave();
    await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
    rerender({ agent: makeAgent("agent-1", reviewStarter.conversation_starters) });
    await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
    await act(async () => finish());
    // A refetch lands someone else's list without the rollback showing first.
    rerender({ agent: makeAgent("agent-1", [{ label: "Theirs", prompt: "New" }]) });
    expect(await screen.findAllByText("Theirs")).not.toHaveLength(0);
    await user.keyboard("{Escape}");
    await generalClosed();

    expect(update.mock.calls.map(([, data]) => data)).toEqual([reviewStarter]);
  });

  it.each([true, false])(
    "handles a queued undo when Escape precedes the first response (accepted=%s)",
    async (accepted) => {
      const user = userEvent.setup();
      let finish = () => {};
      const { update, rerender } = renderSettings();
      update.mockImplementationOnce(async () => {
        await new Promise<void>((resolve) => { finish = resolve; });
        if (!accepted) throw new Error("Rejected");
      });
      await startStarter(user, { complete: true });
      await flushAutosave();
      await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
      rerender({ agent: makeAgent("agent-1", reviewStarter.conversation_starters) });
      await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
      await user.keyboard("{Escape}");
      await generalClosed();
      // The inspector no longer observes the rollback or any later cache updates.
      if (!accepted) rerender({ agent: makeAgent("agent-1") });
      await act(async () => finish());
      expect(update.mock.calls.map(([, data]) => data)).toEqual(
        accepted ? [reviewStarter, { conversation_starters: [] }] : [reviewStarter],
      );
    },
  );

  it("keeps the final name when two queued writes fail", async () => {
    const { QueryClient, useQuery } = await vi.importActual<
      typeof import("@tanstack/react-query")
    >("@tanstack/react-query");
    const qc = new QueryClient();
    const key = ["agents"];
    const initial = makeAgent("agent-1");
    qc.setQueryData(key, [initial]);
    const fail: Array<() => void> = [];
    const update = vi.fn<Update>(async (_, data) => {
      const previous = qc.getQueryData<Agent[]>(key)!;
      qc.setQueryData(key, [{ ...initial, ...data }]);
      await new Promise<void>((resolve) => { fail.push(resolve); });
      qc.setQueryData(key, previous);
      throw new Error("Rejected");
    });
    function Page() {
      const { data } = useQuery<Agent[]>({
        queryKey: key, queryFn: async () => [initial], staleTime: Infinity,
      }, qc);
      return (
        <>
          <output data-testid="cache">{data![0]!.name}</output>
          <Harness agent={data![0]!} onUpdate={update} />
        </>
      );
    }
    renderWithI18n(<Page />);
    const user = userEvent.setup();
    const name = screen.getByLabelText("Name");
    const cache = screen.getByTestId("cache");
    await user.type(name, "X");
    await user.tab();
    await waitFor(() => expect(cache).toHaveTextContent(/^LambdaX$/));
    await user.type(name, "Y");
    // Keep focus on the name. The 650ms debounce queues the second save.
    await flushAutosave();
    expect(update).toHaveBeenCalledTimes(1);
    await act(async () => fail[0]!());
    await waitFor(() => expect(cache).toHaveTextContent(/^LambdaXY$/));
    await user.type(name, "{Backspace}");
    expect(name).toHaveValue("LambdaX");
    await act(async () => fail[1]!());
    await waitFor(() => expect(cache).toHaveTextContent(/^Lambda$/));
    expect(name).toHaveValue("LambdaX");
  });

  it.each([
    { accepted: true, closeFirst: true, undo: true },
    { accepted: false, closeFirst: true, undo: true },
    { accepted: false, closeFirst: false, undo: true },
    { accepted: false, closeFirst: false, undo: false },
  ])(
    "handles a refresh during a starter save (accepted=$accepted, closeFirst=$closeFirst, undo=$undo)",
    async ({ accepted, closeFirst, undo }) => {
      const user = userEvent.setup();
      let finish = () => {};
      const { update, rerender } = renderSettings();
      update.mockImplementationOnce(async () => {
        await new Promise<void>((resolve) => { finish = resolve; });
        if (!accepted) throw new Error("Rejected");
      });
      await startStarter(user, { complete: true });
      await flushAutosave();
      await waitFor(() => expect(update).toHaveBeenCalledTimes(1));
      rerender({ agent: makeAgent("agent-1", reviewStarter.conversation_starters) });
      if (undo) {
        await user.click(screen.getByRole("button", { name: "Remove suggestion 1" }));
      } else {
        await user.type(screen.getByLabelText("Suggestion 1 prompt"), " again");
      }

      // Someone else's list arrives after the last edit, before the request settles.
      rerender({ agent: makeAgent("agent-1", [{ label: "Theirs", prompt: "New" }]) });
      if (!closeFirst) {
        await act(async () => finish());
        if (undo) {
          expect(await screen.findAllByText("Theirs")).not.toHaveLength(0);
        } else {
          expect(screen.getByLabelText("Suggestion 1 prompt")).toHaveValue("Check it again");
        }
      }
      await user.keyboard("{Escape}");
      await generalClosed();
      if (closeFirst) await act(async () => finish());

      const writes = update.mock.calls.map(([, data]) => data);
      if (!undo) {
        expect(writes).toEqual([reviewStarter, {
          conversation_starters: [{ label: "Review", prompt: "Check it again" }],
        }]);
      } else {
        expect(writes).toEqual(
          accepted ? [reviewStarter, { conversation_starters: [] }] : [reviewStarter],
        );
      }
    },
  );
});
