import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  backToReturnPath,
  canGoBackInApp,
  markReturnPath,
  pushWithReturnPath,
  replaceReturnEntry,
  returnEntryPath,
  seedReturnPath,
} from "./in-app-history";

const win = window as unknown as { navigation?: unknown };

function withNavigationApi(navigation: unknown) {
  win.navigation = navigation;
}

afterEach(() => {
  delete win.navigation;
});

describe("canGoBackInApp", () => {
  it("reports the Navigation API's answer when the browser has one", () => {
    withNavigationApi({ canGoBack: true });

    expect(canGoBackInApp()).toBe(true);
  });

  // Not "nothing was pushed yet" — arriving from an external site leaves the
  // same-origin run empty, which is the whole reason we ask the browser.
  it("reports false when the Navigation API says there is no same-origin entry", () => {
    withNavigationApi({ canGoBack: false });

    expect(canGoBackInApp()).toBe(false);
  });

  // jsdom ships no `window.navigation`. Callers then take their fallback path,
  // which is what these browsers did before any of this existed — deliberately
  // no guessing, because a wrong `true` walks the user out of the app.
  it("reports false when the browser has no Navigation API", () => {
    expect(canGoBackInApp()).toBe(false);
  });

  it("reports false for a `navigation` global that is not the Navigation API", () => {
    withNavigationApi({ somethingElse: true });

    expect(canGoBackInApp()).toBe(false);
  });

  it("reports false for a non-boolean canGoBack", () => {
    withNavigationApi({ canGoBack: "yes" });

    expect(canGoBackInApp()).toBe(false);
  });
});

describe("backToReturnPath", () => {
  const chatPath = "/acme/chat";
  const sessionPath = chatPath + "?session=session-9";
  const initialUrl = window.location.href;
  const initialState = window.history.state;

  afterEach(() => {
    window.dispatchEvent(new PopStateEvent("popstate"));
    window.history.replaceState(initialState, "", initialUrl);
    vi.restoreAllMocks();
  });

  it("handles Back again when a pending traversal leaves a cached document", () => {
    window.history.replaceState(null, "", chatPath);
    pushWithReturnPath(sessionPath);
    const back = vi.spyOn(window.history, "back").mockImplementation(() => {});

    expect(backToReturnPath(chatPath)).toBe(true);
    expect(backToReturnPath(chatPath)).toBe(true);
    expect(back).toHaveBeenCalledTimes(1);

    // Cross-document traversal may hide this document without a popstate.
    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true }));
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));

    expect(backToReturnPath(chatPath)).toBe(true);
    expect(back).toHaveBeenCalledTimes(2);
  });

  it("leaves a URL with a different hash to the caller even if the marker is retained", () => {
    window.history.replaceState(null, "", chatPath);
    pushWithReturnPath(sessionPath);
    window.history.replaceState(window.history.state, "", sessionPath + "#details");
    const back = vi.spyOn(window.history, "back").mockImplementation(() => {});

    expect(backToReturnPath(chatPath)).toBe(false);
    expect(back).not.toHaveBeenCalled();
  });
});

