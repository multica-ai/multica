import { afterEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { ActorAvatar } from "./actor-avatar";

const AGENT_A = "0b8f5a52-6f0e-4c2f-9b0c-2f7d7f3c1a01";
const AGENT_B = "6d1e0c3a-8a43-4d6b-a1f2-91c4b8e2f702";

function avatarImage(container: HTMLElement): HTMLImageElement | null {
  return container.querySelector("img");
}

describe("ActorAvatar generated fallback", () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it("draws the same picture for the same agent id", () => {
    const first = render(<ActorAvatar name="Atlas" initials="A" isAgent seed={AGENT_A} />);
    const second = render(<ActorAvatar name="Renamed" initials="R" isAgent seed={AGENT_A} />);

    const a = avatarImage(first.container)?.getAttribute("src");
    expect(a).toMatch(/^data:image\/svg\+xml/);
    expect(avatarImage(second.container)?.getAttribute("src")).toBe(a);
  });

  it("draws different pictures for different ids", () => {
    const first = render(<ActorAvatar name="Atlas" initials="A" isAgent seed={AGENT_A} />);
    const second = render(<ActorAvatar name="Atlas" initials="A" isAgent seed={AGENT_B} />);

    expect(avatarImage(first.container)?.getAttribute("src")).not.toBe(
      avatarImage(second.container)?.getAttribute("src"),
    );
  });

  it("generates one for squads too", () => {
    const { container } = render(
      <ActorAvatar name="Frontend" initials="F" isSquad seed={AGENT_A} />,
    );

    expect(avatarImage(container)?.getAttribute("src")).toMatch(/^data:image\/svg\+xml/);
  });

  it("keeps an uploaded image", () => {
    const { container } = render(
      <ActorAvatar
        name="Atlas"
        initials="A"
        isAgent
        seed={AGENT_A}
        avatarUrl="https://example.com/atlas.png"
      />,
    );

    expect(avatarImage(container)?.getAttribute("src")).toBe("https://example.com/atlas.png");
  });

  it("keeps an emoji avatar", () => {
    const { container } = render(
      <ActorAvatar name="Atlas" initials="A" isAgent seed={AGENT_A} avatarUrl="emoji:🦊" />,
    );

    expect(screen.getByRole("img", { name: "Atlas" })).toHaveTextContent("🦊");
    expect(avatarImage(container)).toBeNull();
  });

  it("falls back to the generated picture when the uploaded image fails", () => {
    const { container } = render(
      <ActorAvatar
        name="Atlas"
        initials="A"
        isAgent
        seed={AGENT_A}
        avatarUrl="https://example.com/missing.png"
      />,
    );

    fireEvent.error(avatarImage(container)!);

    expect(avatarImage(container)?.getAttribute("src")).toMatch(/^data:image\/svg\+xml/);
  });

  // New agents get a saved pixel robot from the server (#12624). It is an
  // ordinary image URL, so it wins while it loads and the generated picture
  // only steps in if it fails.
  it("shows the saved default robot while it loads", () => {
    const { container } = render(
      <ActorAvatar
        name="Atlas"
        initials="A"
        isAgent
        seed={AGENT_A}
        avatarUrl="/api/agent-avatars/v1/407.png"
      />,
    );

    expect(avatarImage(container)?.getAttribute("src")).toBe("/api/agent-avatars/v1/407.png");
  });

  it("falls back to the generated picture when the saved default robot fails", () => {
    const { container } = render(
      <ActorAvatar
        name="Atlas"
        initials="A"
        isAgent
        seed={AGENT_A}
        avatarUrl="/api/agent-avatars/v1/407.png"
      />,
    );

    fireEvent.error(avatarImage(container)!);

    expect(avatarImage(container)?.getAttribute("src")).toMatch(/^data:image\/svg\+xml/);
  });

  it("keeps the built-in icon when no seed is given", () => {
    const { container } = render(<ActorAvatar name="Atlas" initials="A" isAgent />);

    expect(avatarImage(container)).toBeNull();
    expect(container.querySelector("svg")).not.toBeNull();
  });

  it("keeps the Multica mark for the system actor", () => {
    const { container } = render(
      <ActorAvatar name="Multica" initials="M" isSystem isAgent seed={AGENT_A} />,
    );

    expect(avatarImage(container)).toBeNull();
  });

  it("does not generate one for members", () => {
    const { container } = render(<ActorAvatar name="Ada Lovelace" initials="AL" seed={AGENT_A} />);

    expect(avatarImage(container)).toBeNull();
    expect(container).toHaveTextContent("AL");
  });

  it("never requests a remote image for the generated picture", () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const { container } = render(<ActorAvatar name="Atlas" initials="A" isAgent seed={AGENT_A} />);

    const src = avatarImage(container)?.getAttribute("src") ?? "";
    expect(src.startsWith("data:")).toBe(true);
    expect(decodeURIComponent(src)).not.toMatch(/(?:href|src)="https?:/);
    expect(fetchSpy).not.toHaveBeenCalled();
  });
});
