import { afterEach, describe, expect, it } from "vitest";
import { createShortcutChord, createShortcutSequence } from "./definitions";
import { configureShortcutPlatform, configureShortcutRuntime } from "./platform";
import {
  findShortcutConflict,
  getShortcut,
  migrateShortcutState,
  resolveShortcut,
  sanitizeShortcutOverrides,
  useShortcutStore,
} from "./store";

afterEach(() => {
  useShortcutStore.getState().resetAll();
  configureShortcutPlatform(null);
  configureShortcutRuntime(null);
});

describe("shortcut store", () => {
  it("uses defaults, persists overrides, and can disable an action", () => {
    expect(getShortcut("openSearch")).toEqual(
      createShortcutChord("K", { primary: true }),
    );
    expect(getShortcut("send")).toEqual(
      createShortcutChord("Enter", { primary: true }),
    );

    const custom = createShortcutChord("J", { primary: true });
    useShortcutStore.getState().setShortcut("openSearch", custom);
    expect(getShortcut("openSearch")).toEqual(custom);

    useShortcutStore.getState().setShortcut("openSearch", null);
    expect(getShortcut("openSearch")).toBeNull();
  });

  it("removes structurally equal overrides when restoring a default", () => {
    useShortcutStore.getState().setShortcut(
      "createIssue",
      createShortcutChord("I", { primary: true }),
    );
    useShortcutStore.getState().setShortcut(
      "createIssue",
      createShortcutChord("C"),
    );

    expect(useShortcutStore.getState().overrides.createIssue).toBeUndefined();
  });

  it("rejects unsafe programmatic overrides as a store invariant", () => {
    useShortcutStore.getState().setShortcut(
      "send",
      createShortcutChord("C"),
    );
    useShortcutStore.getState().setShortcut(
      "send",
      createShortcutChord("Enter", { shift: true }),
    );
    useShortcutStore.getState().setShortcut(
      "send",
      createShortcutChord("Enter", { primary: true, shift: true }),
    );
    expect(getShortcut("send")).toEqual(
      createShortcutChord("Enter", { primary: true }),
    );
  });

  it("drops persisted Send overrides outside Enter and Mod+Enter", () => {
    expect(
      sanitizeShortcutOverrides({
        send: createShortcutChord("Enter", { shift: true }),
      }),
    ).toEqual({});
  });

  it("keeps browser-only bindings when the runtime is desktop", () => {
    const cmdP = createShortcutChord("P", { primary: true });

    configureShortcutRuntime("desktop");
    expect(sanitizeShortcutOverrides({ openSearch: cmdP })).toEqual({
      openSearch: cmdP,
    });
    useShortcutStore.getState().setShortcut("openSearch", cmdP);
    expect(getShortcut("openSearch")).toEqual(cmdP);

    // The same persisted value hydrating in a browser falls back to default.
    configureShortcutRuntime("web");
    expect(sanitizeShortcutOverrides({ openSearch: cmdP })).toEqual({});
  });

  it("keeps persisted punctuation overrides that remain reachable on desktop", () => {
    const ctrlAmpersand = createShortcutChord("&", { primary: true });

    configureShortcutRuntime("desktop");
    expect(
      sanitizeShortcutOverrides({ openSearch: ctrlAmpersand }),
    ).toEqual({ openSearch: ctrlAmpersand });
  });

  it("finds conflicts against defaults and overrides", () => {
    expect(
      findShortcutConflict(
        "createIssue",
        createShortcutChord("K", { primary: true }),
      ),
    ).toBe("openSearch");

    const custom = createShortcutChord("G", { primary: true });
    useShortcutStore.getState().setShortcut("goInbox", custom);
    expect(findShortcutConflict("goChat", custom)).toBe("goInbox");
  });

  it("treats an Option chord saved under its glyph as taken by the same keypress", () => {
    configureShortcutPlatform("macos");
    useShortcutStore.getState().setShortcut(
      "goInbox",
      createShortcutChord("©", { primary: true, alt: true }),
    );
    const event = {
      key: "©",
      code: "KeyG",
      metaKey: true,
      altKey: true,
      ctrlKey: false,
      shiftKey: false,
    } as KeyboardEvent;
    const physical = createShortcutChord("G", { primary: true, alt: true });
    expect(findShortcutConflict("goChat", physical)).toBeNull();
    expect(findShortcutConflict("goChat", physical, event)).toBe("goInbox");
  });

  it("keeps a persisted Ctrl+Shift+I override on web but not on desktop", () => {
    const devTools = createShortcutChord("I", { primary: true, shift: true });
    configureShortcutPlatform("windows");
    configureShortcutRuntime("web");
    expect(sanitizeShortcutOverrides({ openSearch: devTools })).toEqual({
      openSearch: devTools,
    });
    configureShortcutRuntime("desktop");
    expect(sanitizeShortcutOverrides({ openSearch: devTools })).toEqual({});
  });

  it("migrates v1 string overrides without losing disabled actions", () => {
    expect(
      migrateShortcutState({
        overrides: { openSearch: "Mod+Shift+J", createIssue: null },
      }, 1),
    ).toEqual({
      overrides: {
        openSearch: createShortcutChord("J", { primary: true, shift: true }),
        createIssue: null,
      },
    });
  });

  it("drops malformed current-version storage and unknown actions", () => {
    expect(
      sanitizeShortcutOverrides({
        openSearch: { key: "J", modifiers: { primary: true } },
        findInIssue: createShortcutChord("J"),
        send: createShortcutChord("Enter"),
        goInbox: null,
        goChat: createShortcutChord("Meta"),
        unknownAction: createShortcutChord("X"),
      }),
    ).toEqual({
      send: createShortcutChord("Enter"),
      goInbox: null,
    });

    expect(
      migrateShortcutState({ overrides: "corrupt" }, 2),
    ).toEqual({ overrides: {} });
  });

  it("falls back to defaults instead of disabling when legacy data is invalid", () => {
    expect(
      migrateShortcutState({
        overrides: {
          openSearch: "",
          createIssue: 42,
          goInbox: null,
          unknownAction: "Mod+X",
        },
      }, 1),
    ).toEqual({ overrides: { goInbox: null } });
  });
});

