import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { SupportedLocale } from "@multica/core/i18n";
import { I18nProvider } from "@multica/core/i18n/react";
import { agentRuntimeConfigKeys } from "@multica/core/agents";
import { workspaceKeys } from "@multica/core/workspace/queries";
import type {
  AgentRuntime,
  MemberWithUser,
  UserRuntimePreference,
} from "@multica/core/types";
import { getTestResources } from "../../test/i18n";
import { RuntimePreferenceSection } from "./runtime-preference-section";

const { WS, USER_ID } = vi.hoisted(() => ({
  WS: "ws-1",
  USER_ID: "user-1",
}));

const apiMocks = vi.hoisted(() => ({
  getUserRuntimePreference: vi.fn(),
  updateUserRuntimePreference: vi.fn(),
  resetUserRuntimePreference: vi.fn(),
  listRuntimes: vi.fn(),
  listMembers: vi.fn(),
  initiateListModels: vi.fn(),
}));

const toastMocks = vi.hoisted(() => ({
  success: vi.fn(),
  warning: vi.fn(),
  error: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: apiMocks,
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: WS, name: "Acme", slug: "acme" }),
    useWorkspaceSlug: () => "acme",
  };
});

vi.mock("@multica/core/auth", () => {
  const state = { user: { id: USER_ID, name: "Alice" } };
  return {
    useAuthStore: Object.assign(
      (selector?: (s: typeof state) => unknown) =>
        selector ? selector(state) : state,
      { getState: () => state },
    ),
  };
});

vi.mock("sonner", () => ({
  toast: toastMocks,
}));

const BASE_PREF: UserRuntimePreference = {
  runtime_id: "rt-codex",
  model: "",
  thinking_level: "",
  service_tier: "",
  max_concurrent_tasks: 0,
  prioritize_over_recommended: false,
  persisted: false,
  editable: true,
  resolution_status: "ready",
};

const CODEX_RUNTIME: AgentRuntime = {
  id: "rt-codex",
  workspace_id: WS,
  daemon_id: "daemon-1",
  name: "Codex Local",
  runtime_mode: "local",
  provider: "codex",
  launch_header: "codex",
  status: "online",
  owner_id: USER_ID,
  visibility: "public",
  device_info: "MacBook Pro",
  metadata: {},
  last_seen_at: "2026-12-16T00:00:00Z",
  created_at: "2026-12-16T00:00:00Z",
  updated_at: "2026-12-16T00:00:00Z",
};

const CURSOR_RUNTIME: AgentRuntime = {
  ...CODEX_RUNTIME,
  id: "rt-cursor",
  name: "Cursor Local",
  provider: "cursor",
  launch_header: "cursor",
};

const OTHER_USER_PUBLIC_RUNTIME: AgentRuntime = {
  ...CODEX_RUNTIME,
  id: "rt-other",
  name: "Bob Local",
  owner_id: "user-other",
  visibility: "public",
};

const MEMBER: MemberWithUser = {
  id: "mem-1",
  workspace_id: WS,
  user_id: USER_ID,
  role: "owner",
  created_at: "2026-12-16T00:00:00Z",
  name: "Alice",
  email: "alice@example.com",
  avatar_url: null,
};

function renderSection(locale: SupportedLocale = "en") {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  queryClient.setQueryData(
    agentRuntimeConfigKeys.current(WS, "agent-1", USER_ID),
    {},
  );
  const invalidateSpy = vi.spyOn(queryClient, "invalidateQueries");
  const resources = getTestResources(locale);
  function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        <I18nProvider locale={locale} resources={resources}>
          {children}
        </I18nProvider>
      </QueryClientProvider>
    );
  }
  const view = render(<RuntimePreferenceSection />, { wrapper: Wrapper });
  return { ...view, queryClient, invalidateSpy };
}

