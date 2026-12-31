import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mockUpdateWorkspace = vi.hoisted(() => vi.fn());
const mockInvalidateQueries = vi.hoisted(() => vi.fn());
const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());
const mockDeleteWorkspace = vi.hoisted(() => vi.fn());
const workspaceRef = vi.hoisted(() => ({
  current: {
    id: "workspace-1",
    name: "Test Workspace",
    slug: "test-workspace",
    description: "",
    context: "",
    issue_prefix: "TES",
    repos: [] as { url: string }[],
    settings: {} as Record<string, unknown>,
  },
}));
const membersRef = vi.hoisted(() => ({
  current: [
    { user_id: "user-1", role: "owner" as "owner" | "admin" | "member", name: "Ada" },
  ] as { user_id: string; role: "owner" | "admin" | "member"; name?: string }[],
}));

vi.mock("@multica/core/projects/queries", () => ({ privateProjectOverviewOptions: () => ({}) }));
vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: membersRef.current, isFetched: true }),
  useQueryClient: () => ({
    setQueryData: vi.fn(),
    getQueryData: vi.fn(() => []),
    invalidateQueries: mockInvalidateQueries,
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => workspaceRef.current,
  useHasOnboarded: () => true,
  resolvePostAuthDestination: () => "/",
}));

vi.mock("@multica/core/platform", () => ({
  setCurrentWorkspace: vi.fn(),
}));

vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"], queryFn: vi.fn() }),
  workspaceListOptions: () => ({ queryKey: ["workspaces"], queryFn: vi.fn() }),
  workspaceKeys: { list: () => ["workspaces"] },
}));

vi.mock("@multica/core/issues/queries", () => ({
  issueKeys: { all: (workspaceId: string) => ["issues", workspaceId] },
}));

vi.mock("@multica/core/workspace/mutations", () => ({
  useLeaveWorkspace: () => ({ mutateAsync: vi.fn() }),
  useDeleteWorkspace: () => ({ mutateAsync: mockDeleteWorkspace }),
}));

vi.mock("@multica/core/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/api")>();
  return {
    ApiError: actual.ApiError,
    errorCode: actual.errorCode,
    WORKSPACE_SUBSCRIPTION_ACTIVE_CODE: actual.WORKSPACE_SUBSCRIPTION_ACTIVE_CODE,
    api: {
      updateWorkspace: mockUpdateWorkspace,
      getBaseUrl: () => "http://127.0.0.1:8080",
    },
  };
});

vi.mock("@multica/core/auth", () => {
  const useAuthStore = Object.assign(
    (selector?: (state: { user: { id: string } }) => unknown) =>
      selector ? selector({ user: { id: "user-1" } }) : { user: { id: "user-1" } },
    { getState: () => ({ user: { id: "user-1" } }) },
  );
  return { useAuthStore };
});

vi.mock("../../navigation", () => ({
  useNavigation: () => ({ push: vi.fn() }),
}));

vi.mock("../../billing/storage-limit-notice", () => ({ useStorageLimitToast: () => () => false }));

vi.mock("./private-projects-section", () => ({
  PrivateProjectsSection: () => <div data-testid="private-projects" />,
}));

vi.mock("sonner", () => ({
  toast: { success: mockToastSuccess, error: mockToastError },
}));

import { ApiError } from "@multica/core/api";
import { WorkspaceTab } from "./workspace-tab";

const TEST_RESOURCES = {
  en: { common: enCommon, settings: enSettings },
};

function I18nWrapper({ children }: { children: ReactNode }) {
  return (
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      {children}
    </I18nProvider>
  );
}

