// @vitest-environment jsdom

import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, screen } from "@testing-library/react";
import { configStore } from "@multica/core/config";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { signInForTest, signOutForTest } from "../../test/session";
import { AgentDetailInspector } from "./agent-detail-inspector";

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
