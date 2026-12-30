import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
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
    SpacePanelContent: ({ space }: { space: string | null }) => (
      <div data-testid={`panel-${space}`} data-fade={String(useContext(PanelScrollFadeContext))} />
    ),
  };
});
vi.mock("./app-shell-context", () => ({
  useAppShell: () => ({ space: "work", hasPanel: true }),
}));

afterEach(() => {
  vi.unstubAllGlobals();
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

  it("dismisses the sheet on a query-only change to the selected Inbox row", () => {
    state.pathname = "/acme/inbox";
    state.searchParams = new URLSearchParams("issue=ACME-1");
    state.openMobile = true;
    const { rerender } = renderWithI18n(<CompactNavSheet />);
    state.setOpenMobile.mockClear();

    state.searchParams = new URLSearchParams("issue=ACME-2");
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).toHaveBeenCalledWith(false);
  });

  it("keeps the sheet open when only an unrelated Inbox parameter changes", () => {
    state.pathname = "/acme/inbox";
    state.searchParams = new URLSearchParams("issue=ACME-1");
    state.openMobile = true;
    const { rerender } = renderWithI18n(<CompactNavSheet />);
    state.setOpenMobile.mockClear();

    state.searchParams = new URLSearchParams("issue=ACME-1&filter=unread");
    rerender(<CompactNavSheet />);
    expect(state.setOpenMobile).not.toHaveBeenCalled();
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
