import { render } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  configureShortcutPlatform,
  createShortcutChord,
  useShortcutStore,
} from "@multica/core/shortcuts";
import { useModalStore } from "@multica/core/modals";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { GlobalShortcuts } from "../../layout/global-shortcuts";
import {
  isChatSwitchTarget,
  stepChat,
  useChatSwitchShortcuts,
  type ChatStep,
  type ChatSwitchScope,
} from "./use-chat-switch-shortcuts";

// GlobalShortcuts is mounted beside the chat keys to prove the two share
// ⌘[ / ⌘] without both acting; stub what it reads at render time.
vi.mock("@multica/ui/components/ui/sidebar", () => ({
  useSidebar: () => ({ toggleSidebar: vi.fn() }),
}));
vi.mock("@multica/core/chat", () => ({
  useChatStore: { getState: () => ({ floatingChatEnabled: false }) },
}));
vi.mock("@multica/core/permissions", () => ({ useIsGuest: () => false }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "w" }),
  useWorkspacePaths: () => ({
    inbox: () => "/w/inbox",
    chat: () => "/w/chat",
    myIssues: () => "/w/my-issues",
    issues: () => "/w/issues",
    projects: () => "/w/projects",
    autopilots: () => "/w/autopilots",
    agents: () => "/w/agents",
    squads: () => "/w/squads",
    usage: () => "/w/usage",
    runtimes: () => "/w/runtimes",
    skills: () => "/w/skills",
    settings: () => "/w/settings",
  }),
}));

describe("stepChat", () => {
  const ids = ["a", "b", "c"];

  it("moves one place up or down from the open chat", () => {
    expect(stepChat(ids, "b", "next")).toBe("c");
    expect(stepChat(ids, "b", "previous")).toBe("a");
  });

  it("stops at the top and the bottom instead of wrapping", () => {
    expect(stepChat(ids, "a", "previous")).toBeNull();
    expect(stepChat(ids, "c", "next")).toBeNull();
  });

  it("starts at the top going down, or the bottom going up, when no listed chat is open", () => {
    // A new chat, or an archived one the list leaves out.
    expect(stepChat(ids, null, "next")).toBe("a");
    expect(stepChat(ids, null, "previous")).toBe("c");
    expect(stepChat(ids, "archived", "next")).toBe("a");
    expect(stepChat(ids, "archived", "previous")).toBe("c");
  });

  it("does nothing with an empty list", () => {
    expect(stepChat([], null, "next")).toBeNull();
    expect(stepChat([], "a", "previous")).toBeNull();
  });
});

describe("isChatSwitchTarget", () => {
  afterEach(() => {
    document.body.innerHTML = "";
  });

  it("gives the window and the peek what happens inside them, and the page the rest", () => {
    document.body.innerHTML = `
      <main><button id="page-button"></button></main>
      <div data-chat-switch-scope="window" id="window"><button id="in-window"></button></div>
      <div data-chat-switch-scope="peek" id="peek"><button id="in-peek"></button></div>`;
    const byId = (id: string) => document.getElementById(id)!;
    expect(isChatSwitchTarget(byId("page-button"), "page", null)).toBe(true);
    expect(isChatSwitchTarget(document.body, "page", null)).toBe(true);
    expect(isChatSwitchTarget(byId("in-window"), "page", null)).toBe(false);
    expect(isChatSwitchTarget(byId("in-window"), "window", byId("window"))).toBe(true);
    expect(isChatSwitchTarget(byId("in-peek"), "window", byId("window"))).toBe(false);
    expect(isChatSwitchTarget(byId("page-button"), "window", byId("window"))).toBe(false);
    expect(isChatSwitchTarget(byId("in-peek"), "peek", byId("peek"))).toBe(true);
    expect(isChatSwitchTarget(byId("in-window"), "window", null)).toBe(false);
  });
});

function makeAdapter(): NavigationAdapter {
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    forward: vi.fn(),
    pathname: "/w/chat",
    searchParams: new URLSearchParams(),
    hash: "",
    getShareableUrl: (path) => path,
  };
}

function Surface({
  scope,
  enabled = true,
  onStep,
}: {
  scope: ChatSwitchScope;
  enabled?: boolean;
  onStep: (step: ChatStep) => void;
}) {
  const rootRef = useRef<HTMLDivElement>(null);
  useChatSwitchShortcuts({ scope, enabled, rootRef, onStep });
  const root = (
    <div>
      <div data-mc="chat-input">
        <div contentEditable suppressContentEditableWarning data-testid="composer">
          Draft
        </div>
      </div>
      <input data-testid="rename" />
      <button type="button" data-testid="row">
        Row
      </button>
    </div>
  );
  return scope === "page" ? (
    root
  ) : (
    <div ref={rootRef} data-chat-switch-scope={scope}>
      {root}
    </div>
  );
}

function press(
  target: EventTarget,
  key: string,
  fields: KeyboardEventInit = {},
): KeyboardEvent {
  const event = new KeyboardEvent("keydown", {
    key,
    metaKey: true,
    bubbles: true,
    cancelable: true,
    ...fields,
  });
  target.dispatchEvent(event);
  return event;
}

