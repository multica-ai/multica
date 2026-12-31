/**
 * Avatar profile-link modifier-click (MUL-5456).
 *
 * The trigger is a `<span role="link">`, not an anchor — deliberately, so it
 * can sit inside rows and menus without nesting interactive elements. That
 * also means the browser has nothing native to fall back on: whatever the
 * handler does IS the behaviour. On web (no `openInNewTab` adapter) a
 * cmd/ctrl-click used to fall through to `push()` and navigate in place,
 * throwing away the user's "keep me here" intent.
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { AppLink } from "../navigation/app-link";
import { NavigationProvider } from "../navigation/context";
import type { NavigationAdapter } from "../navigation/types";
import { CardControl } from "./card-control";
import { DeferredPopup } from "./deferred-popup";

const actorDirectory = vi.hoisted(() => ({ known: true as boolean | undefined }));
const viewer = vi.hoisted(() => ({ role: "member" as "owner" | "admin" | "member" | "guest" | null }));

vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: viewer.role, userId: "viewer-1", member: null, isLoading: viewer.role === null }),
}));

vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({
    getActorName: () => "Ada Lovelace",
    getActorInitials: () => "AL",
    getActorAvatarUrl: () => null,
    hasActor: () => actorDirectory.known,
  }),
}));

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({
    memberDetail: (id: string) => `/acme/members/${id}`,
    agentDetail: (id: string) => `/acme/agents/${id}`,
    squadDetail: (id: string) => `/acme/squads/${id}`,
  }),
  useCurrentWorkspace: () => ({ id: "ws1", slug: "acme" }),
}));

vi.mock("@multica/core/agents", () => ({
  useAgentPresenceDetail: () => ({ availability: "offline", workload: null }),
}));

vi.mock("../agents/components/agent-profile-card", () => ({
  AgentProfileCard: () => null,
}));
vi.mock("../agents/components/agent-live-peek-card", () => ({
  AgentLivePeekCard: () => null,
}));
vi.mock("../members/member-profile-card", () => ({
  MemberProfileCard: () => null,
}));
vi.mock("../squads/components/squad-profile-card", () => ({
  SquadProfileCard: () => null,
}));

import { ActorAvatar } from "./actor-avatar";

const MEMBER_ID = "8f14e45f-ceea-4d0e-a1a2-9b1c0d3e4f5a";
const HREF = `/acme/members/${MEMBER_ID}`;

function makeAdapter(overrides: Partial<NavigationAdapter> = {}): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (p) => `https://app.example${p}`,
    ...overrides,
  };
}

function renderAvatar(adapter: NavigationAdapter) {
  return render(
    <NavigationProvider value={adapter}>
      <ActorAvatar actorType="member" actorId={MEMBER_ID} />
    </NavigationProvider>,
  );
}

function renderCardPicker(adapter: NavigationAdapter) {
  return render(
    <NavigationProvider value={adapter}>
      <AppLink href="/acme/issues/issue-1">
        <CardControl>
          <DeferredPopup
            trigger={
              <span>
                <ActorAvatar
                  actorType="member"
                  actorId={MEMBER_ID}
                  enableHoverCard
                />
                <span>Change assignee</span>
              </span>
            }
          >
            {(open) => (
              <span data-testid="mounted-picker" data-open={String(open)}>
                Picker mounted
              </span>
            )}
          </DeferredPopup>
        </CardControl>
      </AppLink>
    </NavigationProvider>,
  );
}

describe("ActorAvatar profile link", () => {
  afterEach(() => {
    actorDirectory.known = true;
    viewer.role = "member";
    vi.restoreAllMocks();
  });

  it("renders a departed timeline member as static hydrated identity", () => {
    actorDirectory.known = false;
    render(
      <NavigationProvider value={makeAdapter()}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Former Member"
          avatarUrl="https://profiles.example.com/former.png"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
      </NavigationProvider>,
    );

    expect(screen.getByAltText("Former Member")).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
  });

  it("keeps hydrated actor interactions while the directory is loading", () => {
    actorDirectory.known = undefined;
    render(
      <NavigationProvider value={makeAdapter()}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
      </NavigationProvider>,
    );

    expect(screen.getByRole("link")).toBeInTheDocument();
  });

  // Someone else's private agent is named wherever it took part (#12377), but
  // opening it would only answer "no access".
  it("shows an agent outside the directory without a link or profile card", () => {
    actorDirectory.known = false;
    const { container } = render(
      <NavigationProvider value={makeAdapter()}>
        <ActorAvatar actorType="agent" actorId="agent-2" enableHoverCard />
      </NavigationProvider>,
    );

    expect(container.querySelector('[data-slot="avatar"]')).toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(container.querySelector('[data-slot="hover-card-trigger"]')).not.toBeInTheDocument();
  });

  it("does not change non-timeline avatar interactions when the directory misses", () => {
    actorDirectory.known = false;
    render(
      <NavigationProvider value={makeAdapter()}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Ada Lovelace"
        />
      </NavigationProvider>,
    );

    expect(screen.getByRole("link")).toBeInTheDocument();
  });

  it("pushes on plain click", () => {
    const push = vi.fn();
    const open = vi.spyOn(window, "open").mockReturnValue(null);

    renderAvatar(makeAdapter({ push }));
    fireEvent.click(screen.getByRole("link"));

    expect(push).toHaveBeenCalledWith(HREF);
    expect(open).not.toHaveBeenCalled();
  });

  it("opens the deferred picker while cancelling the enclosing card link", () => {
    const push = vi.fn();
    renderCardPicker(makeAdapter({ push }));

    expect(fireEvent.click(screen.getByText("Change assignee"))).toBe(false);
    expect(screen.getByTestId("mounted-picker")).toHaveAttribute("data-open", "true");
    expect(push).not.toHaveBeenCalled();
  });

  it("yields to the picker by default without leaking native card navigation", () => {
    const push = vi.fn();
    const { container } = renderCardPicker(makeAdapter({ push }));
    const avatar = container.querySelector('[data-slot="avatar"]');

    expect(avatar).not.toBeNull();
    expect(fireEvent.click(avatar!)).toBe(false);
    expect(screen.getByTestId("mounted-picker")).toHaveAttribute("data-open", "true");
    expect(push).not.toHaveBeenCalled();
  });

  it("uses openInNewTab for cmd/ctrl click when available (desktop)", () => {
    const push = vi.fn();
    const openInNewTab = vi.fn();
    const open = vi.spyOn(window, "open").mockReturnValue(null);

    renderAvatar(makeAdapter({ push, openInNewTab }));
    fireEvent.click(screen.getByRole("link"), { metaKey: true });

    expect(openInNewTab).toHaveBeenCalledWith(HREF, undefined);
    expect(push).not.toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
  });

  it("opens a browser tab against the shareable URL when openInNewTab is absent (web)", () => {
    const push = vi.fn();
    const open = vi.spyOn(window, "open").mockReturnValue(null);

    renderAvatar(makeAdapter({ push }));
    fireEvent.click(screen.getByRole("link"), { metaKey: true });
    fireEvent.click(screen.getByRole("link"), { ctrlKey: true });

    expect(open).toHaveBeenCalledTimes(2);
    expect(open).toHaveBeenNthCalledWith(
      1,
      `https://app.example${HREF}`,
      "_blank",
      "noopener",
    );
    expect(push).not.toHaveBeenCalled();
  });

  it.each([
    { actorType: "member", actorId: MEMBER_ID },
    { actorType: "agent", actorId: "agent-1" },
    { actorType: "squad", actorId: "squad-1" },
  ] as const)(
    "disables profile navigation for a guest clicking a $actorType avatar",
    ({ actorType, actorId }) => {
      viewer.role = "guest";
      const push = vi.fn();
      const openInNewTab = vi.fn();
      const open = vi.spyOn(window, "open").mockReturnValue(null);

      const { container } = render(
        <NavigationProvider value={makeAdapter({ push, openInNewTab })}>
          <ActorAvatar actorType={actorType} actorId={actorId} />
        </NavigationProvider>,
      );

      expect(screen.queryByRole("link")).not.toBeInTheDocument();
      const avatar = container.querySelector('[data-slot="avatar"]');
      expect(avatar).not.toBeNull();

      fireEvent.click(avatar!);
      fireEvent.click(avatar!, { metaKey: true });

      expect(push).not.toHaveBeenCalled();
      expect(openInNewTab).not.toHaveBeenCalled();
      expect(open).not.toHaveBeenCalled();
    },
  );

  it("keeps profile navigation disabled while viewer role is unresolved, then enables it only for non-guests", () => {
    viewer.role = null;
    const push = vi.fn();
    const adapter = makeAdapter({ push });

    const { container, rerender } = render(
      <NavigationProvider value={adapter}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
      </NavigationProvider>,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(container.querySelector('[data-slot="avatar"]')!);
    expect(push).not.toHaveBeenCalled();

    // Resolving as guest stays fail-closed.
    viewer.role = "guest";
    rerender(
      <NavigationProvider value={adapter}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
      </NavigationProvider>,
    );
    expect(screen.queryByRole("link")).not.toBeInTheDocument();

    // Resolving as member activates the profile link.
    viewer.role = "member";
    rerender(
      <NavigationProvider value={adapter}>
        <ActorAvatar
          actorType="member"
          actorId={MEMBER_ID}
          name="Ada Lovelace"
          profileRequiresDirectoryEntry
          enableHoverCard
        />
      </NavigationProvider>,
    );
    fireEvent.click(screen.getByRole("link"));
    expect(push).toHaveBeenCalledWith(HREF);
  });

  it("keeps profile navigation disabled for guests even when profileLink={true} is passed", () => {
    viewer.role = "guest";
    const push = vi.fn();

    const { container } = render(
      <NavigationProvider value={makeAdapter({ push })}>
        <ActorAvatar actorType="member" actorId={MEMBER_ID} profileLink />
      </NavigationProvider>,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(container.querySelector('[data-slot="avatar"]')!);
    expect(push).not.toHaveBeenCalled();
  });
});
