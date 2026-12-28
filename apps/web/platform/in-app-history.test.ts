import { afterEach, describe, expect, it, vi } from "vitest";
import {
  backToReturnPath,
  canGoBackInApp,
  pushWithReturnPath,
  replaceReturnEntry,
  returnEntryPath,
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
  });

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
});
