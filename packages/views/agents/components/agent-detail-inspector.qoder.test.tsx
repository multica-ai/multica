// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, screen } from "@testing-library/react";
import type { Agent, AgentRuntime } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import zhHans from "../../locales/zh-Hans/agents.json";

const picker = vi.hoisted(() => ({
  props: null as null | { runtimes: AgentRuntime[]; canEdit?: boolean },
}));
const mockInitiateListModels = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    initiateListModels: (...args: unknown[]) => mockInitiateListModels(...args),
    getListModelsResult: vi.fn(),
  },
}));
vi.mock("../../common/avatar-upload-control", () => ({
  AvatarUploadControl: () => <div data-testid="avatar-upload" />,
}));
vi.mock("./inspector/runtime-picker", () => ({
  RuntimePicker: (props: { runtimes: AgentRuntime[]; canEdit?: boolean }) => {
    picker.props = props;
    return <div data-testid="runtime-picker" />;
  },
}));

import { AgentDetailInspector } from "./agent-detail-inspector";

function runtime(id: string, provider: string): AgentRuntime {
  return {
    id,
    workspace_id: "workspace-1",
    daemon_id: null,
    name: id,
    runtime_mode: provider === "claude" ? "local" : "cloud",
    provider,
    launch_header: "",
    status: "online",
    device_info: "",
    metadata: {},
    owner_id: "user-1",
    visibility: "public",
    last_seen_at: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  };
}

const claude = runtime("rt-claude", "claude");
const qoder = runtime("rt-qoder", "qoder_cloud");
const contextDB = runtime("rt-contextdb", "agents_api");

function renderInspector(bound: AgentRuntime, locale: "en" | "zh-Hans" = "en") {
  const agent = {
    id: "agent-1",
    workspace_id: "workspace-1",
    name: "Lambda",
    description: "",
    runtime_id: bound.id,
    model: "",
    max_concurrent_tasks: 6,
  } as Agent;
  renderWithI18n(
    <QueryClientProvider
      client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}
    >
      <AgentDetailInspector
        agent={agent}
        runtime={bound}
        runtimes={[claude, qoder, contextDB]}
        members={[]}
        currentUserId="user-1"
        canEdit
        onUpdate={vi.fn(async () => {})}
      />
    </QueryClientProvider>,
    { locale },
  );
}

describe("AgentDetailInspector managed runtime settings", () => {
  beforeEach(() => {
    picker.props = null;
    mockInitiateListModels.mockReset();
  });
  afterEach(cleanup);

  it("locks the runtime and drops model overrides for a Qoder agent", () => {
    renderInspector(qoder);
    expect(picker.props?.canEdit).toBe(false);
    expect(screen.queryByText("Model")).toBeNull();
    expect(
      screen.getByText("Model, tools and skills are set on the agent in Qoder Cloud Agents."),
    ).toBeInTheDocument();
    expect(screen.getByLabelText("Concurrency")).toHaveValue(6);
    expect(mockInitiateListModels).not.toHaveBeenCalled();
  });

  it.each([
    { bound: contextDB, locale: "en", note: "Configure the model and remote tools on the bound agent in ContextDB Agents API. Bind workspace skills in Multica for self-hosted workers." },
    { bound: contextDB, locale: "zh-Hans", note: zhHans.inspector.agents_api_execution_note },
    { bound: qoder, locale: "zh-Hans", note: zhHans.inspector.qoder_execution_note },
  ] as const)("shows the execution note for $bound.provider in $locale", ({ bound, locale, note }) => {
    renderInspector(bound, locale);
    expect(screen.getByText(note)).toBeInTheDocument();
    expect(screen.queryByText(bound === contextDB ? /Qoder Cloud Agents/ : /ContextDB Agents API/)).toBeNull();
  });

  it("does not offer managed runtimes to other agents", () => {
    renderInspector(claude);
    expect(picker.props?.canEdit).toBe(true);
    expect(picker.props?.runtimes.map((r) => r.id)).toEqual(["rt-claude"]);
    expect(screen.getByText("Model")).toBeInTheDocument();
  });
});
