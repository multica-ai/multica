/**
 * MUL-5208 — the web half of the `multica:navigate` bridge.
 *
 * Shared content (comments, chat, issue descriptions) fires this event whenever
 * a link resolves to an in-app destination, including an absolute URL on this
 * deployment's own origin. Desktop answers it by opening a tab; the web must
 * answer it with a router push, or those links silently do nothing.
 */
import { describe, expect, it, vi, afterEach, beforeEach } from "vitest";
import { act, render } from "@testing-library/react";

const router = vi.hoisted(() => ({
  push: vi.fn(),
  replace: vi.fn(),
  back: vi.fn(),
  prefetch: vi.fn(),
}));

vi.mock("next/navigation", () => ({
  useRouter: () => router,
  usePathname: () => "/acme/issues",
  useSearchParams: () => new URLSearchParams(),
}));

const launchDesktopDeepLink = vi.hoisted(() => vi.fn());
vi.mock("@multica/core/desktop-handoff", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/desktop-handoff")>()),
  launchDesktopDeepLink,
}));

const ORIGINAL_BASE_PATH = process.env.NEXT_PUBLIC_BASE_PATH;

import { WebNavigationProvider } from "./navigation";
import { useNavigation, type NavigationAdapter } from "@multica/views/navigation";

afterEach(() => {
  if (ORIGINAL_BASE_PATH === undefined) delete process.env.NEXT_PUBLIC_BASE_PATH;
  else process.env.NEXT_PUBLIC_BASE_PATH = ORIGINAL_BASE_PATH;
});

function navigate(path: string) {
  window.dispatchEvent(
    new CustomEvent("multica:navigate", { detail: { path } }),
  );
}

function renderAdapter(): () => NavigationAdapter {
  let adapter: NavigationAdapter | null = null;
  function Probe() {
    adapter = useNavigation();
    return null;
  }
  render(
    <WebNavigationProvider>
      <Probe />
    </WebNavigationProvider>,
  );
  return () => adapter!;
}

beforeEach(() => {
  router.push.mockReset();
});

describe("WebNavigationProvider internal link bridge", () => {
  it("pushes the path a content link resolved to", () => {
    render(<WebNavigationProvider>{null}</WebNavigationProvider>);

    navigate("/acme/issues/MUL-1");

    expect(router.push).toHaveBeenCalledWith("/acme/issues/MUL-1");
  });

  it("ignores an event without a path", () => {
    render(<WebNavigationProvider>{null}</WebNavigationProvider>);

    window.dispatchEvent(new CustomEvent("multica:navigate", { detail: {} }));

    expect(router.push).not.toHaveBeenCalled();
  });

  it("stops listening once unmounted", () => {
    const { unmount } = render(
      <WebNavigationProvider>{null}</WebNavigationProvider>,
    );

    unmount();
    navigate("/acme/issues/MUL-1");

    expect(router.push).not.toHaveBeenCalled();
  });
});

/**
 * `canGoBack` decides whether a page whose subject was just deleted steps back
 * or replaces with a fallback. A wrong `true` walks the user out of Multica,
 * so the adapter must expose the browser's own answer and nothing derived.
 */
describe("WebNavigationProvider canGoBack", () => {
  const win = window as unknown as { navigation?: unknown };

  afterEach(() => {
    delete win.navigation;
  });

  it("passes through the Navigation API's answer", () => {
    win.navigation = { canGoBack: true };

    expect(renderAdapter()().canGoBack!()).toBe(true);
  });

  it("reads the answer live rather than freezing it at render", () => {
    win.navigation = { canGoBack: true };
    const adapter = renderAdapter();

    win.navigation = { canGoBack: false };

    expect(adapter().canGoBack!()).toBe(false);
  });

  // Regression (PR review, twice): a count of `push` calls stood in for real
  // history here. It could not — Next drops a push to `replaceState` when the
  // canonical URL is unchanged, so a push that committed no entry still made
  // this claim `true`. Calling push must not move this answer at all.
  it("is unmoved by a push that committed no history entry", () => {
    win.navigation = { canGoBack: false };
    const adapter = renderAdapter();

    adapter().push("/acme/issues");

    expect(router.push).toHaveBeenCalledWith("/acme/issues");
    expect(adapter().canGoBack!()).toBe(false);
  });

  it("reports false where the browser cannot answer, so callers use the fallback", () => {
    expect(renderAdapter()().canGoBack!()).toBe(false);
  });
});

