import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import { openCreateIssueWithPreference } from "@multica/core/issues/stores";
import { useRef } from "react";
import enSettings from "../locales/en/settings.json";
import { useChatInputFocus } from "../chat/components/use-chat-input-focus";
import { AppShellProvider } from "./app-shell-context";
import { GlobalShortcuts } from "./global-shortcuts";

// The floating chat overlay is reachable from the keyboard (MUL-5522). What
// matters is not just "the chord calls toggle", but that it stays a no-op —
// without swallowing the keypress — everywhere the overlay cannot exist.
const h = vi.hoisted(() => ({
  chat: {
    floatingChatEnabled: true,
    isOpen: false,
    activeSessionId: null as string | null,
    toggle: vi.fn(),
    setOpen: vi.fn(),
    setActiveSession: vi.fn(),
    startNewChat: vi.fn(),
    composerFocusRequest: null as { id: number; sessionId: string; surface: "page" | "window" } | null,
    dropComposerFocusRequest: vi.fn(),
  },
  navigation: {
    pathname: "/acme/issues",
    searchParams: new URLSearchParams(),
    push: vi.fn(),
    back: vi.fn(),
  },
  toggleSidebar: vi.fn(),
  searchToggle: vi.fn(),
  toast: vi.fn(),
  guest: false,
  viewportWidth: 1280,
  coarsePointer: false,
}));

vi.mock("sonner", () => ({ toast: h.toast }));

vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    (selector: (state: typeof h.chat) => unknown) => selector(h.chat),
    { getState: () => h.chat },
  ),
}));
vi.mock("@multica/core/issues/stores", () => ({
  openCreateIssueWithPreference: vi.fn(),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ modal: null }) },
}));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => h.guest }));
vi.mock("@multica/core/paths", () => ({
  spaceForPath: () => "work",
  useCurrentWorkspace: () => ({ id: "ws-1" }),
  useWorkspacePaths: () => ({
    inbox: () => "/acme/inbox",
    chat: () => "/acme/chat",
    myIssues: () => "/acme/my-issues",
    issues: () => "/acme/issues",
    projects: () => "/acme/projects",
    autopilots: () => "/acme/autopilots",
    agents: () => "/acme/agents",
    squads: () => "/acme/squads",
    usage: () => "/acme/usage",
    runtimes: () => "/acme/runtimes",
    skills: () => "/acme/skills",
    settings: () => "/acme/settings",
  }),
}));
vi.mock("@multica/ui/components/ui/sidebar", () => ({
  useSidebar: () => ({ toggleSidebar: h.toggleSidebar }),
  useSidebarSafe: () => ({ toggleSidebar: h.toggleSidebar, open: true, isCompact: false, setOpen: vi.fn() }),
}));
vi.mock("../navigation", () => ({ useNavigation: () => h.navigation }));
vi.mock("@multica/core/command-bar", () => ({
  useSearchStore: { getState: () => ({ toggle: h.searchToggle }) },
}));

/** Mod+J on macOS, dispatched the way a real keypress reaches the document. */
function pressToggleChat(target: EventTarget = document): boolean {
  const event = new KeyboardEvent("keydown", {
    key: "j",
    metaKey: true,
    bubbles: true,
    cancelable: true,
  });
  target.dispatchEvent(event);
  return event.defaultPrevented;
}

/** Shift+Mod+J on macOS: Shift turns the logical key into "J". */
function pressNewChat(target: EventTarget = document): boolean {
  const event = new KeyboardEvent("keydown", {
    key: "J",
    metaKey: true,
    shiftKey: true,
    bubbles: true,
    cancelable: true,
  });
  target.dispatchEvent(event);
  return event.defaultPrevented;
}

const originalInnerWidth = window.innerWidth;
const originalDesktopAPI = (window as { desktopAPI?: unknown }).desktopAPI;

function syncViewport() {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: h.viewportWidth,
  });
  vi.spyOn(window, "matchMedia").mockImplementation((query: string) => ({
    matches: query === "(pointer: coarse)" ? h.coarsePointer : h.viewportWidth < 768,
    media: query,
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  }) as MediaQueryList);
}

