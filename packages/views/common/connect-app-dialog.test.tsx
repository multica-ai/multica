import { describe, expect, it, vi, beforeEach } from "vitest";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { I18nProvider } from "@multica/core/i18n/react";
import enSettings from "../locales/en/settings.json";
import enBilling from "../locales/en/billing.json";

const { mockConnectApp, mockOpenExternal, platformState } = vi.hoisted(() => ({
  mockConnectApp: vi.fn(),
  mockOpenExternal: vi.fn(),
  platformState: { desktop: false },
}));

vi.mock("@multica/core/api", () => ({
  api: {
    connectApp: mockConnectApp,
    getAppsOverview: vi.fn().mockResolvedValue({
      catalog_mode: "all",
      allowed_toolkits: [],
      team_connections: [],
      personal_connections: [],
      agent_apps: [],
    }),
  },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Agent" }),
}));

vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: { user: { id: string } | null }) => unknown) =>
    selector({ user: { id: "user-1" } }),
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/apps",
    search: "",
    searchParams: new URLSearchParams(),
    hash: "",
    push: vi.fn(),
    replace: vi.fn(),
  }),
  currentPath: ({ pathname, search }: { pathname: string; search?: string }) =>
    `${pathname}${search ? `?${search}` : ""}`,
}));

vi.mock("../platform", () => ({
  isDesktopShell: () => platformState.desktop,
  openExternal: mockOpenExternal,
}));

import { ConnectAppDialog } from "./connect-app-dialog";

function renderDialog(onOpenChange = vi.fn()) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <I18nProvider
        locale="en"
        resources={{ en: { settings: enSettings, billing: enBilling } }}
      >
        <ConnectAppDialog
          open
          onOpenChange={onOpenChange}
          scope="personal"
          slug="gmail"
          name="Gmail"
        />
      </I18nProvider>
    </QueryClientProvider>,
  );
}

describe("ConnectAppDialog", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    platformState.desktop = false;
    mockConnectApp.mockResolvedValue({ redirect_url: "https://oauth.example.test" });
  });

  it("omits the desktop flag on web", async () => {
    renderDialog();
    fireEvent.click(screen.getByRole("button", { name: enSettings.connected_apps.disclosure.continue }));

    await waitFor(() => {
      expect(mockConnectApp).toHaveBeenCalledWith("personal", "gmail", "/acme/apps", undefined);
    });
    expect(mockOpenExternal).toHaveBeenCalledWith("https://oauth.example.test", {
      webTarget: "same-tab",
    });
  });

  it("passes desktop: true and closes the dialog on Desktop", async () => {
    platformState.desktop = true;
    const onOpenChange = vi.fn();
    renderDialog(onOpenChange);

    fireEvent.click(screen.getByRole("button", { name: enSettings.connected_apps.disclosure.continue }));

    await waitFor(() => {
      expect(mockConnectApp).toHaveBeenCalledWith("personal", "gmail", "/acme/apps", {
        desktop: true,
      });
    });
    expect(mockOpenExternal).toHaveBeenCalledWith("https://oauth.example.test", {
      webTarget: "same-tab",
    });
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });
});