describe("WorkspaceTab — automatic updates", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    workspaceRef.current = {
      id: "workspace-1",
      name: "Test Workspace",
      slug: "test-workspace",
      description: "",
      context: "",
      issue_prefix: "TES",
      repos: [],
      settings: {},
    };
    membersRef.current = [{ user_id: "user-1", role: "owner", name: "Ada" }];
    mockUpdateWorkspace.mockImplementation(
      async (_id: string, payload: Record<string, unknown>) => ({
        ...workspaceRef.current,
        ...payload,
        issue_prefix:
          (payload.issue_prefix as string | undefined) ?? workspaceRef.current.issue_prefix,
      }),
    );
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  function setupUser() {
    return userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
  }

  it("shows the prefix and slug as values, not editable fields", () => {
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    expect(screen.getByText("TES")).toBeInTheDocument();
    expect(screen.getByText("test-workspace")).toBeInTheDocument();
    expect(screen.queryByRole("textbox", { name: "Slug" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Save$/ })).toBeNull();
  });

  it("auto-saves ordinary workspace fields silently, without invalidating issue caches", async () => {
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });
    const nameInput = screen.getByDisplayValue("Test Workspace");

    await user.clear(nameInput);
    await user.type(nameInput, "Renamed Workspace");
    await user.tab();

    await waitFor(() => {
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        name: "Renamed Workspace",
      });
    });
    // The inline save state reports success; a toast would repeat it.
    expect(mockToastSuccess).not.toHaveBeenCalled();
    expect(mockInvalidateQueries).not.toHaveBeenCalled();
  });

  it("shows a context changed elsewhere and does not write the old one back", async () => {
    const user = setupUser();
    workspaceRef.current = { ...workspaceRef.current, context: "old context" };
    const { rerender } = render(<WorkspaceTab />, { wrapper: I18nWrapper });
    expect(screen.getByDisplayValue("old context")).toBeInTheDocument();

    workspaceRef.current = { ...workspaceRef.current, context: "new context" };
    rerender(<WorkspaceTab />);
    const contextInput = screen.getByDisplayValue("new context");
    await user.click(contextInput);
    await user.tab();
    await vi.advanceTimersByTimeAsync(1000);

    expect(mockUpdateWorkspace).not.toHaveBeenCalled();
  });

  it("keeps an unsaved edit when the same field changes elsewhere", async () => {
    const user = setupUser();
    const { rerender } = render(<WorkspaceTab />, { wrapper: I18nWrapper });
    const nameInput = screen.getByDisplayValue("Test Workspace");
    await user.type(nameInput, " mine");

    workspaceRef.current = { ...workspaceRef.current, name: "Theirs", context: "new context" };
    rerender(<WorkspaceTab />);
    expect(nameInput).toHaveValue("Test Workspace mine");
    await user.tab();

    await waitFor(() => {
      expect(mockUpdateWorkspace).toHaveBeenCalledExactlyOnceWith("workspace-1", {
        name: "Test Workspace mine",
      });
    });
  });

  it("follows later changes to a field again once its own edit is saved", async () => {
    const user = setupUser();
    const { rerender } = render(<WorkspaceTab />, { wrapper: I18nWrapper });
    const nameInput = screen.getByDisplayValue("Test Workspace");
    await user.type(nameInput, " mine");
    await user.tab();
    await waitFor(() => expect(mockUpdateWorkspace).toHaveBeenCalledOnce());
    workspaceRef.current = { ...workspaceRef.current, name: "Test Workspace mine" };
    rerender(<WorkspaceTab />);
    await vi.advanceTimersByTimeAsync(0);

    workspaceRef.current = { ...workspaceRef.current, name: "Theirs" };
    rerender(<WorkspaceTab />);

    expect(nameInput).toHaveValue("Theirs");
  });

  it("changes the prefix only from its own dialog, after previewing the result", async () => {
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    await user.click(screen.getByRole("button", { name: "Change prefix..." }));
    const dialog = await screen.findByRole("dialog", { name: "Change issue prefix" });
    const input = within(dialog).getByRole("textbox", { name: "New prefix" });

    await user.clear(input);
    await user.type(input, "ab-12!cd");
    expect(input).toHaveValue("AB12CD");
    expect(within(dialog).getByText("TES-123")).toBeInTheDocument();
    expect(within(dialog).getByText("AB12CD-123")).toBeInTheDocument();
    expect(mockUpdateWorkspace).not.toHaveBeenCalled();

    await user.click(within(dialog).getByRole("button", { name: "Change to AB12CD" }));

    await waitFor(() => {
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        issue_prefix: "AB12CD",
      });
    });
    expect(mockInvalidateQueries).toHaveBeenCalledWith({
      queryKey: ["issues", "workspace-1"],
    });
    await waitFor(() => {
      expect(screen.queryByRole("dialog", { name: "Change issue prefix" })).toBeNull();
    });
  });

  it("does not persist a prefix when the dialog is cancelled", async () => {
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    await user.click(screen.getByRole("button", { name: "Change prefix..." }));
    const dialog = await screen.findByRole("dialog", { name: "Change issue prefix" });
    await user.type(within(dialog).getByRole("textbox", { name: "New prefix" }), "X");
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }));

    expect(mockUpdateWorkspace).not.toHaveBeenCalled();
  });

  it("cannot confirm an empty or unchanged prefix", async () => {
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    await user.click(screen.getByRole("button", { name: "Change prefix..." }));
    const dialog = await screen.findByRole("dialog", { name: "Change issue prefix" });
    const input = within(dialog).getByRole("textbox", { name: "New prefix" });
    expect(within(dialog).getByRole("button", { name: "Change to TES" })).toBeDisabled();

    await user.clear(input);
    expect(input).toHaveAttribute("aria-invalid", "true");
    expect(within(dialog).getByRole("button", { name: /^Change to/ })).toBeDisabled();
  });

  it.each([
    ["owner", true],
    ["admin", false],
    ["member", false],
  ] as const)("shows the private projects overview to a workspace %s: %s", (role, shown) => {
    membersRef.current = [
      { user_id: "user-1", role, name: "Ada" },
      { user_id: "user-2", role: "owner", name: "Grace" },
    ];
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    expect(screen.queryByTestId("private-projects") !== null).toBe(shown);
  });

  it("toggles workspace context height with the expand button", async () => {
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    const textarea = screen.getByRole("textbox", { name: enSettings.workspace.context_label });
    const expandBtn = screen.getByRole("button", { name: enCommon.expandable_description.expand });
    expect(textarea).toHaveAttribute("rows", "4");
    expect(expandBtn).toHaveAttribute("aria-expanded", "false");

    await user.click(expandBtn);
    expect(textarea).toHaveAttribute("rows", "12");
    const collapseBtn = screen.getByRole("button", { name: enCommon.expandable_description.collapse });
    expect(collapseBtn).toHaveAttribute("aria-expanded", "true");

    await user.click(collapseBtn);
    expect(textarea).toHaveAttribute("rows", "4");
  });

  it("turns on requiring a project, keeping the other settings", async () => {
    workspaceRef.current.settings = { github_enabled: false };
    const user = setupUser();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    const toggle = screen.getByRole("switch", { name: "Require a project on new issues" });
    expect(toggle).not.toBeChecked();
    await user.click(toggle);

    await waitFor(() =>
      expect(mockUpdateWorkspace).toHaveBeenCalledWith("workspace-1", {
        settings: { github_enabled: false, require_issue_project: true },
      }),
    );
  });

  it("shows members whether a project is required, without letting them change it", () => {
    workspaceRef.current.settings = { require_issue_project: true };
    membersRef.current = [
      { user_id: "user-1", role: "member" },
      { user_id: "user-2", role: "owner", name: "Grace Hopper" },
    ];
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    const toggle = screen.getByRole("switch", { name: "Require a project on new issues" });
    expect(toggle).toBeChecked();
    expect(toggle).toHaveAttribute("aria-disabled", "true");
  });

  it("shows regular members the values read-only, with who to ask", () => {
    membersRef.current = [
      { user_id: "user-1", role: "member" },
      { user_id: "user-2", role: "owner", name: "Grace Hopper" },
    ];
    render(<WorkspaceTab />, { wrapper: I18nWrapper });

    expect(screen.getByRole("note")).toHaveTextContent("Ask Grace Hopper");
    expect(screen.queryByDisplayValue("Test Workspace")).toBeNull();
    expect(screen.getByText("Test Workspace")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Change prefix..." })).toBeNull();
  });
});

