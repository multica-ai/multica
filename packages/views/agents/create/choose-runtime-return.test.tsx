// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useModalStore } from "@multica/core/modals";
import { useProjectDraftStore } from "@multica/core/projects";
import { agentBuilderSessionListOptions } from "@multica/core/agents";
import { runtimeListOptions } from "@multica/core/runtimes/queries";
import { qoderOptions } from "@multica/core/runtimes/qoder";
import { memberListOptions } from "@multica/core/workspace/queries";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { ChooseRuntimePage } from "./choose-runtime-page";

const mocks = vi.hoisted(() => ({
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agents: () => "/acme/agents",
    projects: () => "/acme/projects",
    newAgent: () => "/acme/agents/new",
    newAgentManual: () => "/acme/agents/new/manual",
    newAgentAiSession: (id: string) => `/acme/agents/new/ai/${id}`,
    runtimeDetail: (id: string) => `/acme/runtimes/${id}`,
  }),
}));

vi.mock("../../runtimes/components/connect-remote-dialog", () => ({
  ConnectRemoteDialog: () => null,
}));

vi.mock("../../runtimes/components/remote-runtime-dialog", () => ({
  RemoteRuntimeDialog: () => null,
}));

function renderChooseRuntime(search: string) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(runtimeListOptions("ws-1").queryKey, []);
  qc.setQueryData(memberListOptions("ws-1").queryKey, [
    {
      id: "m-1",
      workspace_id: "ws-1",
      user_id: "user-1",
      name: "Alice",
      email: "alice@example.com",
      avatar_url: null,
      role: "admin",
      created_at: "2026-08-15T00:00:00Z",
    },
  ]);
  qc.setQueryData(qoderOptions("ws-1").queryKey, undefined);
  qc.setQueryData(agentBuilderSessionListOptions("ws-1").queryKey, []);

  const nav: NavigationAdapter = {
    push: mocks.push,
    replace: mocks.replace,
    back: mocks.back,
    pathname: "/acme/agents/new",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (p: string) => `https://app.example${p}`,
  };

  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <NavigationProvider value={nav}>
        <ChooseRuntimePage />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  useModalStore.getState().close();
  useProjectDraftStore.getState().clearDraft();
});

describe("ChooseRuntimePage create-project return behavior", () => {
  it("reopens create-project modal with preserved draft when clicking bottom Cancel", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({
      title: "Q4 Workbench",
      description: "Keep draft intact",
      workflowId: "wf-custom",
      leadAgentId: "agent-prev",
    });

    renderChooseRuntime("from=create-project&return_to=%2Facme%2Fprojects");

    await user.click(screen.getByRole("button", { name: /^cancel$/i }));

    expect(mocks.replace).toHaveBeenCalledWith("/acme/projects");
    expect(useModalStore.getState().modal).toBe("create-project");
    expect(useProjectDraftStore.getState().draft).toMatchObject({
      title: "Q4 Workbench",
      description: "Keep draft intact",
      workflowId: "wf-custom",
      leadAgentId: "agent-prev",
    });
  });

  it("matches top-right Close behavior when returning to create-project", async () => {
    const user = userEvent.setup();
    useProjectDraftStore.getState().setDraft({
      title: "Q4 Workbench",
      workflowId: "wf-custom",
    });

    renderChooseRuntime("from=create-project&return_to=%2Facme%2Fprojects");

    await user.click(screen.getByRole("button", { name: /^close$/i }));

    expect(mocks.replace).toHaveBeenCalledWith("/acme/projects");
    expect(useModalStore.getState().modal).toBe("create-project");
    expect(useProjectDraftStore.getState().draft).toMatchObject({
      title: "Q4 Workbench",
      workflowId: "wf-custom",
    });
  });
});
