import type { ReactNode } from "react";
import { act, fireEvent, screen } from "@testing-library/react";
import { TooltipProvider } from "@multica/ui/components/ui/tooltip";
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

  it("renders nothing when actor_source is absent or not mcp", () => {
    const { container } = renderWithI18n(
      <CommentMcpBadge
        entry={{ id: "c-1", actor_type: "member", actor_id: "u-1" }}
        currentUserId="u-1"
      />,
    );
    expect(container.firstChild).toBeNull();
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

  it("stacks source title, client label, and log hint vertically in the tooltip", async () => {
    renderWithI18n(
      <TooltipProvider delay={0}>
        <CommentMcpBadge
          entry={{
            id: "c-mcp-1",
            actor_type: "member",
            actor_id: "u-1",
            actor_source: "mcp",
            actor_source_label: "Claude Code",
          }}
          currentUserId="u-1"
        />
      </TooltipProvider>,
    );

    const link = screen.getByRole("link", { name: "via MCP · Claude Code" });
    await act(async () => {
      fireEvent.pointerEnter(link, { pointerType: "mouse" });
      fireEvent.mouseEnter(link);
      fireEvent.pointerMove(link, { pointerType: "mouse" });
      fireEvent.mouseMove(link);
    });

    const popup = document.querySelector("[data-slot='tooltip-content']") as HTMLElement | null;
    expect(popup).not.toBeNull();
    expect(popup).toHaveClass("flex-col", "items-start", "gap-0", "wrap-anywhere");
    const rows = Array.from(popup!.children).filter((el) => el.tagName === "DIV");
    expect(rows).toHaveLength(3);
    for (const row of rows) {
      expect(row).toHaveClass("max-w-full");
    }
  });
});
