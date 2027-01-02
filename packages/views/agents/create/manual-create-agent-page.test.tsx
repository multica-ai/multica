// @vitest-environment jsdom

import type { ReactNode } from "react";
import { act, cleanup, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { EMPTY_AGENT_DRAFT } from "@multica/core/agents";
import { renderWithI18n } from "../../test/i18n";
import { ManualCreateAgentPage } from "./manual-create-agent-page";

const nav = vi.hoisted(() => ({
  pathname: "/acme/agents/new/manual",
  searchParams: new URLSearchParams(),
  push: vi.fn(),
  replace: vi.fn(),
}));
const getAgent = vi.hoisted(() => vi.fn());
const seedDuplicate = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    getUserRuntimePreference: vi.fn().mockResolvedValue(null),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    newAgent: () => "/acme/agents/new",
    newAgentManual: () => "/acme/agents/new/manual",
  }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentDetailOptions: (wsId: string, agentId: string) => ({
    queryKey: ["agents", wsId, "detail", agentId],
    queryFn: () => getAgent(agentId),
    enabled: !!wsId && !!agentId,
    retry: false,
  }),
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => nav,
  useBackOrReplace: () => vi.fn(),
}));
vi.mock("./use-create-agent-form", () => ({
  useCreateAgentForm: () => ({
    draft: { ...EMPTY_AGENT_DRAFT, runtimeId: "rt-1" },
    setDraft: vi.fn(),
    runtimes: [],
    runtimesLoading: false,
    runtimesSettled: true,
    usableRuntimes: [],
    selectedRuntime: null,
    members: [],
    currentUserId: "user-1",
    draftReady: true,
  }),
}));
vi.mock("./use-create-agent-submit", () => ({
  useCreateAgentSubmit: () => ({
    creating: false,
    nameError: null,
    formError: null,
    clearNameError: vi.fn(),
    create: vi.fn(),
  }),
}));
vi.mock("./use-duplicate-draft-seed", () => ({ useDuplicateDraftSeed: seedDuplicate }));
vi.mock("./use-manual-draft-sync", () => ({
  useManualDraftSync: () => {},
  clearManualDraftForOwner: vi.fn(),
}));
vi.mock("./agent-configuration-panel", () => ({ AgentConfigurationPanel: () => null }));
vi.mock("./create-agent-footer", () => ({ CreateAgentFooter: () => null }));
vi.mock("./create-shell", () => ({
  AgentCreateShell: ({ children }: { children: ReactNode }) => <>{children}</>,
  AgentCreateChip: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

function mount(
  qc = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const page = () => (
    <QueryClientProvider client={qc}>
      <ManualCreateAgentPage />
    </QueryClientProvider>
  );
  const view = renderWithI18n(page());
  return { refresh: () => view.rerender(page()) };
}

describe("ManualCreateAgentPage runtime guard", () => {
  beforeEach(() => {
    nav.pathname = "/acme/agents/new/manual";
    nav.searchParams = new URLSearchParams();
    nav.replace.mockClear();
  });
  afterEach(cleanup);

  it("sends a visit without a runtime back to step 1", () => {
    mount();
    expect(nav.replace).toHaveBeenCalledWith("/acme/agents/new");
  });

  it("stays put when a runtime is chosen", () => {
    nav.searchParams = new URLSearchParams("runtime=rt-1");
    mount();
    expect(nav.replace).not.toHaveBeenCalled();
  });

  // Desktop: creating replaces the tab URL with the done page while this
  // route is still rendered.
  it("does not redirect once the location has moved to the done page", () => {
    nav.searchParams = new URLSearchParams("runtime=rt-1");
    const view = mount();
    nav.pathname = "/acme/agents/new/done/agent-1";
    nav.searchParams = new URLSearchParams();
    view.refresh();
    expect(nav.replace).not.toHaveBeenCalled();
  });
});

describe("ManualCreateAgentPage duplicate source", () => {
  const DETAIL_KEY = ["agents", "ws-test", "detail", "agent-1"];
  const source = (instructions: string) => ({
    id: "agent-1",
    name: "Reviewer",
    instructions,
    skills: [],
  });
  // What the page last handed the seeding hook as the agent to copy.
  const seedSource = () =>
    (seedDuplicate.mock.lastCall?.[0] as { source: unknown } | undefined)?.source;

  beforeEach(() => {
    nav.pathname = "/acme/agents/new/manual";
    nav.searchParams = new URLSearchParams("duplicate=agent-1");
    getAgent.mockReset();
    seedDuplicate.mockClear();
  });
  afterEach(cleanup);

  // The agent list carries no instructions, so a copy seeded from a list row
  // would be created with an empty prompt.
  it("copies from the agent's own record", async () => {
    getAgent.mockResolvedValue(source("Be terse."));

    mount();

    expect(seedSource()).toBeNull();
    await waitFor(() => expect(seedSource()).toEqual(source("Be terse.")));
    expect(getAgent).toHaveBeenCalledWith("agent-1");
  });

  it("does not read an agent when this is not a duplicate", () => {
    nav.searchParams = new URLSearchParams("runtime=rt-1");

    mount();

    expect(getAgent).not.toHaveBeenCalled();
    expect(seedSource()).toBeNull();
  });

  // Seeding happens once: a copy kept from an earlier visit must not be it
  // while a newer one is on its way.
  it("waits for the refetch of a copy that has gone stale since it was kept", async () => {
    const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    qc.setQueryData(DETAIL_KEY, source("Before the edit."));
    await qc.invalidateQueries({ queryKey: DETAIL_KEY });
    const { promise, resolve } = Promise.withResolvers<ReturnType<typeof source>>();
    getAgent.mockReturnValue(promise);

    mount(qc);

    await waitFor(() => expect(getAgent).toHaveBeenCalledWith("agent-1"));
    expect(seedDuplicate.mock.calls.every(([props]) => props.source === null)).toBe(true);

    await act(async () => resolve(source("After the edit.")));
    await waitFor(() => expect(seedSource()).toEqual(source("After the edit.")));
  });
});