describe("RuntimePreferenceSection", () => {
  beforeEach(() => {
    vi.clearAllMocks();

    apiMocks.getUserRuntimePreference.mockResolvedValue(BASE_PREF);
    apiMocks.listRuntimes.mockResolvedValue([
      CODEX_RUNTIME,
      CURSOR_RUNTIME,
      OTHER_USER_PUBLIC_RUNTIME,
    ]);
    apiMocks.listMembers.mockResolvedValue([MEMBER]);
    apiMocks.initiateListModels.mockResolvedValue({
      id: "req-1",
      runtime_id: "rt-codex",
      status: "completed",
      supported: true,
      models: [
        {
          id: "gpt-5.4",
          label: "GPT 5.4",
          default: true,
          thinking: {
            supported_levels: [{ value: "high", label: "High" }],
            default_level: "high",
          },
          service_tiers: [{ id: "priority", label: "Fast" }],
        },
      ],
      unavailable_models: [],
    });
  });

  afterEach(() => {
    cleanup();
  });

  it("renders default unpersisted state with concurrency 6 and no Reset button", async () => {
    renderSection("en");

    expect(screen.getByText("Preferred runtime")).toBeInTheDocument();
    expect(
      screen.getByText("Default runtime settings for smart-runtime and new agents."),
    ).toBeInTheDocument();
    const concurrency = (await screen.findByLabelText(
      "Concurrency",
    )) as HTMLInputElement;
    expect(concurrency.value).toBe("6");
    expect(screen.getByText("Defaults to 6.")).toBeInTheDocument();
    expect(
      screen.getByText("Prefer this over an agent's recommended runtime."),
    ).toBeInTheDocument();
    const toggle = screen.getByRole("switch", {
      name: "Prioritize over recommended",
    });
    expect(toggle).not.toBeChecked();
    expect(toggle).toBeEnabled();
    expect(
      screen.queryByRole("button", { name: "Reset" }),
    ).not.toBeInTheDocument();
  });

  it("renders concise Chinese copy for preferred runtime descriptions", async () => {
    renderSection("zh-Hans");

    expect(await screen.findByText("偏好运行时")).toBeInTheDocument();
    expect(
      screen.getByText("智能运行时与新建智能体的默认配置。"),
    ).toBeInTheDocument();
    expect(await screen.findByText("默认 6。")).toBeInTheDocument();
    expect(
      screen.getByText("优先使用此处配置，而非智能体推荐配置。"),
    ).toBeInTheDocument();
  });

  it("disables editing and localizes resolution banner when user has no available runtime in English UI", async () => {
    apiMocks.listRuntimes.mockResolvedValue([OTHER_USER_PUBLIC_RUNTIME]);
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      runtime_id: null,
      editable: false,
      resolution_status: "no_user_runtime",
      resolution_message: "Add a runtime first",
    });

    renderSection("en");

    const statuses = await screen.findAllByRole("status");
    expect(
      statuses.some((el) =>
        el.textContent?.includes("Please add a runtime first"),
      ),
    ).toBe(true);
    expect(screen.getByLabelText("Concurrency")).toBeDisabled();
    expect(
      screen.getByRole("switch", { name: "Prioritize over recommended" }),
    ).toHaveAttribute("aria-disabled", "true");
  });

  it("localizes runtime_offline banner across English and zh-Hans", async () => {
    apiMocks.listRuntimes.mockResolvedValue([
      { ...CODEX_RUNTIME, status: "offline" },
    ]);
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      resolution_status: "runtime_offline",
      resolution_message: "Runtime offline",
    });

    renderSection("en");
    const enStatuses = await screen.findAllByRole("status");
    expect(
      enStatuses.some((el) => el.textContent?.includes("Runtime offline")),
    ).toBe(true);

    cleanup();
    renderSection("zh-Hans");
    const zhStatuses = await screen.findAllByRole("status");
    expect(
      zhStatuses.some((el) => el.textContent?.includes("运行时离线")),
    ).toBe(true);
  });

  it("updates concurrency, priority toggle, and invalidates agent queries", async () => {
    const user = userEvent.setup();
    apiMocks.updateUserRuntimePreference
      .mockResolvedValueOnce({
        ...BASE_PREF,
        max_concurrent_tasks: 4,
        persisted: true,
      })
      .mockResolvedValueOnce({
        ...BASE_PREF,
        max_concurrent_tasks: 4,
        prioritize_over_recommended: true,
        persisted: true,
      });

    const { invalidateSpy } = renderSection("en");
    const concurrency = await screen.findByLabelText("Concurrency");

    fireEvent.change(concurrency, { target: { value: "4" } });
    fireEvent.keyDown(concurrency, { key: "Enter" });

    await waitFor(() => {
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenCalledWith({
        max_concurrent_tasks: 4,
      });
    });

    await user.click(
      screen.getByRole("switch", { name: "Prioritize over recommended" }),
    );
    await waitFor(() => {
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenCalledWith({
        prioritize_over_recommended: true,
      });
    });

    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: workspaceKeys.agents(WS),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["agents"],
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: workspaceKeys.squads(WS),
    });
    expect(invalidateSpy).toHaveBeenCalledWith({
      queryKey: ["workspaces", WS, "agent-runtime-config"],
    });
    expect(toastMocks.success).toHaveBeenCalledWith("Preferred runtime updated");
  });

  it("resets persisted preference back to defaults and retries 409 stale model on toggle", async () => {
    const user = userEvent.setup();
    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      model: "stale-model",
      max_concurrent_tasks: 3,
      persisted: true,
    });

    const conflictErr = Object.assign(new Error("conflict"), {
      status: 409,
      body: {
        code: "model_unavailable",
        resolution_message: 'Model "stale-model" is unavailable',
      },
    });
    apiMocks.updateUserRuntimePreference
      .mockRejectedValueOnce(conflictErr)
      .mockResolvedValueOnce({
        ...BASE_PREF,
        model: "",
        max_concurrent_tasks: 3,
        prioritize_over_recommended: true,
        persisted: true,
      });
    apiMocks.resetUserRuntimePreference.mockResolvedValue(BASE_PREF);

    renderSection("en");

    const toggle = await screen.findByRole("switch", {
      name: "Prioritize over recommended",
    });
    await user.click(toggle);

    await waitFor(() => {
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenNthCalledWith(1, {
        prioritize_over_recommended: true,
      });
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenNthCalledWith(2, {
        prioritize_over_recommended: true,
        model: "",
        thinking_level: "",
        service_tier: "",
      });
    });
    expect(toastMocks.warning).toHaveBeenCalledWith(
      expect.stringContaining("stale-model"),
    );

    const resetBtn = await screen.findByRole("button", { name: "Reset" });
    await user.click(resetBtn);

    await waitFor(() => {
      expect(apiMocks.resetUserRuntimePreference).toHaveBeenCalledTimes(1);
    });
    expect(toastMocks.success).toHaveBeenCalledWith(
      "Preferred runtime reset to defaults",
    );
    expect((screen.getByLabelText("Concurrency") as HTMLInputElement).value).toBe(
      "6",
    );
  });

  it("serializes back-to-back concurrency blur and priority toggle mutations", async () => {
    let resolveFirst!: (val: UserRuntimePreference) => void;
    const firstCall = new Promise<UserRuntimePreference>((resolve) => {
      resolveFirst = resolve;
    });

    apiMocks.getUserRuntimePreference.mockResolvedValue({
      ...BASE_PREF,
      max_concurrent_tasks: 2,
      prioritize_over_recommended: false,
      persisted: true,
    });
    apiMocks.updateUserRuntimePreference
      .mockImplementationOnce(() => firstCall)
      .mockResolvedValueOnce({
        ...BASE_PREF,
        max_concurrent_tasks: 7,
        prioritize_over_recommended: true,
        persisted: true,
      });

    renderSection("en");
    const concurrency = (await screen.findByLabelText(
      "Concurrency",
    )) as HTMLInputElement;
    const toggle = screen.getByRole("switch", {
      name: "Prioritize over recommended",
    });

    // Simulate user editing concurrency and immediately clicking the priority toggle
    // in the same event tick before the first PUT finishes.
    fireEvent.change(concurrency, { target: { value: "7" } });
    fireEvent.blur(concurrency);
    fireEvent.click(toggle);

    await waitFor(() => {
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenCalledTimes(1);
    });
    expect(apiMocks.updateUserRuntimePreference).toHaveBeenNthCalledWith(1, {
      max_concurrent_tasks: 7,
    });

    resolveFirst({
      ...BASE_PREF,
      max_concurrent_tasks: 7,
      prioritize_over_recommended: false,
      persisted: true,
    });

    await waitFor(() => {
      expect(apiMocks.updateUserRuntimePreference).toHaveBeenCalledTimes(2);
    });
    expect(apiMocks.updateUserRuntimePreference).toHaveBeenNthCalledWith(2, {
      prioritize_over_recommended: true,
    });
    await waitFor(() => {
      expect(
        screen.getByRole("switch", { name: "Prioritize over recommended" }),
      ).toBeChecked();
    });
    expect((screen.getByLabelText("Concurrency") as HTMLInputElement).value).toBe(
      "7",
    );
  });
});
