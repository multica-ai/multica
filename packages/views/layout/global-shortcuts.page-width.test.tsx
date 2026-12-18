import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render } from "@testing-library/react";
import { DEFAULT_APPEARANCE, useAppearanceStore } from "@multica/core/appearance";
import { I18nProvider } from "@multica/core/i18n/react";
import { configureShortcutPlatform } from "@multica/core/shortcuts";
import enSettings from "../locales/en/settings.json";
import { GlobalShortcuts } from "./global-shortcuts";

const h = vi.hoisted(() => ({
  toast: vi.fn(),
  guest: false,
}));

vi.mock("sonner", () => ({ toast: h.toast }));
vi.mock("@multica/core/chat", () => ({
  useChatStore: Object.assign(
    () => false,
    { getState: () => ({ floatingChatEnabled: false, toggle: vi.fn(), setOpen: vi.fn(), startNewChat: vi.fn() }) },
  ),
}));
vi.mock("@multica/core/modals", () => ({
  useModalStore: { getState: () => ({ modal: null, open: vi.fn() }) },
}));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => h.guest }));
vi.mock("@multica/core/paths", () => ({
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
  useSidebar: () => ({ toggleSidebar: vi.fn() }),
}));
vi.mock("../navigation", () => ({ useNavigation: () => ({ pathname: "/acme/issues/DEV-1", push: vi.fn(), back: vi.fn() }) }));
vi.mock("@multica/core/command-bar", () => ({
  useSearchStore: { getState: () => ({ toggle: vi.fn() }) },
}));

const TEST_RESOURCES = { en: { settings: enSettings } };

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

describe("cyclePageWidth global shortcut (Shift+W)", () => {
  beforeEach(() => {
    configureShortcutPlatform("macos");
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
    h.guest = false;
    h.toast.mockReset();
  });

  afterEach(() => {
    useAppearanceStore.setState(DEFAULT_APPEARANCE);
  });

  it("cycles page width standard -> wide -> full -> standard and toasts", () => {
    render(
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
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
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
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
      <I18nProvider locale="en" resources={TEST_RESOURCES}>
        <GlobalShortcuts />
      </I18nProvider>,
    );

    expect(pressShiftW()).toBe(true);
    expect(useAppearanceStore.getState().contentWidth).toBe("wide");
  });
});
