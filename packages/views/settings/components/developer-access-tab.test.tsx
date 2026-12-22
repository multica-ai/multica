import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import { renderWithI18n } from "../../test/i18n";

const navState = vi.hoisted(() => ({
  search: "tab=access",
  replace: vi.fn(),
}));
const workspaceRef = vi.hoisted(() => ({
  current: { id: "ws-1", name: "Acme" } as { id: string; name: string } | null,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => workspaceRef.current,
}));
vi.mock("../../navigation", () => ({
  useNavigation: () => ({
    pathname: "/acme/settings",
    searchParams: new URLSearchParams(navState.search),
    replace: navState.replace,
    push: vi.fn(),
  }),
}));
vi.mock("./multica-mcp-tab", () => ({
  MulticaMcpTab: ({ embeddedView }: { embeddedView?: string }) => (
    <div data-testid="mcp-panel">{embeddedView}</div>
  ),
}));
vi.mock("./tokens-tab", () => ({
  TokensTab: ({ embedded }: { embedded?: boolean }) => (
    <div data-testid="tokens-panel">{String(embedded)}</div>
  ),
}));

import { DeveloperAccessTab } from "./developer-access-tab";

beforeEach(() => {
  navState.search = "tab=access";
  navState.replace.mockClear();
  workspaceRef.current = { id: "ws-1", name: "Acme" };
});

describe("DeveloperAccessTab", () => {
  it("renders a single flat 3-segment view inside a workspace and switches cleanly", () => {
    renderWithI18n(<DeveloperAccessTab />);

    expect(screen.getAllByRole("tablist")).toHaveLength(1);
    expect(screen.getByTestId("mcp-panel")).toHaveTextContent("connect");

    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));
    expect(navState.replace).toHaveBeenCalledWith("/acme/settings?tab=access&view=logs");

    fireEvent.click(screen.getByRole("tab", { name: "API tokens" }));
    expect(navState.replace).toHaveBeenCalledWith("/acme/settings?tab=access&view=tokens");
  });

  it("opens directly on API tokens from legacy ?tab=tokens links", () => {
    navState.search = "tab=tokens";
    renderWithI18n(<DeveloperAccessTab />);

    expect(screen.getByRole("tab", { name: "API tokens" })).toHaveAttribute(
      "aria-selected",
      "true",
    );
    expect(screen.getByTestId("tokens-panel")).toHaveTextContent("true");
  });

  it("opens Logs when ?view=logs is set and omits it without a workspace", () => {
    navState.search = "tab=access&view=logs";
    const first = renderWithI18n(<DeveloperAccessTab />);
    expect(screen.getByTestId("mcp-panel")).toHaveTextContent("logs");
    first.unmount();

    workspaceRef.current = null;
    renderWithI18n(<DeveloperAccessTab />);
    expect(screen.queryByRole("tab", { name: "Logs" })).toBeNull();
    expect(screen.getByTestId("mcp-panel")).toHaveTextContent("connect");
  });
});