describe("WorkspaceTab — deleting the workspace", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    workspaceRef.current = {
      id: "workspace-1",
      name: "Test Workspace",
      slug: "test-workspace",
      description: "",
      context: "",
      issue_prefix: "TES",
      repos: [],
      settings: {},
    };
    membersRef.current = [{ user_id: "user-1", role: "owner", name: "Ada" }];
  });

  async function confirmDelete() {
    const user = userEvent.setup();
    render(<WorkspaceTab />, { wrapper: I18nWrapper });
    await user.click(screen.getByRole("button", { name: enSettings.workspace.delete_button }));
    const confirmInput = await screen.findByPlaceholderText("Test Workspace");
    const confirmButton = screen.getByRole("button", { name: enSettings.delete_workspace_dialog.confirm });
    expect(confirmButton).toBeDisabled();
    await user.type(confirmInput, "test workspace");
    expect(confirmButton).toBeDisabled();
    await user.clear(confirmInput);
    await user.type(confirmInput, "Test Workspace");
    expect(confirmButton).toBeEnabled();
    await user.click(confirmButton);
  }

  it("tells the owner to cancel the subscription when the server refuses for it", async () => {
    mockDeleteWorkspace.mockRejectedValue(
      new ApiError("cancel this workspace's subscription before deleting the workspace", 409, "Conflict", {
        error: "cancel this workspace's subscription before deleting the workspace",
        code: "workspace_subscription_active",
      }),
    );
    await confirmDelete();
    await waitFor(() =>
      expect(mockToastError).toHaveBeenCalledWith(enSettings.workspace.toast_delete_subscription_active),
    );
    expect(screen.getByPlaceholderText("Test Workspace")).toBeInTheDocument();
  });

  it("shows the server's message for other failures", async () => {
    mockDeleteWorkspace.mockRejectedValue(
      new ApiError("workspace deletion is temporarily blocked by another operation, please try again", 503, "Service Unavailable"),
    );
    await confirmDelete();
    await waitFor(() =>
      expect(mockToastError).toHaveBeenCalledWith(
        "workspace deletion is temporarily blocked by another operation, please try again",
      ),
    );
    expect(screen.getByPlaceholderText("Test Workspace")).toBeInTheDocument();
  });
});
