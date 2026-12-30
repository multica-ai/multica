import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import { createQueryClient } from "@multica/core/query-client";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mocks = vi.hoisted(() => ({
  listInstallations: vi.fn(),
  listRepositories: vi.fn(),
  openExternal: vi.fn(),
  refreshed: false,
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listGitHubInstallations: mocks.listInstallations,
    listGitHubInstallationRepositories: mocks.listRepositories,
    updateWorkspace: vi.fn(),
    getGitHubConnectURL: vi.fn(),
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
vi.mock("@multica/core/vcs", () => ({
  vcsConnectionsOptions: () => ({
    queryKey: ["vcs", "connections"],
    queryFn: async () => ({ available: false }),
    enabled: false,
  }),
  vcsRepositoriesOptions: () => ({
    queryKey: ["vcs", "repositories"],
    queryFn: async () => ({ repositories: [], total_count: 0, next_page: null, url_mismatch_count: 0 }),
    initialPageParam: 1,
    getNextPageParam: () => undefined,
    enabled: false,
  }),
}));
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));
vi.mock("../../platform", () => ({ openExternal: mocks.openExternal }));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    pathname: "/acme/settings",
    searchParams: new URLSearchParams("tab=code"),
  }),
}));

import { RepositoriesSection } from "./repositories-section";
import { githubKeys } from "@multica/core/github";

const connection = {
  connecting: false,
  connect: vi.fn(),
  connectExisting: vi.fn(),
  connectNewInstall: vi.fn(),
  connectedInstallationID: "",
  reset: vi.fn(),
};

function Wrapper({ children }: { children: ReactNode }) {
  const qc = createQueryClient();
  return (
    <QueryClientProvider client={qc}>
      <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
        {children}
      </I18nProvider>
    </QueryClientProvider>
  );
}

function repo(id: number, fullName: string) {
  return {
    id,
    full_name: fullName,
    html_url: `https://github.com/${fullName}`,
    clone_url: `https://github.com/${fullName}.git`,
    description: null,
    private: true,
    archived: false,
    default_branch: "main",
  };
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.refreshed = false;
  mocks.listInstallations.mockResolvedValue({
    installations: [
      {
        id: "org-row",
        workspace_id: "workspace-1",
        installation_id: 4242,
        account_login: "acme-org",
        account_type: "Organization",
        account_avatar_url: null,
        created_at: "2026-01-01T00:00:00Z",
      },
      {
        id: "personal-row",
        workspace_id: "workspace-1",
        installation_id: 77,
        account_login: "alice",
        account_type: "User",
        account_avatar_url: null,
        created_at: "2026-01-02T00:00:00Z",
      },
    ],
    configured: true,
    repository_browse_configured: true,
    can_manage: true,
  });
  mocks.listRepositories.mockImplementation(async (_ws: string, installationId: string) => {
    if (installationId === "org-row") {
      return {
        repository_selection: "selected",
        repositories: [mocks.refreshed ? repo(2, "acme-org/new") : repo(1, "acme-org/old")],
        total_count: 1,
        next_page: null,
      };
    }
    return {
      repository_selection: "all",
      repositories: [repo(3, "alice/personal")],
      total_count: 1,
      next_page: null,
    };
  });
});

describe("RepositoriesSection refresh after updating access", () => {
  it("refreshes the installation when returning, reopening, and switching accounts", async () => {
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
    expect(await screen.findByText("acme-org/old")).toBeInTheDocument();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: /Update repository access/ }));
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://github.com/organizations/acme-org/settings/installations/4242",
    );

    mocks.refreshed = true;
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    window.dispatchEvent(new Event("focus"));

    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
    expect(await screen.findByText("acme-org/new")).toBeInTheDocument();
    expect(screen.queryByText("acme-org/old")).toBeNull();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(2);
    expect(mocks.listRepositories).toHaveBeenLastCalledWith("workspace-1", "org-row", {
      page: 1,
      per_page: 100,
    });

    const accountSelect = screen.getByRole("combobox", { name: "GitHub account" });
    await user.click(accountSelect);
    await user.click(await screen.findByRole("option", { name: "alice" }));
    expect(await screen.findByText("alice/personal")).toBeInTheDocument();

    await user.click(screen.getByRole("combobox", { name: "GitHub account" }));
    await user.click(await screen.findByRole("option", { name: "acme-org" }));
    expect(await screen.findByText("acme-org/new")).toBeInTheDocument();
    expect(screen.queryByText("acme-org/old")).toBeNull();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(3);
  }, 15_000);

  it("invalidates the exact installation repository query once on visibility return", async () => {
    const user = userEvent.setup();
    const client = createQueryClient();
    const invalidate = vi.spyOn(client, "invalidateQueries");
    render(
      <QueryClientProvider client={client}>
        <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
          <RepositoriesSection connection={connection} />
        </I18nProvider>
      </QueryClientProvider>,
    );
    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
    await screen.findByText("acme-org/old");
    await user.click(screen.getByRole("button", { name: /Update repository access/ }));

    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(invalidate).toHaveBeenCalledTimes(1);
    expect(invalidate).toHaveBeenCalledWith({
      queryKey: githubKeys.repositories("workspace-1", "org-row"),
    });
  });
});
