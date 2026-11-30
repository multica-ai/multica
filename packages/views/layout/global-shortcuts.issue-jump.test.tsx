import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { useCommandBarContextStore } from "@multica/core/command-bar";
import { useCommentComposerStore } from "@multica/core/issues/stores";
import { configureShortcutPlatform, createShortcutChord, useShortcutStore } from "@multica/core/shortcuts";
import type { Issue } from "@multica/core/types";
import { registerTimelineJump } from "../issues/components/timeline-jump";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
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

describe("GlobalShortcuts issue jumps", () => {
  const jump = { top: vi.fn(), latest: vi.fn() };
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
  const vimMode = (enabled: boolean) =>
    act(() => useCommentComposerStore.setState({ vimMode: enabled }));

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
    vimMode(false);
    act(() => useShortcutStore.getState().resetAll());
    configureShortcutPlatform(null);
  });

  it("jumps the issue in front to its top on G then G with Vim mode on", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    vimMode(true);

    expect(press("g").defaultPrevented).toBe(true);
    expect(press("g").defaultPrevented).toBe(true);
    expect(jump.top).toHaveBeenCalledTimes(1);
    expect(jump.latest).not.toHaveBeenCalled();
    expect(adapter.push).not.toHaveBeenCalled();
  });

  it("jumps to the latest entry on Shift+G", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    vimMode(true);

    expect(press("G", { shiftKey: true }).defaultPrevented).toBe(true);
    expect(jump.latest).toHaveBeenCalledTimes(1);
    expect(jump.top).not.toHaveBeenCalled();
  });

  it("still goes to a page on G then a letter", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    vimMode(true);

    press("g");
    press("i");
    expect(adapter.push).toHaveBeenCalledWith("/w/inbox");
    expect(jump.top).not.toHaveBeenCalled();
  });

  it("leaves G G and Shift+G alone with Vim mode off", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");

    press("g");
    expect(press("g").defaultPrevented).toBe(false);
    expect(press("G", { shiftKey: true }).defaultPrevented).toBe(false);
    expect(jump.top).not.toHaveBeenCalled();
    expect(jump.latest).not.toHaveBeenCalled();
  });

  it("leaves the keys alone while the issue in front has no timeline", () => {
    openIssue("issue-1");
    vimMode(true);

    press("g");
    expect(press("g").defaultPrevented).toBe(false);
    expect(press("G", { shiftKey: true }).defaultPrevented).toBe(false);
  });

  it("answers with the issue registered last, as R does", () => {
    const page = { top: vi.fn(), latest: vi.fn() };
    const peek = { top: vi.fn(), latest: vi.fn() };
    openIssue("issue-1");
    mountTimeline("issue-1", page);
    openIssue("issue-2");
    mountTimeline("issue-2", peek);
    vimMode(true);

    press("G", { shiftKey: true });
    expect(peek.latest).toHaveBeenCalledTimes(1);
    expect(page.latest).not.toHaveBeenCalled();
  });

  it("follows a rebound jump, and the old one no longer", () => {
    openIssue("issue-1");
    mountTimeline("issue-1");
    vimMode(true);
    act(() => useShortcutStore.getState().setShortcut("jumpToIssueLatest", createShortcutChord("J", { shift: true })));

    expect(press("G", { shiftKey: true }).defaultPrevented).toBe(false);
    expect(press("J", { shiftKey: true }).defaultPrevented).toBe(true);
    expect(jump.latest).toHaveBeenCalledTimes(1);
  });
});
