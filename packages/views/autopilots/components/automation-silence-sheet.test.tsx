import { describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { memberListOptions } from "@multica/core/workspace/queries";
import type { MemberWithUser, Workspace } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider } from "../../navigation";
import {
  QuietHoursOverrideControl,
  WorkspaceQuietHoursPopover,
} from "./automation-silence-sheet";

let mockCurrentUserId = "user-admin";
let mockWorkspace: Workspace | null = null;

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: mockCurrentUserId ? { id: mockCurrentUserId } : null }),
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws-1" }));
vi.mock("@multica/core/paths", () => ({
  paths: {
    workspace: (slug: string) => ({
      autopilots: () => `/${slug}/autopilots`,
      autopilotDetail: (id: string) => `/${slug}/autopilots/${id}`,
      projectDetail: (id: string) => `/${slug}/projects/${id}`,
      chat: () => `/${slug}/chat`,
    }),
  },
  useWorkspaceSlug: () => "ws",
  useWorkspacePaths: () => ({
    autopilots: () => "/ws/autopilots",
    autopilotDetail: (id: string) => `/ws/autopilots/${id}`,
    projectDetail: (id: string) => `/ws/projects/${id}`,
    chat: () => "/ws/chat",
  }),
  useCurrentWorkspace: () => mockWorkspace,
}));
vi.mock("../../layout/app-shell-context", () => ({
  useAppShell: () => ({ v1Enabled: true }),
}));

const wsDefaultQuiet = {
  enabled: true,
  start: "23:00",
  end: "08:00",
  timezone: "Asia/Shanghai",
};

const navAdapter = {
  pathname: "/ws/autopilots",
  searchParams: new URLSearchParams(),
  hash: "",
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  forward: vi.fn(),
  getShareableUrl: (p: string) => p,
};

function wrap(ui: React.ReactElement, client = new QueryClient()) {
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <NavigationProvider value={navAdapter}>
        {ui}
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

describe("QuietHoursOverrideControl", () => {
  it("shows inherited workspace default and lets users customize or reset to default", () => {
    const onSave = vi.fn();
    const { rerender } = wrap(
      <QuietHoursOverrideControl
        value={null}
        workspaceDefault={wsDefaultQuiet}
        onSave={onSave}
      />,
    );

    expect(screen.getByText(/Default 23:00–08:00/)).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Customize" }));
    expect(onSave).toHaveBeenCalledWith(wsDefaultQuiet);

    onSave.mockClear();
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <NavigationProvider value={navAdapter}>
          <QuietHoursOverrideControl
            value={{ ...wsDefaultQuiet, start: "22:00" }}
            workspaceDefault={wsDefaultQuiet}
            onSave={onSave}
          />
        </NavigationProvider>
      </QueryClientProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Use default" }));
    expect(onSave).toHaveBeenCalledWith(null);
  });

  it("saves an edited window when the page goes away", () => {
    const onSave = vi.fn();
    wrap(<QuietHoursOverrideControl value={wsDefaultQuiet} workspaceDefault={null} onSave={onSave} />);

    fireEvent.keyDown(screen.getByRole("textbox", { name: "Window start hour" }), { key: "ArrowDown" });
    expect(onSave).not.toHaveBeenCalled();
    fireEvent(window, new Event("pagehide"));

    expect(onSave).toHaveBeenCalledExactlyOnceWith({ ...wsDefaultQuiet, start: "22:00" });
  });
});

describe("WorkspaceQuietHoursPopover permissions", () => {
  const members: MemberWithUser[] = [
    {
      id: "m-1",
      workspace_id: "ws-1",
      user_id: "user-admin",
      role: "admin",
      created_at: "2026-01-01T00:00:00Z",
      name: "Admin",
      email: "admin@test.local",
      avatar_url: null,
    },
    {
      id: "m-2",
      workspace_id: "ws-1",
      user_id: "user-member",
      role: "member",
      created_at: "2026-01-01T00:00:00Z",
      name: "Member",
      email: "member@test.local",
      avatar_url: null,
    },
  ];

  it("renders interactive trigger for workspace admins and read-only badge for regular members", () => {
    mockWorkspace = {
      id: "ws-1",
      name: "Demo",
      slug: "demo",
      description: null,
      context: null,
      settings: { automation_quiet_hours: wsDefaultQuiet },
      repos: [],
      issue_prefix: "MUL",
      avatar_url: null,
      created_at: "2026-01-01T00:00:00Z",
      updated_at: "2026-01-01T00:00:00Z",
    };

    const client = new QueryClient();
    client.setQueryData(memberListOptions("ws-1").queryKey, members);

    mockCurrentUserId = "user-admin";
    const { unmount } = wrap(<WorkspaceQuietHoursPopover />, client);
    expect(screen.getByTestId("automation-quiet-hours-trigger")).toBeInTheDocument();
    unmount();

    mockCurrentUserId = "user-member";
    wrap(<WorkspaceQuietHoursPopover />, client);
    expect(screen.queryByTestId("automation-quiet-hours-trigger")).not.toBeInTheDocument();
    expect(screen.getByTestId("automation-quiet-hours-readonly")).toHaveTextContent("23:00–08:00");
  });
});
