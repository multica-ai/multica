// @vitest-environment jsdom

import type { ReactNode } from "react";
import { cleanup, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";
import { AgentCreatedPage } from "./agent-created-page";

const nav = vi.hoisted(() => ({
  pathname: "/acme/agents/new/done/agent-1",
  searchParams: new URLSearchParams(),
  push: vi.fn(),
  replace: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ open: vi.fn() }) },
}));
vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agents: () => "/acme/agents",
    agentDetail: (id: string) => `/acme/agents/${id}`,
    chat: () => "/acme/chat",
    issues: () => "/acme/issues",
    squads: () => "/acme/squads",
    squadDetail: (id: string) => `/acme/squads/${id}`,
  }),
}));
vi.mock("@multica/core/runtimes", () => ({ runtimeDisplayLabel: () => "Runtime" }));
vi.mock("@multica/core/runtimes/queries", () => ({
  runtimeListOptions: () => ({ queryKey: ["runtimes"], queryFn: () => [] }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  agentDetailOptions: (_ws: string, id: string) => ({
    queryKey: ["agent", id],
    queryFn: () => ({ id, name: "Mika", runtime_id: null, avatar_url: null }),
  }),
  agentListOptions: () => ({ queryKey: ["agents"], queryFn: () => [] }),
  squadListOptions: () => ({ queryKey: ["squads"], queryFn: () => [] }),
}));
vi.mock("../../common/actor-avatar", () => ({ ActorAvatar: () => null }));
vi.mock("../../navigation", () => ({
  useNavigation: () => nav,
  AppLink: ({ href, children, ...rest }: { href: string; children?: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("./create-agent-footer", () => ({
  CreateFlowFooter: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("./create-shell", () => ({
  AgentCreateShell: ({ children }: { children: ReactNode }) => <>{children}</>,
}));

function mount(locale: "en" | "zh-Hans" = "en") {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return renderWithI18n(
    <QueryClientProvider client={qc}>
      <AgentCreatedPage agentId="agent-1" />
    </QueryClientProvider>,
    { locale },
  );
}

describe("AgentCreatedPage next steps", () => {
  afterEach(cleanup);

  it("links to a chat with the new agent", () => {
    mount();
    const link = screen.getByRole("link", { name: /Chat with it/ });
    expect(link.getAttribute("href")).toBe("/acme/chat?agent=agent-1");
  });

  it("uses the localized label", () => {
    mount("zh-Hans");
    expect(screen.getByRole("link", { name: /和它聊天/ })).toBeTruthy();
  });
});
