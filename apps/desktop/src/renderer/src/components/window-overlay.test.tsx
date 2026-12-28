import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactNode } from "react";
import { Button } from "@multica/ui/components/ui/button";
import { beforeEach, describe, expect, it, vi } from "vitest";

const tab = vi.hoisted(() => ({ url: "/acme/issues" as string | null, listeners: new Set<() => void>() }));

vi.mock("@/stores/tab-store", async (importOriginal) => {
  const { useSyncExternalStore } = await import("react");
  return {
    ...(await importOriginal<object>()),
    useActiveTabUrl: () =>
      useSyncExternalStore(
        (listener) => (tab.listeners.add(listener), () => tab.listeners.delete(listener)),
        () => tab.url,
      ),
  };
});
vi.mock("@multica/core/appearance", () => ({ useReducedMotion: () => true }));
vi.mock("@tanstack/react-query", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  useQuery: () => ({ data: [{ id: "ws-1" }] }),
}));
vi.mock("@multica/views/navigation", () => ({ useNavigation: () => ({ push: vi.fn() }) }));
vi.mock("@multica/views/invitations", () => ({ InvitationsPage: ({ onBack }: { onBack?: () => void }) => (
    <FlowStub onClose={onBack}>invitations</FlowStub>
  ),
 }));
vi.mock("@multica/views/onboarding", () => ({ OnboardingFlow: ({ onCancel }: { onCancel?: () => void }) => (
    <FlowStub onClose={onCancel}>setup</FlowStub>
  ),
 }));
vi.mock("../platform/use-local-runtimes-pending", () => ({ useLocalRuntimesPending: () => false }));

import { useRenderedRouteStore } from "@/stores/rendered-route-store";
import { useWindowOverlayStore, type WindowOverlay as Overlay } from "@/stores/window-overlay-store";
import { WindowOverlay } from "./window-overlay";

/** Hands the click event to its callback, as the real screens' buttons do. */
function FlowStub({ onClose, children }: { onClose?: () => void; children: ReactNode }) {
  return (
    <div>
      <span>{children}</span>
      {onClose && <Button onClick={onClose}>Close</Button>}
    </div>
  );
}

const project = "/acme/projects/p-1";
const goTo = (url: string) => {
  tab.url = url;
  tab.listeners.forEach((listener) => listener());
};
const paint = (pathname: string) => act(() => useRenderedRouteStore.getState().setPathname(pathname));
/** What the navigation adapter does, in its order. */
const leave = (path: string, tabUrl = path) =>
  act(() => {
    useWindowOverlayStore.getState().leaveFor(path);
    goTo(tabUrl);
  });

describe("WindowOverlay on the way to a page", () => {
  beforeEach(() => {
    tab.url = "/acme/issues";
    useRenderedRouteStore.setState({ pathname: "/acme/issues" });
    useWindowOverlayStore.setState({ overlay: null, leaving: null });
  });

  it.each<[Overlay, string]>([
    [{ type: "onboarding" }, "setup"],
    [{ type: "new-workspace" }, "setup"],
    [{ type: "invitations" }, "invitations"],
  ])("covers the previous page until the new one is painted (%o)", (overlay, text) => {
    useWindowOverlayStore.getState().open(overlay);
    render(<WindowOverlay />);
    leave(project);
    expect(screen.getByText(text)).toBeInTheDocument();

    paint(project);
    expect(screen.queryByText(text)).not.toBeInTheDocument();
  });

  it("lets go when this window is not going there", () => {
    useWindowOverlayStore.getState().open({ type: "onboarding" });
    render(<WindowOverlay />);
    leave(project, "/acme/issues");
    expect(screen.queryByText("setup")).not.toBeInTheDocument();
  });

  it("does not come back on a later visit to the same page", () => {
    useWindowOverlayStore.getState().open({ type: "onboarding" });
    render(<WindowOverlay />);
    leave(project);
    paint(project);

    act(() => goTo("/acme/issues"));
    paint("/acme/issues");
    act(() => goTo(project));
    expect(screen.queryByText("setup")).not.toBeInTheDocument();
  });

  it("does not come back after going elsewhere before arriving", () => {
    useWindowOverlayStore.getState().open({ type: "onboarding" });
    render(<WindowOverlay />);
    leave(project);
    act(() => goTo("/acme/inbox"));
    expect(screen.queryByText("setup")).not.toBeInTheDocument();

    act(() => goTo(project));
    expect(screen.queryByText("setup")).not.toBeInTheDocument();
  });

  it.each<[Overlay, string]>([
    [{ type: "new-workspace" }, "setup"],
    [{ type: "invitations" }, "invitations"],
  ])("closes at once from its own Close button (%o)", (overlay, text) => {
    useWindowOverlayStore.getState().open(overlay);
    render(<WindowOverlay />);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByText(text)).not.toBeInTheDocument();
    expect(useWindowOverlayStore.getState()).toMatchObject({ overlay: null, leaving: null });
  });
});