beforeEach(() => {
  // Pin the platform: jsdom's user agent reports the host OS, so Command vs
  // Control would otherwise depend on where the suite runs.
  configureShortcutPlatform("macos");
  h.chat.floatingChatEnabled = true;
  h.chat.isOpen = false;
  h.chat.activeSessionId = null;
  h.chat.composerFocusRequest = null;
  h.navigation.pathname = "/acme/issues";
  h.navigation.searchParams = new URLSearchParams();
  h.guest = false;
  h.viewportWidth = 1280;
  h.coarsePointer = false;
  syncViewport();
});

afterEach(() => {
  Object.defineProperty(window, "innerWidth", {
    configurable: true,
    writable: true,
    value: originalInnerWidth,
  });
  if (originalDesktopAPI === undefined) {
    delete (window as { desktopAPI?: unknown }).desktopAPI;
  } else {
    (window as { desktopAPI?: unknown }).desktopAPI = originalDesktopAPI;
  }
  configureShortcutPlatform(null);
  vi.restoreAllMocks();
  vi.clearAllMocks();
});

describe("composer focus request guard", () => {
  it.each([false, true])("drops a superseded request in the shell with 1.0 %s", (v1Enabled) => {
    const shell = () => (
      <AppShellProvider v1Enabled={v1Enabled}>
        <GlobalShortcuts />
      </AppShellProvider>
    );
    const { rerender } = render(shell());
    h.chat.composerFocusRequest = { id: 7, sessionId: "B", surface: "page" };

    // The pick's own navigation lands: the request is still wanted.
    h.navigation.pathname = "/acme/chat";
    h.navigation.searchParams = new URLSearchParams("session=B");
    rerender(shell());
    expect(h.chat.dropComposerFocusRequest).not.toHaveBeenCalled();

    h.navigation.pathname = "/acme/issues";
    h.navigation.searchParams = new URLSearchParams();
    rerender(shell());
    expect(h.chat.dropComposerFocusRequest).toHaveBeenCalledExactlyOnceWith(7);
  });
});

