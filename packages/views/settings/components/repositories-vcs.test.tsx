import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { I18nProvider } from "@multica/core/i18n/react";
import { api } from "@multica/core/api";
import { ApiError } from "@multica/core/api/errors";
import { vcsKeys } from "@multica/core/vcs";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";
import { RepositoriesSection } from "./repositories-section";

const existing = { url: "git@git.example.org:team/api.git", description: "Keep this" };
const workspace = { id: "ws", repos: [existing] };
const forge = {
  id: "forge", workspace_id: "ws", provider: "forgejo" as const, instance_url: "https://git.example.org",
  account_login: "alex", webhook_url: "", webhook_path: "", created_at: "", repository_browse_configured: true,
};
const connections = { configured: true, can_manage: true, connections: [forge] };

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/permissions", () => ({ useCurrentMember: () => ({ role: "admin" }) }));
vi.mock("@multica/core/paths", () => ({ useCurrentWorkspace: () => workspace }));
vi.mock("@multica/core/api", () => ({
  api: {
    listGitHubInstallations: vi.fn().mockResolvedValue({ installations: [], can_manage: false }),
    listGitHubInstallationRepositories: vi.fn(),
    listVCSConnections: vi.fn(),
    listVCSConnectionRepositories: vi.fn(),
    updateWorkspace: vi.fn().mockResolvedValue({ id: "ws" }),
  },
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({ searchParams: new URLSearchParams("tab=code") }),
}));

type ConnectionOverrides = Partial<{
  connecting: boolean;
  connect: () => Promise<boolean>;
  connectExisting: () => Promise<boolean>;
  connectNewInstall: () => Promise<boolean>;
  connectedInstallationID: string;
  reset: () => void;
}>;

function setup(
  vcsAvailable = true,
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
  overrides: ConnectionOverrides = {},
) {
  const user = userEvent.setup();
  const connection = {
    connecting: false,
    connect: vi.fn(async () => true),
    connectExisting: vi.fn(async () => true),
    connectNewInstall: vi.fn(async () => true),
    connectedInstallationID: "",
    reset: vi.fn(),
    ...overrides,
  };
  render(
    <QueryClientProvider client={client}>
      <I18nProvider locale="en" resources={{ en: { common: enCommon, settings: enSettings } }}>
        <RepositoriesSection connection={connection} vcsAvailable={vcsAvailable} />
      </I18nProvider>
    </QueryClientProvider>,
  );
  return user;
}

const repo = (id: number, name: string) => ({
  id, full_name: name, clone_url: "https://git.example.org/" + name + ".git",
  archived: false, private: true, description: null,
});

beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.listVCSConnectionRepositories).mockReset();
  vi.mocked(api.listVCSConnections).mockResolvedValue(connections);
});

async function openForgePicker() {
  const user = setup();
  await user.click(screen.getByRole("button", { name: /Add repository/ }));
  await user.click(await screen.findByRole("menuitem", { name: /git\.example\.org/ }));
  return user;
}

