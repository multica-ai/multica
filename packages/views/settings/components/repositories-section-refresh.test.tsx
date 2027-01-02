import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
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

describe("RepositoriesSection after updating access on GitHub", () => {
  it("closes the picker and loads the current list every time it opens", async () => {
    let version = 0;
    mocks.listRepositories.mockImplementation(async () =>
      page([repo(version + 1, `acme-org/v${version}`)]),
    );
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    expect(await screen.findByText("acme-org/v0")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Update access" }));
    expect(mocks.openExternal).toHaveBeenCalledWith(
      "https://github.com/organizations/acme-org/settings/installations/4242",
    );
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // Looking at the picker before saving on GitHub must not pin the old list.
    for (version = 1; version <= 2; version += 1) {
      await openGitHubPicker(user);
      expect(await screen.findByText(`acme-org/v${version}`)).toBeInTheDocument();
      expect(screen.queryByText(`acme-org/v${version - 1}`)).toBeNull();
      await user.click(screen.getByRole("button", { name: "Cancel" }));
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    }
  }, 15_000);

  it("asks before clearing ticks, so a repository that lost access is not imported", async () => {
    // More pages stay unloaded, so the picker cannot tell a removed repository
    // from one that moved to a later page.
    mocks.listRepositories.mockResolvedValue(page([repo(1, "acme-org/a")], 2));
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/a/ }));
    await user.click(screen.getByRole("button", { name: "Update access" }));
    let confirm = await screen.findByRole("alertdialog");
    expect(mocks.openExternal).not.toHaveBeenCalled();
    await user.click(within(confirm).getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    expect(screen.getByRole("checkbox", { name: /acme-org\/a/ })).toBeChecked();

    await user.click(screen.getByRole("button", { name: "Update access" }));
    confirm = await screen.findByRole("alertdialog");
    await user.click(within(confirm).getByRole("button", { name: "Update access" }));
    expect(mocks.openExternal).toHaveBeenCalledOnce();
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    mocks.listRepositories.mockResolvedValue(page([repo(3, "acme-org/new")], 2));
    await openGitHubPicker(user);
    await user.click(await screen.findByRole("checkbox", { name: /acme-org\/new/ }));
    await user.click(screen.getByRole("button", { name: "Add 1 repository" }));
    await waitFor(() =>
      expect(mocks.updateWorkspace).toHaveBeenCalledWith("workspace-1", {
        repos: [{ url: "https://github.com/acme-org/new.git" }],
      }),
    );
  }, 15_000);

  it("does not reuse a request that was still running when the picker closed", async () => {
    let resolveOld: (value: ReturnType<typeof page>) => void = () => {};
    mocks.listRepositories.mockImplementationOnce(
      () => new Promise((resolve) => {
        resolveOld = resolve;
      }),
    );
    mocks.listRepositories.mockResolvedValue(page([repo(2, "acme-org/current")]));
    const user = userEvent.setup();
    render(<RepositoriesSection connection={connection} />, { wrapper: Wrapper });

    await openGitHubPicker(user);
    await waitFor(() => expect(mocks.listRepositories).toHaveBeenCalledOnce());
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await openGitHubPicker(user);
    expect(await screen.findByText("acme-org/current")).toBeInTheDocument();
    resolveOld(page([repo(1, "acme-org/old")]));
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.getByText("acme-org/current")).toBeInTheDocument();
    expect(screen.queryByText("acme-org/old")).toBeNull();
  }, 15_000);
});
