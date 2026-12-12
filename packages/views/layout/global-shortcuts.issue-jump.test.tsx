import { act, cleanup, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useCommandBarContextStore } from "@multica/core/command-bar";
import { useModalStore } from "@multica/core/modals";
import { configureShortcutPlatform, createShortcutChord, useShortcutStore } from "@multica/core/shortcuts";
import type { Issue } from "@multica/core/types";
import { registerComposerFocus } from "../issues/components/composer-focus";
import { registerTimelineJump } from "../issues/components/timeline-jump";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { IssueShortcuts } from "../search/issue-shortcuts";
import { GlobalShortcuts } from "./global-shortcuts";

vi.mock("@multica/ui/components/ui/sidebar", () => ({
  useSidebar: () => ({ toggleSidebar: vi.fn() }),
}));
vi.mock("@multica/core/chat", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/chat")>()),
  useChatStore: { getState: () => ({ floatingChatEnabled: false }) },
}));
vi.mock("@multica/core/permissions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/permissions")>()),
  useIsGuest: () => false,
}));
// IssueShortcuts reads the signed-in user to decide which verbs it may run;
// a reader who is not signed in keeps its member queries off.
vi.mock("@multica/core/auth", async (importOriginal) => {
  const state = { user: null };
  return {
    ...(await importOriginal<typeof import("@multica/core/auth")>()),
    useAuthStore: Object.assign((selector?: (s: typeof state) => unknown) => (selector ? selector(state) : state), {
      getState: () => state,
    }),
  };
});
vi.mock("@multica/core/paths", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/paths")>()),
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

const adapter: NavigationAdapter = {
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  pathname: "/w/issues/MUL-1",
  searchParams: new URLSearchParams(),
  hash: "",
  getShareableUrl: (path) => path,
};

function press(key: string, init: KeyboardEventInit = {}) {
  const event = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...init });
  document.body.dispatchEvent(event);
  return event;
}

describe("GlobalShortcuts issue jump", () => {
  const jump = { bottom: vi.fn() };
  const releases: (() => void)[] = [];
  const contexts: string[] = [];

  /** The page under the reader registered `issueId` as the issue in front. */
  const openIssue = (issueId: string) => {
    const token = `jump-test-${contexts.length}`;
    contexts.push(token);
    act(() =>
      useCommandBarContextStore
        .getState()
        .register(token, { kind: "issue", issue: { id: issueId } as unknown as Issue }),
    );
  };
  const mountTimeline = (issueId: string, timeline = jump) => {
    releases.push(registerTimelineJump(issueId, timeline));
  };

  beforeEach(() => {
    configureShortcutPlatform("macos");
    vi.clearAllMocks();
    render(
      <NavigationProvider value={adapter}>
        <GlobalShortcuts />
      </NavigationProvider>,
    );
  });

  afterEach(() => {
    cleanup();
    for (const release of releases) release();
    releases.length = 0;
    for (const token of contexts) act(() => useCommandBarContextStore.getState().unregister(token));
    contexts.length = 0;
    act(() => useModalStore.getState().close());
    act(() => useShortcutStore.getState().resetAll());
    configureShortcutPlatform(null);
  });

  it("jumps the issue in front to its bottom on B", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");

    expect(press("b").defaultPrevented).toBe(true);
    expect(jump.bottom).toHaveBeenCalledTimes(1);
    expect(adapter.push).not.toHaveBeenCalled();
  });

  it("leaves B alone while the issue in front has no timeline", () => {
    openIssue("issue-1");

    expect(press("b").defaultPrevented).toBe(false);
    expect(jump.bottom).not.toHaveBeenCalled();
  });

  it("leaves B alone with no issue in front", () => {
    mountTimeline("issue-1");

    expect(press("b").defaultPrevented).toBe(false);
    expect(jump.bottom).not.toHaveBeenCalled();
  });

  it("leaves B alone while a modal owns the keys", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    act(() => useModalStore.getState().open("keyboard-shortcuts"));

    expect(press("b").defaultPrevented).toBe(false);
    expect(jump.bottom).not.toHaveBeenCalled();
  });

  it("answers with the issue registered last, as R does", () => {
    const page = { bottom: vi.fn() };
    const peek = { bottom: vi.fn() };
    openIssue("issue-1");
    mountTimeline("issue-1", page);
    openIssue("issue-2");
    mountTimeline("issue-2", peek);

    press("b");
    expect(peek.bottom).toHaveBeenCalledTimes(1);
    expect(page.bottom).not.toHaveBeenCalled();
  });

  it("follows a rebound jump, and the old one no longer", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    act(() =>
      useShortcutStore.getState().setShortcut("jumpToIssueBottom", createShortcutChord("J", { shift: true })),
    );

    expect(press("b").defaultPrevented).toBe(false);
    expect(press("J", { shiftKey: true }).defaultPrevented).toBe(true);
    expect(jump.bottom).toHaveBeenCalledTimes(1);
  });

  it("still goes to a page on G then a letter", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");

    press("g");
    press("i");
    expect(adapter.push).toHaveBeenCalledWith("/w/inbox");
    expect(jump.bottom).not.toHaveBeenCalled();
  });

  it("answers B with the Reply binding an older release let the reader save", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    const focus = vi.fn();
    releases.push(registerComposerFocus("issue-1", focus));
    render(
      <QueryClientProvider client={new QueryClient()}>
        <NavigationProvider value={adapter}>
          <IssueShortcuts />
        </NavigationProvider>
      </QueryClientProvider>,
    );
    // Before this default existed, Reply could be bound to B; that config comes
    // back on upgrade, and the reader's own binding keeps the key.
    act(() => useShortcutStore.setState({ overrides: { replyToIssue: createShortcutChord("B") } }));

    expect(press("b").defaultPrevented).toBe(true);
    expect(jump.bottom).not.toHaveBeenCalled();
    expect(focus).toHaveBeenCalledTimes(1);
  });

  it("runs a saved binding that shares its key with an earlier action's default", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    act(() =>
      useShortcutStore.setState({ overrides: { goInbox: createShortcutChord("K", { primary: true }) } }),
    );

    expect(press("k", { metaKey: true }).defaultPrevented).toBe(true);
    expect(adapter.push).toHaveBeenCalledWith("/w/inbox");
    expect(jump.bottom).not.toHaveBeenCalled();
  });
});