/**
 * MUL-6784 — the fragment is the only part of the current location Next.js
 * never hands to React: `usePathname()` drops it. Shared views rebuild share
 * and feedback links from the adapter, so a missing `hash` silently turns a
 * `#comment-…` deep link into a link to the whole page.
 */
describe("WebNavigationProvider hash", () => {
  afterEach(() => {
    window.location.hash = "";
  });

  it("reports the fragment of the page being rendered", () => {
    window.location.hash = "#comment-c1";

    expect(renderAdapter()().hash).toBe("#comment-c1");
  });

  it('reports "" when the location has no fragment', () => {
    expect(renderAdapter()().hash).toBe("");
  });

  it("re-reads the fragment when it changes after mount", async () => {
    const adapter = renderAdapter();

    await act(async () => {
      window.location.hash = "#comment-c2";
      // jsdom dispatches hashchange in a later task, like the browser.
      await new Promise((resolve) => setTimeout(resolve, 0));
    });

    expect(adapter().hash).toBe("#comment-c2");
  });
});

/**
 * MUL-12122 — a page's route payload does not depend on its query, so moving
 * between queries of the page on screen must not ask the server for one.
 */
describe("WebNavigationProvider query-only navigation", () => {
  beforeEach(() => {
    router.replace.mockReset();
    router.prefetch.mockReset();
    window.history.replaceState(null, "", "/acme/inbox?issue=a");
  });

  afterEach(() => {
    window.history.replaceState(null, "", "/");
  });

  it("replaces the query in place, without the router or a history entry", () => {
    const entries = window.history.length;

    renderAdapter()().replace("/acme/inbox?view=archived&issue=b");

    expect(window.location.search).toBe("?view=archived&issue=b");
    expect(window.history.length).toBe(entries);
    expect(router.replace).not.toHaveBeenCalled();
  });

  it("pushes a history entry for the new query, without the router", () => {
    const entries = window.history.length;

    renderAdapter()().push("/acme/inbox?issue=b");

    expect(window.location.search).toBe("?issue=b");
    expect(window.history.length).toBe(entries + 1);
    expect(router.push).not.toHaveBeenCalled();
  });

  it("clears the query in place", () => {
    renderAdapter()().replace("/acme/inbox");

    expect(window.location.pathname + window.location.search).toBe("/acme/inbox");
    expect(router.replace).not.toHaveBeenCalled();
  });

  it.each([
    ["with another query", "/acme/inbox?issue=b"],
    ["at the URL already shown", "/acme/inbox?issue=a"],
    ["with a fragment", "/acme/inbox?issue=a#comment-c1"],
  ])("does not prefetch the page on screen %s", (_, path) => {
    renderAdapter()().prefetch?.(path);

    expect(router.prefetch).not.toHaveBeenCalled();
  });

  it.each([
    ["another page", "/acme/issues?issue=b"],
    ["a fragment to scroll to", "/acme/inbox?issue=b#comment-c1"],
    ["the URL already shown", "/acme/inbox?issue=a"],
  ])("leaves %s to the router", (_, path) => {
    const adapter = renderAdapter()();

    adapter.push(path);
    adapter.replace(path);

    expect(router.push).toHaveBeenCalledWith(path);
    expect(router.replace).toHaveBeenCalledWith(path);
    expect(window.location.search).toBe("?issue=a");
  });
});

describe("WebNavigationProvider prefetch", () => {
  it("prefetches a route's full payload, not just its loading shell (MUL-9538)", () => {
    const adapter = renderAdapter();

    adapter().prefetch?.("/acme/issues/MUL-1");

    expect(router.prefetch).toHaveBeenCalledWith("/acme/issues/MUL-1", { kind: "full" });
  });
});

describe("WebNavigationProvider getShareableUrl with basePath", () => {
  const origin = typeof window !== "undefined" ? window.location.origin : "";

  it("returns origin + path when NEXT_PUBLIC_BASE_PATH is unset", () => {
    delete process.env.NEXT_PUBLIC_BASE_PATH;
    const adapter = renderAdapter();

    expect(adapter().getShareableUrl("/acme/issues/MUL-1")).toBe(`${origin}/acme/issues/MUL-1`);
  });

  it("returns origin + basePath + path for a root-relative path", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().getShareableUrl("/acme/issues/MUL-1")).toBe(`${origin}/multica/acme/issues/MUL-1`);
  });

  it("does not double-prefix a path that already starts with basePath", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().getShareableUrl("/multica/acme/issues/MUL-1")).toBe(`${origin}/multica/acme/issues/MUL-1`);
  });

  it("strips trailing slash from basePath", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica/";
    const adapter = renderAdapter();

    expect(adapter().getShareableUrl("/acme/issues/MUL-1")).toBe(`${origin}/multica/acme/issues/MUL-1`);
  });

  it("returns path unchanged when it does not start with /", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().getShareableUrl("relative/path")).toBe("relative/path");
  });
});

