import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const listRepositories = vi.hoisted(() => vi.fn());
const listInstallations = vi.hoisted(() => vi.fn());

vi.mock("@multica/core/api", () => ({
  api: {
    listGitHubInstallations: listInstallations,
    listGitHubInstallationRepositories: listRepositories,
    updateWorkspace: vi.fn(),
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: "owner", isLoading: false }),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({
    id: "workspace-1",
    name: "Test Workspace",
    slug: "test-workspace",
    repos: [],
  }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  workspaceKeys: { list: () => ["workspaces"] },
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    pathname: "/acme/settings",
    searchParams: new URLSearchParams("tab=code"),
  }),
}));

import { RepositoriesSection } from "./repositories-section";

const connection = {
  connecting: false,
  connect: vi.fn(),
  connectExisting: vi.fn(),
  connectNewInstall: vi.fn(),
  connectedInstallationID: "",
  reset: vi.fn(),
};

function Wrapper({ children }: { children: ReactNode }) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  listInstallations.mockResolvedValue({
    installations: [
      { id: "personal-row", account_login: "alice", account_type: "User", installation_id: 1, workspace_id: "workspace-1", account_avatar_url: null, created_at: "2026-01-01T00:00:00Z" },
      { id: "org-row", account_login: "acme-org", account_type: "Organization", installation_id: 2, workspace_id: "workspace-1", account_avatar_url: null, created_at: "2026-01-02T00:00:00Z" },
    ],
    configured: true,
    repository_browse_configured: true,
    can_manage: true,
  });
  listRepositories.mockImplementation(async (_ws: string, installationId: string) => ({
    repository_selection: "all",
    repositories: [
      {
        id: installationId === "personal-row" ? 1 : 2,
        full_name: installationId === "personal-row" ? "alice/personal" : "acme-org/org-repo",
        html_url: "https://github.com/x/y",
        clone_url: `https://github.com/${installationId === "personal-row" ? "alice/personal" : "acme-org/org-repo"}.git`,
        description: null,
        private: false,
        archived: false,
        default_branch: "main",
      },
    ],
    total_count: 1,
    next_page: null,
  }));
});

describe("RepositoriesSection installation switching", () => {
  it("loads repositories for the selected connected account", async () => {
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });
    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
    expect(await screen.findByText("alice/personal")).toBeInTheDocument();
    expect(listRepositories).toHaveBeenCalledWith("workspace-1", "personal-row", { page: 1, per_page: 100 }, expect.any(AbortSignal));

    const trigger = screen.getByRole("combobox", { name: "GitHub account" });
    await user.click(trigger);
    await user.click(await screen.findByRole("option", { name: "acme-org" }));
    await waitFor(() => expect(screen.getByText("acme-org/org-repo")).toBeInTheDocument());
    expect(listRepositories).toHaveBeenCalledWith("workspace-1", "org-row", { page: 1, per_page: 100 }, expect.any(AbortSignal));
  });
});
