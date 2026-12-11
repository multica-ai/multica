import type { ReactNode } from "react";
import { screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../../test/i18n";

const roleState = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" }));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@multica/core/paths")>();
  return {
    ...actual,
    useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme", slug: "acme" }),
  };
});

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: roleState.role }),
}));

vi.mock("../../navigation", () => ({
  AppLink: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
  useOptionalNavigation: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/acme/issues/ACM-1",
    searchParams: new URLSearchParams(),
    hash: "",
    openInNewTab: vi.fn(),
    getShareableUrl: (p: string) => p,
  }),
}));

import { CommentMcpBadge } from "./comment-mcp-badge";

describe("CommentMcpBadge", () => {
  beforeEach(() => {
    roleState.role = "member";
  });

  it("renders nothing for a direct comment", () => {
    const { container } = renderWithI18n(
      <CommentMcpBadge
        entry={{ id: "c-1", actor_type: "member", actor_id: "u-1" }}
        currentUserId="u-1"
      />,
    );
    expect(container.firstChild).toBeNull();
  });

  it("identifies agent-supplied history without implying a verified agent", () => {
    renderWithI18n(
      <CommentMcpBadge
        entry={{ id: "c-1", actor_type: "member", actor_id: "u-1", actor_source: "agent_supplied" }}
        currentUserId="u-1"
      />,
    );
    expect(screen.getByText("Agent-supplied")).toBeVisible();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("renders a clickable link to MCP logs for the comment author", () => {
    renderWithI18n(
      <CommentMcpBadge
        entry={{
          id: "c-mcp-1",
          actor_type: "member",
          actor_id: "u-1",
          actor_source: "mcp",
          actor_source_label: "Claude Code",
        }}
        currentUserId="u-1"
      />,
    );

    const link = screen.getByRole("link", { name: "via MCP · Claude Code" });
    expect(link).toHaveAttribute(
      "href",
      "/acme/settings?tab=multica-mcp&view=logs&comment=c-mcp-1",
    );
  });

  it("renders a non-link badge for teammates and guests", () => {
    renderWithI18n(
      <CommentMcpBadge
        entry={{
          id: "c-mcp-2",
          actor_type: "member",
          actor_id: "u-other",
          actor_source: "mcp",
          actor_source_label: "Codex",
        }}
        currentUserId="u-1"
      />,
    );

    expect(screen.getByText("via MCP · Codex")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();

    roleState.role = "guest";
    renderWithI18n(
      <CommentMcpBadge
        entry={{
          id: "c-mcp-3",
          actor_type: "member",
          actor_id: "u-1",
          actor_source: "mcp",
        }}
        currentUserId="u-1"
      />,
    );
    expect(screen.getByText("via MCP")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });
});
