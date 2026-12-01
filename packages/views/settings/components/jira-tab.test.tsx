// @vitest-environment jsdom

import type { ReactNode } from "react";
import { describe, it, expect, beforeEach, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSettings from "../../locales/en/settings.json";

const mockConnectJira = vi.hoisted(() => vi.fn());
const mockDeleteJiraConnection = vi.hoisted(() => vi.fn());
const mockSyncJiraConnection = vi.hoisted(() => vi.fn());
const mockInvalidate = vi.hoisted(() => vi.fn());
const mockToastSuccess = vi.hoisted(() => vi.fn());
const mockToastError = vi.hoisted(() => vi.fn());

const connectionsRef = vi.hoisted(() => ({
  current: {
    connections: [] as {
      id: string;
      workspace_id: string;
      base_url: string;
      account_email: string;
      jql: string;
      created_at: string;
    }[],
    configured: true,
    can_manage: true as boolean,
  },
}));

vi.mock("@tanstack/react-query", () => ({
  useQuery: () => ({ data: connectionsRef.current }),
  useQueryClient: () => ({ invalidateQueries: mockInvalidate }),
  queryOptions: <T,>(opts: T) => opts,
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace-1",
}));

vi.mock("@multica/core/jira", () => ({
  jiraConnectionsOptions: () => ({ queryKey: ["jira", "workspace-1", "connections"] }),
}));

vi.mock("@multica/core/issues", () => ({
  issueKeys: { all: (wsId: string) => ["issues", wsId] as const },
}));

vi.mock("@multica/core/api", () => {
  class ApiError extends Error {
    readonly status: number;
    readonly statusText: string;
    constructor(message: string, status: number, statusText: string) {
      super(message);
      this.name = "ApiError";
      this.status = status;
      this.statusText = statusText;
    }
  }
  return {
    ApiError,
    api: {
      connectJira: mockConnectJira,
      deleteJiraConnection: mockDeleteJiraConnection,
      syncJiraConnection: mockSyncJiraConnection,
    },
  };
});

vi.mock("sonner", () => ({
  toast: { success: mockToastSuccess, error: mockToastError },
}));

import { ApiError } from "@multica/core/api";
import { JiraTab } from "./jira-tab";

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

function renderTab() {
  return render(<JiraTab />, { wrapper: I18nWrapper });
}

const CONNECTION = {
  id: "conn-1",
  workspace_id: "workspace-1",
  base_url: "https://acme.atlassian.net",
  account_email: "ops@acme.test",
  jql: "",
  created_at: "2026-01-01T00:00:00Z",
};

describe("Settings JiraTab", () => {
  beforeEach(() => {
    mockConnectJira.mockReset();
    mockDeleteJiraConnection.mockReset();
    mockSyncJiraConnection.mockReset();
    mockInvalidate.mockReset();
    mockToastSuccess.mockReset();
    mockToastError.mockReset();
    connectionsRef.current = {
      connections: [],
      configured: true,
      can_manage: true,
    };
  });

  it("connects a site and clears the form", async () => {
    const user = userEvent.setup();
    mockConnectJira.mockResolvedValue({ ...CONNECTION });
    renderTab();

    await user.type(screen.getByLabelText(/Jira site URL/i), "https://acme.atlassian.net");
    await user.type(screen.getByLabelText(/Account email/i), "ops@acme.test");
    await user.type(screen.getByLabelText(/API token/i), "tok-123");
    await user.click(screen.getByRole("button", { name: /^Connect$/i }));

    await waitFor(() => {
      expect(mockConnectJira).toHaveBeenCalledWith("workspace-1", {
        base_url: "https://acme.atlassian.net",
        account_email: "ops@acme.test",
        api_token: "tok-123",
        jql: "",
      });
    });
    expect(mockInvalidate).toHaveBeenCalledWith({ queryKey: ["jira", "workspace-1"] });
    expect(mockToastSuccess).toHaveBeenCalled();
  });

  it("surfaces bad credentials inline", async () => {
    const user = userEvent.setup();
    mockConnectJira.mockRejectedValue(
      new ApiError("jira rejected the email/API token pair", 400, "Bad Request"),
    );
    renderTab();

    await user.type(screen.getByLabelText(/Jira site URL/i), "https://acme.atlassian.net");
    await user.type(screen.getByLabelText(/Account email/i), "ops@acme.test");
    await user.type(screen.getByLabelText(/API token/i), "bad");
    await user.click(screen.getByRole("button", { name: /^Connect$/i }));

    expect(await screen.findByText(/rejected the email\/API token/i)).toBeInTheDocument();
  });

  it("runs Sync now and shows a summary toast", async () => {
    const user = userEvent.setup();
    connectionsRef.current.connections = [CONNECTION];
    mockSyncJiraConnection.mockResolvedValue({ created: 2, updated: 1, total: 3 });
    renderTab();

    await user.click(screen.getByRole("button", { name: /Sync now/i }));
    await waitFor(() => {
      expect(mockSyncJiraConnection).toHaveBeenCalledWith("workspace-1", "conn-1");
    });
    expect(mockToastSuccess).toHaveBeenCalled();
  });

  it("hides the connect form when the secret key is unset", () => {
    connectionsRef.current.configured = false;
    renderTab();
    expect(screen.getByText(/not configured on this server/i)).toBeInTheDocument();
    expect(screen.queryByLabelText(/Jira site URL/i)).not.toBeInTheDocument();
  });
});