describe("WebNavigationProvider resolveHref with basePath", () => {
  it("returns path unchanged when NEXT_PUBLIC_BASE_PATH is unset", () => {
    delete process.env.NEXT_PUBLIC_BASE_PATH;
    const adapter = renderAdapter();

    expect(adapter().resolveHref!("/acme/issues/MUL-1")).toBe("/acme/issues/MUL-1");
  });

  it("prepends basePath to a root-relative path", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().resolveHref!("/acme/issues/MUL-1")).toBe("/multica/acme/issues/MUL-1");
  });

  it("does not double-prefix a path that already starts with basePath", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().resolveHref!("/multica/acme/issues/MUL-1")).toBe("/multica/acme/issues/MUL-1");
  });

  it("strips trailing slash from basePath", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica/";
    const adapter = renderAdapter();

    expect(adapter().resolveHref!("/acme/issues/MUL-1")).toBe("/multica/acme/issues/MUL-1");
  });

  it("returns path unchanged when it does not start with /", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    expect(adapter().resolveHref!("relative/path")).toBe("relative/path");
  });

  it("returns path without origin (relative), unlike getShareableUrl which is absolute", () => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    const adapter = renderAdapter();

    const resolved = adapter().resolveHref!("/acme/issues/MUL-1");
    const shareable = adapter().getShareableUrl("/acme/issues/MUL-1");

    expect(resolved).toBe("/multica/acme/issues/MUL-1");
    expect(shareable).toBe(`${window.location.origin}/multica/acme/issues/MUL-1`);
  });
});

describe("WebNavigationProvider history and Desktop links with basePath", () => {
  beforeEach(() => {
    process.env.NEXT_PUBLIC_BASE_PATH = "/multica";
    router.push.mockReset();
    router.prefetch.mockReset();
    launchDesktopDeepLink.mockReset();
    window.history.replaceState(null, "", "/multica/acme/chat?session=a");
  });

  afterEach(() => {
    window.history.replaceState(null, "", "/");
  });

  it("changes only the query in place, under the base path", () => {
    const adapter = renderAdapter()();

    adapter.push("/acme/chat?session=b");
    expect(window.location.pathname + window.location.search).toBe("/multica/acme/chat?session=b");

    adapter.replace("/acme/chat");
    expect(window.location.pathname + window.location.search).toBe("/multica/acme/chat");
    expect(router.push).not.toHaveBeenCalled();
  });

  it("does not prefetch the page on screen", () => {
    renderAdapter()().prefetch?.("/acme/chat?session=b");

    expect(router.prefetch).not.toHaveBeenCalled();
  });

  it("keeps return-path entries under the base path and reports app paths", () => {
    const back = vi.spyOn(window.history, "back").mockImplementation(() => {});
    const adapter = renderAdapter()();

    adapter.pushWithReturnPath!("/acme/chat");
    expect(window.location.pathname).toBe("/multica/acme/chat");
    expect(adapter.returnEntryPath!("/acme/chat")).toBe("/acme/chat");

    expect(adapter.replaceReturnEntry!("/acme/chat?session=c")).toBe(true);
    expect(window.location.pathname + window.location.search).toBe("/multica/acme/chat?session=c");

    expect(adapter.backToReturnPath!("/acme/chat")).toBe(true);
    expect(back).toHaveBeenCalledOnce();
    window.dispatchEvent(new PopStateEvent("popstate"));
    back.mockRestore();
  });

  it("includes the base path in the Desktop deep link", () => {
    renderAdapter()().openInDesktop!("/acme/issues/MUL-1");

    const url = `${window.location.origin}/multica/acme/issues/MUL-1`;
    expect(launchDesktopDeepLink).toHaveBeenCalledWith(
      `multica://open/issue?url=${encodeURIComponent(url)}`,
    );
  });
});