describe("useChatSwitchShortcuts", () => {
  let onStep: ReturnType<typeof vi.fn<(step: ChatStep) => void>>;
  let adapter: NavigationAdapter;

  function renderSurface(scope: ChatSwitchScope, enabled = true) {
    adapter = makeAdapter();
    return render(
      <NavigationProvider value={adapter}>
        <GlobalShortcuts />
        <Surface scope={scope} enabled={enabled} onStep={onStep} />
        <button type="button" data-testid="outside">
          Outside
        </button>
      </NavigationProvider>,
    );
  }

  beforeEach(() => {
    configureShortcutPlatform("macos");
    onStep = vi.fn();
  });

  afterEach(() => {
    configureShortcutPlatform(null);
    useShortcutStore.getState().resetAll();
    useModalStore.setState({ modal: null });
    document.body.innerHTML = "";
  });

  it("steps from the compose box, and Go back / Go forward stay out of it", () => {
    const view = renderSurface("page");
    const composer = view.getByTestId("composer");
    const previous = press(composer, "[");
    const next = press(composer, "]");
    expect(onStep.mock.calls).toEqual([["previous"], ["next"]]);
    expect(previous.defaultPrevented).toBe(true);
    expect(next.defaultPrevented).toBe(true);
    expect(adapter.back).not.toHaveBeenCalled();
    expect(adapter.forward).not.toHaveBeenCalled();
  });

  it("takes Ctrl+[ and Ctrl+] on Windows and Linux", () => {
    configureShortcutPlatform("windows");
    const view = renderSurface("page");
    const composer = view.getByTestId("composer");
    press(composer, "[", { metaKey: false, ctrlKey: true });
    press(composer, "]", { metaKey: false, ctrlKey: true });
    // Command on Windows is the Windows key, not this action.
    press(composer, "]", { metaKey: true });
    expect(onStep.mock.calls).toEqual([["previous"], ["next"]]);
  });

  it("works on the Chat page wherever the focus is, the body included", () => {
    const view = renderSurface("page");
    press(view.getByTestId("row"), "]");
    press(document.body, "[");
    expect(onStep.mock.calls).toEqual([["next"], ["previous"]]);
    expect(adapter.back).not.toHaveBeenCalled();
  });

  it("leaves the keys to Go back / Go forward when the surface is off", () => {
    const view = renderSurface("page", false);
    press(document.body, "[");
    press(view.getByTestId("row"), "]");
    expect(onStep).not.toHaveBeenCalled();
    expect(adapter.back).toHaveBeenCalledTimes(1);
    expect(adapter.forward).toHaveBeenCalledTimes(1);
  });

  it("acts in the window only while the focus is inside it", () => {
    const view = renderSurface("window");
    press(view.getByTestId("composer"), "]");
    expect(onStep.mock.calls).toEqual([["next"]]);
    // Outside the window the page keeps Go back.
    const outside = press(view.getByTestId("outside"), "[");
    expect(onStep).toHaveBeenCalledTimes(1);
    expect(outside.defaultPrevented).toBe(true);
    expect(adapter.back).toHaveBeenCalledTimes(1);
  });

  it("acts in the peek only while the focus is inside it", () => {
    const view = renderSurface("peek");
    press(view.getByTestId("row"), "[");
    press(view.getByTestId("outside"), "]");
    expect(onStep.mock.calls).toEqual([["previous"]]);
    expect(adapter.forward).toHaveBeenCalledTimes(1);
  });

  it("leaves other fields, popups, dialogs, the recorder and IME composition alone", () => {
    const view = renderSurface("page");
    // Renaming a chat: the input keeps its keys, and Go back stays out of an input too.
    const rename = press(view.getByTestId("rename"), "]");
    expect(rename.defaultPrevented).toBe(false);

    const menu = document.createElement("div");
    menu.setAttribute("role", "menu");
    const item = document.createElement("button");
    menu.append(item);
    document.body.append(menu);
    press(item, "]");

    const recorder = document.createElement("button");
    recorder.setAttribute("data-shortcut-recorder", "");
    document.body.append(recorder);
    press(recorder, "]");

    press(view.getByTestId("composer"), "]", { isComposing: true });

    useModalStore.setState({ modal: "keyboard-shortcuts" });
    press(view.getByTestId("composer"), "]");

    expect(onStep).not.toHaveBeenCalled();
  });

  it("never claims the composer's caret and selection keys", () => {
    const view = renderSurface("page");
    const composer = view.getByTestId("composer");
    const chords: [string, KeyboardEventInit][] = [
      ["ArrowLeft", {}],
      ["ArrowRight", {}],
      ["ArrowUp", {}],
      ["ArrowDown", {}],
      ["ArrowLeft", { shiftKey: true }],
      ["ArrowRight", { shiftKey: true }],
      ["ArrowLeft", { altKey: true, metaKey: false }],
      ["ArrowUp", { altKey: true, metaKey: false }],
      ["Home", { metaKey: false }],
      ["End", { shiftKey: true, metaKey: false }],
      ["{", { shiftKey: true }],
      ["}", { shiftKey: true }],
      ["[", { metaKey: false }],
      ["]", { metaKey: false }],
    ];
    for (const [key, fields] of chords) {
      const event = press(composer, key, fields);
      expect(event.defaultPrevented, `${key} ${JSON.stringify(fields)}`).toBe(false);
    }
    expect(onStep).not.toHaveBeenCalled();
  });

  it("claims a held key's repeats without stepping again", () => {
    const view = renderSurface("page");
    const composer = view.getByTestId("composer");
    press(composer, "]");
    const repeat = press(composer, "]", { repeat: true });
    expect(repeat.defaultPrevented).toBe(true);
    expect(onStep).toHaveBeenCalledTimes(1);
  });

  it("follows a binding changed in Settings, and an unbound action does nothing", () => {
    useShortcutStore
      .getState()
      .setShortcut("nextChat", createShortcutChord("Down", { primary: true, alt: true }));
    useShortcutStore.getState().setShortcut("previousChat", null);
    const view = renderSurface("page");
    const composer = view.getByTestId("composer");
    press(composer, "ArrowDown", { altKey: true });
    press(composer, "[");
    expect(onStep.mock.calls).toEqual([["next"]]);
  });
});
