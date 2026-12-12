// @vitest-environment jsdom
import { beforeAll, beforeEach, afterEach, describe, expect, it } from "vitest";
import { useCommentComposerStore } from "./comment-composer-store";

// Node 25 ships a partial `localStorage` shim under jsdom that's missing
// `clear`/`removeItem`; replace it with a real in-memory Storage so persist
// can round-trip values.
beforeAll(() => {
  if (typeof globalThis.localStorage?.setItem !== "function") {
    const values = new Map<string, string>();
    const storage: Storage = {
      get length() { return values.size; },
      clear: () => values.clear(),
      getItem: (k) => values.get(k) ?? null,
      key: (i) => Array.from(values.keys())[i] ?? null,
      removeItem: (k) => { values.delete(k); },
      setItem: (k, v) => { values.set(k, v); },
    };
    Object.defineProperty(globalThis, "localStorage", { configurable: true, value: storage });
    Object.defineProperty(window, "localStorage", { configurable: true, value: storage });
  }
});

describe("comment composer store", () => {
  beforeEach(() => {
    useCommentComposerStore.setState({
      sticky: true,
      runningAgentReply: "steer",
      imageLayout: "thumbnails",
      vimMode: false,
      autoFoldLongComments: false,
    });
  });

  afterEach(() => {
    useCommentComposerStore.setState({ vimMode: false });
  });

  it("toggleSticky flips the preference", () => {
    useCommentComposerStore.getState().toggleSticky();
    expect(useCommentComposerStore.getState().sticky).toBe(false);

    useCommentComposerStore.getState().toggleSticky();
    expect(useCommentComposerStore.getState().sticky).toBe(true);
  });

  it("steers a running agent by default and remembers starting after the run", () => {
    expect(useCommentComposerStore.getState().runningAgentReply).toBe("steer");
    useCommentComposerStore.getState().setRunningAgentReply("after_run");
    expect(useCommentComposerStore.getState().runningAgentReply).toBe("after_run");
    expect(JSON.parse(localStorage.getItem("multica_comment_composer")!).state.runningAgentReply).toBe("after_run");
  });

  it("keeps defaults for preferences saved before newer options existed", async () => {
    localStorage.setItem("multica_comment_composer", JSON.stringify({ state: { sticky: false }, version: 0 }));
    await useCommentComposerStore.persist.rehydrate();
    expect(useCommentComposerStore.getState()).toMatchObject({
      sticky: false,
      runningAgentReply: "steer",
      imageLayout: "thumbnails",
      vimMode: false,
      autoFoldLongComments: false,
    });
  });

  it("shows comment images as thumbnails by default and remembers full size", () => {
    expect(useCommentComposerStore.getState().imageLayout).toBe("thumbnails");
    useCommentComposerStore.getState().setImageLayout("full");
    expect(useCommentComposerStore.getState().imageLayout).toBe("full");
    expect(JSON.parse(localStorage.getItem("multica_comment_composer")!).state.imageLayout).toBe("full");
  });

  it("keeps Vim mode off until turned on, then remembers it", () => {
    expect(useCommentComposerStore.getState().vimMode).toBe(false);
    useCommentComposerStore.getState().setVimMode(true);
    expect(useCommentComposerStore.getState().vimMode).toBe(true);
    expect(JSON.parse(localStorage.getItem("multica_comment_composer")!).state.vimMode).toBe(true);
  });

  it("keeps auto-folding long comments off by default and persists enabling it", () => {
    expect(useCommentComposerStore.getState().autoFoldLongComments).toBe(false);
    useCommentComposerStore.getState().setAutoFoldLongComments(true);
    expect(useCommentComposerStore.getState().autoFoldLongComments).toBe(true);
    expect(JSON.parse(localStorage.getItem("multica_comment_composer")!).state.autoFoldLongComments).toBe(true);
  });
});