describe("return path entries", () => {
  const chatPath = "/acme/chat";
  const sessionPath = (id: string) => `${chatPath}?session=${id}`;
  const href = (path: string) => new URL(path, window.location.href).href;
  const initialUrl = window.location.href;
  const initialState = window.history.state;

  afterEach(() => {
    window.history.replaceState(initialState, "", initialUrl);
    vi.restoreAllMocks();
    delete (navigator as { userActivation?: unknown }).userActivation;
  });

  // jsdom has no user activation; give the page the browser's answer.
  function withActivation(isActive: boolean) {
    Object.defineProperty(navigator, "userActivation", {
      configurable: true,
      value: { get isActive() { return isActive; } },
    });
  }

  it("reports the path of an entry pushed from the given path", () => {
    window.history.replaceState(null, "", chatPath);
    expect(returnEntryPath(chatPath)).toBeNull();

    pushWithReturnPath(sessionPath("s1"));
    expect(returnEntryPath(chatPath)).toBe(sessionPath("s1"));
    expect(returnEntryPath("/acme/inbox")).toBeNull();

    // A draft pushed over the list repeats the list's URL.
    window.history.replaceState(null, "", chatPath);
    pushWithReturnPath(chatPath);
    expect(returnEntryPath(chatPath)).toBe(chatPath);
  });

  it("replaces the URL of a marked entry and keeps its return path", () => {
    window.history.replaceState(null, "", chatPath);
    pushWithReturnPath(chatPath);
    const length = window.history.length;

    expect(replaceReturnEntry(sessionPath("s2"))).toBe(true);
    expect(window.location.href).toBe(href(sessionPath("s2")));
    expect(returnEntryPath(chatPath)).toBe(sessionPath("s2"));
    expect(window.history.length).toBe(length);
  });

  it("leaves an unmarked entry to the caller's own replace", () => {
    window.history.replaceState(null, "", sessionPath("s1"));
    const replace = vi.spyOn(window.history, "replaceState");

    expect(replaceReturnEntry(sessionPath("s2"))).toBe(false);
    expect(replace).not.toHaveBeenCalled();
  });

  it("puts the list under a conversation opened directly, at once with the user's activation", () => {
    withActivation(true);
    window.history.replaceState(null, "", sessionPath("s1"));
    const length = window.history.length;
    const writes: string[] = [];
    vi.spyOn(window.history, "replaceState").mockImplementation(function (this: History, data, unused, url) {
      writes.push(`replace ${String(url)}`);
      return History.prototype.replaceState.call(this, data, unused, url);
    });
    vi.spyOn(window.history, "pushState").mockImplementation(function (this: History, data, unused, url) {
      writes.push(`push ${String(url)}`);
      return History.prototype.pushState.call(this, data, unused, url);
    });

    seedReturnPath(chatPath);

    expect(writes).toEqual([`replace ${chatPath}`, `push ${href(sessionPath("s1"))}`]);
    expect(window.history.length).toBe(length + 1);
    expect(returnEntryPath(chatPath)).toBe(sessionPath("s1"));

    // A marked entry is never seeded twice (a reload, a re-render).
    seedReturnPath(chatPath);
    expect(writes).toHaveLength(2);
  });

  it("does not rewrite an entry reached by Back or Forward", () => {
    window.history.replaceState(null, "", sessionPath("s1"));
    window.dispatchEvent(new PopStateEvent("popstate"));
    const push = vi.spyOn(window.history, "pushState");
    const replace = vi.spyOn(window.history, "replaceState");

    seedReturnPath(chatPath);
    markReturnPath(chatPath);

    expect(push).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
  });

  it("marks an entry a link pushed over the list without adding one", () => {
    window.history.replaceState(null, "", chatPath);
    window.history.pushState(null, "", sessionPath("s3"));
    const length = window.history.length;

    markReturnPath(chatPath);

    expect(window.history.length).toBe(length);
    expect(returnEntryPath(chatPath)).toBe(sessionPath("s3"));
  });
});

