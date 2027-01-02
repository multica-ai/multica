import { describe, expect, it, vi } from "vitest";
import { screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";
import { NavigationProvider } from "../../navigation";
import type { NavigationAdapter } from "../../navigation";
import { AgentAccessRevokedBanner } from "./agent-access-revoked-banner";
import { ArchivedAgentBanner } from "./archived-agent-banner";
import { ArchivedSessionBanner } from "./archived-session-banner";
import { RuntimeRequiredBanner } from "./runtime-required-banner";

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useWorkspaceSlug: () => "acme",
    useWorkspacePaths: () => actual.paths.workspace("acme"),
  };
});

function makeAdapter(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/chat",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
}

describe("chat status banners", () => {
  it("renders AgentAccessRevokedBanner as a prominent warning status naming only the agent owner", () => {
    renderWithI18n(<AgentAccessRevokedBanner agentName="Lambda" />);
    const banner = screen.getByRole("status");
    expect(banner).toHaveTextContent(
      "You no longer have permission to run Lambda — this conversation is read-only. Ask the agent owner to restore access.",
    );
    expect(banner).not.toHaveTextContent(/workspace admin/i);
    expect(banner.className).toContain("bg-warning-soft");
    expect(banner.className).toContain("text-foreground");
  });

  it("renders ArchivedAgentBanner and ArchivedSessionBanner (session and project variants) with status semantics", () => {
    const { unmount } = renderWithI18n(<ArchivedAgentBanner agentName="Lambda" />);
    expect(screen.getByRole("status")).toHaveTextContent(
      "Lambda is archived, so this chat is read-only.",
    );
    unmount();

    const { unmount: unmountSession } = renderWithI18n(<ArchivedSessionBanner />);
    expect(screen.getByRole("status")).toHaveTextContent(
      "This conversation is archived and read-only.",
    );
    unmountSession();

    renderWithI18n(<ArchivedSessionBanner variant="project" />);
    expect(screen.getByRole("status")).toHaveTextContent(
      "This project is archived, so this chat is read-only.",
    );
  });

  it("shows Bind runtime action in RuntimeRequiredBanner only when the user can edit the agent", () => {
    const { unmount } = renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <RuntimeRequiredBanner agentId="agent-1" agentName="Lambda" canEditAgent />
      </NavigationProvider>,
    );
    expect(screen.getByRole("status")).toHaveTextContent(
      "Lambda needs a runtime before it can reply.",
    );
    expect(screen.getByRole("button", { name: "Bind runtime" })).toHaveAttribute(
      "href",
      "/acme/agents/agent-1?view=general",
    );
    unmount();

    const { unmount: unmountNoPerm } = renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <RuntimeRequiredBanner agentId="agent-1" agentName="Lambda" canEditAgent={false} />
      </NavigationProvider>,
    );
    expect(screen.getByRole("status")).toHaveTextContent(
      "Lambda needs a runtime before it can reply. Ask the agent owner or a workspace admin to bind one.",
    );
    expect(screen.queryByRole("button", { name: "Bind runtime" })).toBeNull();
    unmountNoPerm();

    renderWithI18n(
      <NavigationProvider value={makeAdapter()}>
        <RuntimeRequiredBanner agentId="agent-1" agentName="Lambda" canEditAgent={null} />
      </NavigationProvider>,
    );
    const pendingBanner = screen.getByRole("status");
    expect(pendingBanner).toHaveTextContent(
      "Lambda needs a runtime before it can reply.",
    );
    expect(pendingBanner).not.toHaveTextContent(/ask the agent owner/i);
    expect(screen.queryByRole("button", { name: "Bind runtime" })).toBeNull();
  });
});
