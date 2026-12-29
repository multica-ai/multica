import { fireEvent } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { CompactInboxReturnContext } from "./compact-inbox-return";
import { CompactNavSheet } from "./compact-nav-sheet";

const state = vi.hoisted(() => ({
  pathname: "/acme/issues",
  searchParams: new URLSearchParams(),
  isCompact: true,
  openMobile: false,
  setOpenMobile: vi.fn(),
}));

vi.mock("../navigation", () => ({
  useNavigation: () => ({ pathname: state.pathname, searchParams: state.searchParams }),
}));
vi.mock("@multica/ui/components/ui/sidebar", () => ({
  useSidebar: () => ({
    isCompact: state.isCompact,
    openMobile: state.openMobile,
    setOpenMobile: state.setOpenMobile,
  }),
}));
vi.mock("./app-rail", () => ({
  AppRail: ({ footerSlot, showLabels }: { footerSlot?: React.ReactNode; showLabels?: boolean }) => (
    <nav data-testid="rail" data-show-labels={String(!!showLabels)}>{footerSlot}</nav>
  ),
}));
vi.mock("./space-panel", async () => {
  const { useContext } = await import("react");
  const { PanelScrollFadeContext } = await import("./panel-nav");
  return {
    SpacePanelContent: ({ space }: { space: string | null }) => {
      const rememberReturn = useContext(CompactInboxReturnContext);
      return (
        <div data-testid={`panel-${space}`} data-fade={String(useContext(PanelScrollFadeContext))}>
          <button type="button" onClick={() => rememberReturn?.("/acme/inbox?issue=ACME-1")}>
            Open sample notification
          </button>
        </div>
      );
    },
  };
});
vi.mock("./app-shell-context", () => ({
  useAppShell: () => ({ space: "work", hasPanel: true }),
}));

afterEach(() => {
  vi.unstubAllGlobals();
  window.history.replaceState(null, "", "/");
});

beforeEach(() => {
  state.pathname = "/acme/issues";
  state.searchParams = new URLSearchParams();
  state.isCompact = true;
  state.openMobile = false;
  state.setOpenMobile.mockClear();
});

// The sheet covers the page on a phone: a tap that navigates but leaves it
// open renders the destination underneath and reads as a dead tap.
describe("CompactNavSheet dismissal", () => {
  it("dismisses the sheet once the route changes", () => {
    const { rerender } = renderWithI18n(<CompactNavSheet />);
    state.setOpenMobile.mockClear();

    state.pathname = "/acme/inbox";
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).toHaveBeenCalledWith(false);
  });

  it("restores the sheet on the history entry that opened an Inbox notification", () => {
    const source = "/acme/issues?view=mine";
    window.history.replaceState({ routerState: "keep" }, "", source);
    state.searchParams = new URLSearchParams("view=mine");
    state.openMobile = true;
    const { getByRole, rerender } = renderWithI18n(<CompactNavSheet restoreInboxOnBack />);
    fireEvent.click(getByRole("button", { name: "Open sample notification" }));
    const sourceState = window.history.state;
    expect(sourceState.routerState).toBe("keep");

    state.pathname = "/acme/inbox";
    state.searchParams = new URLSearchParams("issue=ACME-1");
    window.history.pushState(null, "", "/acme/inbox?issue=ACME-1");
    rerender(<CompactNavSheet restoreInboxOnBack />);
    expect(state.setOpenMobile).toHaveBeenLastCalledWith(false);

    state.pathname = "/acme/issues";
    state.searchParams = new URLSearchParams("view=mine");
    window.history.replaceState(sourceState, "", source);
    rerender(<CompactNavSheet restoreInboxOnBack />);
    expect(state.setOpenMobile).toHaveBeenLastCalledWith(true);

    state.pathname = "/acme/inbox";
    state.searchParams = new URLSearchParams("issue=ACME-1");
    window.history.replaceState(null, "", "/acme/inbox?issue=ACME-1");
    rerender(<CompactNavSheet restoreInboxOnBack />);
    state.pathname = "/acme/issues";
    state.searchParams = new URLSearchParams("view=mine");
    window.history.pushState(null, "", source);
    rerender(<CompactNavSheet restoreInboxOnBack />);
    expect(state.setOpenMobile).toHaveBeenLastCalledWith(false);
  });

  it("dismisses a notification opened by a router with a static browser URL", () => {
    const rendererState = { renderer: "keep" };
    window.history.replaceState(rendererState, "", "/index.html");
    const rendererUrl = window.location.href;
    state.openMobile = true;
    const { getByRole, rerender } = renderWithI18n(<CompactNavSheet />);

    fireEvent.click(getByRole("button", { name: "Open sample notification" }));
    state.pathname = "/acme/inbox";
    state.searchParams = new URLSearchParams("issue=ACME-1");
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).toHaveBeenLastCalledWith(false);
    expect(window.history.state).toEqual(rendererState);

    window.history.replaceState({ ...rendererState, multicaCompactInboxReturn: rendererUrl }, "");
    state.pathname = "/acme/issues";
    state.searchParams = new URLSearchParams();
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).toHaveBeenLastCalledWith(false);
    expect(window.location.href).toBe(rendererUrl);
  });

  it("dismisses the sheet on a query-only change to the selected Inbox row", () => {
    state.pathname = "/acme/inbox";
    const { rerender } = renderWithI18n(<CompactNavSheet />);
    state.setOpenMobile.mockClear();

    state.searchParams = new URLSearchParams("issue=ACME-1");
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).toHaveBeenCalledWith(false);
  });

  it("does not re-dismiss while the route holds still", () => {
    const { rerender } = renderWithI18n(<CompactNavSheet />);
    state.setOpenMobile.mockClear();

    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).not.toHaveBeenCalled();
  });
});

describe("CompactNavSheet content", () => {
  it("holds the rail with visible labels and the current space's panel", () => {
    state.openMobile = true;
    const { getByTestId } = renderWithI18n(<CompactNavSheet />);
    expect(getByTestId("rail")).toHaveAttribute("data-show-labels", "true");
    expect(getByTestId("panel-work")).toBeInTheDocument();
  });

  it("forwards railFooterSlot into the embedded AppRail", () => {
    state.openMobile = true;
    const { getByTestId } = renderWithI18n(
      <CompactNavSheet railFooterSlot={<button type="button" data-testid="drawer-footer-slot" />} />,
    );
    expect(getByTestId("drawer-footer-slot")).toBeInTheDocument();
  });

  it("renders nothing above the compact breakpoint", () => {
    state.isCompact = false;
    state.openMobile = true;
    const { queryByTestId } = renderWithI18n(<CompactNavSheet />);
    expect(queryByTestId("rail")).toBeNull();
  });

  // Some Android WebViews paint the scroll-fade mask as a black block over
  // the panel rows, so touch screens drop it inside the sheet.
  it.each([
    { pointer: "coarse", fade: "false" },
    { pointer: "fine", fade: "true" },
  ])("sets the panel scroll fade to $fade on a $pointer pointer", ({ pointer, fade }) => {
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === `(pointer: ${pointer})`,
    }));
    state.openMobile = true;
    const { getByTestId } = renderWithI18n(<CompactNavSheet />);
    expect(getByTestId("panel-work")).toHaveAttribute("data-fade", fade);
  });
});
