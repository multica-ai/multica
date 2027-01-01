import { vi, it, expect, beforeEach, afterEach } from "vitest";
import {
  render,
  screen,
  fireEvent,
  waitFor,
  cleanup,
} from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enRuntimes from "../../locales/en/runtimes.json";
import { QoderConfiguration } from "./qoder-configuration";
import { AgentsApiConfiguration } from "./agents-api-configuration";
import { AgentsApiConnectionCard } from "./agents-api-connection-cards";
import type { AgentsApiConnection } from "@multica/core/runtimes/agents-api";
import type { ManagedCloudProvider } from "@multica/core/runtimes/managed-cloud";

const mocks = vi.hoisted(() => ({
  getQoderConnection: vi.fn(),
  getAgentsApiConnection: vi.fn(),
  listMembers: vi.fn(),
  listQoderEnvironments: vi.fn(),
  listAgentsApiEnvironments: vi.fn(),
  checkQoderConnection: vi.fn(),
  checkAgentsApiConnection: vi.fn(),
  saveQoderConnection: vi.fn(),
  saveAgentsApiConnection: vi.fn(),
}));
vi.mock("@multica/core/api", () => ({ api: mocks }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-test" }));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "owner" } };
  return {
    useAuthStore: Object.assign(
      (selector: (s: typeof state) => unknown) => selector(state),
      { getState: () => state },
    ),
  };
});
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }));

beforeEach(() => {
  mocks.getQoderConnection.mockResolvedValue({
    available: true,
    configured: true,
    name: "QCA",
    baseUrl: "https://api.qoder.com/api/v1/cloud",
    environmentId: "",
    hasToken: true,
    repositories: [],
    enabled: true,
    status: "online",
    lastError: "",
    maxConcurrency: 3,
    runTimeoutMinutes: 60,
    activeRuns: 0,
    queuedRuns: 0,
  });
  mocks.listMembers.mockResolvedValue([{ user_id: "owner", role: "owner" }]);
  mocks.checkQoderConnection.mockResolvedValue(undefined);
});
afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});
function mount(onConnected?: () => void, provider: ManagedCloudProvider = "qoder_cloud") {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const Configuration = provider === "agents_api" ? AgentsApiConfiguration : QoderConfiguration;
  render(
    <I18nProvider locale="en" resources={{ en: { runtimes: enRuntimes } }}>
      <QueryClientProvider client={client}>
        <Configuration onConnected={onConnected} />
      </QueryClientProvider>
    </I18nProvider>,
  );
  return client;
}
it("explains missing server encryption setup without offering credential submission", async () => {
  mocks.getQoderConnection.mockResolvedValue({ available: false, configured: false });
  const client = mount();
  expect(
    await screen.findByText("Qoder Cloud Agents isn't enabled on this server yet. A server administrator needs to configure credential encryption (MULTICA_VCS_SECRET_KEY)."),
  ).toBeInTheDocument();
  expect(screen.queryByPlaceholderText("pt-…")).not.toBeInTheDocument();
  expect(mocks.saveQoderConnection).not.toHaveBeenCalled();
  client.clear();
});
it("points an existing connection to its runtime page", async () => {
  const client = mount();
  expect(
    await screen.findByText("Qoder connected. It will be ready in a few seconds."),
  ).toBeInTheDocument();
  expect(screen.queryByRole("button", { name: "Connect" })).not.toBeInTheDocument();
  expect(mocks.listQoderEnvironments).not.toHaveBeenCalled();
  client.clear();
});
it("connects a first-time workspace with the short form", async () => {
  mocks.getQoderConnection.mockResolvedValue({
    ...(await mocks.getQoderConnection()),
    configured: false,
    hasToken: false,
    enabled: false,
    status: "offline",
  });
  mocks.listQoderEnvironments.mockResolvedValue([]);
  const client = mount();
  expect(await screen.findByRole("button", { name: "Connect" })).toBeDisabled();
  expect(screen.queryByRole("button", { name: "Test connection" })).not.toBeInTheDocument();
  client.clear();
});
it("reports a first-time connection so the caller can close", async () => {
  mocks.getQoderConnection.mockResolvedValue({
    ...(await mocks.getQoderConnection()),
    configured: false,
    hasToken: false,
    enabled: false,
    status: "offline",
  });
  mocks.listQoderEnvironments.mockResolvedValue([
    { id: "env_one", name: "Web environment" },
  ]);
  mocks.saveQoderConnection.mockResolvedValue(undefined);
  const onConnected = vi.fn();
  const client = mount(onConnected);
  fireEvent.change(await screen.findByPlaceholderText("pt-…"), {
    target: { value: "pt-test" },
  });
  const connect = screen.getByRole("button", { name: "Connect" });
  await waitFor(() => expect(connect).toBeEnabled(), { timeout: 3000 });
  fireEvent.click(connect);
  await waitFor(() => expect(onConnected).toHaveBeenCalledTimes(1));
  expect(mocks.saveQoderConnection).toHaveBeenCalledWith(
    "ws-test",
    expect.objectContaining({ environmentId: "env_one", qoderToken: "pt-test" }),
  );
  client.clear();
});

