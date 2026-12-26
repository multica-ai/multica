// @vitest-environment jsdom

import { useEffect } from "react";
import { act, render } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  createChatStore,
  registerChatStore,
  useChatStore,
  type ComposerFocusSurface,
} from "@multica/core/chat";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import {
  pendingFocusRequest,
  useComposerFocusRequest,
  useDropComposerFocusOnNavigation,
} from "./use-chat-input-focus";

/**
 * The composer focus request end to end: the real chat store, the real
 * surface hooks and the real navigation guard. Only the composer is a
 * stand-in, keeping ChatInput's contract (pinned to the previous chat's draft
 * while an upload is in flight, focus on a non-zero nonce including the first
 * render, report each handled nonce, report the draft it holds).
 */

vi.mock("@multica/core/paths", () => ({
  useWorkspacePaths: () => ({ chat: () => "/acme/chat" }),
}));

const memory = new Map<string, string>();
registerChatStore(
  createChatStore({
    storage: {
      getItem: (k) => memory.get(k) ?? null,
      setItem: (k, v) => void memory.set(k, v),
      removeItem: (k) => void memory.delete(k),
    },
  }),
);

/** Which chat's draft each focus landed in. */
let focusedIn: string[] = [];

function Composer({
  sessionId,
  pinnedTo,
  focusRequest,
  onFocusRequestApplied,
  onDraftLoaded,
}: {
  sessionId: string | null;
  /** An upload in flight keeps the editor on this draft. */
  pinnedTo: string | null;
  focusRequest: number;
  onFocusRequestApplied: (request: number) => void;
  onDraftLoaded: (key: string | null) => void;
}) {
  const held = pinnedTo ?? sessionId;
  useEffect(() => {
    if (!focusRequest) return;
    focusedIn.push(held ?? "new");
    onFocusRequestApplied(focusRequest);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- once per request, as ChatInput
  }, [focusRequest]);
  useEffect(() => {
    onDraftLoaded(held);
    return () => onDraftLoaded(null);
  }, [held, onDraftLoaded]);
  return null;
}

interface SurfaceProps {
  surface: ComposerFocusSurface;
  isActive: boolean;
  /** The Chat page on desktop unmounts its conversation for the empty list. */
  composerMounted: boolean;
  pinnedTo: string | null;
  disabled?: boolean;
  /** The conversation's own new-chat nonce. */
  newChatRequest?: number;
}

/** A chat surface (the Chat page or the window) as far as focus goes. */
function Surface({ surface, isActive, composerMounted, pinnedTo, disabled = false, newChatRequest = 0 }: SurfaceProps) {
  const sessionId = useChatStore((s) => s.activeSessionId);
  const focus = useComposerFocusRequest({
    surface,
    isActive,
    sessionId,
    ready: true,
    disabled,
  });
  return composerMounted ? (
    <Composer
      sessionId={sessionId}
      pinnedTo={pinnedTo}
      focusRequest={pendingFocusRequest(newChatRequest + focus.focusRequest, focus.appliedFocusRequest)}
      onFocusRequestApplied={focus.onFocusRequestApplied}
      onDraftLoaded={focus.onDraftLoaded}
    />
  ) : null;
}

/** The dashboard shell: the navigation guard is always mounted. */
function Shell(props: SurfaceProps) {
  useDropComposerFocusOnNavigation();
  return <Surface {...props} />;
}

function nav(path: string): NavigationAdapter {
  const url = new URL(path, "http://localhost");
  return {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: url.pathname,
    searchParams: url.searchParams,
    hash: "",
    getShareableUrl: (p) => p,
  };
}

function renderShell(path: string, props: SurfaceProps) {
  let current = { path, props };
  const ui = () => (
    <NavigationProvider value={nav(current.path)}>
      <Shell {...current.props} />
    </NavigationProvider>
  );
  const view = render(ui());
  return {
    update(next: { path?: string; props?: Partial<SurfaceProps> }) {
      current = {
        path: next.path ?? current.path,
        props: { ...current.props, ...next.props },
      };
      view.rerender(ui());
    },
  };
}

const store = () => useChatStore.getState();
const page = { surface: "page" as const, isActive: true, composerMounted: true, pinnedTo: null };

