import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, screen } from "@testing-library/react";

const state = vi.hoisted(() => ({
  onboarded: false,
  replace: vi.fn(),
  push: vi.fn(),
  complete: null as null | ((ws: unknown, destination: unknown) => void),
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ replace: state.replace, push: state.push }),
}));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: (selector: (s: unknown) => unknown) =>
    selector({ user: { id: "user-1" }, isLoading: false }),
}));
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useHasOnboarded: () => state.onboarded,
}));
vi.mock("@multica/core/workspace", () => ({
  useWorkspaceList: () => ({ workspaces: [], ready: true }),
}));
vi.mock("@multica/views/onboarding", () => ({
  CliInstallInstructions: () => null,
  OnboardingFlow: ({ onComplete }: { onComplete: typeof state.complete }) => {
    state.complete = onComplete;
    return <div>setup</div>;
  },
}));

import OnboardingPage from "./page";

describe("OnboardingPage", () => {
  beforeEach(() => {
    state.onboarded = false;
    state.replace.mockReset();
    state.push.mockReset();
  });

  it("keeps the last step on screen until the first project opens", () => {
    const view = render(<OnboardingPage />);
    act(() =>
      state.complete?.({ slug: "acme" }, { kind: "project", projectId: "p-1" }),
    );
    state.onboarded = true;
    view.rerender(<OnboardingPage />);

    expect(screen.getByText("setup")).toBeInTheDocument();
    expect(state.push).toHaveBeenCalledWith("/acme/projects/p-1");
    expect(state.replace).not.toHaveBeenCalled();
  });

  it("does not show setup to someone who finished it before", () => {
    state.onboarded = true;
    render(<OnboardingPage />);

    expect(screen.queryByText("setup")).not.toBeInTheDocument();
    expect(state.replace).toHaveBeenCalled();
  });
});