describe("chat toggle shortcut", () => {
  it("lets C create an issue after the focused floating composer closes", () => {
    function Composer({ isOpen }: { isOpen: boolean }) {
      const windowRef = useRef<HTMLDivElement>(null);
      useChatInputFocus(isOpen, windowRef);
      return <div ref={windowRef} inert={!isOpen}><div data-testid="composer" contentEditable tabIndex={0} /></div>;
    }
    const { getByTestId, rerender } = render(<><GlobalShortcuts /><Composer isOpen /></>);
    const editor = getByTestId("composer");
    editor.focus();
    expect(document.activeElement).toBe(editor);

    const pressCreate = () => document.activeElement?.dispatchEvent(new KeyboardEvent("keydown", {
      key: "c", bubbles: true, cancelable: true,
    }));
    pressCreate();
    expect(openCreateIssueWithPreference).not.toHaveBeenCalled();

    rerender(<><GlobalShortcuts /><Composer isOpen={false} /></>);
    expect(document.activeElement).toBe(document.body);
    expect(getByTestId("composer").parentElement).toHaveAttribute("inert");
    pressCreate();
    expect(openCreateIssueWithPreference).toHaveBeenCalledTimes(1);
  });

  it("leaves C unclaimed for a guest, who cannot create issues (MUL-9420)", () => {
    h.guest = true;
    render(<GlobalShortcuts />);
    const event = new KeyboardEvent("keydown", { key: "c", bubbles: true, cancelable: true });
    document.dispatchEvent(event);

    expect(event.defaultPrevented).toBe(false);
    expect(openCreateIssueWithPreference).not.toHaveBeenCalled();
  });

  it("toggles the floating window and consumes the chord", () => {
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(true);
    expect(h.chat.toggle).toHaveBeenCalledTimes(1);
  });

  it("still fires while the caret is inside a text input", () => {
    render(<GlobalShortcuts />);
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();

    expect(pressToggleChat(input)).toBe(true);
    expect(h.chat.toggle).toHaveBeenCalledTimes(1);

    input.remove();
  });

  it("leaves the chord alone on the Chat tab, where the overlay is suppressed", () => {
    h.navigation.pathname = "/acme/chat";
    render(<GlobalShortcuts />);

    // Not prevented: an action that cannot run must not swallow the keypress.
    expect(pressToggleChat()).toBe(false);
    expect(h.chat.toggle).not.toHaveBeenCalled();
  });

  it("leaves the chord alone when the floating window is turned off", () => {
    h.chat.floatingChatEnabled = false;
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(false);
    expect(h.chat.toggle).not.toHaveBeenCalled();
  });

  it("leaves both chat chords alone for a guest, who has no floating chat", () => {
    h.guest = true;
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(false);
    expect(pressNewChat()).toBe(false);
    expect(h.chat.toggle).not.toHaveBeenCalled();
    expect(h.chat.startNewChat).not.toHaveBeenCalled();
  });

  it("leaves both chat chords alone on wide touch viewports (>= md, coarse pointer)", () => {
    h.viewportWidth = 951;
    h.coarsePointer = true;
    syncViewport();
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(false);
    expect(pressNewChat()).toBe(false);
    expect(h.chat.toggle).not.toHaveBeenCalled();
    expect(h.chat.startNewChat).not.toHaveBeenCalled();
  });

  it("keeps chat chords active in touch-primary Electron Desktop app (>= md, coarse pointer)", () => {
    (window as { desktopAPI?: unknown }).desktopAPI = {};
    h.viewportWidth = 1280;
    h.coarsePointer = true;
    syncViewport();
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(true);
    expect(pressNewChat()).toBe(true);
    expect(h.chat.toggle).toHaveBeenCalledTimes(1);
    expect(h.chat.startNewChat).toHaveBeenCalledTimes(1);
  });

  it("keeps chat chords active on portrait phones (< md, coarse pointer) where the FAB is present", () => {
    h.viewportWidth = 390;
    h.coarsePointer = true;
    syncViewport();
    render(<GlobalShortcuts />);

    expect(pressToggleChat()).toBe(true);
    expect(h.chat.toggle).toHaveBeenCalledTimes(1);
  });

  it("reads the preference at press time, not at mount", () => {
    render(<GlobalShortcuts />);

    h.chat.floatingChatEnabled = false;
    expect(pressToggleChat()).toBe(false);

    h.chat.floatingChatEnabled = true;
    expect(pressToggleChat()).toBe(true);
    expect(h.chat.toggle).toHaveBeenCalledTimes(1);
  });

  it("does not confuse the chat chord with the other global bindings", () => {
    render(<GlobalShortcuts />);

    document.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "b",
        metaKey: true,
        bubbles: true,
        cancelable: true,
      }),
    );
    expect(h.toggleSidebar).toHaveBeenCalledTimes(1);
    expect(h.chat.toggle).not.toHaveBeenCalled();
  });
});

