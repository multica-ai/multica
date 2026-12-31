import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, screen } from "@testing-library/react";
import type { MemberRole } from "@multica/core/types";
import { renderWithI18n } from "../../test/i18n";

const navState = vi.hoisted(() => ({
  search: "tab=access",
  replace: vi.fn(),
}));
const workspaceRef = vi.hoisted(() => ({
  current: { id: "ws-1", name: "Acme" } as { id: string; name: string } | null,
}));
const memberRef = vi.hoisted(() => ({
  role: "member" as MemberRole | null,
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => workspaceRef.current,
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: memberRef.role, isLoading: memberRef.role === null }),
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
  memberRef.role = "member";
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

  it("opens Logs when ?view=logs or ?section=logs is set and falls back to tokens without a workspace", () => {
    navState.search = "tab=access&view=logs";
    const first = renderWithI18n(<DeveloperAccessTab />);
    expect(screen.getByTestId("mcp-panel")).toHaveTextContent("logs");
    first.unmount();

    navState.search = "tab=access&section=logs";
    const second = renderWithI18n(<DeveloperAccessTab />);
    expect(screen.getByTestId("mcp-panel")).toHaveTextContent("logs");
    second.unmount();

    workspaceRef.current = null;
    renderWithI18n(<DeveloperAccessTab />);
    expect(screen.queryByRole("tablist")).toBeNull();
    expect(screen.queryByTestId("mcp-panel")).toBeNull();
    expect(screen.getByTestId("tokens-panel")).toHaveTextContent("true");
  });

  it.each(["guest", null] as const)(
    "exposes only personal API tokens for role=%s even on legacy MCP/logs URLs",
    (role) => {
      memberRef.role = role;
      for (const search of [
        "tab=access",
        "tab=access&view=logs",
        "tab=access&section=logs",
        "tab=multica-mcp",
        "tab=multica-mcp&view=logs",
      ]) {
        navState.search = search;
        const { unmount } = renderWithI18n(<DeveloperAccessTab />);
        expect(screen.queryByRole("tablist")).toBeNull();
        expect(screen.queryByTestId("mcp-panel")).toBeNull();
        expect(screen.getByTestId("tokens-panel")).toHaveTextContent("true");
        unmount();
      }
    },
  );
});