describe("seedReturnPath without the user's activation", () => {
  const chatPath = "/acme/chat";
  // A fresh conversation per test: an earlier test's Back already counts as
  // a traversal onto its URL.
  let opened = 0;
  let sessionPath = "";
  const href = (path: string) => new URL(path, window.location.href).href;
  const initialUrl = window.location.href;
  const initialState = window.history.state;
  let isActive = false;
  let listeners: Map<string, EventListener>;
  let writes: string[];

  beforeEach(() => {
    opened += 1;
    sessionPath = `${chatPath}?session=fresh-${opened}`;
    isActive = false;
    Object.defineProperty(navigator, "userActivation", {
      configurable: true,
      value: { get isActive() { return isActive; } },
    });
    window.history.replaceState(null, "", sessionPath);
    // jsdom can't make trusted events: keep the listeners the seed adds and
    // call them as the browser would.
    listeners = new Map();
    const add = window.addEventListener.bind(window);
    vi.spyOn(window, "addEventListener").mockImplementation((type, listener, options) => {
      if (typeof listener === "function") listeners.set(type, listener);
      add(type, listener, options);
    });
    const remove = window.removeEventListener.bind(window);
    vi.spyOn(window, "removeEventListener").mockImplementation((type, listener, options) => {
      if (listeners.get(type) === listener) listeners.delete(type);
      remove(type, listener, options);
    });
    writes = [];
    vi.spyOn(window.history, "replaceState").mockImplementation(function (this: History, data, unused, url) {
      writes.push(`replace ${String(url)}`);
      return History.prototype.replaceState.call(this, data, unused, url);
    });
    vi.spyOn(window.history, "pushState").mockImplementation(function (this: History, data, unused, url) {
      writes.push(`push ${String(url)}`);
      return History.prototype.pushState.call(this, data, unused, url);
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
    window.history.replaceState(initialState, "", initialUrl);
    delete (navigator as { userActivation?: unknown }).userActivation;
  });

  /** A real input event: the browser grants activation, then dispatches it. */
  function input(type: string, init: { pointerType?: string; key?: string; isTrusted?: boolean } = {}) {
    const { isTrusted = true, ...rest } = init;
    if (isTrusted) isActive = true;
    listeners.get(type)?.({ type, isTrusted, ...rest } as unknown as Event);
  }
  const seeded = () => [`replace ${chatPath}`, `push ${href(sessionPath)}`];

  it("writes nothing until the user's first tap, then seeds inside it", () => {
    const length = window.history.length;
    seedReturnPath(chatPath);
    expect(writes).toEqual([]);
    expect(returnEntryPath(chatPath)).toBeNull();

    input("pointerup", { pointerType: "touch" });

    expect(writes).toEqual(seeded());
    expect(window.history.length).toBe(length + 1);
    expect(returnEntryPath(chatPath)).toBe(sessionPath);
    expect(listeners.size).toBe(0);
  });

  it.each([
    ["a touch lifting off", "touchend", {}],
    ["a mouse press", "pointerdown", { pointerType: "mouse" }],
    ["a key", "keydown", { key: "a" }],
    ["a click", "click", {}],
  ] as const)("seeds on %s", (_name, type, init) => {
    seedReturnPath(chatPath);
    input(type, init);
    expect(writes).toEqual(seeded());
  });

  it.each([
    ["a touch going down", "pointerdown", { pointerType: "touch" }],
    ["a mouse release", "pointerup", { pointerType: "mouse" }],
    ["Escape", "keydown", { key: "Escape" }],
    ["a synthetic tap", "pointerup", { pointerType: "touch", isTrusted: false }],
  ] as const)("keeps waiting through %s", (_name, type, init) => {
    seedReturnPath(chatPath);
    input(type, init);
    expect(writes).toEqual([]);

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual(seeded());
  });

  it("keeps waiting through input the browser doesn't count as activation", () => {
    seedReturnPath(chatPath);
    // The touch that ends a scroll.
    listeners.get("touchend")?.({ type: "touchend", isTrusted: true } as unknown as Event);
    expect(writes).toEqual([]);

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual(seeded());
  });

  it("drops the seed when the page has left the entry before the tap", () => {
    seedReturnPath(chatPath);
    History.prototype.pushState.call(window.history, null, "", "/acme/issues");

    input("pointerup", { pointerType: "touch" });

    expect(writes).toEqual([]);
    expect(listeners.size).toBe(0);
  });

  it("drops the seed on Back or Forward", () => {
    seedReturnPath(chatPath);
    window.dispatchEvent(new PopStateEvent("popstate"));
    expect(listeners.size).toBe(0);

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual([]);
  });

  it("drops the seed when the caller cancels it", () => {
    const cancel = seedReturnPath(chatPath);
    cancel();
    expect(listeners.size).toBe(0);

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual([]);
  });

  it("keeps one seed waiting, for the latest call", () => {
    seedReturnPath("/acme/inbox");
    seedReturnPath(chatPath);

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual(seeded());
  });

  it("does not seed an entry marked in the meantime", () => {
    seedReturnPath(chatPath);
    markReturnPath(chatPath);
    writes.length = 0;

    input("pointerup", { pointerType: "touch" });
    expect(writes).toEqual([]);
  });
});