describe("new chat shortcut", () => {
  it("starts a new chat instead of reopening the last one", () => {
    h.chat.activeSessionId = "session-1";
    render(<GlobalShortcuts />);

    expect(pressNewChat()).toBe(true);
    expect(h.chat.startNewChat).toHaveBeenCalledTimes(1);
    expect(h.chat.toggle).not.toHaveBeenCalled();
  });

  it("switches an open window from another chat to a new one", () => {
    h.chat.isOpen = true;
    h.chat.activeSessionId = "session-1";
    render(<GlobalShortcuts />);

    expect(pressNewChat()).toBe(true);
    expect(h.chat.startNewChat).toHaveBeenCalledTimes(1);
    expect(h.chat.setOpen).not.toHaveBeenCalled();
  });

  it("closes the window while it shows the new chat, like Ask Multica", () => {
    h.chat.isOpen = true;
    h.chat.activeSessionId = null;
    render(<GlobalShortcuts />);

    expect(pressNewChat()).toBe(true);
    expect(h.chat.setOpen).toHaveBeenCalledWith(false);
    expect(h.chat.startNewChat).not.toHaveBeenCalled();
  });

  it("still fires while the caret is inside a text input", () => {
    render(<GlobalShortcuts />);
    const input = document.createElement("input");
    document.body.appendChild(input);
    input.focus();

    expect(pressNewChat(input)).toBe(true);
    expect(h.chat.startNewChat).toHaveBeenCalledTimes(1);

    input.remove();
  });

  it("leaves the chord alone where the floating window is unavailable", () => {
    h.navigation.pathname = "/acme/chat";
    const { unmount } = render(<GlobalShortcuts />);
    expect(pressNewChat()).toBe(false);
    unmount();

    h.navigation.pathname = "/acme/issues";
    h.chat.floatingChatEnabled = false;
    render(<GlobalShortcuts />);
    expect(pressNewChat()).toBe(false);
    expect(h.chat.startNewChat).not.toHaveBeenCalled();
  });

  it("routes toggleChat and newChat directly to the visible Chat page under Multica 1.0", () => {
    h.chat.toggle.mockClear();
    h.chat.startNewChat.mockClear();
    h.chat.setActiveSession.mockClear();
    h.navigation.push.mockClear();
    h.navigation.pathname = "/acme/issues";

    render(
      <AppShellProvider v1Enabled>
        <GlobalShortcuts />
      </AppShellProvider>,
    );

    // With no active session, Mod+J opens Chat straight into a ready composer (?new=1).
    expect(pressToggleChat()).toBe(true);
    expect(h.navigation.push).toHaveBeenCalledWith("/acme/chat?new=1");
    expect(h.chat.toggle).not.toHaveBeenCalled();

    // With an active session, Mod+J resumes that session.
    h.chat.activeSessionId = "sess-42";
    h.navigation.push.mockClear();
    expect(pressToggleChat()).toBe(true);
    expect(h.navigation.push).toHaveBeenCalledWith("/acme/chat?session=sess-42");

    // Shift+Mod+J always clears active session and lands straight in a new composer.
    h.navigation.push.mockClear();
    expect(pressNewChat()).toBe(true);
    expect(h.chat.setActiveSession).toHaveBeenCalledWith(null);
    expect(h.navigation.push).toHaveBeenCalledWith("/acme/chat?new=1");
    expect(h.chat.startNewChat).not.toHaveBeenCalled();
  });
});

describe("cyclePageWidth global shortcut (Shift+W)", () => {
  const settingsResources = { en: { settings: enSettings } };

  function pressShiftW(target: EventTarget = document): boolean {
    const event = new KeyboardEvent("keydown", {
      key: "W",
      shiftKey: true,
      bubbles: true,
      cancelable: true,
    });
    target.dispatchEvent(event);
    return event.defaultPrevented;
  }

  beforeEach(() => {
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
    h.guest = false;
    h.toast.mockReset();
  });

  afterEach(() => {
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
  });

  it("cycles page width standard -> wide -> full -> standard and toasts", () => {
    render(
      <I18nProvider locale="en" resources={settingsResources}>
        <GlobalShortcuts />
      </I18nProvider>,
    );

    expect(pressShiftW()).toBe(true);
    expect(useAppearanceStore.getState().contentWidth).toBe("wide");
    expect(h.toast).toHaveBeenLastCalledWith("Page width: Wide", { id: "content-width-toast" });

    expect(pressShiftW()).toBe(true);
    expect(useAppearanceStore.getState().contentWidth).toBe("full");
    expect(h.toast).toHaveBeenLastCalledWith("Page width: Full", { id: "content-width-toast" });

    expect(pressShiftW()).toBe(true);
    expect(useAppearanceStore.getState().contentWidth).toBe("standard");
    expect(h.toast).toHaveBeenLastCalledWith("Page width: Standard", { id: "content-width-toast" });
  });

  it("ignores Shift+W inside editable inputs", () => {
    render(
      <I18nProvider locale="en" resources={settingsResources}>
        <GlobalShortcuts />
        <input data-testid="editor" />
      </I18nProvider>,
    );

    const input = document.querySelector("input")!;
    expect(pressShiftW(input)).toBe(false);
    expect(useAppearanceStore.getState().contentWidth).toBe("standard");
  });

  it("remains available for guests as a device-local reading preference", () => {
    h.guest = true;
    render(
      <I18nProvider locale="en" resources={settingsResources}>
        <GlobalShortcuts />
      </I18nProvider>,
    );

    expect(pressShiftW()).toBe(true);
    expect(useAppearanceStore.getState().contentWidth).toBe("wide");
  });
});
