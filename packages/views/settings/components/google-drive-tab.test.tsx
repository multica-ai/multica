import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { GoogleDriveTab } from "./google-drive-tab";

const fixture = vi.hoisted(() => ({
  role: "owner",
  begin: vi.fn(),
  applySharing: vi.fn(),
}));

vi.mock("@multica/core/api", () => ({
  api: { beginGoogleDriveConnection: fixture.begin, applyGoogleDriveSharing: fixture.applySharing },
}));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "workspace",
}));

vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...await importOriginal<typeof import("@multica/core/permissions")>(),
  useCurrentMember: () => ({ userId: "teammate", role: fixture.role }),
}));

const navigation: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/team/settings",
  searchParams: new URLSearchParams("tab=google-drive"),
  hash: "",
  getShareableUrl: (path) => `https://app.example.test${path}`,
};

function renderDrive(connected = false, hasFolder = true) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { staleTime: Infinity } } });
  queryClient.setQueryData(["google-drive", "workspace"], {
    available: true, connected,
    ...(hasFolder && { root_folder_id: "team", root_folder_name: "SEO Deliverables" }),
    ...(connected && { account_email: "drive-owner@example.test" }),
  });
  return renderWithI18n(
    <QueryClientProvider client={queryClient}>
      <NavigationProvider value={navigation}>
        <GoogleDriveTab />
      </NavigationProvider>
    </QueryClientProvider>,
  );
}

describe("GoogleDriveTab revoked grant", () => {
  beforeEach(() => {
    fixture.role = "owner";
    fixture.begin.mockReset();
    fixture.begin.mockRejectedValue(new Error("The authorization service is unavailable"));
  });

  it("starts reauthorization for the retained folder", async () => {
    renderDrive();

    expect(screen.getByRole("status")).toHaveTextContent("A workspace admin needs to reconnect Google Drive.");
    expect(screen.getByRole("combobox", { name: "Team access" })).toHaveTextContent("Keep existing permissions");
    expect(screen.getByLabelText("Folder URL or ID")).not.toHaveValue("team");
    fireEvent.click(screen.getByRole("button", { name: "Reconnect Google Drive" }));
    await waitFor(() => expect(fixture.begin).toHaveBeenCalledExactlyOnceWith("workspace", "team"));
    expect(await screen.findByRole("alert")).toHaveTextContent("The authorization service is unavailable");
  });

  it("shows the retained folder and reconnection status to a member", () => {
    fixture.role = "member";
    renderDrive();

    expect(screen.getByRole("status")).toHaveTextContent("A workspace admin needs to reconnect Google Drive.");
    expect(screen.getByRole("link", { name: "SEO Deliverables" })).toBeVisible();
    expect(screen.getByRole("region", { name: "Who can connect" })).toHaveTextContent("Workspace owners and admins");
    expect(screen.getByRole("region", { name: "After connecting" })).toHaveTextContent("Agents on another runtime can continue the same issue");
    expect(screen.queryByRole("button", { name: /Reconnect|Disconnect|Change folder|Show folder/ })).toBeNull();
    expect(screen.queryByRole("combobox", { name: "Team access" })).toBeNull();
  });

  it("starts desktop authorization from the same workspace in the browser", () => {
    const openExternal = vi.fn();
    vi.stubGlobal("desktopAPI", { openExternal, pickDirectory: vi.fn() });
    try {
      renderDrive();

      fireEvent.click(screen.getByRole("button", { name: "Manage connection in browser" }));

      expect(openExternal).toHaveBeenCalledExactlyOnceWith("https://app.example.test/team/settings?tab=google-drive");
      expect(fixture.begin).not.toHaveBeenCalled();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

it("preselects link editing before the first connection and allows changing the choice", async () => {
  fixture.role = "owner";
  fixture.applySharing.mockReset();
  const user = userEvent.setup();
  renderDrive(false, false);

  const teamAccess = screen.getByRole("combobox", { name: "Team access" });
  expect(teamAccess).toHaveTextContent("Anyone with the link can edit");
  expect(teamAccess).toHaveAccessibleDescription(
    "Anyone who gets the link can edit this folder and the files that inherit its access.",
  );
  await user.click(teamAccess);
  await user.click(await screen.findByRole("option", { name: "Keep existing permissions" }));
  expect(teamAccess).toHaveTextContent("Keep existing permissions");
  expect(fixture.applySharing).not.toHaveBeenCalled();
});

it.each(["owner", "admin"])("requires an explicit folder edit for the workspace %s", async (role) => {
  fixture.role = role;
  fixture.begin.mockReset();
  fixture.begin.mockRejectedValue(new Error("The authorization service is unavailable"));
  const user = userEvent.setup();
  renderDrive(true);

  const input = screen.getByLabelText("Folder URL or ID");
  expect(input).toHaveAttribute("readonly");
  expect(input).not.toHaveValue("team");
  await user.click(screen.getByRole("button", { name: "Show folder URL or ID" }));
  expect(input).toHaveValue("team");
  expect(input).toHaveAttribute("readonly");
  await user.type(input, "wrong{Enter}");
  expect(input).toHaveValue("team");
  expect(fixture.begin).not.toHaveBeenCalled();
  await user.click(screen.getByRole("button", { name: "Hide folder URL or ID" }));
  expect(input).not.toHaveValue("team");

  const change = screen.getByRole("button", { name: "Change folder" });
  await user.click(change);
  expect(input).toHaveAttribute("type", "password");
  expect(input).not.toHaveAttribute("readonly");
  expect(input).toHaveValue("");
  expect(screen.getByRole("button", { name: "Connect Google Drive" })).toBeDisabled();
  expect(screen.getByRole("combobox", { name: "Team access" })).toBeDisabled();
  await user.type(input, "discarded");
  await user.click(screen.getByRole("button", { name: "Cancel" }));
  expect(input).toHaveAttribute("readonly");
  expect(input).not.toHaveValue("team");
  expect(fixture.begin).not.toHaveBeenCalled();

  await user.click(screen.getByRole("button", { name: "Change folder" }));
  await user.type(input, " replacement ");
  await user.click(screen.getByRole("button", { name: "Connect Google Drive" }));
  expect(fixture.begin).toHaveBeenCalledExactlyOnceWith("workspace", "replacement");
  expect(await screen.findByRole("alert")).toHaveTextContent("The authorization service is unavailable");
});

it("shows the connected Google account and only applies an explicit sharing choice", async () => {
  fixture.role = "owner";
  fixture.applySharing.mockReset();
  fixture.applySharing.mockResolvedValue({ granted: 1, unchanged: 2, failed: ["blocked@example.test"] });
  const user = userEvent.setup();
  renderDrive(true);

  expect(screen.getByText("Connected as drive-owner@example.test")).toBeVisible();
  expect(screen.getByRole("heading", { name: "After connecting" })).toBeVisible();
  const apply = screen.getByRole("button", { name: "Apply sharing" });
  expect(apply).toBeDisabled();
  await user.click(screen.getByRole("combobox", { name: "Team access" }));
  await user.click(await screen.findByRole("option", { name: "Invite Workspace members" }));
  expect(apply).toBeEnabled();
  await user.click(apply);

  await waitFor(() => expect(fixture.applySharing).toHaveBeenCalledExactlyOnceWith("workspace", "team", "members"));
  expect(await screen.findByRole("status")).toHaveTextContent("Google could not share with blocked@example.test.");
});
