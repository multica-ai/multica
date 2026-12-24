// @vitest-environment jsdom

import { beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { I18nProvider } from "@multica/core/i18n/react";
import enCommon from "../../locales/en/common.json";
import enSquads from "../../locales/en/squads.json";

const TEST_RESOURCES = { en: { common: enCommon, squads: enSquads } };

const mockViewer = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" | null }));
const mockSquads = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockAgents = vi.hoisted(() => ({ current: [] as unknown[] }));
const mockMembers = vi.hoisted(() => ({ current: [] as unknown[] }));

vi.mock("@multica/core/hooks", () => ({
  useWorkspaceId: () => "ws-1",
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    squadDetail: (id: string) => `/acme/squads/${id}`,
    agentDetail: (id: string) => `/acme/agents/${id}`,
    memberDetail: (id: string) => `/acme/members/${id}`,
  }),
}));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: mockViewer.role, userId: "viewer-1", member: null, isLoading: mockViewer.role === null }),
}));

vi.mock("../../common/actor-avatar", () => ({
  ActorAvatar: ({ actorType, actorId }: { actorType: string; actorId: string }) => (
    <span data-testid={`actor-avatar-${actorType}-${actorId}`} />
  ),
}));

vi.mock("../../navigation", () => ({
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
    useQuery: (opts: { queryKey: readonly unknown[] }) => {
      const key = opts.queryKey;
      if (key[0] === "workspaces" && key[2] === "squads") {
        return { data: mockSquads.current, isLoading: false };
      }
      if (key[0] === "workspaces" && key[2] === "agents") {
        return { data: mockAgents.current, isLoading: false };
      }
      if (key[0] === "workspaces" && key[2] === "members") {
        return { data: mockMembers.current, isLoading: false };
      }
      return { data: undefined, isLoading: false };
    },
  };
});

import { SquadProfileCard } from "./squad-profile-card";

function renderCard() {
  return render(
    <I18nProvider locale="en" resources={TEST_RESOURCES}>
      <SquadProfileCard squadId="squad-1" />
    </I18nProvider>,
  );
}

beforeEach(() => {
  vi.clearAllMocks();
  cleanup();
  mockViewer.role = "member";
  mockSquads.current = [
    {
      id: "squad-1",
      name: "Core Squad",
      description: "Platform engineering",
      avatar_url: null,
      leader_id: "agent-1",
      archived_at: null,
      member_count: 2,
      member_preview: [
        { member_type: "agent", member_id: "agent-1" },
        { member_type: "member", member_id: "user-1" },
      ],
    },
  ];
  mockAgents.current = [{ id: "agent-1", name: "Lambda" }];
  mockMembers.current = [{ user_id: "user-1", name: "Ada Lovelace", role: "admin" }];
});

describe("SquadProfileCard", () => {
  it("links the squad detail and member rows for non-guests", () => {
    renderCard();

    expect(screen.getByRole("link", { name: enSquads.profile_card.detail_link })).toHaveAttribute(
      "href",
      "/acme/squads/squad-1",
    );
    expect(screen.getByRole("link", { name: /Lambda/ })).toHaveAttribute(
      "href",
      "/acme/agents/agent-1",
    );
    expect(screen.getByRole("link", { name: /Ada Lovelace/ })).toHaveAttribute(
      "href",
      "/acme/members/user-1",
    );
  });

  it("resolves and links a nested squad member", () => {
    mockSquads.current = [
      {
        id: "squad-1",
        name: "Core Squad",
        description: "",
        avatar_url: null,
        leader_id: "agent-1",
        archived_at: null,
        member_count: 3,
        member_preview: [
          { member_type: "agent", member_id: "agent-1" },
          { member_type: "member", member_id: "user-1" },
          { member_type: "squad", member_id: "squad-2" },
        ],
      },
      {
        id: "squad-2",
        name: "Child Squad",
        description: "",
        avatar_url: null,
        leader_id: "agent-2",
        archived_at: null,
      },
    ];

    renderCard();

    expect(screen.getByRole("link", { name: /Child Squad/ })).toHaveAttribute(
      "href",
      "/acme/squads/squad-2",
    );
    expect(screen.getByTestId("actor-avatar-squad-squad-2")).toBeInTheDocument();
  });

  it("hides squad and member navigation links for guests", () => {
    mockViewer.role = "guest";
    renderCard();

    expect(screen.getByText("Core Squad")).toBeInTheDocument();
    expect(screen.getByText("Lambda")).toBeInTheDocument();
    expect(screen.getByText("Ada Lovelace")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByText(enSquads.profile_card.detail_link)).not.toBeInTheDocument();
  });

  it("stays fail-closed while viewer role is unresolved and enables links once member role resolves", () => {
    mockViewer.role = null;
    const { rerender } = renderCard();

    expect(screen.queryByRole("link")).not.toBeInTheDocument();

    mockViewer.role = "member";
    rerender(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <SquadProfileCard squadId="squad-1" />
      </I18nProvider>,
    );

    expect(screen.getByRole("link", { name: enSquads.profile_card.detail_link })).toHaveAttribute(
      "href",
      "/acme/squads/squad-1",
    );
  });
});