it.each([
  { mode: "default", url: "https://context-database.aliyuncs.com/", prefix: "ctxdb" },
  { mode: "custom", url: "https://agents.example.test", prefix: "pt" },
])("loads and saves an Agents API connection using the $mode URL", async ({ mode, url, prefix }) => {
  mocks.getAgentsApiConnection.mockResolvedValue({
    available: true,
    configured: false,
    baseUrl: "",
    passTokenViaEnvironment: false,
    maxConcurrency: 3,
    runTimeoutMinutes: 60,
  });
  mocks.listAgentsApiEnvironments.mockResolvedValue([{ id: "env_one", name: "Web environment" }]);
  mocks.checkAgentsApiConnection.mockResolvedValue(undefined);
  mocks.saveAgentsApiConnection.mockResolvedValue(undefined);
  const client = mount(undefined, "agents_api");
  const apiUrl = await screen.findByLabelText("API URL");
  const tokenInput = screen.getByLabelText("ContextDB API key");
  expect(apiUrl).toHaveValue("https://context-database.aliyuncs.com/");
  expect(tokenInput).toHaveAttribute("placeholder", "ctxdb-…");
  expect(mocks.listAgentsApiEnvironments).not.toHaveBeenCalled();
  if (mode === "custom") fireEvent.change(apiUrl, { target: { value: url } });
  expect(tokenInput).toHaveAttribute("placeholder", `${prefix}-…`);
  fireEvent.change(tokenInput, { target: { value: `${prefix}-test` } });
  if (mode === "custom") {
    fireEvent.click(screen.getByRole("switch", {
      name: "Pass Multica token through session environment",
    }));
  }
  const connect = screen.getByRole("button", { name: "Connect" });
  await waitFor(() => expect(connect).toBeEnabled(), { timeout: 3000 });
  expect(screen.queryByText("GitHub authorization")).not.toBeInTheDocument();
  expect(screen.queryByText(/GitHub tokens/)).not.toBeInTheDocument();
  expect(mocks.listAgentsApiEnvironments).not.toHaveBeenCalled();
  fireEvent.click(connect);
  const input = expect.objectContaining({
    name: "ContextDB Agents API",
    baseUrl: url,
    token: `${prefix}-test`,
    passTokenViaEnvironment: mode === "custom",
  });
  await waitFor(() => expect(mocks.saveAgentsApiConnection).toHaveBeenCalledWith(
    "ws-test", input,
  ));
  expect(mocks.checkAgentsApiConnection).toHaveBeenCalledWith("ws-test", input);
  expect(mocks.saveAgentsApiConnection.mock.calls[0]![1]).not.toHaveProperty("environmentId");
  expect(mocks.saveAgentsApiConnection.mock.calls[0]![1]).not.toHaveProperty("githubTokens");
  expect(mocks.listQoderEnvironments).not.toHaveBeenCalled();
  expect(mocks.saveQoderConnection).not.toHaveBeenCalled();
  client.clear();
});

it.each([
  ["https://context-database.aliyuncs.com/v1/agents-api", "ctxdb-…"],
  ["https://agents.example.test", "pt-…"],
])("updates the token hint while editing a saved Agents API URL (%s)", (baseUrl, placeholder) => {
  const client = new QueryClient();
  const data: AgentsApiConnection = {
    available: true, configured: true, name: "ContextDB Agents API", baseUrl,
    hasToken: true, enabled: true, status: "online", lastError: "",
    passTokenViaEnvironment: false, maxConcurrency: 3, runTimeoutMinutes: 60,
    activeRuns: 0, queuedRuns: 0,
  };
  render(
    <I18nProvider locale="en" resources={{ en: { runtimes: enRuntimes } }}>
      <QueryClientProvider client={client}>
        <AgentsApiConnectionCard wsId="ws-test" data={data} canManage />
      </QueryClientProvider>
    </I18nProvider>,
  );
  fireEvent.click(screen.getByRole("button", { name: "Edit" }));
  const apiUrl = screen.getByLabelText("API URL");
  const tokenInput = screen.getByLabelText(placeholder === "ctxdb-…" ? "ContextDB API key" : "Personal access token");
  const save = screen.getByRole("button", { name: "Test and save" });
  expect(apiUrl).toHaveValue(baseUrl);
  expect(tokenInput).toHaveAttribute("placeholder", placeholder);
  expect(save).toBeEnabled();
  for (const url of [
    "",
    "http://context-database.aliyuncs.com/",
    "https://context-database.aliyuncs.com.example.test/",
    "https://context-database.aliyuncs.com@agents.example.test/",
  ]) {
    fireEvent.change(apiUrl, { target: { value: url } });
    expect(tokenInput).toHaveAccessibleName("Personal access token");
    expect(tokenInput).toHaveAttribute("placeholder", "pt-…");
    expect(save).toBeDisabled();
  }
  fireEvent.change(apiUrl, { target: { value: "https://context-database.aliyuncs.com/v1/agents-api" } });
  expect(tokenInput).toHaveAccessibleName("ContextDB API key");
  expect(tokenInput).toHaveAttribute("placeholder", "ctxdb-…");
  client.clear();
});
