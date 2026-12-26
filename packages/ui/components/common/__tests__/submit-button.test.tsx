import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ReducedMotionProvider } from "@multica/ui/lib/reduced-motion";
import { SubmitButton } from "../submit-button";
import { ReactionBar } from "../reaction-bar";

afterEach(cleanup);

describe("SubmitButton", () => {
  it("keeps the same button element across send, loading, and stop modes", () => {
    const onClick = vi.fn();
    const onStop = vi.fn();
    const { rerender } = render(
      <SubmitButton onClick={onClick} onStop={onStop} ariaLabel="Send" stopAriaLabel="Stop" />,
    );
    const initialButton = screen.getByRole("button", { name: "Send" });
    fireEvent.click(initialButton);
    expect(onClick).toHaveBeenCalledTimes(1);

    rerender(
      <SubmitButton onClick={onClick} onStop={onStop} loading ariaLabel="Send" stopAriaLabel="Stop" />,
    );
    const loadingButton = screen.getByRole("button", { name: "Send" });
    expect(loadingButton).toBe(initialButton);
    expect(loadingButton).toHaveAttribute("aria-busy", "true");
    // Uses compositor-friendly HTML Spinner wrapper instead of spinning SVG directly.
    expect(loadingButton.querySelector("[data-slot='spinner']")).not.toBeNull();

    rerender(
      <SubmitButton onClick={onClick} onStop={onStop} running ariaLabel="Send" stopAriaLabel="Stop" />,
    );
    const stopButton = screen.getByRole("button", { name: "Stop" });
    expect(stopButton).toBe(initialButton);
    fireEvent.click(stopButton);
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it("uses Tailwind v4 standalone scale property in icon layer transitions", () => {
    render(<SubmitButton onClick={vi.fn()} ariaLabel="Send" />);
    const button = screen.getByRole("button", { name: "Send" });
    const layers = button.querySelectorAll("span.col-start-1.row-start-1");
    expect(layers.length).toBe(3);
    for (const layer of layers) {
      expect(layer.className).toContain("transition-[opacity,scale]");
      expect(layer.className).not.toContain("transition-[opacity,transform]");
    }
  });
});

describe("ReactionBar", () => {
  it("hydrates and removes reactions without enter animation or layout projection wrappers", () => {
    const initial = [
      { id: "r1", actor_type: "member", actor_id: "u1", emoji: "👍" },
    ];
    const { rerender } = render(
      <ReducedMotionProvider value={false}>
        <ReactionBar
          reactions={[]}
          currentUserId="u1"
          onToggle={vi.fn()}
          getActorName={() => "Alice"}
        />
      </ReducedMotionProvider>,
    );
    const pickerButton = screen.getByRole("button", { name: "Add reaction" });
    expect(pickerButton.closest("[data-projection-id]")).toBeNull();

    // Async hydration (e.g. detail refetch after list cache initialData) must not animate pills in.
    rerender(
      <ReducedMotionProvider value={false}>
        <ReactionBar
          reactions={[
            ...initial,
            { id: "r2", actor_type: "member", actor_id: "u1", emoji: "🔥" },
          ]}
          currentUserId="u1"
          onToggle={vi.fn()}
          getActorName={() => "Alice"}
        />
      </ReducedMotionProvider>,
    );
    const thumbs = screen.getByRole("button", { name: /👍/ });
    const fire = screen.getByRole("button", { name: /🔥/ });
    expect(thumbs.className).not.toContain("animate-in");
    expect(fire.className).not.toContain("animate-in");
    expect(thumbs.closest("[data-projection-id]")).toBeNull();

    rerender(
      <ReducedMotionProvider value={false}>
        <ReactionBar
          reactions={initial}
          currentUserId="u1"
          onToggle={vi.fn()}
          getActorName={() => "Alice"}
          showPicker={false}
        />
      </ReducedMotionProvider>,
    );
    expect(screen.getAllByRole("button")).toHaveLength(1);
  });

  it("animates a brand-new pill only when the user just added it from this bar", () => {
    const initial = [
      { id: "r1", actor_type: "member", actor_id: "u1", emoji: "👍" },
    ];
    const onToggle = vi.fn();
    const { rerender } = render(
      <ReducedMotionProvider value={false}>
        <ReactionBar
          reactions={initial}
          currentUserId="u1"
          onToggle={onToggle}
          getActorName={() => "Alice"}
        />
      </ReducedMotionProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Add reaction" }));
    fireEvent.click(screen.getByRole("button", { name: "🎉" }));
    expect(onToggle).toHaveBeenCalledWith("🎉");

    rerender(
      <ReducedMotionProvider value={false}>
        <ReactionBar
          reactions={[
            ...initial,
            { id: "r2", actor_type: "member", actor_id: "u1", emoji: "🎉" },
          ]}
          currentUserId="u1"
          onToggle={onToggle}
          getActorName={() => "Alice"}
        />
      </ReducedMotionProvider>,
    );
    expect(screen.getByRole("button", { name: /🎉/ }).className).toContain("animate-in");
    expect(screen.getByRole("button", { name: /👍/ }).className).not.toContain("animate-in");
  });
});