beforeEach(() => {
  focusedIn = [];
  act(() => {
    store().setActiveSession(null);
    store().setOpen(false);
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("composer focus request", () => {
  it("focuses a picked chat once its draft has loaded, and only once", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, pinnedTo: "A" });

    // A history pick while an image is still uploading in A.
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    shell.update({ path: "/acme/chat?session=B" });
    expect(focusedIn).toEqual([]);
    expect(store().composerFocusRequest).not.toBeNull();

    // The upload settles and the editor loads B's draft.
    shell.update({ props: { pinnedTo: null } });
    expect(focusedIn).toEqual(["B"]);
    expect(store().composerFocusRequest).toBeNull();

    // Later renders, and the composer remounting, never replay it.
    shell.update({ props: { composerMounted: false } });
    shell.update({ props: { composerMounted: true } });
    expect(focusedIn).toEqual(["B"]);
  });

  it("keeps waiting while the surface still shows the previous chat mid-switch", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/issues", { ...page, isActive: false });

    // A pick from the command palette: the request comes before the route.
    act(() => store().requestComposerFocus("B", "page"));
    shell.update({ path: "/acme/chat?session=B", props: { isActive: true } });
    // The page is up but still shows A until its URL effect selects B.
    expect(store().composerFocusRequest?.sessionId).toBe("B");
    expect(focusedIn).toEqual([]);

    act(() => store().setActiveSession("B"));
    expect(focusedIn).toEqual(["B"]);
  });

  it("never lands in another chat after the composer unmounts (back to the empty list, then a ?session= link)", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, pinnedTo: "A" });

    // An image uploading in A; pick B from the list.
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    shell.update({ path: "/acme/chat?session=B" });
    expect(focusedIn).toEqual([]);

    // The Chat icon: back to the list with nothing selected. On desktop the
    // conversation, and its composer, unmount.
    shell.update({ path: "/acme/chat", props: { composerMounted: false } });
    act(() => store().setActiveSession(null));
    expect(store().composerFocusRequest).toBeNull();

    // A `?session=` link to repliable chat C on the same page.
    shell.update({ path: "/acme/chat?session=C" });
    act(() => store().setActiveSession("C"));
    shell.update({ props: { composerMounted: true, pinnedTo: null } });

    expect(focusedIn).toEqual([]);
  });

  it("doesn't replay an earlier focus into a chat opened by link after the composer remounts", () => {
    const shell = renderShell("/acme/chat", { ...page, newChatRequest: 0 });
    // New chat: the conversation's own nonce focuses the new-chat draft.
    shell.update({ props: { newChatRequest: 1 } });
    expect(focusedIn).toEqual(["new"]);

    shell.update({ props: { composerMounted: false } });
    shell.update({ path: "/acme/chat?session=C" });
    act(() => store().setActiveSession("C"));
    shell.update({ props: { composerMounted: true } });

    expect(focusedIn).toEqual(["new"]);
  });

  it("drops a request whose navigation was interrupted, so a later link to that chat doesn't focus", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/issues", { ...page, isActive: false });

    // A pick in the command palette or the sidebar's Chat peek…
    act(() => store().requestComposerFocus("B", "page"));
    // …superseded before Chat showed B: the person went elsewhere.
    shell.update({ path: "/acme/projects" });
    expect(store().composerFocusRequest).toBeNull();

    // Later, B opened from a link: no focus.
    shell.update({ path: "/acme/chat?session=B", props: { isActive: true } });
    act(() => store().setActiveSession("B"));
    expect(focusedIn).toEqual([]);
  });

  it("drops a request when a same-path navigation changes only other params", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/issues?view=list", { ...page, isActive: false });

    // A palette pick of B…
    act(() => store().requestComposerFocus("B", "page"));
    // …interrupted by a navigation that stays on the page and changes its query.
    shell.update({ path: "/acme/issues?view=board" });
    expect(store().composerFocusRequest).toBeNull();

    // Later, B opened from a link: no focus.
    shell.update({ path: "/acme/chat?session=B", props: { isActive: true } });
    act(() => store().setActiveSession("B"));
    expect(focusedIn).toEqual([]);
  });

  it("keeps a request while a navigation on the Chat page stays on its chat", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, pinnedTo: "A" });
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    shell.update({ path: "/acme/chat?session=B" });
    shell.update({ path: "/acme/chat?session=B&filter=unread" });
    expect(store().composerFocusRequest?.sessionId).toBe("B");

    shell.update({ props: { pinnedTo: null } });
    expect(focusedIn).toEqual(["B"]);
  });

  it("drops a request superseded by another pick, and focuses only the newer one", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, pinnedTo: "A" });

    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    act(() => {
      store().requestComposerFocus("C", "page");
      store().setActiveSession("C");
    });
    shell.update({ path: "/acme/chat?session=C", props: { pinnedTo: null } });

    expect(focusedIn).toEqual(["C"]);
  });

  it("drops a request once the person leaves the target chat after it landed", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, pinnedTo: "A" });
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    shell.update({ path: "/acme/chat?session=B" });

    // Archiving B advances back to A, whose draft the editor already holds.
    act(() => store().setActiveSession("A"));
    shell.update({ path: "/acme/chat?session=A", props: { pinnedTo: null } });

    expect(store().composerFocusRequest).toBeNull();
    expect(focusedIn).toEqual([]);
  });

  it("drops a request when the composer is disabled there, without focusing later", () => {
    act(() => store().setActiveSession("A"));
    const shell = renderShell("/acme/chat?session=A", { ...page, disabled: true });
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });
    expect(store().composerFocusRequest).toBeNull();

    shell.update({ path: "/acme/chat?session=B", props: { disabled: false } });
    expect(focusedIn).toEqual([]);
  });

  it("drops a request on a touch screen without focusing", () => {
    vi.stubGlobal(
      "matchMedia",
      vi.fn((query: string) => ({ matches: query === "(pointer: coarse)" })),
    );
    act(() => store().setActiveSession("A"));
    renderShell("/acme/chat?session=A", page);
    act(() => {
      store().requestComposerFocus("B", "page");
      store().setActiveSession("B");
    });

    expect(store().composerFocusRequest).toBeNull();
    expect(focusedIn).toEqual([]);
  });

  it("leaves a request for the other surface alone", () => {
    act(() => store().setActiveSession("A"));
    renderShell("/acme/issues", { ...page, surface: "window", isActive: true });
    act(() => {
      store().requestComposerFocus("A", "page");
    });
    expect(focusedIn).toEqual([]);
    expect(store().composerFocusRequest?.surface).toBe("page");
  });

  describe("in the floating window", () => {
    const windowSurface = { surface: "window" as const, isActive: true, composerMounted: true, pinnedTo: null };

    it("focuses a chip's chat once the window shows it with its draft loaded", () => {
      act(() => {
        store().setActiveSession("A");
        store().setOpen(true);
      });
      const shell = renderShell("/acme/issues", { ...windowSurface, pinnedTo: "A" });
      act(() => {
        store().requestComposerFocus("B", "window");
        store().setActiveSession("B");
      });
      expect(focusedIn).toEqual([]);

      shell.update({ props: { pinnedTo: null } });
      expect(focusedIn).toEqual(["B"]);
    });

    it("drops the request when the page changes only its query (another Inbox notification)", () => {
      act(() => {
        store().setActiveSession("A");
        store().setOpen(true);
      });
      const shell = renderShell("/acme/inbox?issue=1", { ...windowSurface, pinnedTo: "A" });
      // The window switches A → B while an upload in A holds the editor.
      act(() => {
        store().requestComposerFocus("B", "window");
        store().setActiveSession("B");
      });
      // Another notification: only `?issue=` changes.
      shell.update({ path: "/acme/inbox?issue=2" });
      expect(store().composerFocusRequest).toBeNull();

      // The upload finishes: focus stays on the page.
      shell.update({ props: { pinnedTo: null } });
      expect(focusedIn).toEqual([]);
    });

    it("drops the request when the window closes or the page navigates", () => {
      act(() => {
        store().setActiveSession("A");
        store().setOpen(true);
      });
      const shell = renderShell("/acme/issues", { ...windowSurface, pinnedTo: "A" });
      act(() => {
        store().requestComposerFocus("B", "window");
        store().setActiveSession("B");
      });
      act(() => store().setOpen(false));
      expect(store().composerFocusRequest).toBeNull();

      // Reopened on B, with an upload now in flight in B; a chip picks A.
      shell.update({ props: { pinnedTo: "B" } });
      act(() => {
        store().setOpen(true);
        store().requestComposerFocus("A", "window");
        store().setActiveSession("A");
      });
      // It waits for A's draft; then the person navigates.
      expect(store().composerFocusRequest?.sessionId).toBe("A");
      shell.update({ path: "/acme/projects" });
      expect(store().composerFocusRequest).toBeNull();

      shell.update({ props: { pinnedTo: null } });
      expect(focusedIn).toEqual([]);
    });
  });
});