describe("shortcut sequences in the store", () => {
  const seq = (first: string, then: string) => createShortcutSequence(first, createShortcutChord(then));

  it("keeps legacy single-key overrides ahead of newly introduced defaults", () => {
    const custom = createShortcutChord("G");
    const stored = migrateShortcutState({ overrides: { goSettings: custom } }, 2);

    expect(resolveShortcut(stored.overrides, "goSettings")).toEqual(custom);
    expect(resolveShortcut(stored.overrides, "goInbox")).toBeNull();
    expect(resolveShortcut(stored.overrides, "goProjects")).toBeNull();
    expect(resolveShortcut({}, "goInbox")).toEqual(seq("G", "I"));
  });

  it("checks defaults that return when a saved single key becomes a sequence", () => {
    const { setShortcut } = useShortcutStore.getState();
    setShortcut("goSettings", createShortcutChord("G"));
    expect(findShortcutConflict("goSettings", seq("G", "I"))).toBe("goInbox");
    expect(findShortcutConflict("goSettings", seq("G", "S"))).toBeNull();
    expect(findShortcutConflict("goProjects", seq("G", "S"))).toBe("goSettings");
    expect(getShortcut("goInbox")).toBeNull();

    setShortcut("goInbox", null);
    expect(findShortcutConflict("goSettings", seq("G", "I"))).toBeNull();
    setShortcut("goInbox", seq("Y", "I"));
    expect(findShortcutConflict("goSettings", seq("G", "I"))).toBeNull();
    expect(findShortcutConflict("goSettings", seq("Y", "I"))).toBe("goInbox");
  });

  it("keeps an explicitly assigned sequence when its default owner is reset", () => {
    const { setShortcut, resetShortcut } = useShortcutStore.getState();
    setShortcut("goInbox", createShortcutChord("Y"));
    setShortcut("goSettings", seq("G", "I"));
    resetShortcut("goInbox");
    expect(getShortcut("goInbox")).toBeNull();
    expect(getShortcut("goSettings")).toEqual(seq("G", "I"));
    expect(getShortcut("goMyIssues")).toEqual(seq("G", "M"));
    expect(findShortcutConflict("goSettings", seq("G", "I"))).toBeNull();
    expect(findShortcutConflict("goProjects", seq("G", "I"))).toBe("goSettings");

    resetShortcut("goSettings");
    expect(getShortcut("goInbox")).toEqual(seq("G", "I"));
  });

  it("preserves explicit sequences and ignores disabled or unrelated overrides", () => {
    expect(resolveShortcut({ goSettings: null }, "goInbox")).toEqual(seq("G", "I"));
    expect(resolveShortcut({ goSettings: createShortcutChord("Z") }, "goInbox")).toEqual(seq("G", "I"));
    expect(resolveShortcut({ goSettings: seq("G", "S") }, "goInbox")).toEqual(seq("G", "I"));
    expect(resolveShortcut({ goSettings: createShortcutChord("G"), goInbox: seq("G", "N") }, "goInbox"))
      .toEqual(seq("G", "N"));
    expect(resolveShortcut({ goSettings: createShortcutChord("G"), goInbox: null }, "goInbox")).toBeNull();
    expect(resolveShortcut({ goSettings: createShortcutChord("G") }, "createIssue"))
      .toEqual(createShortcutChord("C"));
  });

  it("keeps a stored sequence, and drops a malformed or longer one", () => {
    expect(sanitizeShortcutOverrides({ goSettings: seq("G", "S") })).toEqual({ goSettings: seq("G", "S") });
    expect(
      sanitizeShortcutOverrides({ goSettings: { ...createShortcutChord("G"), then: { key: "S" } } }),
    ).toEqual({});
    expect(
      sanitizeShortcutOverrides({ goSettings: createShortcutSequence("G", seq("S", "T")) }),
    ).toEqual({});
    expect(sanitizeShortcutOverrides({ createIssue: seq("G", "N") })).toEqual({});
  });

  it("takes a key that starts another action's sequence, and the other way round", () => {
    expect(findShortcutConflict("createIssue", createShortcutChord("G"))).toBe("goInbox");
    expect(findShortcutConflict("goSettings", seq("C", "S"))).toBe("createIssue");
    expect(findShortcutConflict("goSettings", seq("G", "I"))).toBe("goInbox");
    expect(findShortcutConflict("goSettings", seq("G", "S"))).toBeNull();
    expect(findShortcutConflict("goInbox", seq("G", "N"))).toBeNull();
  });

  it("reports conflicts against fixed list/cursor and filter keys (J, K, X, Space, /)", () => {
    expect(findShortcutConflict("createIssue", createShortcutChord("X"))).toBe("listSelect");
    expect(findShortcutConflict("createIssue", createShortcutChord("Space"))).toBe("listPeek");
    expect(findShortcutConflict("createIssue", createShortcutChord("/"))).toBe("collectionSearch");
    // Sequences starting with a fixed list/filter key also conflict.
    expect(findShortcutConflict("goSettings", seq("X", "S"))).toBe("listSelect");
    expect(findShortcutConflict("goSettings", seq("/", "S"))).toBe("collectionSearch");

    // Disabling inbox J/K still protects list cursor J/K for other actions.
    useShortcutStore.getState().setShortcut("nextInboxItem", null);
    useShortcutStore.getState().setShortcut("prevInboxItem", null);
    expect(findShortcutConflict("createIssue", createShortcutChord("J"))).toBe("listMoveDown");
    expect(findShortcutConflict("createIssue", createShortcutChord("K"))).toBe("listMoveUp");
    // Inbox J/K remain exempt so they can be restored or rebound to J/K.
    expect(findShortcutConflict("nextInboxItem", createShortcutChord("J"))).toBeNull();
    expect(findShortcutConflict("prevInboxItem", createShortcutChord("K"))).toBeNull();
  });
});
