// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../locales/en/common.json";
import enMembers from "../locales/en/members.json";

const TEST_RESOURCES = { en: { common: enCommon, members: enMembers } };

const mockViewer = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" | null }));
const mockMembers = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockAgents = vi.hoisted(() => ({ current: [] as unknown[] }));
const seenQueryOptions = vi.hoisted(() => ({ runCountsEnabled: undefined as boolean | undefined }));

vi.mock("@multica/core", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    agentDetail: (id: string) => `/acme/agents/${id}`,
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: mockViewer.role, userId: "viewer-1", member: null, isLoading: mockViewer.role === null }),
}));

vi.mock("@multica/core/api", () => ({
  api: {
    getBaseUrl: () => "http://127.0.0.1:8080",
  },
}));

vi.mock("../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId }: { actorType: string; actorId: string }) => (
    <span data-testid={`actor-avatar-${actorType}-${actorId}`} />
  ),
}));

vi.mock("../navigation", () => ({
  AppLink: ({
    href,
    children,
    ...rest
  }: {
    href: string;
    children: React.ReactNode;
    [k: string]: unknown;
  }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));

vi.mock("@tanstack/react-query", async () => {
  const actual = await vi.importActual<typeof import("@tanstack/react-query")>(
    "@tanstack/react-query",
  );
  return {
    ...actual,
    useQuery: (opts: { queryKey: readonly unknown[]; enabled?: boolean }) => {
      const key = opts.queryKey;
      if (key[0] === "workspaces" && key[2] === "members") {
        return { data: mockMembers.current, isLoading: false };
      }
      if (key[0] === "workspaces" && key[2] === "agents") {
        return { data: mockAgents.current, isLoading: false };
      }
      if (key[0] === "workspaces" && key[2] === "agent-run-counts") {
        seenQueryOptions.runCountsEnabled = opts.enabled;
        return { data: [], isLoading: false };
      }
      return { data: undefined, isLoading: false };
    },
  };
});

import { MemberProfileCard } from "./member-profile-card";

function renderCard() {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <MemberProfileCard userId="user-1" />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  cleanup();
  mockViewer.role = "member";
  seenQueryOptions.runCountsEnabled = undefined;
  mockMembers.current = [
    {
      id: "mem-1",
      workspace_id: "ws-1",
      user_id: "user-1",
      name: "Ada Lovelace",
      email: "ada@example.com",
      avatar_url: null,
      role: "admin",
      created_at: "2026-01-01T00:00:00Z",
    },
  ];
  mockAgents.current = [
    {
      id: "agent-1",
      workspace_id: "ws-1",
      name: "Lambda",
      description: "Full-stack engineer",
      owner_id: "user-1",
      archived_at: null,
    },
  ];
});

describe("MemberProfileCard", () => {
  it("links owned agents to their detail pages and fetches run counts for members", () => {
    renderCard();

    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: /Lambda/ })).toHaveAttribute(
      "href",
      "/acme/agents/agent-1",
    );
    expect(seenQueryOptions.runCountsEnabled).toBe(true);
  });

  it("renders owned agents as static rows and skips run-count queries for guests", () => {
    mockViewer.role = "guest";
    renderCard();

    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByText(enMembers.card.detail_link)).not.toBeInTheDocument();
    expect(seenQueryOptions.runCountsEnabled).toBe(false);
  });

  it("stays fail-closed while viewer role is unresolved and enables links once member role resolves", () => {
    mockViewer.role = null;
    const { rerender } = renderCard();

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(seenQueryOptions.runCountsEnabled).toBe(false);

    mockViewer.role = "member";
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <MemberProfileCard userId="user-1" />
      </I18nProvider>,
    );

    expect(screen.getByRole("link", { name: /Lambda/ })).toHaveAttribute(
      "href",
      "/acme/agents/agent-1",
    );
    expect(seenQueryOptions.runCountsEnabled).toBe(true);
  });
});
