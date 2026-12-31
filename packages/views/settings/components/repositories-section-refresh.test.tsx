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
  updateWorkspace: vi.fn(),
  openExternal: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    listGitHubInstallations: mocks.listInstallations,
    listGitHubInstallationRepositories: mocks.listRepositories,
    updateWorkspace: mocks.updateWorkspace,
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

function page(repositories: ReturnType<typeof repo>[], nextPage: number | null = null) {
  return {
    repository_selection: "selected",
    repositories,
    total_count: repositories.length,
    next_page: nextPage,
  };
}

beforeEach(() => {
  vi.clearAllMocks();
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
  mocks.updateWorkspace.mockImplementation(async (_id: string, payload: { repos: unknown[] }) => ({
    id: "workspace-1",
    name: "Test Workspace",
    slug: "test-workspace",
    repos: payload.repos,
  }));
});

async function openGitHubPicker(user: ReturnType<typeof userEvent.setup>) {
  await user.click(screen.getByRole("button", { name: /Add repository/ }));
  await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
}

async function switchAccount(user: ReturnType<typeof userEvent.setup>, login: string) {
  await user.click(screen.getByRole("combobox", { name: "GitHub account" }));
  await user.click(await screen.findByRole("option", { name: login }));
}

describe("RepositoriesSection refresh after updating access", () => {
  it("refreshes once per return, refreshes on later returns, and reopens with fresh data", async () => {
    let version = 0;
    mocks.listRepositories.mockImplementation(async (_ws: string, installationId: string) => {
      if (installationId === "org-row") return page([repo(version + 1, `acme-org/v${version}`)]);
      return { ...page([repo(3, "alice/personal")]), repository_selection: "all" };
    });
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    expect(await screen.findByText("acme-org/v0")).toBeInTheDocument();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole("button", { name: "Update access" }));
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://github.com/organizations/acme-org/settings/installations/4242",
    );
    // Close the picker before returning; the refresh still populates the cache.
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    version = 1;
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    await waitFor(() => expect(mocks.listRepositories).toHaveBeenCalledTimes(2));

    await openGitHubPicker(user);
    expect(await screen.findByText("acme-org/v1")).toBeInTheDocument();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(2);

    // A second leave/return refreshes again after the first return consumed its event.
    window.dispatchEvent(new Event("blur"));
    version = 2;
    window.dispatchEvent(new Event("focus"));
    document.dispatchEvent(new Event("visibilitychange"));
    expect(await screen.findByText("acme-org/v2")).toBeInTheDocument();
    expect(mocks.listRepositories).toHaveBeenCalledTimes(3);
  }, 15_000);

  it("drops inaccessible ticks for the refreshed installation, keeps other installations, and imports the remaining payload", async () => {
    mocks.listRepositories.mockImplementation(async (_ws: string, installationId: string) => {
      if (installationId !== "org-row") {
        return { ...page([repo(2, "alice/b")]), repository_selection: "all" };
      }
      return page([repo(1, "acme-org/a")]);
    });
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/a/ }));
    await switchAccount(user, "alice");
    await user.click(await screen.findByRole("checkbox", { name: /alice\/b/ }));
    await switchAccount(user, "acme-org");
    expect(screen.getByRole("button", { name: "Add 2 repositories" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Update access" }));
    let resolveNext: ((value: ReturnType<typeof page>) => void) | null = null;
    mocks.listRepositories.mockImplementation(async (_ws: string, installationId: string) => {
      if (installationId !== "org-row") {
        return { ...page([repo(2, "alice/b")]), repository_selection: "all" };
      }
      return new Promise<ReturnType<typeof page>>((resolve) => {
        resolveNext = resolve;
      });
    });

    window.dispatchEvent(new Event("focus"));
    await waitFor(() => expect(mocks.listRepositories).toHaveBeenCalledTimes(3));
    expect(screen.getByRole("button", { name: "Add 2 repositories" })).toBeDisabled();

    resolveNext!(page([repo(3, "acme-org/new")]));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Add 1 repository" })).toBeEnabled(),
    );
    await user.click(screen.getByRole("button", { name: "Add 1 repository" }));
    await waitFor(() =>
      expect(mocks.updateWorkspace).toHaveBeenCalledWith("workspace-1", {
        repos: [{ url: "https://github.com/alice/b.git" }],
      }),
    );
    expect(screen.queryByRole("dialog")).toBeNull();
  }, 15_000);

  it("prunes a ticked repository from a later loaded page once every page refreshes", async () => {
    const orgPages: number[] = [];
    let refreshed = false;
    mocks.listRepositories.mockImplementation(
      async (_ws: string, installationId: string, params: { page: number }) => {
        if (installationId !== "org-row") {
          return { ...page([repo(2, "alice/b")]), repository_selection: "all" };
        }
        orgPages.push(params.page);
        if (params.page === 1) {
          return page([repo(1, "acme-org/a")], 2);
        }
        return refreshed ? page([repo(5, "acme-org/new")]) : page([repo(4, "acme-org/b")]);
      },
    );
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/a/ }));
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/b/ }));
    expect(screen.getByRole("button", { name: "Add 2 repositories" })).toBeEnabled();

    await user.click(screen.getByRole("button", { name: "Update access" }));
    refreshed = true;
    window.dispatchEvent(new Event("focus"));

    await waitFor(() => expect(orgPages).toEqual([1, 2, 1, 2]));
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Add 1 repository" })).toBeEnabled(),
    );
    expect(screen.getByRole("checkbox", { name: /acme-org\/a/ })).toBeChecked();
    await user.click(screen.getByRole("button", { name: "Add 1 repository" }));
    await waitFor(() =>
      expect(mocks.updateWorkspace).toHaveBeenCalledWith("workspace-1", {
        repos: [{ url: "https://github.com/acme-org/a.git" }],
      }),
    );
  }, 15_000);

  it("keeps a ticked repository when a refresh only loads page one and more pages remain", async () => {
    mocks.listRepositories.mockImplementation(async (_ws: string, installationId: string) => {
      if (installationId !== "org-row") return page([repo(2, "alice/b")]);
      if (mocks.listRepositories.mock.calls.filter((call) => call[1] === "org-row").length <= 1) {
        return page([repo(1, "acme-org/a")], 2);
      }
      return page([repo(3, "acme-org/new")], 2);
    });
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/a/ }));
    await user.click(screen.getByRole("button", { name: "Update access" }));
    window.dispatchEvent(new Event("focus"));

    expect(await screen.findByText("acme-org/new")).toBeInTheDocument();
    await waitFor(() =>
      expect(screen.getByRole("button", { name: "Add 1 repository" })).toBeEnabled(),
    );
    expect(screen.getByRole("checkbox", { name: /acme-org\/new/ })).not.toBeChecked();
    await user.click(screen.getByRole("button", { name: "Add 1 repository" }));
    await waitFor(() =>
      expect(mocks.updateWorkspace).toHaveBeenCalledWith("workspace-1", {
        repos: [{ url: "https://github.com/acme-org/a.git" }],
      }),
    );
  }, 15_000);
});
