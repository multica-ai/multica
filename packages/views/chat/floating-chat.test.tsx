import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { FloatingChat } from "./floating-chat";

const h = vi.hoisted(() => ({
  chat: {
    floatingChatEnabled: true,
    isOpen: false,
    setOpen: vi.fn(),
  },
  isMobile: false as boolean | undefined,
  isCoarsePointer: false,
  guest: false,
}));

vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (selector: (state: typeof h.chat) => unknown) => selector(h.chat),
    { getState: () => h.chat },
  ),
}));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-test" }),
  useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
}));
vi.mock("@multica/core/permissions", () => ({
  useIsGuest: () => h.guest,
}));
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useMobileBreakpoint: () => h.isMobile,
  useIsCoarsePointer: () => h.isCoarsePointer,
}));
vi.mock("./components/chat-window", () => ({
  ChatWindow: () => <div data-testid="chat-window" />,
}));
vi.mock("./components/chat-fab", () => ({
  ChatFab: () => <div data-testid="chat-fab" />,
}));

function renderOverlay(pathname = "/acme/issues") {
  const adapter: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname,
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
  return render(
    <NavigationProvider value={adapter}>
      <FloatingChat />
    </NavigationProvider>,
  );
}

beforeEach(() => {
  h.chat.floatingChatEnabled = true;
  h.chat.isOpen = false;
  h.chat.setOpen.mockClear();
  h.isMobile = false;
  h.isCoarsePointer = false;
  h.guest = false;
});

describe("FloatingChat", () => {
  it("mounts ChatWindow and ChatFab on desktop wide viewports", () => {
    renderOverlay();

    expect(screen.getByTestId("chat-window")).toBeInTheDocument();
    expect(screen.getByTestId("chat-fab")).toBeInTheDocument();
  });

  it("keeps ChatWindow and ChatFab mounted on portrait phones and preserves persisted isOpen", () => {
    h.isMobile = true;
    h.isCoarsePointer = true;
    h.chat.isOpen = true;
    renderOverlay();

    expect(screen.getByTestId("chat-window")).toBeInTheDocument();
    expect(screen.getByTestId("chat-fab")).toBeInTheDocument();
    expect(h.chat.setOpen).not.toHaveBeenCalled();
  });

  it("does not clear persisted isOpen during hydration before viewport width resolves", () => {
    h.isMobile = undefined;
    h.isCoarsePointer = true;
    h.chat.isOpen = true;
    renderOverlay();

    expect(h.chat.setOpen).not.toHaveBeenCalled();
  });

  it("suppresses the overlay and clears stale isOpen on wide touch viewports (>= md, coarse pointer)", () => {
    h.isMobile = false;
    h.isCoarsePointer = true;
    h.chat.isOpen = true;

    const { container } = renderOverlay();

    expect(container).toBeEmptyDOMElement();
    expect(h.chat.setOpen).toHaveBeenCalledWith(false);
  });
});
