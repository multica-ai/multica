import { act, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const tab = vi.hoisted(() => ({ url: "/acme/issues" as string | null, listeners: new Set<() => void>() }));

vi.mock("@/stores/tab-store", async () => {
  const { useSyncExternalStore } = await import("react");
  return {
    splitTabUrl: (url: string) => ({ pathname: url.split(/[?#]/)[0]! }),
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
  useQuery: () => ({ data: [] }),
}));
vi.mock("@multica/views/navigation", () => ({ useNavigation: () => ({ push: vi.fn() }) }));
vi.mock("@multica/views/invitations", () => ({ InvitationsPage: () => <div>invitations</div> }));
vi.mock("@multica/views/onboarding", () => ({ OnboardingFlow: () => <div>setup</div> }));
vi.mock("../platform/use-local-runtimes-pending", () => ({ useLocalRuntimesPending: () => false }));

import { useRenderedRouteStore } from "@/stores/rendered-route-store";
import { useWindowOverlayStore, type WindowOverlay as Overlay } from "@/stores/window-overlay-store";
import { WindowOverlay } from "./window-overlay";

const project = "/acme/projects/p-1";
/** What the navigation adapter does, in its order. */
const leave = (path: string, tabUrl = path) =>
  act(() => {
    useWindowOverlayStore.getState().close(path);
    tab.url = tabUrl;
    tab.listeners.forEach((listener) => listener());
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

    act(() => useRenderedRouteStore.getState().setPathname(project));
    expect(screen.queryByText(text)).not.toBeInTheDocument();
  });

  it("lets go when this window is not going there", () => {
    useWindowOverlayStore.getState().open({ type: "onboarding" });
    render(<WindowOverlay />);
    leave(project, "/acme/issues");
    expect(screen.queryByText("setup")).not.toBeInTheDocument();
  });

  it("closes at once without a destination", () => {
    useWindowOverlayStore.getState().open({ type: "new-workspace" });
    render(<WindowOverlay />);
    act(() => useWindowOverlayStore.getState().close());
    expect(screen.queryByText("setup")).not.toBeInTheDocument();
  });
});