describe("workspace repository discovery", () => {
  it("distinguishes skipped repositories from an empty page and totals mismatches across pages", async () => {
    vi.mocked(api.listVCSConnectionRepositories)
      .mockResolvedValueOnce({ repositories: [], next_page: 2, url_mismatch_count: 1 })
      .mockResolvedValueOnce({ repositories: [repo(2, "team/web")], next_page: null, url_mismatch_count: 2 });
    const user = await openForgePicker();
    const notice = await screen.findByRole("status");
    expect(notice).toHaveTextContent("Skipped 1 repository");
    expect(notice).toHaveTextContent(/Check the instance URL.*by URL/);
    expect(screen.queryByText(enSettings.repositories.vcs_empty)).toBeNull();
    await user.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("checkbox", { name: /team\/web/ })).toBeEnabled();
    expect(screen.getByRole("status")).toHaveTextContent("Skipped 3 repositories");
    await user.type(screen.getByRole("textbox"), "missing");
    expect(screen.getByText(enSettings.repositories.github_no_search_results)).toBeInTheDocument();
  });

  it("shows the empty state when the provider returned no repositories", async () => {
    vi.mocked(api.listVCSConnectionRepositories)
      .mockResolvedValueOnce({ repositories: [], next_page: null, url_mismatch_count: 0 });
    await openForgePicker();
    expect(await screen.findByText(enSettings.repositories.vcs_empty)).toBeInTheDocument();
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("names the scopes when the connection token cannot list repositories", async () => {
    const denied = new ApiError("Denied", 502, "Bad Gateway", { code: "vcs_repository_access_denied" });
    vi.mocked(api.listVCSConnectionRepositories)
      .mockRejectedValueOnce(denied)
      .mockResolvedValueOnce({ repositories: [repo(1, "team/web")], next_page: 2, url_mismatch_count: 0 })
      .mockRejectedValueOnce(denied);
    const user = await openForgePicker();
    expect(await screen.findByText(/read:user.*read:repository/)).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Try again" }));
    await user.click(await screen.findByRole("button", { name: "Load more" }));
    expect(await screen.findByText(/read:user.*read:repository/)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: /team\/web/ })).toBeInTheDocument();
  });

  it("uses the latest name and drops an archived selection when IDs repeat on a later page", async () => {
    vi.mocked(api.listVCSConnectionRepositories)
      .mockResolvedValueOnce({ repositories: [repo(1, "team/web"), repo(2, "team/docs")], next_page: 2, url_mismatch_count: 0 })
      .mockResolvedValueOnce({
        repositories: [repo(1, "team/site"), { ...repo(2, "team/docs"), archived: true }],
        next_page: null, url_mismatch_count: 0,
      });
    const user = await openForgePicker();
    await user.click(await screen.findByRole("checkbox", { name: /team\/web/ }));
    await user.click(screen.getByRole("checkbox", { name: /team\/docs/ }));
    await user.click(screen.getByRole("button", { name: "Load more" }));
    expect(await screen.findByRole("checkbox", { name: /team\/site/ })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: /team\/docs/ })).not.toBeChecked();
    await user.click(screen.getByRole("button", { name: "Add 1 repository" }));
    await waitFor(() => expect(api.updateWorkspace).toHaveBeenCalledWith("ws", {
      repos: [existing, { url: "https://git.example.org/team/site.git" }],
    }));
  });

  it("loads only on demand, keeps selections across pages and saves once", async () => {
    const list = vi.mocked(api.listVCSConnectionRepositories);
    list.mockResolvedValueOnce({
      repositories: [repo(1, "team/api"), { ...repo(2, "team/old"), archived: true }, repo(3, "team/ui")],
      next_page: 2, url_mismatch_count: 0,
    }).mockResolvedValueOnce({
      repositories: [{ ...repo(4, "team/docs"), description: " Docs " }], next_page: null, url_mismatch_count: 0,
    });
    const user = setup();
    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    const item = await screen.findByRole("menuitem", { name: /Forgejo.*git\.example\.org/ });
    expect(list).not.toHaveBeenCalled();
    await user.click(item);
    expect(await screen.findByRole("checkbox", { name: /team\/api/ })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: /team\/old/ })).toHaveAttribute("aria-disabled", "true");
    expect(list).toHaveBeenCalledWith("ws", "forge", 1, expect.anything());
    await user.click(screen.getByRole("checkbox", { name: /team\/ui/ }));
    await user.click(screen.getByRole("button", { name: "Load more" }));
    await user.click(await screen.findByRole("checkbox", { name: /team\/docs/ }));
    expect(list).toHaveBeenLastCalledWith("ws", "forge", 2, expect.anything());
    await user.type(screen.getByRole("textbox"), "docs");
    expect(screen.queryByRole("checkbox", { name: /team\/ui/ })).toBeNull();
    expect(api.updateWorkspace).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Add 2 repositories" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(api.updateWorkspace).toHaveBeenCalledOnce();
    expect(api.updateWorkspace).toHaveBeenCalledWith("ws", {
      repos: [existing, { url: "https://git.example.org/team/ui.git" },
        { url: "https://git.example.org/team/docs.git", description: "Docs" }],
    });
  });

  it("keeps selected rows when the next page fails and retries that page", async () => {
    const list = vi.mocked(api.listVCSConnectionRepositories);
    list.mockResolvedValueOnce({ repositories: [repo(1, "team/web")], next_page: 2, url_mismatch_count: 0 })
      .mockRejectedValueOnce(new Error("temporarily offline"))
      .mockResolvedValueOnce({ repositories: [repo(1, "team/web"), repo(2, "team/mobile")], next_page: null, url_mismatch_count: 0 });
    const user = await openForgePicker();
    await user.click(await screen.findByRole("checkbox", { name: /team\/web/ }));
    await user.click(screen.getByRole("button", { name: "Load more" }));
    const retry = await screen.findByRole("button", { name: "Try again" });
    expect(screen.getByRole("checkbox", { name: /team\/web/ })).toBeChecked();
    expect(screen.queryByText(/read:repository/)).toBeNull();
    await user.click(retry);
    expect(await screen.findByRole("checkbox", { name: /team\/mobile/ })).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: /team\/web/ })).toBeChecked();
    expect(list.mock.calls.map((call) => call[2])).toEqual([1, 2, 2]);
  });

  it("discards private results and selections when switching between hosts with overlapping IDs", async () => {
    const other = { ...forge, id: "other", provider: "gitea" as const, instance_url: "https://code.example.org" };
    vi.mocked(api.listVCSConnections).mockResolvedValue({ ...connections, connections: [forge, other] });
    vi.mocked(api.listVCSConnectionRepositories)
      .mockResolvedValueOnce({ repositories: [repo(1, "team/web")], next_page: null, url_mismatch_count: 0 })
      .mockResolvedValueOnce({ repositories: [repo(1, "team/mobile")], next_page: null, url_mismatch_count: 0 });
    const client = new QueryClient();
    const user = setup(true, client);
    const add = screen.getByRole("button", { name: /Add repository/ });
    await user.click(add);
    await user.click(await screen.findByRole("menuitem", { name: /git\.example\.org/ }));
    await user.click(await screen.findByRole("checkbox", { name: /team\/web/ }));
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(client.getQueryData(vcsKeys.repositories("ws", "forge"))).toBeUndefined());
    await user.click(add);
    await user.click(await screen.findByRole("menuitem", { name: /Gitea.*code\.example\.org/ }));
    expect(await screen.findByRole("checkbox", { name: /team\/mobile/ })).not.toBeChecked();
    expect(screen.queryByText("team/web")).toBeNull();
    expect(api.updateWorkspace).not.toHaveBeenCalled();
  });

  it("does not close a different picker when a delayed connect request finishes", async () => {
    vi.mocked(api.listGitHubInstallations).mockResolvedValueOnce({
      installations: [{
        id: "gh-row", workspace_id: "ws", installation_id: 42, account_login: "octocat",
        account_type: "Organization", account_avatar_url: null, created_at: "2026-01-01T00:00:00Z",
      }],
      configured: true, repository_browse_configured: true, can_manage: true,
    } as never);
    vi.mocked(api.listGitHubInstallationRepositories).mockResolvedValue({
      repository_selection: "selected",
      repositories: [{
        id: 10, full_name: "octocat/hello", html_url: "https://github.com/octocat/hello",
        clone_url: "https://github.com/octocat/hello.git", description: null,
        private: true, archived: false, default_branch: "main",
      }],
      total_count: 1,
      next_page: null,
    });
    vi.mocked(api.listVCSConnectionRepositories).mockResolvedValueOnce({
      repositories: [repo(1, "team/mobile")], next_page: null, url_mismatch_count: 0,
    });
    let resolveConnect: (value: boolean) => void = () => {};
    const connectExisting = vi.fn(() => new Promise<boolean>((resolve) => {
      resolveConnect = resolve;
    }));
    const user = setup(true, new QueryClient({ defaultOptions: { queries: { retry: false } } }), { connectExisting });

    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /Choose from GitHub/ }));
    await user.click(await screen.findByRole("button", { name: "Connect existing installation" }));
    expect(connectExisting).toHaveBeenCalledOnce();
    await user.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    await user.click(await screen.findByRole("menuitem", { name: /git\.example\.org/ }));
    const checkbox = await screen.findByRole("checkbox", { name: /team\/mobile/ });
    await user.click(checkbox);
    expect(checkbox).toBeChecked();

    resolveConnect(true);
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: /team\/mobile/ })).toBeChecked();
    expect(api.updateWorkspace).not.toHaveBeenCalled();
  });

  it("does not request connections when the deployment has disabled VCS", async () => {
    const user = setup(false);
    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    expect(await screen.findByRole("menuitem", { name: /Enter a URL/ })).toBeInTheDocument();
    expect(api.listVCSConnections).not.toHaveBeenCalled();
    expect(api.listVCSConnectionRepositories).not.toHaveBeenCalled();
  });

  it.each([
    { ...connections, can_manage: false },
    { ...connections, configured: false },
    { ...connections, connections: [{ ...forge, repository_browse_configured: undefined }] },
  ])("hides discovery when the connection cannot be browsed", async (data) => {
    vi.mocked(api.listVCSConnections).mockResolvedValue(data);
    const user = setup();
    await user.click(screen.getByRole("button", { name: /Add repository/ }));
    expect(await screen.findByRole("menuitem", { name: /Enter a URL/ })).toBeInTheDocument();
    expect(screen.queryByRole("menuitem", { name: /git\.example\.org/ })).toBeNull();
    expect(api.listVCSConnectionRepositories).not.toHaveBeenCalled();
  });
});
